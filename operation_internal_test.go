// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"net"
	"testing"
	"time"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

func TestReceiveMsgBorrowsRequestStorage(t *testing.T) {
	ring := newInternalTestBackend(t).Ring()
	ext := ring.ExtSQE()
	if ext == nil {
		t.Fatal("missing request storage")
	}
	defer ring.PutExtSQE(ext)
	ctx := uring.PackExtended(ext)
	storeToken(ext, tokenFromContext(ctx))
	storeCompletionOwner(ext, completionStream)
	ext.UserData[trackedControlOffset] = 1

	// A nil header rejects the operation after the ring reads the FD.
	// Reuse the same request without publishing an SQE.
	op := ReceiveMsgOp{FD: 4097}
	if allocs := testing.AllocsPerRun(1000, func() {
		if err := op.submit(ring, ctx); err != uring.ErrInvalidParam {
			t.Fatalf("receive without header = %v, want ErrInvalidParam", err)
		}
	}); allocs != 0 {
		t.Fatalf("receive preparation allocated %g times", allocs)
	}
	if got := ctx.FD(); got != op.FD {
		t.Fatalf("request descriptor = %d, want %d", got, op.FD)
	}
	if loadToken(ext) != tokenFromContext(ctx) || loadCompletionOwner(ext) != completionStream || ext.UserData[trackedControlOffset] != 1 {
		t.Fatal("receive preparation overwrote completion metadata")
	}
}

func TestBackendOpsSubmitThroughLiveRing(t *testing.T) {
	// Keep the completion deadline independent of filesystem writeback.
	syncFile, err := iofd.NewMemFD("sync")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syncFile.Close() })
	shutdownPair, err := sock.UnixSocketPair()
	if err != nil {
		t.Fatalf("UnixSocketPair: %v", err)
	}
	t.Cleanup(func() {
		_ = shutdownPair[0].Close()
		_ = shutdownPair[1].Close()
	})

	b := newInternalTestBackend(t)

	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
	tests := []struct {
		name string
		op   any
	}{
		{name: "nop", op: NopOp{}},
		{name: "accept", op: AcceptOp{ListenerFD: -1}},
		{name: "connect", op: ConnectOp{FD: -1, Remote: addr}},
		{name: "read", op: ReadOp{FD: -1, Buf: make([]byte, 1)}},
		{name: "write", op: WriteOp{FD: -1, Buf: []byte("x")}},
		{name: "readv", op: ReadVOp{FD: -1, IOVs: [][]byte{make([]byte, 1)}}},
		{name: "writev", op: WriteVOp{FD: -1, IOVs: [][]byte{[]byte("x")}}},
		{name: "readFixed", op: ReadFixedOp{FD: -1, BufIndex: 0}},
		{name: "writeFixed", op: WriteFixedOp{FD: -1, BufIndex: 0, N: 1}},
		{name: "receive", op: ReceiveOp{FD: -1, Buf: make([]byte, 1)}},
		{name: "send", op: SendOp{FD: -1, Buf: []byte("x")}},
		{name: "close", op: CloseOp{FD: -1}},
		{name: "shutdown", op: ShutdownOp{FD: int32(shutdownPair[0].FD().Raw())}},
		{name: "cancel", op: CancelOp{Target: takt.Token(1)}},
		{name: "timeout", op: TimeoutOp{Duration: time.Nanosecond}},
		{name: "linkTimeout", op: LinkTimeoutOp{Duration: time.Nanosecond}},
		{name: "bind", op: BindOp{FD: -1, Addr: addr}},
		{name: "listen", op: ListenOp{FD: -1, Backlog: 1}},
		{name: "splice", op: SpliceOp{FDOut: -1, FDIn: -1, N: 1}},
		{name: "tee", op: TeeOp{FDOut: -1, FDIn: -1, Length: 1}},
		{name: "sync", op: SyncOp{FD: syncFile.Raw()}},
		{name: "openAt", op: OpenAtOp{FD: -100, Pathname: "/definitely-not-a-urex-test-file"}},
		{name: "pollAdd", op: PollAddOp{FD: -1, Events: 1}},
		{name: "pollRemove", op: PollRemoveOp{Target: takt.Token(1)}},
	}
	submitted := 0
	for _, tc := range tests {
		tok, err := b.Submit(tc.op)
		if err != nil {
			continue
		}
		if tok == 0 {
			t.Fatalf("%s Submit returned zero token", tc.name)
		}
		_ = pollInternalCompletion(t, b, tok, tc.name)
		submitted++
	}
	if submitted == 0 {
		t.Fatal("no backend operation reached the ring")
	}
}

func TestBackendOpsSubmitDelegatesWithoutLiveRing(t *testing.T) {
	var ring *uring.Uring
	ctx := uring.SQEContext(0)
	addr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}
	tests := []struct {
		name string
		op   backendOp[uring.SQEContext]
	}{
		{name: "nop", op: NopOp{}},
		{name: "accept", op: AcceptOp{ListenerFD: -1}},
		{name: "connect", op: ConnectOp{FD: -1, Remote: addr}},
		{name: "read", op: ReadOp{FD: -1, Buf: make([]byte, 1)}},
		{name: "write", op: WriteOp{FD: -1, Buf: []byte("x")}},
		{name: "readv", op: ReadVOp{FD: -1, IOVs: [][]byte{make([]byte, 1)}}},
		{name: "writev", op: WriteVOp{FD: -1, IOVs: [][]byte{[]byte("x")}}},
		{name: "readFixed", op: ReadFixedOp{FD: -1, BufIndex: 0}},
		{name: "writeFixed", op: WriteFixedOp{FD: -1, BufIndex: 0, N: 1}},
		{name: "receive", op: ReceiveOp{FD: -1, Buf: make([]byte, 1)}},
		{name: "send", op: SendOp{FD: -1, Buf: []byte("x")}},
		{name: "close", op: CloseOp{FD: -1}},
		{name: "shutdown", op: ShutdownOp{FD: -1}},
		{name: "timeout", op: TimeoutOp{Duration: time.Nanosecond}},
		{name: "linkTimeout", op: LinkTimeoutOp{Duration: time.Nanosecond}},
		{name: "bind", op: BindOp{FD: -1, Addr: addr}},
		{name: "listen", op: ListenOp{FD: -1, Backlog: 1}},
		{name: "splice", op: SpliceOp{FDOut: -1, FDIn: -1, N: 1}},
		{name: "tee", op: TeeOp{FDOut: -1, FDIn: -1, Length: 1}},
		{name: "sync", op: SyncOp{FD: -1}},
		{name: "openAt", op: OpenAtOp{FD: -100, Pathname: "/definitely-not-a-urex-test-file"}},
		{name: "pollAdd", op: PollAddOp{FD: -1, Events: 1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertOperationDelegateFailsWithoutRing(t, tc.name, func() error {
				return tc.op.submit(ring, ctx)
			})
		})
	}
	for name, op := range map[string]backendOp[controlContext]{
		"cancel": CancelOp{Target: 1}, "pollRemove": PollRemoveOp{Target: 1},
	} {
		t.Run(name, func(t *testing.T) {
			assertOperationDelegateFailsWithoutRing(t, name, func() error {
				return op.submit(ring, controlContext(ctx))
			})
		})
	}
}

func TestStreamOpsSubscribeThroughLiveRing(t *testing.T) {
	b := newInternalTestBackend(t)
	stream := streamBackendFor(b)

	tests := []struct {
		name string
		op   streamOp
	}{
		{name: "acceptMultishot", op: AcceptMultiShotOp{ListenerFD: -1}},
		{name: "receiveMultishot", op: ReceiveMultiShotOp{FD: -1}},
	}
	for _, tc := range tests {
		id, err := stream.Subscribe(tc.op)
		if err != nil {
			continue
		}
		if id.IsZero() {
			t.Fatalf("%s Subscribe returned zero route", tc.name)
		}
		pollInternalStreamCompletion(t, stream, id)
	}
}

func TestStreamOpsSubmitDelegatesWithoutLiveRing(t *testing.T) {
	var ring *uring.Uring
	ctx := uring.SQEContext(0)
	tests := []struct {
		name string
		op   streamOp
	}{
		{name: "acceptMultishot", op: AcceptMultiShotOp{ListenerFD: -1}},
		{name: "receiveMultishot", op: ReceiveMultiShotOp{FD: -1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertOperationDelegateFailsWithoutRing(t, tc.name, func() error {
				return tc.op.submitStream(ring, ctx)
			})
		})
	}
}

func assertOperationDelegateFailsWithoutRing(t *testing.T, name string, call func() error) {
	t.Helper()

	defer func() {
		if recover() != nil {
			return
		}
	}()
	if err := call(); err == nil {
		t.Fatalf("%s returned nil error without a live ring", name)
	}
}

func pollInternalStreamCompletion(t *testing.T, stream *StreamBackend, id takt.RouteID) {
	t.Helper()

	completions := make([]takt.StreamCompletion[CQEResult], 4)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		n, err := stream.Poll(completions)
		if err != nil {
			t.Fatalf("Poll stream %v: %v", id, err)
		}
		for i := range n {
			if completions[i].ID == id {
				if completions[i].More {
					continue
				}
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("stream route %v not observed before deadline", id)
}
