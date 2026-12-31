// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"testing"
	"time"

	"code.hybscloud.com/cove/expr"
)

func TestGuardReturnStopsAtClose(t *testing.T) {
	for _, mode := range []string{"separate", "fused", "tree"} {
		t.Run(mode, func(t *testing.T) {
			const conn = Conn(17)
			ctx := t.Context()
			rt := &Runtime{
				connBufs:     make(map[Conn][]byte),
				closing:      make(map[Conn]struct{}),
				closeStarter: func(Conn) error { return nil },
			}
			rt.openConn(conn)
			m := NewConnContextMap()
			retire := false
			checks, calls := 0, 0
			first := RequireConn("first", func(cc ConnContext) bool {
				checks++
				if retire {
					if err := rt.Close(cc.Conn); err != nil {
						t.Fatal(err)
					}
				} else if mode != "separate" {
					m.Lookup(conn).Listener = 9
				}
				return true
			})
			second := RequireConn("second", func(cc ConnContext) bool {
				checks++
				if cc.Listener != 7 {
					t.Error("guard list read its context twice")
				}
				return true
			})
			next := new(ServeMux)
			next.OnData(func(context.Context, Conn, []byte) { calls++ })
			next.OnError(func(_ context.Context, err error) { t.Error(err) })
			var h Handler
			switch mode {
			case "separate":
				h = Apply(next, GuardMiddleware(rt, m, first), GuardMiddleware(rt, m, second))
			case "fused":
				h = GuardMiddleware(rt, m, first, second)(next)
			case "tree":
				tree := new(HandlerTree)
				tree.UseGuard(1, 0, expr.Atom(first.Check))
				tree.UseGuard(1, 16, expr.Atom(second.Check))
				tree.Register(1, next)
				tree.Build()
				h = NewGuardedCodeDispatcher(tree, next, func([]byte) EventCode { return 1 }, m, rt)
			}
			rt.handler = WithConnContext(m)(h)
			rt.handler.HandleAccept(ctx, conn, 7)
			if n := testing.AllocsPerRun(100, func() {
				checks, calls = 0, 0
				m.Lookup(conn).Listener = 7
				rt.handler.HandleData(ctx, conn, nil)
			}); n != 0 || checks != 2 || calls != 1 {
				t.Fatalf("live: allocations=%g checks=%d calls=%d", n, checks, calls)
			}
			retire, checks, calls = true, 0, 0
			m.Lookup(conn).Listener = 7
			rt.handler.HandleData(ctx, conn, nil)
			if !rt.isClosing(conn) || checks != 1 || calls != 0 {
				t.Fatalf("closing=%t checks=%d calls=%d", rt.isClosing(conn), checks, calls)
			}
		})
	}
}

func TestNoopHandlerMethodsInternal(t *testing.T) {
	h := NoopHandler{}
	ctx := context.Background()

	h.HandleAccept(ctx, 1, 2)
	h.HandleConnect(ctx, 3)
	h.HandleData(ctx, 4, []byte("payload"))
	h.HandleWritten(ctx, 5, 6)
	h.HandleDisconnect(ctx, 7)
	h.HandleClose(ctx, 8)
	h.HandleListen(ctx, 9)
	h.HandleError(ctx, nil)
	h.HandleStop(ctx)

	if !h.HandleTicked(ctx, 10, time.Unix(11, 12)) {
		t.Fatal("HandleTicked = false, want true")
	}
}

func TestSimpleHandlersInternalNilRuntimePaths(t *testing.T) {
	ctx := context.Background()

	DiscardHandler{}.HandleData(ctx, 1, []byte("discard"))

	echo := NewEchoHandler(nil)
	echo.HandleData(ctx, 2, []byte("echo"))

	forward := NewForwardHandler(nil, func(Conn) Conn { return 3 })
	forward.HandleData(ctx, 2, []byte("forward"))

	drop := NewForwardHandler(nil, func(Conn) Conn { return -1 })
	drop.HandleData(ctx, 2, []byte("drop"))
}

func TestSimpleHandlersInternalBoundRuntimeQueuesSends(t *testing.T) {
	ctx := context.Background()
	const (
		echoConn    = Conn(11)
		forwardSrc  = Conn(12)
		forwardDest = Conn(13)
	)

	rt := withTestSendStorage(&Runtime{
		connBufs: map[Conn][]byte{
			echoConn:    nil,
			forwardDest: nil,
		},
		closing: make(map[Conn]struct{}),
		sends: map[Conn]*connSendState{
			echoConn:    testSendState("echo-busy"),
			forwardDest: testSendState("forward-busy"),
		},
	})

	echo := NewEchoHandler(rt)
	echo.HandleData(ctx, echoConn, []byte("echo-data"))
	assertQueuedSend(t, rt.sends[echoConn], "echo-data")

	forward := NewForwardHandler(rt, func(conn Conn) Conn {
		if conn == forwardSrc {
			return forwardDest
		}
		return -1
	})
	forward.HandleData(ctx, forwardSrc, []byte("forward-data"))
	assertQueuedSend(t, rt.sends[forwardDest], "forward-data")

	forward.HandleData(ctx, echoConn, []byte("drop-data"))
	if got := max(0, rt.sends[echoConn].items-1); got != 1 {
		t.Fatalf("echo queue length after dropped forward = %d, want 1", got)
	}
}

func TestSimpleHandlersInternalReportSendFailures(t *testing.T) {
	ctx := context.Background()

	echoErrors := &helperSendErrorRecorder{}
	echoRT := withTestSendStorage(&Runtime{
		handler: echoErrors,
		connBufs: map[Conn][]byte{
			21: nil,
		},
		closing: make(map[Conn]struct{}),
		sends:   make(map[Conn]*connSendState),
		sendStarter: func(Conn) error {
			return ErrClosed
		},
	})

	echo := NewEchoHandler(echoRT)
	echo.HandleData(ctx, 21, []byte("echo-fail"))
	assertRecordedError(t, echoErrors, ErrClosed)

	forwardErrors := &helperSendErrorRecorder{}
	const (
		forwardSrc  = Conn(22)
		forwardDest = Conn(23)
	)
	forwardRT := withTestSendStorage(&Runtime{
		handler: forwardErrors,
		connBufs: map[Conn][]byte{
			forwardDest: nil,
		},
		closing: make(map[Conn]struct{}),
		pendingConns: map[Conn]struct{}{
			forwardDest: {},
		},
		sends: make(map[Conn]*connSendState),
	})

	forward := NewForwardHandler(forwardRT, func(conn Conn) Conn {
		if conn == forwardSrc {
			return forwardDest
		}
		return -1
	})
	forward.HandleData(ctx, forwardSrc, []byte("forward-fail"))
	assertRecordedError(t, forwardErrors, ErrNotConnected)
}

func TestSimpleHandlersInternalKeepAcceptedWouldBlockQuiet(t *testing.T) {
	ctx := context.Background()
	const conn = Conn(31)

	recorder := &helperSendErrorRecorder{}
	rt := withTestSendStorage(&Runtime{
		handler: recorder,
		connBufs: map[Conn][]byte{
			conn: nil,
		},
		closing: make(map[Conn]struct{}),
		sends:   make(map[Conn]*connSendState),
		sendStarter: func(Conn) error {
			return ErrWouldBlock
		},
	})

	echo := NewEchoHandler(rt)
	echo.HandleData(ctx, conn, []byte("accepted-would-block"))

	if got := len(recorder.errs); got != 0 {
		t.Fatalf("recorded errors = %d, want 0", got)
	}
	if !rt.sends[conn].waiting[rawSend] {
		t.Fatal("pending submit missing after accepted ErrWouldBlock")
	}
	state := rt.sends[conn]
	if state == nil || state.items == 0 {
		t.Fatal("current send missing after accepted ErrWouldBlock")
	}
	if got := string(state.remaining()); got != "accepted-would-block" {
		t.Fatalf("current send payload = %q, want %q", got, "accepted-would-block")
	}
}

type helperSendErrorRecorder struct {
	NoopHandler
	errs []error
}

func (h *helperSendErrorRecorder) HandleError(_ context.Context, err error) {
	h.errs = append(h.errs, err)
}

func assertRecordedError(t *testing.T, recorder *helperSendErrorRecorder, target error) {
	t.Helper()
	if got := len(recorder.errs); got != 1 {
		t.Fatalf("recorded errors = %d, want 1", got)
	}
	if !errors.Is(recorder.errs[0], target) {
		t.Fatalf("recorded error = %v, want %v", recorder.errs[0], target)
	}
}

func assertQueuedSend(t *testing.T, state *connSendState, want string) {
	t.Helper()
	if state == nil {
		t.Fatal("send state is nil")
	}
	if state.items != 2 {
		t.Fatalf("pending sends = %d, want 2", state.items)
	}
	next := state.records[(state.head+1)%len(state.records)]
	if next.size != len(want) {
		t.Fatalf("queued length = %d, want %d", next.size, len(want))
	}
	start := state.read + state.records[state.head].size
	for i := 0; i < next.size; i++ {
		if got := state.arena[(start+i)%len(state.arena)]; got != want[i] {
			t.Fatalf("queued byte %d = %q, want %q", i, got, want[i])
		}
	}
}
