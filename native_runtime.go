// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"time"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func (r *Runtime) openEndpoint(conn Conn, e Endpoint) error {
	if f := r.opts.Framed; f != nil {
		if err := f.prepare(e); err != nil {
			return err
		}
		c := &f.conns[e.slot]
		r.sends[conn] = &c.state
		r.connBufs[conn] = c.inputs[0].data[:]
	} else {
		r.openConn(conn)
	}
	r.attachEndpoint(conn, e)
	return nil
}

func (f *Framed) releaseInput(c *framedConn) {
	if c.settled && c.loans == 0 && c.inputCharge.ledger != nil {
		charge := c.inputCharge
		c.inputCharge = Reservation{}
		c.endpoint.owner.observe(c.endpoint, ReleaseObservation, uint64(len(c.inputs)))
		_ = charge.Return()
	}
}

func (f *Framed) settled(c *framedConn) {
	c.settled = true
	f.stop(c)
	// All target CQEs have settled before this method, including any send loan.
	if c.head >= 0 {
		f.complete(c, ErrClosed)
	}
	control := c.controlCharge
	c.controlCharge = Reservation{}
	_ = control.Return()
	f.releaseInput(c)
}

func (f *Framed) notify(c *framedConn, i int) {
	if fn := f.options.OnReceipt; fn != nil {
		c.endpoint.owner.depth++
		fn(Receipt{accepted: Draft{f, c.endpoint, i, c.records[i].generation}})
		c.endpoint.owner.depth--
	}
}

func (f *Framed) complete(c *framedConn, err error) {
	i := c.head
	r := &c.records[i]
	c.head = r.next
	if c.head < 0 {
		c.tail = -1
	}
	r.next = -1
	r.host = false
	f.releaseBlocks(c, r)
	if !r.result.Done {
		r.result.Done, r.result.Err = true, err
		r.result.Written = max(0, r.offset-r.headerLen)
	}
	r.phase = frameReceipt
	f.notify(c, i)
}

func (c *framedConn) failInput(reason error) {
	// A drained EOF and an earlier failure are terminal inbox results.
	if c.inputErr == nil && (!c.inputEnd || c.inboxLength > 0) {
		c.inputErr = reason
	}
}

func (f *Framed) stop(c *framedConn) {
	c.failInput(ErrClosed)
	c.inputEnd, c.outputEnd = true, true
	c.cursor, c.length = 0, 0
	f.discardInput(c)
	// Only the current record can have a host loan. Mark its outcome now,
	// but retain the storage until the target CQE or settled close path.
	i := c.head
	if i < 0 {
		return
	}
	r := &c.records[i]
	if r.host {
		first := !r.result.Done
		r.result.Done, r.result.Err = true, ErrClosed
		r.result.Written = max(0, r.offset-r.headerLen)
		i = r.next
		r.next = -1
		c.tail = c.head
		if first {
			f.notify(c, c.head)
		}
	} else {
		c.head, c.tail = -1, -1
	}
	for i >= 0 {
		r = &c.records[i]
		next := r.next
		r.result.Done, r.result.Err = true, ErrClosed
		r.result.Written = max(0, r.offset-r.headerLen)
		f.releaseBlocks(c, r)
		r.phase, r.next = frameReceipt, -1
		f.notify(c, i)
		i = next
	}
}

func (f *Framed) receive(ctx context.Context, c *framedConn, cqe *uring.CQEView) {
	if !c.endpoint.owner.slots[c.endpoint.slot].life.live() || c.inputEnd {
		return
	}
	if cqe.Res > 0 {
		// The owner pump parses once after the whole CQE batch is dispatched.
		return
	}
	if err := runtimeCQEError(cqe); err != nil {
		if iox.IsWouldBlock(err) {
			return
		}
		c.endpoint.owner.abort(c.endpoint, err)
		return
	}
	if err := c.decoder.Finish(); err != nil {
		c.endpoint.owner.abort(c.endpoint, err)
		return
	}
	// A receive may reserve the next frame before discovering clean EOF.
	if c.assembling >= 0 {
		i := c.assembling
		c.assembling = -1
		f.returnMessage(c, i)
	}
	c.inputEnd = true
	f.endNotice(c, Input)
}

func (f *Framed) decode(c *framedConn) bool {
	if c.cursor == c.length || c.inputEnd {
		return false
	}
	e := c.endpoint
	if err := f.runtime.opts.Policy.check(e, ResumeFrontier, time.Now()); err != nil {
		e.owner.abort(e, err)
		return true
	}
	if f.stream != nil {
		return f.stream.deliver(c)
	}
	progress := false
	for range f.options.Quantum {
		if c.cursor == c.length || !e.owner.slots[e.slot].life.live() || c.inputEnd {
			break
		}
		now := time.Now()
		if err := f.runtime.opts.Policy.check(e, DeliveryFrontier, now); err != nil {
			e.owner.abort(e, err)
			return true
		}
		if err := f.reserveMessage(c); err != nil {
			if !iox.IsWouldBlock(err) {
				e.owner.abort(e, err)
				return true
			}
			return progress
		}
		block := &c.inputs[c.active]
		start := c.cursor
		n, chunk, err := c.decoder.Decode(block.bytes(c.cursor, c.length))
		c.cursor += n
		progress = progress || n > 0
		if err != nil && err != framer.ErrMore {
			e.owner.abort(e, err)
			return true
		}
		if len(c.messages) > 0 {
			f.assemble(c, chunk, start, n, now)
		} else if fn := f.options.OnChunk; fn != nil && (chunk.Begin || chunk.End || len(chunk.Data) > 0) {
			fn(e, InputChunk{Chunk: chunk, owner: f, endpoint: e, block: c.active, generation: block.generation})
			if f.runtime.isStopping() {
				break
			}
		}
	}
	return progress
}

func (f *Framed) send(c *framedConn) error {
	if c.head < 0 {
		return nil
	}
	r := &c.records[c.head]
	if r.host {
		return nil
	}
	conn := c.endpoint.owner.slots[c.endpoint.slot].admission.Conn
	if err := f.runtime.policyEligibility(conn); err != nil {
		return err
	}
	if r.headerLen+r.length == 0 {
		f.complete(c, nil)
		return nil
	}
	var data []byte
	off := r.offset
	if off < r.headerLen {
		data = r.header[off:r.headerLen:r.headerLen]
	} else {
		off -= r.headerLen
		block := off / 8192
		end := min(8192, r.length-block*8192)
		data = c.blocks[r.blocks[block]][off%8192 : end : end]
	}
	tok, err := submitReserved(f.runtime, &f.runtime.writeSQE, SendOp{FD: int32(conn), Buf: data})
	if err != nil {
		return err
	}
	r.host = true
	f.runtime.rememberRoute(tok, runtimeRouteSend, int32(conn))
	return nil
}

func (f *Framed) written(c *framedConn, cqe *uring.CQEView) {
	if c.head < 0 {
		return
	}
	r := &c.records[c.head]
	r.host = false
	if r.result.Done {
		// Preserve target progress reported after the stop decision.
		if cqe.Res > 0 {
			r.offset += int(cqe.Res)
			r.result.Written = max(0, r.offset-r.headerLen)
		}
		f.complete(c, r.result.Err)
		return
	}
	if err := runtimeCQEError(cqe); err != nil || cqe.Res == 0 {
		if iox.IsWouldBlock(err) {
			return
		}
		if err == nil {
			err = ErrClosed
		}
		c.endpoint.owner.fail(c.endpoint, err, c)
		return
	}
	r.offset += int(cqe.Res)
	if r.offset == r.headerLen+r.length {
		f.complete(c, nil)
	}
}

// End closes one direction without needing ordinary data credits. Output
// waits for every accepted frame before SHUT_WR. Input abandons decoding and
// queued messages even after peer EOF, and performs SHUT_RD if input is live;
// it does not release a still-live receive target or consumer-held message.
// Repeating End is harmless. Both ended directions permit whole-stream close.
// OnEnd runs under Runtime dispatch. Callback-requested shutdown follows the
// outermost callback; shutdown errors go to HandleError, preserving End's result.
func (f *Framed) End(e Endpoint, direction Direction) error {
	c := f.lookup(e)
	if c == nil || !e.owner.slots[e.slot].life.live() {
		return ErrClosed
	}
	if direction != Input && direction != Output {
		return ErrInvalidParam
	}
	conn := e.owner.slots[e.slot].admission.Conn
	if _, pending := f.runtime.pendingConns[conn]; pending {
		return ErrNotConnected
	}
	if direction == Output {
		c.outputEnd = true
		return nil
	}
	if c.inputEnd && c.inboxLength == 0 {
		return nil
	}
	if !c.inputEnd {
		if errno := zcall.Shutdown(uintptr(int32(conn)), zcall.SHUT_RD); errno != 0 {
			return zcall.Errno(errno)
		}
	}
	c.inputEnd = true
	c.cursor, c.length = 0, 0
	if len(c.messages) > 0 {
		c.inputErr = ErrClosed
		if f.options.AssemblyTimeout > 0 {
			e.owner.disarm(e.slot*e.owner.deadlineKinds + 2)
		}
		f.discardInput(c)
	}
	f.endNotice(c, Input)
	return nil
}

func (f *Framed) endNotice(c *framedConn, direction Direction) {
	if direction == Input {
		if c.inboxLength > 0 || c.inputNoticed {
			return
		}
		c.inputNoticed = true
	}
	p := c.endpoint.owner
	rt := f.runtime
	ownsDispatch := !rt.dispatchActive && !rt.shutdownActive
	if ownsDispatch {
		rt.dispatchActive = true
	}
	p.depth++
	if fn := f.options.OnEnd; fn != nil {
		fn(c.endpoint, direction)
	}
	if c.inputEnd && c.outputDone && c.inboxLength == 0 && c.endpoint.owner.slots[c.endpoint.slot].life.live() {
		_ = f.runtime.Close(c.endpoint.owner.slots[c.endpoint.slot].admission.Conn)
	}
	p.depth--
	if ownsDispatch {
		_ = rt.finishDispatch(nil)
	}
}

// Aligned reads and writes share a visit unless the sweep starts between
// them. When the orders differ, each direction checks its own resident.
// Only the output visit decodes and handles shutdown.
func (f *Framed) pump(ctx context.Context) bool {
	progress := false
	start, next := f.pumpStart, -1
	n := len(f.conns)
	lag := f.readLag
	steps := n + start%2
	if lag != 0 {
		steps = 2 * n
	}
	front, posted, waiting := false, false, false
	for step := range steps {
		if f.runtime.isStopping() {
			break
		}
		i := start/2 + step
		rx, tx := step != 0 || start%2 == 0, step < n
		if lag != 0 {
			i = (start + step) / 2
			rx = (start+step)%2 == 0
			tx = !rx
		}
		if i >= n {
			i -= n
		}
		slot := i
		if !tx {
			slot -= lag
			if slot < 0 {
				slot += n
			}
		}
		c := &f.conns[slot]
		e := c.endpoint
		if e.owner == nil || e.owner.lookup(e) == nil || !e.owner.slots[e.slot].life.live() {
			continue
		}
		conn := e.owner.slots[e.slot].admission.Conn
		if _, pending := f.runtime.pendingConns[conn]; pending {
			continue
		}
		if tx {
			if f.decode(c) {
				progress = true
			}
			if !e.owner.slots[e.slot].life.live() || f.runtime.isStopping() {
				continue
			}
		}
		if rx {
			if !c.inputEnd && c.cursor == c.length && (len(c.inputs) > 1 || c.loans == 0) && !c.state.isReading() {
				if err := f.runtime.startRecv(conn, &c.state); !iox.IsWouldBlock(err) {
					progress = true
					if err != nil {
						e.owner.abort(e, err)
						continue
					}
				} else if c.state.receiving == inputPrepared && next < 0 {
					if step == 0 {
						front = true
					} else {
						next = 2 * i
					}
				}
			}
		}
		if !tx {
			continue
		}
		if c.head >= 0 && !c.records[c.head].host {
			head := &c.records[c.head]
			if err := f.send(c); !iox.IsWouldBlock(err) {
				progress = true
				if err != nil {
					e.owner.abort(e, err)
					continue
				}
				// An empty stream record can finish without a host request.
				posted = posted || head.host
			} else {
				waiting = true
				if next < 0 {
					next = 2*i + 1
				}
			}
		}
		if c.outputEnd && !c.outputDone && c.head < 0 && e.owner.slots[e.slot].life.live() && !f.runtime.isStopping() {
			if errno := zcall.Shutdown(uintptr(int32(conn)), zcall.SHUT_WR); errno != 0 {
				e.owner.abort(e, zcall.Errno(errno))
			} else {
				c.outputDone = true
				f.endNotice(c, Output)
			}
			progress = true
		}
	}
	// A reserve-only post can advance the writers without spending a
	// reader's turn. Move the read positions with the start to cancel
	// that shift for every reader.
	if front {
		next = start
		if posted && waiting {
			next += 2
			if next == 2*n {
				next = 0
			}
			lag++
			if lag == n {
				lag = 0
			}
		}
	}
	if next < 0 {
		lag = 0
	}
	f.pumpStart = max(next, 0)
	f.readLag = lag
	return progress
}
