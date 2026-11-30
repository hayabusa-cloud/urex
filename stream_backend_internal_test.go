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

func TestStreamBackendSatisfiesSubscriptionBackend(t *testing.T) {
	var _ takt.SubscriptionBackend[*StreamBackend, CQEResult] = (*StreamBackend)(nil)
}

func TestSharedBackendPollsDoNotConsumeEachOthersCompletions(t *testing.T) {
	backend := newInternalTestBackend(t)
	stream := streamBackendFor(backend)

	id, err := stream.Subscribe(AcceptMultiShotOp{ListenerFD: -1})
	if err != nil {
		t.Fatalf("Subscribe invalid-fd accept: %v", err)
	}
	tok, err := backend.Submit(NopOp{})
	if err != nil {
		t.Fatalf("Submit nop: %v", err)
	}

	oneShotCompletions := make([]Completion, 4)
	streamCompletions := make([]takt.StreamCompletion[CQEResult], 4)
	deadline := time.Now().Add(2 * time.Second)
	seenOneShot := false
	seenStream := false
	for time.Now().Before(deadline) && (!seenOneShot || !seenStream) {
		n, err := backend.Poll(oneShotCompletions)
		if err != nil && !errors.Is(err, iox.ErrWouldBlock) {
			t.Fatalf("Backend.Poll: %v", err)
		}
		for i := range n {
			if oneShotCompletions[i].Token == tok {
				seenOneShot = true
			}
		}

		n, err = stream.Poll(streamCompletions)
		if err != nil && !errors.Is(err, iox.ErrWouldBlock) {
			t.Fatalf("StreamBackend.Poll: %v", err)
		}
		for i := range n {
			if streamCompletions[i].ID == id {
				seenStream = true
			}
		}
	}
	if !seenOneShot || !seenStream {
		t.Fatalf("observed completions = (one-shot:%v, stream:%v), want both", seenOneShot, seenStream)
	}
}

func TestNewStreamBackendCreatesRing(t *testing.T) {
	b, err := NewStreamBackend(DefaultBackendOptions())
	if err != nil {
		t.Skipf("NewStreamBackend unavailable: %v", err)
	}
	t.Cleanup(func() {
		if err := b.Ring().Stop(); err != nil {
			t.Errorf("Ring().Stop: %v", err)
		}
	})

	if b.Backend() == nil {
		t.Fatal("Backend() returned nil")
	}
	if b.Ring() == nil {
		t.Fatal("Ring() returned nil")
	}
	if b.Backend().Ring() != b.Ring() {
		t.Fatal("StreamBackend and Backend should expose the same ring")
	}
	if b.routes == nil {
		t.Fatal("routes table is nil")
	}
	if b.generations == nil {
		t.Fatal("generations table is nil")
	}
}

func TestStreamBackendForInitializesRouteTables(t *testing.T) {
	backend := &Backend{}
	b := streamBackendFor(backend)

	if b.Backend() != backend {
		t.Fatal("Backend() should return the backend passed to streamBackendFor")
	}
	if b.Ring() != nil {
		t.Fatal("Ring() should forward the backend ring")
	}
	if b.routes == nil {
		t.Fatal("routes table is nil")
	}
	if b.generations == nil {
		t.Fatal("generations table is nil")
	}
}

func TestStreamBackendSubscribeRejectsOneShotOp(t *testing.T) {
	b := &StreamBackend{}

	id, err := b.Subscribe(NopOp{})
	if id != (takt.RouteID{}) {
		t.Fatalf("Subscribe id = %#v, want zero", id)
	}
	if !errors.Is(err, uring.ErrInvalidParam) {
		t.Fatalf("Subscribe err = %v, want %v", err, uring.ErrInvalidParam)
	}
}

func TestStreamBackendCancelRejectsUnknownRoute(t *testing.T) {
	b := &StreamBackend{routes: newTokenRouteTable[streamRoute]()}

	if err := b.Cancel(takt.RouteID{}); !errors.Is(err, takt.ErrUnknownSubscription) {
		t.Fatalf("Cancel zero err = %v, want %v", err, takt.ErrUnknownSubscription)
	}
	if err := b.Cancel(takt.NewRouteID(9, 1)); !errors.Is(err, takt.ErrUnknownSubscription) {
		t.Fatalf("Cancel unknown err = %v, want %v", err, takt.ErrUnknownSubscription)
	}
}

func TestStreamBackendCancelRejectsStaleRouteGeneration(t *testing.T) {
	routes := newTokenRouteTable[streamRoute]()
	current := takt.NewRouteID(9, 2)
	routes.Store(current.Token(), streamRoute{generation: current.Generation()})
	b := &StreamBackend{routes: routes}

	stale := takt.NewRouteID(current.Token(), 1)
	if err := b.Cancel(stale); !errors.Is(err, takt.ErrUnknownSubscription) {
		t.Fatalf("Cancel stale generation err = %v, want %v", err, takt.ErrUnknownSubscription)
	}
}

func TestStreamBackendNextRouteIDIncrementsGeneration(t *testing.T) {
	b := &StreamBackend{generations: newTokenRouteTable[uint64]()}

	first := b.nextRouteID(11)
	second := b.nextRouteID(11)

	if first.Token() != 11 || first.Generation() != 1 {
		t.Fatalf("first route = (%d,%d), want (11,1)", first.Token(), first.Generation())
	}
	if second.Token() != 11 || second.Generation() != 2 {
		t.Fatalf("second route = (%d,%d), want (11,2)", second.Token(), second.Generation())
	}
}

func TestTokenRouteTableStoresExtendedStyleTokens(t *testing.T) {
	routes := newTokenRouteTable[int]()
	tok := takt.Token(uint64(uring.CtxModeExtended) | (uint64(99) << 7))

	routes.Store(tok, 42)
	value, ok := routes.Load(tok)
	if !ok || value != 42 {
		t.Fatalf("Load = (%d,%v), want (42,true)", value, ok)
	}
	if got := routes.Len(); got != 1 {
		t.Fatalf("Len = %d, want 1", got)
	}
	routes.Delete(tok)
	if _, ok := routes.Load(tok); ok {
		t.Fatal("Delete should remove route")
	}
	if got := routes.Len(); got != 0 {
		t.Fatalf("Len after Delete = %d, want 0", got)
	}
}

func TestTokenRouteTableStoreInitializesNilShard(t *testing.T) {
	var routes tokenRouteTable[int]
	tok := takt.Token(12345)

	routes.Store(tok, 99)

	if got, ok := routes.Load(tok); !ok || got != 99 {
		t.Fatalf("Load = (%d,%v), want (99,true)", got, ok)
	}
	if routes.shards[tokenRouteShardFor(tok)].items == nil {
		t.Fatal("Store should initialize a nil shard map")
	}
}

func TestTokenRouteTableNilAndIteration(t *testing.T) {
	var nilRoutes *tokenRouteTable[int]
	if _, ok := nilRoutes.Load(1); ok {
		t.Fatal("nil Load should miss")
	}
	nilRoutes.Delete(1)
	if got := nilRoutes.Len(); got != 0 {
		t.Fatalf("nil Len = %d, want 0", got)
	}
	nilRoutes.Clear()
	nilRoutes.ForEach(func(takt.Token, int) bool {
		t.Fatal("nil ForEach should not call fn")
		return false
	})

	var zeroRoutes tokenRouteTable[int]
	if _, ok := zeroRoutes.Load(1); ok {
		t.Fatal("zero-value Load should miss when the shard map is nil")
	}

	routes := newTokenRouteTable[int]()
	routes.Store(1, 10)
	routes.Store(2, 20)
	routes.Store(3, 30)

	seen := 0
	routes.ForEach(func(takt.Token, int) bool {
		seen++
		return seen < 2
	})
	if seen != 2 {
		t.Fatalf("early-stop ForEach visited %d items, want 2", seen)
	}

	routes.Clear()
	if got := routes.Len(); got != 0 {
		t.Fatalf("Len after Clear = %d, want 0", got)
	}
}

func TestTokenRouteShardForUsesShiftedPointerBits(t *testing.T) {
	var seen [numShards]bool
	count := 0
	for i := range 512 {
		tok := takt.Token(uint64(uring.CtxModeExtended) | (uint64(i) << 7))
		shard := tokenRouteShardFor(tok)
		if !seen[shard] {
			seen[shard] = true
			count++
		}
	}
	if count < 2 {
		t.Fatalf("extended-style tokens used %d shard, want multiple shards", count)
	}
}

func TestStreamCompletionFromCQELiveValue(t *testing.T) {
	id := takt.NewRouteID(3, 1)
	c := streamCompletionFromCQE(id, &uring.ExtCQE{Res: 4, Flags: uring.IORING_CQE_F_MORE})

	if c.ID != id {
		t.Fatalf("ID = %#v, want %#v", c.ID, id)
	}
	if !c.More {
		t.Fatal("More = false, want true")
	}
	if !c.HasValue || c.Value != (CQEResult{Res: 4}) {
		t.Fatalf("value = (%v,%#v), want (true,CQEResult{Res:4})", c.HasValue, c.Value)
	}
	if c.EventErr != nil {
		t.Fatalf("EventErr = %v, want nil", c.EventErr)
	}
}

func TestStreamCompletionFromCQESelectedBuffer(t *testing.T) {
	ext := new(uring.ExtSQE)
	uring.PackExtended(ext).WithBufGroup(31)
	id := takt.NewRouteID(4, 1)
	for _, tc := range []struct {
		name       string
		res        int32
		bufID      uint16
		more       bool
		bufferMore bool
		err        error
	}{
		{"data", 8, 12, true, true, nil},
		{"empty", 0, 0, false, false, nil},
		{"terminal error", -int32(zcall.ENOTCONN), 12, false, false, zcall.ENOTCONN},
		{"live would-block", -int32(zcall.EAGAIN), 0, true, false, iox.ErrWouldBlock},
		{"retained buffer", -int32(zcall.EIO), 7, false, true, zcall.EIO},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := uint32(uring.IORING_CQE_F_BUFFER) | uint32(tc.bufID)<<uring.IORING_CQE_BUFFER_SHIFT
			if tc.more {
				flags |= uring.IORING_CQE_F_MORE
			}
			if tc.bufferMore {
				flags |= uring.IORING_CQE_F_BUF_MORE
			}
			c := streamCompletionFromCQE(id, &uring.ExtCQE{Res: tc.res, Flags: flags, Ext: ext})
			want := CQEResult{Res: tc.res, HasBuffer: true, BufID: tc.bufID, BufGroup: 31, BufferMore: tc.bufferMore}
			if c.ID != id || c.More != tc.more || !c.HasValue || c.Value != want || !errors.Is(c.EventErr, tc.err) {
				t.Fatalf("completion = %+v, want route %v, More=%t, value %+v and error %v", c, id, tc.more, want, tc.err)
			}
		})
	}
}

func TestStreamCompletionFromCQEWouldBlock(t *testing.T) {
	id := takt.NewRouteID(5, 1)
	c := streamCompletionFromCQE(id, &uring.ExtCQE{Res: -int32(zcall.EAGAIN), Flags: uring.IORING_CQE_F_MORE})

	if c.ID != id {
		t.Fatalf("ID = %#v, want %#v", c.ID, id)
	}
	if !c.More {
		t.Fatal("More = false, want true")
	}
	if c.HasValue {
		t.Fatal("HasValue = true, want false")
	}
	if !errors.Is(c.EventErr, iox.ErrWouldBlock) {
		t.Fatalf("EventErr = %v, want %v", c.EventErr, iox.ErrWouldBlock)
	}
}

func TestStreamCompletionFromCQETerminalError(t *testing.T) {
	id := takt.NewRouteID(7, 1)
	c := streamCompletionFromCQE(id, &uring.ExtCQE{Res: -int32(zcall.EPIPE)})

	if c.ID != id {
		t.Fatalf("ID = %#v, want %#v", c.ID, id)
	}
	if c.More {
		t.Fatal("More = true, want false")
	}
	if c.HasValue {
		t.Fatal("HasValue = true, want false")
	}
	if !errors.Is(c.EventErr, zcall.EPIPE) {
		t.Fatalf("EventErr = %v, want %v", c.EventErr, zcall.EPIPE)
	}
}
