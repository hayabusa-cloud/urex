// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
)

type sessionLifecycleRecorder struct {
	NoopHandler
	accepted     []Conn
	disconnected []Conn
	stopped      int
}

func (r *sessionLifecycleRecorder) HandleAccept(_ context.Context, conn Conn, _ Listener) {
	r.accepted = append(r.accepted, conn)
}

func (r *sessionLifecycleRecorder) HandleDisconnect(_ context.Context, conn Conn) {
	r.disconnected = append(r.disconnected, conn)
}

func (r *sessionLifecycleRecorder) HandleStop(context.Context) {
	r.stopped++
}

type sessionErrorRecorder struct {
	NoopHandler
	errors []error
}

func (r *sessionErrorRecorder) HandleError(_ context.Context, err error) {
	r.errors = append(r.errors, err)
}

func recvThenClose() kont.Eff[struct{}] {
	return sess.RecvBind(func([]byte) kont.Eff[struct{}] {
		return sess.CloseDone(struct{}{})
	})
}

func TestSessionAccessors(t *testing.T) {
	driver, peer := sess.New()
	s := &Session{conn: 42, endpoint: peer}

	if got := s.Conn(); got != 42 {
		t.Fatalf("Conn() = %d, want 42", got)
	}
	if got := s.Endpoint(); got != peer {
		t.Fatalf("Endpoint() = %p, want %p", got, peer)
	}
	if driver == nil {
		t.Fatal("driver endpoint should be allocated with the peer")
	}
}

func TestSessionMiddlewareAdvancesAndCleansUp(t *testing.T) {
	h := SessionMiddleware(func(Conn, *sess.Endpoint) kont.Eff[struct{}] {
		return sess.SendThen([]byte("session"), sess.CloseDone(struct{}{}))
	})(NoopHandler{}).(*sessionHandler)

	const conn = Conn(88)
	h.HandleAccept(context.Background(), conn, 9)
	if _, ok := h.sessions[conn]; !ok {
		t.Fatal("session should be tracked after accept")
	}

	h.HandleData(context.Background(), conn, []byte("payload"))
	if _, ok := h.sessions[conn]; ok {
		t.Fatal("ready send-then-close session should be removed after data progress")
	}

	h.HandleWritten(context.Background(), conn, len("session"))
	if _, ok := h.sessions[conn]; ok {
		t.Fatal("session should be removed after protocol completion")
	}
}

func TestSessionMiddlewareDisconnectAndStopCleanup(t *testing.T) {
	rec := &sessionLifecycleRecorder{}
	h := SessionMiddleware(func(Conn, *sess.Endpoint) kont.Eff[struct{}] {
		return sess.SendThen([]byte("session"), sess.CloseDone(struct{}{}))
	})(rec).(*sessionHandler)

	ctx := context.Background()
	h.HandleAccept(ctx, 101, 9)
	h.HandleAccept(ctx, 102, 9)
	if len(h.sessions) != 2 {
		t.Fatalf("sessions after accepts = %d, want 2", len(h.sessions))
	}
	if len(rec.accepted) != 2 {
		t.Fatalf("accepted = %v, want two forwarded accepts", rec.accepted)
	}

	h.HandleDisconnect(ctx, 101)
	if _, ok := h.sessions[101]; ok {
		t.Fatal("disconnect should discard the session for conn 101")
	}
	if _, ok := h.sessions[102]; !ok {
		t.Fatal("disconnect should not discard unrelated sessions")
	}
	if len(rec.disconnected) != 1 || rec.disconnected[0] != 101 {
		t.Fatalf("disconnected = %v, want [101]", rec.disconnected)
	}

	h.HandleStop(ctx)
	if len(h.sessions) != 0 {
		t.Fatalf("sessions after stop = %d, want 0", len(h.sessions))
	}
	if rec.stopped != 1 {
		t.Fatalf("stopped = %d, want 1", rec.stopped)
	}
}

func TestSessionMiddlewareAcceptGuardRejects(t *testing.T) {
	rec := &sessionLifecycleRecorder{}
	h := SessionMiddleware(func(Conn, *sess.Endpoint) kont.Eff[struct{}] {
		return sess.SendThen([]byte("session"), sess.CloseDone(struct{}{}))
	}, WithSessionMwGuardExpr(cove.ExprFalse[ConnContext]()))(rec).(*sessionHandler)

	const conn = Conn(111)
	h.HandleAccept(context.Background(), conn, 7)

	if _, ok := h.sessions[conn]; ok {
		t.Fatal("guard-rejected accept should not track a session")
	}
	if len(rec.accepted) != 1 || rec.accepted[0] != conn {
		t.Fatalf("accepted = %v, want forwarded guarded accept", rec.accepted)
	}
}

func TestSessionHandlerLifecycleCleanup(t *testing.T) {
	h := NewSessionHandler(nil, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
		return recvThenClose()
	})

	ctx := context.Background()
	h.HandleAccept(ctx, 201, 7)
	if _, ok := h.sessions[201]; !ok {
		t.Fatal("session handler should track accepted sessions")
	}

	h.HandleDisconnect(ctx, 201)
	if _, ok := h.sessions[201]; ok {
		t.Fatal("disconnect should discard the standalone session")
	}

	h.HandleClose(ctx, 201)
	h.HandleAccept(ctx, 202, 7)
	h.HandleAccept(ctx, 203, 7)
	if len(h.sessions) != 2 {
		t.Fatalf("sessions before stop = %d, want 2", len(h.sessions))
	}

	h.HandleStop(ctx)
	if len(h.sessions) != 0 {
		t.Fatalf("sessions after stop = %d, want 0", len(h.sessions))
	}
}

func TestSessionHandlerAcceptGuardRejectsAndReports(t *testing.T) {
	rec := &sessionErrorRecorder{}
	rt := withTestSendStorage(&Runtime{
		handler:  rec,
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
	})
	h := NewSessionHandler(rt, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
		return sess.SendThen([]byte("session"), sess.CloseDone(struct{}{}))
	}, WithSessionGuardExpr(cove.ExprFalse[ConnContext]()))

	const conn = Conn(211)
	h.HandleAccept(context.Background(), conn, 7)

	if _, ok := h.sessions[conn]; ok {
		t.Fatal("guard-rejected accept should not track a standalone session")
	}
	if len(rec.errors) != 1 {
		t.Fatalf("errors = %v, want one guard violation", rec.errors)
	}
	gv, ok := rec.errors[0].(*GuardViolation)
	if !ok || gv.Conn != conn || gv.Failed != "session accept guard" {
		t.Fatalf("guard error = %#v, want session accept guard for conn %d", rec.errors[0], conn)
	}
}

func TestSessionHandlerGuardFailureCleansActiveSession(t *testing.T) {
	rec := &sessionErrorRecorder{}
	rt := withTestSendStorage(&Runtime{
		handler:  rec,
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
	})
	h := NewSessionHandler(rt, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
		return recvThenClose()
	})

	const conn = Conn(212)
	rt.openConn(conn)
	rt.closeStarter = func(Conn) error { return nil }
	h.HandleAccept(context.Background(), conn, 7)
	if _, ok := h.sessions[conn]; !ok {
		t.Fatal("session should be tracked before guard failure")
	}

	h.guard = cove.ExprFalse[ConnContext]()
	h.HandleData(context.Background(), conn, []byte("payload"))

	if _, ok := h.sessions[conn]; ok {
		t.Fatal("guard failure should discard and remove the active session")
	}
	if len(rec.errors) != 1 {
		t.Fatalf("errors = %v, want one guard violation", rec.errors)
	}
	gv, ok := rec.errors[0].(*GuardViolation)
	if !ok || gv.Conn != conn || gv.Failed != "session guard" {
		t.Fatalf("guard error = %#v, want session guard for conn %d", rec.errors[0], conn)
	}
}

func TestSessionHandlerImmediateCompletionLeavesNoSession(t *testing.T) {
	h := NewSessionHandler(nil, func(Conn, *sess.Endpoint, *Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})

	const conn = Conn(213)
	h.HandleAccept(context.Background(), conn, 7)

	if _, ok := h.sessions[conn]; ok {
		t.Fatal("pure session protocol should complete without tracked session state")
	}
}

func TestSessionHandlerHandleWrittenAdvances(t *testing.T) {
	var peer *sess.Endpoint
	h := NewSessionHandler(nil, func(_ Conn, p *sess.Endpoint, _ *Runtime) kont.Eff[struct{}] {
		peer = p
		return recvThenClose()
	})

	const conn = Conn(301)
	h.HandleAccept(context.Background(), conn, 11)
	if ss := h.sessions[conn]; ss == nil || ss.sv.Suspension == nil {
		t.Fatal("session should start suspended")
	}
	if peer == nil {
		t.Fatal("session peer should be available after accept")
	}

	sess.Exec(peer, sess.SendThen([]byte("session"), kont.Pure(struct{}{})))
	h.HandleWritten(context.Background(), conn, len("session"))
	if _, ok := h.sessions[conn]; ok {
		t.Fatal("write progress should complete the ready recv-then-close session")
	}
}
