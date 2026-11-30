// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"errors"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func TestExtCQEQueueIsBoundedAndWraps(t *testing.T) {
	q := newExtCQEQueue(2)
	if !q.push(uring.ExtCQE{Res: 1}) || !q.push(uring.ExtCQE{Res: 2}) {
		t.Fatal("queue rejected an item before reaching capacity")
	}
	if q.push(uring.ExtCQE{Res: 3}) {
		t.Fatal("queue accepted an item beyond capacity")
	}
	first, ok := q.pop()
	if !ok || first.Res != 1 {
		t.Fatalf("first pop = (%#v,%v), want Res 1", first, ok)
	}
	if !q.push(uring.ExtCQE{Res: 3}) {
		t.Fatal("queue did not reuse a wrapped slot")
	}
	for _, want := range []int32{2, 3} {
		got, ok := q.pop()
		if !ok || got.Res != want {
			t.Fatalf("pop = (%#v,%v), want Res %d", got, ok, want)
		}
	}
	if _, ok := q.pop(); ok {
		t.Fatal("empty queue pop succeeded")
	}
}

func TestStreamBackendForEnablesBoundedMixedPolling(t *testing.T) {
	backend := &Backend{cqes: make([]uring.ExtCQE, 3)}
	stream := streamBackendFor(backend)
	if backend.stream != stream || streamBackendFor(backend) != stream {
		t.Fatal("mixed polling requires one owner for the stream routes")
	}
	if backend.oneShotPending.free() != 3 || backend.streamPending.free() != 3 {
		t.Fatalf("pending capacities = (%d,%d), want (3,3)", backend.oneShotPending.free(), backend.streamPending.free())
	}
	if &backend.oneShotPending.items[0] != &backend.streamPending.items[0] {
		t.Fatal("mixed polling allocated a second pending CQE array")
	}
}

func TestMixedPollQueueHandoff(t *testing.T) {
	b := newInternalTestBackend(t)
	b.cqes = b.cqes[:2]
	stream := streamBackendFor(b)
	var single [1]Completion
	var multi [1]takt.StreamCompletion[CQEResult]
	pollOne := func() (int, error) { return b.Poll(single[:]) }
	pollStream := func() (int, error) { return stream.Poll(multi[:]) }

	queueNext := func(q *extCQEQueue, poll func() (int, error)) {
		t.Helper()
		before := q.size
		deadline := time.Now().Add(2 * time.Second)
		for q.size == before && time.Now().Before(deadline) {
			if n, err := poll(); n != 0 || err != nil {
				t.Fatalf("foreign poll returned %d, %v", n, err)
			}
		}
		if q.size != before+1 {
			t.Fatalf("foreign queue grew from %d to %d, want one new entry", before, q.size)
		}
	}
	queueOne := func() takt.Token {
		t.Helper()
		tok, err := b.Submit(NopOp{})
		if err != nil {
			t.Fatal(err)
		}
		queueNext(&b.oneShotPending, pollStream)
		return tok
	}
	takeOne := func(want takt.Token) {
		t.Helper()
		if n, err := pollOne(); n != 1 || err != nil || single[0].Token != want || single[0].Err != nil {
			t.Fatalf("one-shot poll = %d, %v, %+v, want token %v", n, err, single[0], want)
		}
	}

	first, second := queueOne(), queueOne()
	takeOne(first)
	third := queueOne() // Refill the freed slot with the second CQE still live.
	takeOne(second)
	takeOne(third)

	id, err := stream.Subscribe(AcceptMultiShotOp{ListenerFD: -1})
	if err != nil {
		t.Fatal(err)
	}
	queueNext(&b.streamPending, pollOne)
	if n, err := pollStream(); n != 1 || err != nil || multi[0].ID != id || multi[0].More || multi[0].EventErr == nil {
		t.Fatalf("stream poll = %d, %v, %+v, want terminal event for %v", n, err, multi[0], id)
	}
	takeOne(queueOne())

	// Poll releases both terminal contexts before the caller dispatches the batch.
	first, second = queueOne(), queueOne()
	holdSpareContexts(t, b)
	var batch [2]Completion
	if n, err := b.Poll(batch[:]); n != 2 || err != nil || batch[0].Token != first || batch[1].Token != second {
		t.Fatalf("one-shot batch = %d, %v, %+v", n, err, batch)
	}
	next, last := queueOne(), queueOne()
	if !((next == first && last == second) || (next == second && last == first)) {
		t.Fatalf("successor tokens %v, %v did not reuse the batch tokens %v, %v", next, last, first, second)
	}
	takeOne(next)
	takeOne(last)
}

func TestCompletionOwnerDefaultsUnknownValuesToOneShot(t *testing.T) {
	ext := new(uring.ExtSQE)
	storeCompletionOwner(ext, completionStream)
	if got := loadCompletionOwner(ext); got != completionStream {
		t.Fatalf("owner = %d, want stream", got)
	}
	ext.UserData[8] = 0xff
	if got := loadCompletionOwner(ext); got != completionOneShot {
		t.Fatalf("unknown owner = %d, want one-shot", got)
	}
}

func TestMixedPollersBackpressureOnFullForeignQueue(t *testing.T) {
	backend := &Backend{cqes: make([]uring.ExtCQE, 1)}
	stream := streamBackendFor(backend)

	if !backend.streamPending.push(uring.ExtCQE{}) {
		t.Fatal("failed to fill stream pending queue")
	}
	if n, err := backend.Poll(make([]Completion, 1)); n != 0 || !errors.Is(err, iox.ErrWouldBlock) {
		t.Fatalf("Backend.Poll = (%d,%v), want (0,ErrWouldBlock)", n, err)
	}
	if _, ok := backend.streamPending.pop(); !ok {
		t.Fatal("failed to drain stream pending queue")
	}

	if !backend.oneShotPending.push(uring.ExtCQE{}) {
		t.Fatal("failed to fill one-shot pending queue")
	}
	if n, err := stream.Poll(make([]takt.StreamCompletion[CQEResult], 1)); n != 0 || !errors.Is(err, iox.ErrWouldBlock) {
		t.Fatalf("StreamBackend.Poll = (%d,%v), want (0,ErrWouldBlock)", n, err)
	}
}

func TestMixedPollersReturnQueuedOutputBeforeWaiting(t *testing.T) {
	t.Run("one-shot", func(t *testing.T) {
		backend := &Backend{cqes: make([]uring.ExtCQE, 1)}
		streamBackendFor(backend)
		ext := new(uring.ExtSQE)
		const tok = takt.Token(41)
		storeToken(ext, tok)
		storeCompletionOwner(ext, completionOneShot)
		if !backend.oneShotPending.push(uring.ExtCQE{
			Res:   7,
			Flags: uring.IORING_CQE_F_MORE,
			Ext:   ext,
		}) {
			t.Fatal("failed to queue one-shot completion")
		}

		completions := make([]Completion, 2)
		n, err := backend.Poll(completions)
		if err != nil {
			t.Fatalf("Backend.Poll: %v", err)
		}
		if n != 1 || completions[0].Token != tok || completions[0].Value.Res != int32(7) {
			t.Fatalf("Backend.Poll = (%d,%#v), want queued token %d with value 7", n, completions[0], tok)
		}
	})

	t.Run("stream", func(t *testing.T) {
		backend := &Backend{cqes: make([]uring.ExtCQE, 1)}
		stream := streamBackendFor(backend)
		ext := new(uring.ExtSQE)
		uring.PackExtended(ext).WithBufGroup(17)
		const tok = takt.Token(42)
		storeToken(ext, tok)
		storeCompletionOwner(ext, completionStream)
		id := stream.nextRouteID(tok)
		stream.routes.Store(tok, streamRoute{generation: id.Generation()})
		if !backend.streamPending.push(uring.ExtCQE{
			Res:   -int32(zcall.EAGAIN),
			Flags: uring.IORING_CQE_F_MORE | uring.IORING_CQE_F_BUFFER,
			Ext:   ext,
		}) {
			t.Fatal("failed to queue stream completion")
		}

		completions := make([]takt.StreamCompletion[CQEResult], 2)
		n, err := stream.Poll(completions)
		if err != nil {
			t.Fatalf("StreamBackend.Poll: %v", err)
		}
		want := CQEResult{Res: -int32(zcall.EAGAIN), HasBuffer: true, BufGroup: 17, BufID: 0}
		c := completions[0]
		if n != 1 || c.ID != id || !c.More || !c.HasValue || c.Value != want || !errors.Is(c.EventErr, iox.ErrWouldBlock) {
			t.Fatalf("StreamBackend.Poll = (%d,%+v), want live route %v, value %+v and would-block", n, c, id, want)
		}
	})
}
