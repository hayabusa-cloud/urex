// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/zcall"
)

const (
	packetAttemptLive = frameReceipt + 1 + iota
	packetAttemptDone
)

// PacketAttempt identifies one published send and owns its packet loan.
// Copies refer to the same attempt; Recover or Return invalidates all of them.
type PacketAttempt struct{ published PacketDraft }

// PacketAttemptResult separates the logical result from the terminal target.
// Cancel or host closure can fix Done/Err before Released. When Released is
// true, Written and TargetErr describe the actual target, even after cancellation.
// EAGAIN sets logical ErrWouldBlock while TargetErr retains the kernel errno.
// PublishedAt estimates SQ publication time; ObservedAt is CQE observation time.
// Neither is a network transmission timestamp or evidence of peer delivery.
type PacketAttemptResult struct {
	DatagramResult
	PublishedAt time.Time
	TargetErr   error
}

// TrySubmit publishes exactly one send using a sealed packet from this host.
// Requires DatagramOptions.Attempts. Success consumes packet; any error retains
// it and publishes nothing. One TX target is admitted at a time, including its
// referencing cancellation. EAGAIN, EINTR and short results terminate the attempt;
// the host never resubmits it. After EAGAIN, use [PacketAttempt.Recover] to
// reclaim the packet and offer it again when the protocol permits. To park until
// writability and submission capacity return, register [PacketWaitSubmit] with
// [Datagrams.WaitWritable].
func (p *Datagrams) TrySubmit(packet Packet) (PacketAttempt, error) {
	d := packet.sealed
	if !p.options.Attempts || d.owner != p {
		return PacketAttempt{}, ErrInvalidParam
	}
	r := d.lookup(frameSealed)
	if r == nil || p.closing || p.runtime.isStopping() {
		return PacketAttempt{}, ErrClosed
	}
	if p.txToken != 0 || p.txCancel != 0 {
		return PacketAttempt{}, ErrWouldBlock
	}
	r.buffer.send(r.length, r.path)
	now := time.Now()
	tok, err := submitBackendOpConcrete(p.runtime.backend, SendMsgOp{FD: p.fd, Msg: &r.buffer.msg})
	if err != nil {
		return PacketAttempt{}, err
	}
	r.phase, r.next = packetAttemptLive, -1
	r.result, r.targetErr, r.publishedAt = DatagramResult{}, nil, now
	p.head, p.tail, p.txToken = d.slot, d.slot, tok
	p.txPoll, p.txCancelWanted, p.txCancelRequested = false, false, false
	p.remember(tok, packetSend)
	return PacketAttempt{published: d}, nil
}

// Observe returns the current logical and target facts, or false after recovery
// or return. OnAttempt is called when the logical result or release changes.
func (a PacketAttempt) Observe() (PacketAttemptResult, bool) {
	d := a.published
	r := d.lookup(packetAttemptLive)
	if r == nil {
		r = d.lookup(packetAttemptDone)
	}
	if r == nil {
		return PacketAttemptResult{}, false
	}
	return PacketAttemptResult{r.result, r.publishedAt, r.targetErr}, true
}

// Cancel fixes an unfinished attempt's logical result to ErrClosed and requests
// cancellation of only its target. Polling publishes the cancellation when
// capacity permits. It neither closes the UDP host nor proves non-transmission.
// Observe the eventual Released, Written and TargetErr before recovery/return.
// Cancel is idempotent for a valid attempt, including after target completion.
// A changed result invokes OnAttempt synchronously under Runtime dispatch.
// Callback-requested shutdown runs after the outermost callback returns; any shutdown
// error goes to HandleError and does not change cancellation's accepted result.
func (a PacketAttempt) Cancel() error {
	d := a.published
	r := d.lookup(packetAttemptLive)
	if r == nil {
		if d.lookup(packetAttemptDone) != nil {
			return nil
		}
		return ErrClosed
	}
	if !r.result.Done {
		r.result.Done, r.result.Err = true, ErrClosed
		d.owner.txCancelWanted = true
		rt := d.owner.runtime
		ownsDispatch := !rt.dispatchActive && !rt.shutdownActive
		if ownsDispatch {
			rt.dispatchActive = true
		}
		d.owner.notifyPacket(d.slot)
		if ownsDispatch {
			// Cancellation is already accepted; shutdown reports its own errors.
			_ = rt.finishDispatch(nil)
		}
	}
	return nil
}

// Recover consumes a released attempt and returns its unchanged sealed packet
// with a new generation. It does not decide whether a retry is safe: inspect
// TargetErr/Written and recheck protocol/path/key eligibility first. The packet
// is returnable even after host closure. ErrWouldBlock retains the attempt when
// its target is live or the slot's generation space is exhausted.
func (a PacketAttempt) Recover() (Packet, error) {
	d := a.published
	if d.lookup(packetAttemptLive) != nil {
		return Packet{}, ErrWouldBlock
	}
	r := d.lookup(packetAttemptDone)
	if r == nil {
		return Packet{}, ErrClosed
	}
	if r.generation == ^uint64(0) {
		return Packet{}, ErrWouldBlock
	}
	r.generation++
	r.phase = frameSealed
	d.generation = r.generation
	return Packet{sealed: d}, nil
}

// Return consumes a released attempt and returns its storage to the host.
// A live target returns ErrWouldBlock and retains the attempt.
func (a PacketAttempt) Return() error {
	d := a.published
	if d.lookup(packetAttemptLive) != nil {
		return ErrWouldBlock
	}
	if d.lookup(packetAttemptDone) == nil {
		return ErrClosed
	}
	d.owner.returnRecord(d.slot)
	return nil
}

// PacketWaitKind selects the resource a parked packet producer needs.
type PacketWaitKind uint8

const (
	// PacketWaitStorage waits for a free Borrow record, independently of TX.
	PacketWaitStorage PacketWaitKind = iota + 1
	// PacketWaitSubmit waits for TX, SQ and request-context capacity, and for
	// socket writability after EAGAIN. It does not require a free packet record.
	PacketWaitSubmit
)

// PacketWait identifies one pending producer notification. It is comparable;
// callbacks receive the exact handle returned by WaitWritable.
type PacketWait struct {
	owner      *Datagrams
	generation uint64
}

// WaitWritable registers one owner notification for an attempt-mode host.
// OnWritable must be configured. WaitWritable returns before OnWritable runs.
// The runtime rechecks capacity when it next services the host. A wait
// registered in OnPacket can fire later in the same [Runtime.Poll].
//
// The host consumes the wait before calling OnWritable with nil when ready,
// [ErrClosed] on host closure, or a readiness error. Readiness reserves no
// capacity. A second registration while a wait is pending returns [ErrWouldBlock].
// OnWritable can call [Driver.Wake]. Keep DriverState.Ready clear while blocked.
func (p *Datagrams) WaitWritable(kind PacketWaitKind) (PacketWait, error) {
	if !p.options.Attempts || p.options.OnWritable == nil || kind < PacketWaitStorage || kind > PacketWaitSubmit {
		return PacketWait{}, ErrInvalidParam
	}
	if !p.active() {
		return PacketWait{}, ErrClosed
	}
	if p.waitKind != 0 || p.waitGeneration == ^uint64(0) {
		return PacketWait{}, ErrWouldBlock
	}
	p.waitGeneration++
	p.waitKind = kind
	return PacketWait{p, p.waitGeneration}, nil
}

// Cancel suppresses this pending notification. An associated readiness poll is
// retired by the owner; no packet target or other wait generation is canceled.
// An already notified, canceled or stale handle returns ErrClosed.
func (w PacketWait) Cancel() error {
	p := w.owner
	if p == nil || p.waitKind == 0 || p.waitGeneration != w.generation {
		return ErrClosed
	}
	p.waitKind = 0
	if p.txToken != 0 && p.txPoll && p.txWaitGeneration == w.generation {
		p.txCancelWanted = true
	}
	return nil
}

func (p *Datagrams) notifyWait(err error) bool {
	if p.waitKind == 0 {
		return false
	}
	w := PacketWait{p, p.waitGeneration}
	p.waitKind = 0
	p.options.OnWritable(w, err)
	return true
}

func (p *Datagrams) submissionAvailable() bool {
	if p.txToken != 0 || p.txCancel != 0 || p.txPoll || p.runtime.ring.SQAvailable() == 0 {
		return false
	}
	// SQ slots and completion contexts have different lifetimes. Check both;
	// a free SQ alone must not wake a producer while every target is still live.
	ext := p.runtime.ring.ExtSQE()
	if ext == nil {
		return false
	}
	p.runtime.ring.PutExtSQE(ext)
	return true
}

func (p *Datagrams) pumpAttempts() bool {
	progress := false
	if p.txToken != 0 && p.txCancelWanted && !p.txCancelRequested {
		progress = p.cancelWrite()
	}
	if p.txToken == 0 && p.txCancel == 0 && p.txPoll && p.waitKind == PacketWaitSubmit {
		tok, err := submitBackendOpConcrete(p.runtime.backend, PollAddOp{FD: p.fd, Events: zcall.POLLOUT})
		if err == nil {
			p.txToken = tok
			p.remember(tok, packetWriteReady)
			p.txWaitGeneration = p.waitGeneration
			p.txCancelWanted, p.txCancelRequested = false, false
			progress = true
		} else if !iox.IsWouldBlock(err) {
			return p.notifyWait(err) || progress
		}
	}
	if p.waitKind == PacketWaitStorage && p.freeRecord >= 0 ||
		p.waitKind == PacketWaitSubmit && p.submissionAvailable() {
		return p.notifyWait(nil) || progress
	}
	return progress
}
