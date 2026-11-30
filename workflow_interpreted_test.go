// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.
//go:build linux

package urex_test

import (
	_ "embed"
	"encoding/json"
	"io"
	"testing"

	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/examples/workflow"
)

// The reference interpreter consumes the same source graph checked by the
// emitter and recognizer. Construction is cold. It does not call emitted code.
//
//go:embed examples/workflow/echo.json
var echoGraph []byte

type sourceNode struct {
	Op                   string
	Next, EOF, Max, Else int
}
type sourceWorkflow struct {
	nodes    []sourceNode
	pc       sourcePC
	owned    uint8
	epoch    uint64
	stopping bool
	err      error
	message  urex.Message
	record   urex.Record
	receipt  urex.Receipt
}

func newSourceWorkflow(t testing.TB) *sourceWorkflow {
	t.Helper()
	var graph struct{ Nodes []sourceNode }
	if err := json.Unmarshal(echoGraph, &graph); err != nil {
		t.Fatal(err)
	}
	return &sourceWorkflow{nodes: graph.Nodes}
}

type sourcePC uint16

const sourceDone sourcePC = 256

type sourceWait struct {
	w     *sourceWorkflow
	epoch uint64
}

func (s sourceWait) Op() kont.Operation { return s.w.pc }
func (s sourceWait) Resume(v kont.Resumed) (struct{}, sourceWait) {
	if s.epoch != s.w.epoch {
		panic("workflow: consumed frontier")
	}
	s.w.pc = v.(sourcePC)
	s.w.epoch++
	return struct{}{}, sourceWait{s.w, s.w.epoch}
}

type sourceDispatcher struct {
	w *sourceWorkflow
	f *urex.Framed
	p *urex.Policy[int]
	e urex.Endpoint
}

func (w *sourceWorkflow) Step(f *urex.Framed, p *urex.Policy[int], e urex.Endpoint) error {
	if w.pc == sourceDone {
		return w.err
	}
	_, _, err := takt.AdvanceSuspension(sourceDispatcher{w, f, p, e}, sourceWait{w, w.epoch})
	if err != nil {
		return err
	}
	if w.pc == sourceDone {
		return w.err
	}
	return urex.ErrMore
}
func (d sourceDispatcher) Dispatch(op kont.Operation) (kont.Resumed, error) {
	w := d.w
	if w.stopping {
		return d.retire()
	}
	if err := d.p.Check(d.e, urex.ResumeFrontier); err != nil {
		return d.stop(err)
	}
	n := w.nodes[op.(sourcePC)]
	switch n.Op {
	case "receive":
		q, err := d.f.Inbox(d.e)
		if err != nil {
			return d.stop(err)
		}
		m, err := q.Take()
		if err == urex.ErrWouldBlock {
			return nil, err
		}
		if err == io.EOF {
			return sourcePC(n.EOF), nil
		}
		if err != nil {
			return d.stop(err)
		}
		w.message = m
		w.owned = 1
	case "length":
		if w.message.Len() > n.Max {
			return sourcePC(n.Else), nil
		}
	case "build":
		b, err := d.f.Borrow(d.e, w.message.Len())
		if err == urex.ErrWouldBlock {
			return nil, err
		}
		if err != nil {
			return d.stop(err)
		}
		segment, offset := 0, 0
		for i := range w.message.Segments() {
			data := w.message.Bytes(i)
			for len(data) > 0 {
				target := b.Bytes(segment)
				copied := copy(target[offset:], data)
				data, offset = data[copied:], offset+copied
				if offset == len(target) {
					segment++
					offset = 0
				}
			}
		}
		w.record, _ = b.Commit(w.message.Len())
		_ = w.message.Return()
		w.message = urex.Message{}
		w.owned = 2
	case "send":
		r, err := d.f.TrySend(d.e, w.record)
		if err == urex.ErrWouldBlock {
			return nil, err
		}
		if err != nil {
			return d.stop(err)
		}
		w.receipt, w.record = r, urex.Record{}
		w.owned = 3
	case "receipt":
		r, _ := w.receipt.Observe()
		if !r.Done || !r.Released {
			return nil, urex.ErrWouldBlock
		}
		_ = w.receipt.Return()
		w.receipt = urex.Receipt{}
		w.owned = 0
		if r.Err != nil {
			return d.stop(r.Err)
		}
	case "end":
		if err := d.f.End(d.e, urex.Output); err != nil {
			return d.stop(err)
		}
		if err := d.f.End(d.e, urex.Input); err != nil {
			return d.stop(err)
		}
		return sourceDone, nil
	case "abort":
		return d.stop(urex.ErrClosed)
	default:
		panic("workflow: unsupported checked node")
	}
	return sourcePC(n.Next), nil
}
func (d sourceDispatcher) stop(err error) (kont.Resumed, error) {
	d.w.err, d.w.stopping = err, true
	_ = d.f.Abort(d.e)
	return d.retire()
}
func (d sourceDispatcher) retire() (kont.Resumed, error) {
	w := d.w
	switch w.owned {
	case 1:
		_ = w.message.Return()
		w.message = urex.Message{}
	case 2:
		_ = w.record.Return()
		w.record = urex.Record{}
	case 3:
		if err := w.receipt.Return(); err == urex.ErrWouldBlock {
			return nil, err
		}
		w.receipt = urex.Receipt{}
	}
	w.owned = 0
	return sourceDone, nil
}

func workflowStep(t testing.TB, mode string, f *urex.Framed, p *urex.Policy[int], e urex.Endpoint) func() error {
	switch mode {
	case "interpreted":
		w := newSourceWorkflow(t)
		return func() error { return w.Step(f, p, e) }
	case "direct":
		w := new(directEcho)
		return func() error { return w.step(f, p, e) }
	default:
		w := new(workflow.Echo)
		return func() error { return w.Step(f, p, e) }
	}
}
