// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"testing"

	"code.hybscloud.com/cove/expr"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/urex"
)

// Measure the role's receive/send pair independently of peer queues and I/O.
func BenchmarkSessionProtocol(b *testing.B) {
	for _, tc := range []struct {
		name string
		role kont.Eff[struct{}]
	}{
		{"Echo", urex.EchoProtocol()},
		{"RequestReply", urex.RequestReplyProtocol(func(p []byte) []byte { return p })},
		{"Counted", urex.CountedProtocol(func(_ int, p []byte) []byte { return p })},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var request kont.Resumed = []byte("payload")
			_, s := sess.Step(kont.Reify(tc.role))
			b.ReportAllocs()
			for b.Loop() {
				_, s = s.Resume(request)
				_, s = s.Resume(struct{}{})
			}
			s.Discard()
		})
	}
}

func TestEchoProtocolRoundTrip(t *testing.T) {
	server, peer := sess.New()
	_, role := sess.Step(kont.Reify(urex.EchoProtocol()))
	for _, data := range [][]byte{nil, {}, []byte("hello")} {
		_, request := sess.Step(sess.ExprSendThen(data, sess.ExprRecvBind(kont.ExprReturn[[]byte])))
		_, receive := mustAdvance(t, peer, request)
		_, send := mustAdvance(t, server, role)
		requireSendBytes(t, send, string(data))
		_, role = mustAdvance(t, server, send)
		requireRecvBytes(t, role)
		got, done := mustAdvance(t, peer, receive)
		requireComplete(t, done)
		if !bytes.Equal(got, data) || (got == nil) != (data == nil) {
			t.Fatalf("echo = %#v, want %#v", got, data)
		}
	}
	role.Discard()
}

func TestRequestReplyProtocolTypeChecks(t *testing.T) {
	p := urex.RequestReplyProtocol(func(data []byte) []byte {
		return data
	})
	var _ kont.Eff[struct{}] = p
}

func TestCountedProtocolTypeChecks(t *testing.T) {
	p := urex.CountedProtocol(func(count int, data []byte) []byte {
		return data
	})
	var _ kont.Eff[struct{}] = p
}

func TestRequestReplyProtocolRoundTripAndClose(t *testing.T) {
	serverEP, peerEP := sess.New()
	calls := 0
	server := kont.Reify[struct{}](urex.RequestReplyProtocol(func(data []byte) []byte {
		calls++
		switch string(data) {
		case "alpha":
			return []byte("ALPHA")
		case "stop":
			return nil
		default:
			t.Fatalf("request = %q, want alpha or stop", data)
			return nil
		}
	}))
	peer := kont.Reify[struct{}](
		sess.SendThen[[]byte, struct{}]([]byte("alpha"),
			sess.RecvBind[[]byte, struct{}](func(reply []byte) kont.Eff[struct{}] {
				if string(reply) != "ALPHA" {
					t.Errorf("reply = %q, want %q", reply, "ALPHA")
				}
				return sess.SendThen[[]byte, struct{}]([]byte("stop"),
					sess.CloseDone[struct{}](struct{}{}))
			}),
		),
	)

	_, serverSusp := sess.Step[struct{}](server)
	_, peerSusp := sess.Step[struct{}](peer)
	requireRecvBytes(t, serverSusp)
	requireSendBytes(t, peerSusp, "alpha")

	_, peerSusp = mustAdvance(t, peerEP, peerSusp)
	_, serverSusp = mustAdvance(t, serverEP, serverSusp)
	requireSendBytes(t, serverSusp, "ALPHA")
	requireRecvBytes(t, peerSusp)

	_, serverSusp = mustAdvance(t, serverEP, serverSusp)
	_, peerSusp = mustAdvance(t, peerEP, peerSusp)
	requireRecvBytes(t, serverSusp)
	requireSendBytes(t, peerSusp, "stop")

	_, peerSusp = mustAdvance(t, peerEP, peerSusp)
	_, serverSusp = mustAdvance(t, serverEP, serverSusp)
	requireClose(t, peerSusp)
	requireClose(t, serverSusp)

	_, peerSusp = mustAdvance(t, peerEP, peerSusp)
	_, serverSusp = mustAdvance(t, serverEP, serverSusp)
	requireComplete(t, peerSusp)
	requireComplete(t, serverSusp)
	if calls != 2 {
		t.Fatalf("process calls = %d, want 2", calls)
	}
}

func TestCountedProtocolCountsAndTerminates(t *testing.T) {
	serverEP, peerEP := sess.New()
	var seenCounts []int
	server := kont.Reify[struct{}](urex.CountedProtocol(func(count int, data []byte) []byte {
		seenCounts = append(seenCounts, count)
		if string(data) == "stop" {
			return nil
		}
		return []byte{byte('0' + count), ':', data[0]}
	}))
	peer := kont.Reify[struct{}](
		sess.SendThen[[]byte, struct{}]([]byte("a"),
			sess.RecvBind[[]byte, struct{}](func(reply []byte) kont.Eff[struct{}] {
				if string(reply) != "0:a" {
					t.Errorf("first reply = %q, want %q", reply, "0:a")
				}
				return sess.SendThen[[]byte, struct{}]([]byte("b"),
					sess.RecvBind[[]byte, struct{}](func(reply []byte) kont.Eff[struct{}] {
						if string(reply) != "1:b" {
							t.Errorf("second reply = %q, want %q", reply, "1:b")
						}
						return sess.SendThen[[]byte, struct{}]([]byte("stop"),
							sess.CloseDone[struct{}](struct{}{}))
					}))
			}),
		),
	)

	_, serverSusp := sess.Step[struct{}](server)
	_, peerSusp := sess.Step[struct{}](peer)
	requireRecvBytes(t, serverSusp)
	requireSendBytes(t, peerSusp, "a")

	_, peerSusp = mustAdvance(t, peerEP, peerSusp)
	_, serverSusp = mustAdvance(t, serverEP, serverSusp)
	requireSendBytes(t, serverSusp, "0:a")
	requireRecvBytes(t, peerSusp)

	_, serverSusp = mustAdvance(t, serverEP, serverSusp)
	_, peerSusp = mustAdvance(t, peerEP, peerSusp)
	requireRecvBytes(t, serverSusp)
	requireSendBytes(t, peerSusp, "b")

	_, peerSusp = mustAdvance(t, peerEP, peerSusp)
	_, serverSusp = mustAdvance(t, serverEP, serverSusp)
	requireSendBytes(t, serverSusp, "1:b")
	requireRecvBytes(t, peerSusp)

	_, serverSusp = mustAdvance(t, serverEP, serverSusp)
	_, peerSusp = mustAdvance(t, peerEP, peerSusp)
	requireRecvBytes(t, serverSusp)
	requireSendBytes(t, peerSusp, "stop")

	_, peerSusp = mustAdvance(t, peerEP, peerSusp)
	_, serverSusp = mustAdvance(t, serverEP, serverSusp)
	requireClose(t, peerSusp)
	requireClose(t, serverSusp)

	_, peerSusp = mustAdvance(t, peerEP, peerSusp)
	_, serverSusp = mustAdvance(t, serverEP, serverSusp)
	requireComplete(t, peerSusp)
	requireComplete(t, serverSusp)

	if len(seenCounts) != 3 {
		t.Fatalf("seenCounts = %v, want [0 1 2]", seenCounts)
	}
	for i, got := range seenCounts {
		if got != i {
			t.Fatalf("seenCounts = %v, want [0 1 2]", seenCounts)
		}
	}
}

func TestCountedProtocolIndependentRuns(t *testing.T) {
	role := urex.CountedProtocol(func(count int, data []byte) []byte {
		if count == 0 {
			return []byte{}
		}
		return nil
	})
	_, first := sess.Step(kont.Reify(role))
	_, second := sess.Step(kont.Reify(role))
	server, peer := sess.New()
	_, blocked, err := sess.Advance(server, second)
	if !iox.IsWouldBlock(err) || blocked != second {
		t.Fatalf("empty receive returned %p, %v, want original suspension %p and would-block", blocked, err, second)
	}

	// Discard the first run after one reply while the second still waits.
	_, send := first.Resume([]byte("first"))
	requireSendBytes(t, send, "")
	_, next := send.Resume(struct{}{})
	requireRecvBytes(t, next)
	next.Discard()

	_, request := sess.Step(sess.ExprSendThen([]byte("second"), sess.ExprRecvBind(kont.ExprReturn[[]byte])))
	_, receive := mustAdvance(t, peer, request)
	_, send = mustAdvance(t, server, blocked)
	requireSendBytes(t, send, "")
	_, next = mustAdvance(t, server, send)
	reply, done := mustAdvance(t, peer, receive)
	requireComplete(t, done)
	if reply == nil || len(reply) != 0 {
		t.Fatalf("first reply = %#v, want non-nil empty slice", reply)
	}
	_, closeOp := next.Resume([]byte("stop"))
	requireClose(t, closeOp)
	_, end := mustAdvance(t, server, closeOp)
	requireComplete(t, end)
}

func TestBranchProtocolTypeChecks(t *testing.T) {
	p := urex.BranchProtocol(
		func() kont.Eff[struct{}] { return kont.Pure[struct{}](struct{}{}) },
		func() kont.Eff[struct{}] { return kont.Pure[struct{}](struct{}{}) },
	)
	var _ kont.Eff[struct{}] = p
}

func TestBranchProtocolSelectsBothBranches(t *testing.T) {
	tests := []struct {
		name       string
		selectLeft bool
	}{
		{name: "left", selectLeft: true},
		{name: "right", selectLeft: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serverEP, peerEP := sess.New()
			left, right := 0, 0
			server := kont.Reify[struct{}](urex.BranchProtocol(
				func() kont.Eff[struct{}] {
					left++
					return sess.CloseDone[struct{}](struct{}{})
				},
				func() kont.Eff[struct{}] {
					right++
					return sess.CloseDone[struct{}](struct{}{})
				},
			))
			var peerEff kont.Eff[struct{}]
			if tt.selectLeft {
				peerEff = sess.SelectLThen[struct{}](sess.CloseDone[struct{}](struct{}{}))
			} else {
				peerEff = sess.SelectRThen[struct{}](sess.CloseDone[struct{}](struct{}{}))
			}
			peer := kont.Reify[struct{}](peerEff)

			_, serverSusp := sess.Step[struct{}](server)
			_, peerSusp := sess.Step[struct{}](peer)
			requireOffer(t, serverSusp)
			if tt.selectLeft {
				requireSelectL(t, peerSusp)
			} else {
				requireSelectR(t, peerSusp)
			}

			_, peerSusp = mustAdvance(t, peerEP, peerSusp)
			_, serverSusp = mustAdvance(t, serverEP, serverSusp)
			requireClose(t, peerSusp)
			requireClose(t, serverSusp)

			_, peerSusp = mustAdvance(t, peerEP, peerSusp)
			_, serverSusp = mustAdvance(t, serverEP, serverSusp)
			requireComplete(t, peerSusp)
			requireComplete(t, serverSusp)

			if tt.selectLeft {
				if left != 1 || right != 0 {
					t.Fatalf("branch counts = left:%d right:%d, want left:1 right:0", left, right)
				}
			} else if left != 0 || right != 1 {
				t.Fatalf("branch counts = left:%d right:%d, want left:0 right:1", left, right)
			}
		})
	}
}

func mustAdvance[R any](t *testing.T, ep *sess.Endpoint, susp *kont.Suspension[R]) (R, *kont.Suspension[R]) {
	t.Helper()
	if susp == nil {
		t.Fatal("expected suspended protocol")
	}
	result, next, err := sess.Advance[R](ep, susp)
	if err != nil {
		t.Fatalf("Advance: %v", err)
	}
	return result, next
}

func requireRecvBytes[R any](t *testing.T, susp *kont.Suspension[R]) {
	t.Helper()
	if susp == nil {
		t.Fatal("expected Recv suspension, got complete")
	}
	if _, ok := susp.Op().(sess.Recv[[]byte]); !ok {
		t.Fatalf("suspension op = %T, want sess.Recv[[]byte]", susp.Op())
	}
}

func requireSendBytes[R any](t *testing.T, susp *kont.Suspension[R], want string) {
	t.Helper()
	if susp == nil {
		t.Fatalf("expected Send(%q) suspension, got complete", want)
	}
	send, ok := susp.Op().(sess.Send[[]byte])
	if !ok {
		t.Fatalf("suspension op = %T, want sess.Send[[]byte]", susp.Op())
	}
	if string(send.Value) != want {
		t.Fatalf("send value = %q, want %q", send.Value, want)
	}
}

func requireClose[R any](t *testing.T, susp *kont.Suspension[R]) {
	t.Helper()
	if susp == nil {
		t.Fatal("expected Close suspension, got complete")
	}
	if _, ok := susp.Op().(sess.Close); !ok {
		t.Fatalf("suspension op = %T, want sess.Close", susp.Op())
	}
}

func requireOffer[R any](t *testing.T, susp *kont.Suspension[R]) {
	t.Helper()
	if susp == nil {
		t.Fatal("expected Offer suspension, got complete")
	}
	if _, ok := susp.Op().(sess.Offer); !ok {
		t.Fatalf("suspension op = %T, want sess.Offer", susp.Op())
	}
}

func requireSelectL[R any](t *testing.T, susp *kont.Suspension[R]) {
	t.Helper()
	if susp == nil {
		t.Fatal("expected SelectL suspension, got complete")
	}
	if _, ok := susp.Op().(sess.SelectL); !ok {
		t.Fatalf("suspension op = %T, want sess.SelectL", susp.Op())
	}
}

func requireSelectR[R any](t *testing.T, susp *kont.Suspension[R]) {
	t.Helper()
	if susp == nil {
		t.Fatal("expected SelectR suspension, got complete")
	}
	if _, ok := susp.Op().(sess.SelectR); !ok {
		t.Fatalf("suspension op = %T, want sess.SelectR", susp.Op())
	}
}

func requireComplete[R any](t *testing.T, susp *kont.Suspension[R]) {
	t.Helper()
	if susp != nil {
		t.Fatalf("suspension op = %T, want complete", susp.Op())
	}
}

func TestSessionMiddlewareAcceptsConnSignature(t *testing.T) {
	mw := urex.SessionMiddleware(func(conn urex.Conn, peer *sess.Endpoint) kont.Eff[struct{}] {
		_ = conn
		return sess.CloseDone[struct{}](struct{}{})
	})
	if mw == nil {
		t.Fatal("SessionMiddleware returned nil")
	}
	h := mw(urex.NoopHandler{})
	if h == nil {
		t.Fatal("middleware returned nil handler")
	}
}

func TestSessionMiddlewareWithGuard(t *testing.T) {
	mw := urex.SessionMiddleware(
		func(conn urex.Conn, peer *sess.Endpoint) kont.Eff[struct{}] {
			return sess.RecvBind[[]byte, struct{}](func(data []byte) kont.Eff[struct{}] {
				return sess.CloseDone[struct{}](struct{}{})
			})
		},
		urex.WithSessionMwGuard(urex.IsAlive()),
	)
	if mw == nil {
		t.Fatal("SessionMiddleware with guard returned nil")
	}
	h := mw(urex.NoopHandler{})
	if h == nil {
		t.Fatal("middleware with guard returned nil handler")
	}
}

func TestNewSessionHandlerCreates(t *testing.T) {
	h := urex.NewSessionHandler(nil, func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
		return sess.CloseDone[struct{}](struct{}{})
	})
	if h == nil {
		t.Fatal("NewSessionHandler returned nil")
	}
}

func TestNewSessionHandlerWithGuard(t *testing.T) {
	h := urex.NewSessionHandler(nil,
		func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
			return sess.CloseDone[struct{}](struct{}{})
		},
		urex.WithSessionGuard(urex.IsAlive()),
	)
	if h == nil {
		t.Fatal("NewSessionHandler with guard returned nil")
	}
}

func TestSessionHandlerConnCtxAfterAccept(t *testing.T) {
	h := urex.NewSessionHandler(nil, func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
		return sess.RecvBind[[]byte, struct{}](func(data []byte) kont.Eff[struct{}] {
			return sess.CloseDone[struct{}](struct{}{})
		})
	})

	h.HandleAccept(context.Background(), 5, 10)

	cc, ok := h.ConnCtx(5)
	if !ok {
		t.Fatal("ConnCtx should return true for active session conn")
	}
	if cc.Conn != 5 {
		t.Errorf("ConnCtx.Conn = %d, want 5", cc.Conn)
	}
	if cc.Listener != 10 {
		t.Errorf("ConnCtx.Listener = %d, want 10", cc.Listener)
	}
}

func TestSessionHandlerConnCtxClearedOnStop(t *testing.T) {
	h := urex.NewSessionHandler(nil, func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
		return sess.RecvBind[[]byte, struct{}](func(data []byte) kont.Eff[struct{}] {
			return sess.CloseDone[struct{}](struct{}{})
		})
	})

	h.HandleAccept(context.Background(), 5, 10)

	if _, ok := h.ConnCtx(5); !ok {
		t.Fatal("ConnCtx should return true for active session conn")
	}

	h.HandleStop(context.Background())

	if _, ok := h.ConnCtx(5); ok {
		t.Fatal("ConnCtx should return false after HandleStop")
	}
}

func TestSessionHandlerConnCtxMissing(t *testing.T) {
	h := urex.NewSessionHandler(nil, func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
		return sess.CloseDone[struct{}](struct{}{})
	})

	_, ok := h.ConnCtx(99)
	if ok {
		t.Fatal("ConnCtx should return false for unknown conn")
	}
}

func TestSessionHandlerGuardBlocksResumption(t *testing.T) {
	// Guard that rejects all connections.
	h := urex.NewSessionHandler(nil,
		func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
			return sess.RecvBind[[]byte, struct{}](func(data []byte) kont.Eff[struct{}] {
				return sess.CloseDone[struct{}](struct{}{})
			})
		},
		urex.WithSessionGuard(func(cc urex.ConnContext) bool { return false }),
	)

	h.HandleAccept(context.Background(), 3, 7)

	_, ok := h.ConnCtx(3)
	if ok {
		t.Fatal("guard should reject the session during accept")
	}
}

func TestSessionHandlerGuardExprBlocks(t *testing.T) {
	// Expr-world guard that rejects all connections via ExprFalse.
	h := urex.NewSessionHandler(nil,
		func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
			return sess.RecvBind[[]byte, struct{}](func(data []byte) kont.Eff[struct{}] {
				return sess.CloseDone[struct{}](struct{}{})
			})
		},
		urex.WithSessionGuardExpr(expr.False[urex.ConnContext]()),
	)

	h.HandleAccept(context.Background(), 3, 7)

	_, ok := h.ConnCtx(3)
	if ok {
		t.Fatal("ExprFalse guard should reject the session during accept")
	}
}

func TestSessionMiddlewareGuardExprBlocks(t *testing.T) {
	// Expr-world guard that rejects all connections.
	var nextDataSeen bool
	inner := &testSessionInner{
		onData: func(ctx context.Context, conn urex.Conn, data []byte) {
			nextDataSeen = true
		},
	}
	mw := urex.SessionMiddleware(
		func(conn urex.Conn, peer *sess.Endpoint) kont.Eff[struct{}] {
			return sess.RecvBind[[]byte, struct{}](func(data []byte) kont.Eff[struct{}] {
				return sess.CloseDone[struct{}](struct{}{})
			})
		},
		urex.WithSessionMwGuardExpr(expr.False[urex.ConnContext]()),
	)
	h := mw(inner)

	h.HandleAccept(context.Background(), 5, 10)
	h.HandleData(context.Background(), 5, []byte("x"))

	if !nextDataSeen {
		t.Fatal("middleware should forward data to next even after guard discard")
	}
}

type testSessionInner struct {
	urex.NoopHandler
	onData func(context.Context, urex.Conn, []byte)
}

func (h *testSessionInner) HandleData(ctx context.Context, conn urex.Conn, data []byte) {
	if h.onData != nil {
		h.onData(ctx, conn, data)
	}
}

func TestEffEchoProtocolTypeChecks(t *testing.T) {
	p := urex.EffEchoProtocol(1)
	var _ kont.Eff[struct{}] = p
}

func TestEffEchoProtocolSuspends(t *testing.T) {
	// EffEchoProtocol should suspend on recv immediately.
	h := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.EffEchoProtocol(conn)
	})

	h.HandleAccept(context.Background(), 1, 2)

	// After accept, handler should be waiting for data (recv suspend).
	cc, ok := h.ConnCtx(1)
	if !ok {
		t.Fatal("conn should be active after accept with EffEchoProtocol")
	}
	if cc.Conn != 1 {
		t.Errorf("ConnCtx.Conn = %d, want 1", cc.Conn)
	}
}

func TestEffEchoProtocolEchoesAndLoops(t *testing.T) {
	const conn urex.Conn = 8
	expr := kont.Reify[struct{}](urex.EffEchoProtocol(conn))

	_, susp := kont.StepExpr(expr)
	requireEffRecv(t, susp, conn)

	_, susp = susp.Resume([]byte("one"))
	requireEffSend(t, susp, conn, "one")

	_, susp = susp.Resume(len("one"))
	requireEffRecv(t, susp, conn)
}

func TestEffRequestReplyProtocolTypeChecks(t *testing.T) {
	p := urex.EffRequestReplyProtocol(1, func(data []byte) []byte {
		return data
	})
	var _ kont.Eff[struct{}] = p
}

func TestEffRequestReplyProtocolSuspends(t *testing.T) {
	h := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.EffRequestReplyProtocol(conn, func(data []byte) []byte {
			return data
		})
	})

	h.HandleAccept(context.Background(), 1, 2)

	_, ok := h.ConnCtx(1)
	if !ok {
		t.Fatal("conn should be active after accept with EffRequestReplyProtocol")
	}
}

func TestEffRequestReplyProtocolRoundTripAndClose(t *testing.T) {
	const conn urex.Conn = 9
	calls := 0
	expr := kont.Reify[struct{}](urex.EffRequestReplyProtocol(conn, func(data []byte) []byte {
		calls++
		switch string(data) {
		case "alpha":
			return []byte("ALPHA")
		case "stop":
			return nil
		default:
			t.Fatalf("request = %q, want alpha or stop", data)
			return nil
		}
	}))

	_, susp := kont.StepExpr(expr)
	requireEffRecv(t, susp, conn)

	_, susp = susp.Resume([]byte("alpha"))
	requireEffSend(t, susp, conn, "ALPHA")

	_, susp = susp.Resume(len("ALPHA"))
	requireEffRecv(t, susp, conn)

	_, susp = susp.Resume([]byte("stop"))
	requireEffClose(t, susp, conn)

	_, susp = susp.Resume(struct{}{})
	requireEffComplete(t, susp)

	if calls != 2 {
		t.Fatalf("process calls = %d, want 2", calls)
	}
}

func TestEffCountedProtocolTypeChecks(t *testing.T) {
	p := urex.EffCountedProtocol(1, func(count int, data []byte) []byte {
		return data
	})
	var _ kont.Eff[struct{}] = p
}

func TestEffCountedProtocolSuspends(t *testing.T) {
	h := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.EffCountedProtocol(conn, func(count int, data []byte) []byte {
			return data
		})
	})

	h.HandleAccept(context.Background(), 1, 2)

	_, ok := h.ConnCtx(1)
	if !ok {
		t.Fatal("conn should be active after accept with EffCountedProtocol")
	}
}

func TestEffCountedProtocolCountsAndTerminates(t *testing.T) {
	const conn urex.Conn = 10
	var seenCounts []int
	expr := kont.Reify[struct{}](urex.EffCountedProtocol(conn, func(count int, data []byte) []byte {
		seenCounts = append(seenCounts, count)
		if string(data) == "stop" {
			return nil
		}
		return []byte{byte('0' + count), ':', data[0]}
	}))

	_, susp := kont.StepExpr(expr)
	requireEffRecv(t, susp, conn)

	_, susp = susp.Resume([]byte("a"))
	requireEffSend(t, susp, conn, "0:a")

	_, susp = susp.Resume(len("0:a"))
	requireEffRecv(t, susp, conn)

	_, susp = susp.Resume([]byte("b"))
	requireEffSend(t, susp, conn, "1:b")

	_, susp = susp.Resume(len("1:b"))
	requireEffRecv(t, susp, conn)

	_, susp = susp.Resume([]byte("stop"))
	requireEffClose(t, susp, conn)

	_, susp = susp.Resume(struct{}{})
	requireEffComplete(t, susp)

	if len(seenCounts) != 3 {
		t.Fatalf("seenCounts = %v, want [0 1 2]", seenCounts)
	}
	for i, got := range seenCounts {
		if got != i {
			t.Fatalf("seenCounts = %v, want [0 1 2]", seenCounts)
		}
	}
}

func requireEffRecv(t *testing.T, susp *kont.Suspension[struct{}], wantConn urex.Conn) {
	t.Helper()
	if susp == nil {
		t.Fatal("expected RecvDataOp suspension, got complete")
	}
	recv, ok := susp.Op().(urex.RecvDataOp)
	if !ok {
		t.Fatalf("suspension op = %T, want urex.RecvDataOp", susp.Op())
	}
	if recv.Conn != wantConn {
		t.Fatalf("recv conn = %d, want %d", recv.Conn, wantConn)
	}
}

func requireEffSend(t *testing.T, susp *kont.Suspension[struct{}], wantConn urex.Conn, want string) {
	t.Helper()
	if susp == nil {
		t.Fatalf("expected SendDataOp(%q) suspension, got complete", want)
	}
	send, ok := susp.Op().(urex.SendDataOp)
	if !ok {
		t.Fatalf("suspension op = %T, want urex.SendDataOp", susp.Op())
	}
	if send.Conn != wantConn {
		t.Fatalf("send conn = %d, want %d", send.Conn, wantConn)
	}
	if string(send.Data) != want {
		t.Fatalf("send data = %q, want %q", send.Data, want)
	}
}

func requireEffClose(t *testing.T, susp *kont.Suspension[struct{}], wantConn urex.Conn) {
	t.Helper()
	if susp == nil {
		t.Fatal("expected CloseConnOp suspension, got complete")
	}
	closeOp, ok := susp.Op().(urex.CloseConnOp)
	if !ok {
		t.Fatalf("suspension op = %T, want urex.CloseConnOp", susp.Op())
	}
	if closeOp.Conn != wantConn {
		t.Fatalf("close conn = %d, want %d", closeOp.Conn, wantConn)
	}
}

func requireEffComplete(t *testing.T, susp *kont.Suspension[struct{}]) {
	t.Helper()
	if susp != nil {
		t.Fatalf("suspension op = %T, want complete", susp.Op())
	}
}
