// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"errors"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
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
	streamBackendFor(backend)

	if !backend.mixedPollingMode {
		t.Fatal("mixed polling mode was not enabled")
	}
	if backend.oneShotPending.free() != 3 || backend.streamPending.free() != 3 {
		t.Fatalf("pending capacities = (%d,%d), want (3,3)", backend.oneShotPending.free(), backend.streamPending.free())
	}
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
		const tok = takt.Token(42)
		storeToken(ext, tok)
		storeCompletionOwner(ext, completionStream)
		id := stream.nextRouteID(tok)
		stream.routes.Store(tok, id)
		if !backend.streamPending.push(uring.ExtCQE{
			Res:   8,
			Flags: uring.IORING_CQE_F_MORE,
			Ext:   ext,
		}) {
			t.Fatal("failed to queue stream completion")
		}

		completions := make([]takt.StreamCompletion[CQEResult], 2)
		n, err := stream.Poll(completions)
		if err != nil {
			t.Fatalf("StreamBackend.Poll: %v", err)
		}
		if n != 1 || completions[0].ID != id || !completions[0].HasValue || completions[0].Value.Res != 8 {
			t.Fatalf("StreamBackend.Poll = (%d,%#v), want queued route %#v with value 8", n, completions[0], id)
		}
	})
}
