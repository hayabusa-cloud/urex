// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"errors"
	"io"
	"time"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

const (
	packetReceive uint8 = iota + 1
	packetSend
	packetReadReady
	packetWriteReady
	packetCancelRead
	packetCancelWrite
)

type packetRoute struct {
	owner *Datagrams
	kind  uint8
}

// Keep a target's identity unavailable for reuse while a published cancellation
// can still match it. Target completion releases payload readers, but not this
// numeric cancellation reference. Both CQE orders discharge the same pair.
func (p *Datagrams) recycle(kind uint8, cqe *uring.ExtCQE) {
	switch kind {
	case packetReceive, packetReadReady:
		// A closing host can cancel this context and cannot submit another receive.
		return
	case packetSend, packetWriteReady:
		if cqe.Ext == p.queuedTX {
			// The host owns this context for its lifetime. Only Close can
			// cancel a queued target, and Close prevents its resubmission.
			return
		}
		if p.txCancel != 0 {
			p.txRetired = cqe.Ext
			return
		}
	case packetCancelRead:
		p.runtime.settleCancel(cqe, nil)
		return
	case packetCancelWrite:
		p.runtime.settleCancel(cqe, p.txRetired)
		p.txRetired = nil
		return
	}
	p.runtime.ring.PutExtSQE(cqe.Ext)
}

func (p *Datagrams) remember(tok takt.Token, kind uint8) {
	p.runtime.packetRoutes.Store(tok, packetRoute{p, kind})
}

func (p *Datagrams) report(err error) {
	if p.options.OnError != nil {
		p.options.OnError(err)
	} else {
		p.runtime.handler.HandleError(p.runtime.runtimeContext(), err)
	}
}

func (r *Runtime) pumpDatagrams() bool {
	progress := false
	for i, p := range r.datagrams {
		if p.closing || r.isStopping() {
			return r.pumpDatagramSuffix(i) || progress
		}
		if p.pumpOpen() {
			progress = true
		}
	}
	return progress
}

// Only the suffix starting at the first closing host can lose entries.
// Swap survivors into the gaps so later callbacks still see each host once.
func (r *Runtime) pumpDatagramSuffix(first int) bool {
	progress := false
	n := first
	for i := first; i < len(r.datagrams); i++ {
		p := r.datagrams[i]
		if p.closing || r.isStopping() {
			p.closing = true
			if p.drain() {
				progress = true
			}
			if p.Retired() {
				continue
			}
		} else if p.pumpOpen() {
			progress = true
		}
		if i != n {
			r.datagrams[n], r.datagrams[i] = p, r.datagrams[n]
		}
		n++
	}
	clear(r.datagrams[n:])
	r.datagrams = r.datagrams[:n]
	return progress
}

// A caller can return the last loan between sweeps.
func (r *Runtime) datagramsRetired() bool {
	for _, p := range r.datagrams {
		if !p.Retired() {
			return false
		}
	}
	return true
}

func (p *Datagrams) pumpOpen() bool {
	if p.fd < 0 {
		return false
	}
	progress := false
	if p.rxToken == 0 {
		err := p.receive()
		if err == nil {
			progress = p.rxToken != 0
		} else if !errors.Is(err, ErrWouldBlock) {
			p.report(err)
			p.closing = true
		}
	}
	if p.closing || p.runtime.isStopping() {
		return progress
	}
	if p.options.Attempts {
		return p.pumpAttempts() || progress
	}
	if p.txToken == 0 && p.head >= 0 {
		err := p.submitQueuedHead()
		if err == nil {
			progress = true
		} else if !errors.Is(err, ErrWouldBlock) {
			p.finishPacket(err, 0, time.Time{})
			progress = true
		}
	}
	return progress
}

func (p *Datagrams) receive() error {
	ctx := uring.PackExtended(&p.rxSQE)
	if p.rxPoll {
		if err := (PollAddOp{FD: p.fd, Events: zcall.POLLIN}).submit(p.runtime.ring, ctx); err != nil {
			return err
		}
		p.rxToken = tokenFromContext(ctx)
		p.remember(p.rxToken, packetReadReady)
		return nil
	}
	slot := p.freeInput
	if slot < 0 {
		return ErrWouldBlock
	}
	b := &p.inputs[slot]
	b.buffer.receive()
	if err := (ReceiveMsgOp{FD: p.fd, Msg: &b.buffer.msg}).submit(p.runtime.ring, ctx); err != nil {
		return err
	}
	p.freeInput = b.next
	p.rxToken, p.rxSlot = tokenFromContext(ctx), slot
	p.remember(p.rxToken, packetReceive)
	return nil
}

func (p *Datagrams) submitQueuedHead() error {
	ctx := uring.PackExtended(p.queuedTX)
	var err error
	kind := packetSend
	if p.txPoll {
		err = (PollAddOp{FD: p.fd, Events: zcall.POLLOUT}).submit(p.runtime.ring, ctx)
		kind = packetWriteReady
	} else {
		r := &p.records[p.head]
		r.buffer.send(r.length, r.path)
		err = (SendMsgOp{FD: p.fd, Msg: &r.buffer.msg}).submit(p.runtime.ring, ctx)
	}
	if err != nil {
		return err
	}
	p.txToken = tokenFromContext(ctx)
	p.remember(p.txToken, kind)
	return nil
}

func packetWouldBlock(res int32) bool { return res == -int32(zcall.EAGAIN) }

func (p *Datagrams) complete(kind uint8, cqe *uring.ExtCQE) {
	p.dispatchDepth++
	defer func() { p.dispatchDepth-- }()
	if p.runtime.isStopping() {
		p.closing = true
	}
	now := time.Now()
	switch kind {
	case packetCancelRead:
		p.rxCancel = 0
	case packetCancelWrite:
		p.txCancel = 0
	case packetReadReady:
		p.rxToken, p.rxPoll = 0, false
		if cqe.Res < 0 && !p.closing {
			p.report(zcall.Errno(-cqe.Res))
			p.closing = true
		}
	case packetWriteReady:
		p.txToken = 0
		if p.options.Attempts {
			p.txPoll = cqe.Res < 0
			if cqe.Res < 0 && !p.closing && !p.txCancelWanted && p.waitKind == PacketWaitSubmit && p.txWaitGeneration == p.waitGeneration {
				p.notifyWait(zcall.Errno(-cqe.Res))
			}
			return
		}
		p.txPoll = false
		if cqe.Res < 0 && !p.closing {
			p.finishPacket(zcall.Errno(-cqe.Res), 0, now)
		}
	case packetReceive:
		p.rxToken = 0
		slot := p.rxSlot
		b := &p.inputs[slot]
		p.rxSlot = -1
		defer p.returnInput(slot)
		if p.closing {
			return
		}
		if packetWouldBlock(cqe.Res) {
			p.rxPoll = true
			return
		}
		if cqe.Res == -int32(zcall.EINTR) {
			return
		}
		if cqe.Res < 0 {
			switch -cqe.Res {
			case int32(zcall.EBADF), int32(zcall.EINVAL), int32(zcall.EFAULT), int32(zcall.ENOTSOCK):
				p.closing = true
			}
			p.report(zcall.Errno(-cqe.Res))
			return
		}
		b.length = min(int(cqe.Res), len(b.buffer.data))
		b.info = p.metadata(&b.buffer, now)
		if !b.info.Peer.IsValid() {
			p.report(ErrInvalidParam)
			return
		}
		if p.options.OnPacket != nil {
			b.generation++
			b.delivering, b.issued = true, false
			p.options.OnPacket(PacketView{p, slot, b.generation})
			b.delivering = false
		}
	case packetSend:
		p.txToken = 0
		if !p.options.Attempts && !p.closing && packetWouldBlock(cqe.Res) {
			p.txPoll = true
			return
		}
		if !p.options.Attempts && !p.closing && cqe.Res == -int32(zcall.EINTR) {
			return
		}
		var err error
		if cqe.Res < 0 {
			err = zcall.Errno(-cqe.Res)
		} else if int(cqe.Res) != p.records[p.head].length {
			err = io.ErrShortWrite
		}
		if p.options.Attempts {
			p.records[p.head].targetErr = err
			p.txPoll = packetWouldBlock(cqe.Res)
			if p.txPoll {
				err = ErrWouldBlock
			}
		}
		if p.closing {
			err = ErrClosed
		}
		p.finishPacket(err, max(0, int(cqe.Res)), now)
	}
}

func (p *Datagrams) notifyPacket(slot int) {
	if p.options.Attempts {
		if p.options.OnAttempt != nil {
			p.options.OnAttempt(PacketAttempt{published: PacketDraft{p, slot, p.records[slot].generation}})
		}
	} else if p.options.OnReceipt != nil {
		p.options.OnReceipt(PacketReceipt{queued: PacketDraft{p, slot, p.records[slot].generation}})
	}
}

func (p *Datagrams) finishPacket(err error, written int, now time.Time) {
	i := p.head
	r := &p.records[i]
	p.head = r.next
	if p.head < 0 {
		p.tail = -1
	}
	if !r.result.Done {
		r.result.Done, r.result.Err = true, err
	}
	r.result.Written += written
	r.result.Released, r.result.ObservedAt = true, now
	r.phase, r.next = frameReceipt, -1
	if p.options.Attempts {
		r.phase = packetAttemptDone
	}
	p.notifyPacket(i)
}

func (p *Datagrams) cancel(target takt.Token, kind uint8) (takt.Token, error) {
	tok, err := p.runtime.submitCancel(target)
	if err != nil {
		return 0, err
	}
	p.remember(tok, kind)
	return tok, nil
}

func (p *Datagrams) drain() bool {
	progress := p.notifyWait(ErrClosed)
	if p.head >= 0 {
		if p.txToken != 0 && !p.txPoll {
			r := &p.records[p.head]
			if !r.result.Done {
				r.result.Done, r.result.Err = true, ErrClosed
				p.notifyPacket(p.head)
				progress = true
			}
		} else {
			p.finishPacket(ErrClosed, 0, time.Time{})
			progress = true
		}
	}
	if p.rxToken != 0 && !p.rxCancelRequested {
		tok, err := p.cancel(p.rxToken, packetCancelRead)
		if err == nil {
			p.rxCancel, p.rxCancelRequested = tok, true
			progress = true
		} else if !errors.Is(err, ErrWouldBlock) {
			p.report(err)
		}
	}
	if p.txToken != 0 && !p.txCancelRequested {
		progress = p.cancelWrite() || progress
	}
	if p.fd >= 0 && p.rxToken == 0 && p.txToken == 0 && p.rxCancel == 0 && p.txCancel == 0 && p.dispatchDepth == 0 {
		errno := zcall.Close(uintptr(p.fd))
		p.fd = -1
		if errno != 0 && errno != uintptr(zcall.EBADF) {
			p.report(zcall.Errno(errno))
		}
		progress = true
	}
	return progress
}

func (p *Datagrams) cancelWrite() bool {
	tok, err := p.cancel(p.txToken, packetCancelWrite)
	if err == nil {
		p.txCancel, p.txCancelRequested = tok, true
		return true
	}
	if !errors.Is(err, ErrWouldBlock) {
		p.report(err)
	}
	return false
}
