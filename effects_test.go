// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"testing"

	"code.hybscloud.com/kont"
	"code.hybscloud.com/urex"
)

func TestSendDataOpType(t *testing.T) {
	op := urex.SendDataOp{Conn: 1, Data: []byte("hello")}
	var _ kont.Op[urex.SendDataOp, int] = op
}

func TestRecvDataOpType(t *testing.T) {
	op := urex.RecvDataOp{Conn: 1}
	var _ kont.Op[urex.RecvDataOp, []byte] = op
}

func TestCloseConnOpType(t *testing.T) {
	op := urex.CloseConnOp{Conn: 1}
	var _ kont.Op[urex.CloseConnOp, struct{}] = op
}

func TestAcceptConnOpType(t *testing.T) {
	op := urex.AcceptConnOp{Listener: 10}
	var _ kont.Op[urex.AcceptConnOp, urex.Conn] = op
}

func TestDialOpType(t *testing.T) {
	op := urex.DialOp{Network: "tcp", Address: "127.0.0.1:8080"}
	var _ kont.Op[urex.DialOp, urex.Conn] = op
}

func TestPerformSendReturnsEff(t *testing.T) {
	eff := urex.PerformSend(1, []byte("data"))
	var _ kont.Eff[int] = eff
}

func TestPerformRecvReturnsEff(t *testing.T) {
	eff := urex.PerformRecv(1)
	var _ kont.Eff[[]byte] = eff
}

func TestPerformCloseReturnsEff(t *testing.T) {
	eff := urex.PerformClose(1)
	var _ kont.Eff[struct{}] = eff
}

func TestPerformAcceptReturnsEff(t *testing.T) {
	eff := urex.PerformAccept(10)
	var _ kont.Eff[urex.Conn] = eff
}

func TestSendThenReturnsEff(t *testing.T) {
	inner := urex.PerformClose(1)
	eff := urex.SendThen(1, []byte("data"), inner)
	var _ kont.Eff[struct{}] = eff
}

func TestRecvBindReturnsEff(t *testing.T) {
	eff := urex.RecvBind(1, func(data []byte) kont.Eff[struct{}] {
		return urex.PerformClose(1)
	})
	var _ kont.Eff[struct{}] = eff
}

func TestCloseThenReturnsEff(t *testing.T) {
	inner := urex.PerformSend(2, []byte("hi"))
	eff := urex.CloseThen(1, inner)
	var _ kont.Eff[int] = eff
}

// --- Reify bridge tests ---
// Verify that Cont-world protocols, when Reified and stepped via
// StepExpr, produce the correct Expr-world suspensions.

func TestReifySendStepsToSuspension(t *testing.T) {
	eff := urex.PerformSend(1, []byte("hello"))
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("Reified PerformSend should suspend on StepExpr")
	}
	op, ok := susp.Op().(urex.SendDataOp)
	if !ok {
		t.Fatalf("expected SendDataOp, got %T", susp.Op())
	}
	if op.Conn != 1 {
		t.Errorf("op.Conn = %d, want 1", op.Conn)
	}
	if string(op.Data) != "hello" {
		t.Errorf("op.Data = %q, want %q", op.Data, "hello")
	}
}

func TestReifyRecvStepsToSuspension(t *testing.T) {
	eff := urex.PerformRecv(5)
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("Reified PerformRecv should suspend on StepExpr")
	}
	op, ok := susp.Op().(urex.RecvDataOp)
	if !ok {
		t.Fatalf("expected RecvDataOp, got %T", susp.Op())
	}
	if op.Conn != 5 {
		t.Errorf("op.Conn = %d, want 5", op.Conn)
	}
	got, next := susp.Resume([]byte("reply"))
	if next != nil || string(got) != "reply" {
		t.Fatalf("resume = %q, %v, want reply and no suspension", got, next)
	}
}

func TestReifySendThenSequences(t *testing.T) {
	eff := urex.SendThen(1, []byte("a"), urex.PerformClose(1))
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("should suspend at Send")
	}
	if _, ok := susp.Op().(urex.SendDataOp); !ok {
		t.Fatalf("first suspension should be SendDataOp, got %T", susp.Op())
	}
	// Resume with bytes-written, should advance to CloseConnOp.
	_, susp = susp.Resume(5)
	if susp == nil {
		t.Fatal("should suspend at Close after Send")
	}
	if _, ok := susp.Op().(urex.CloseConnOp); !ok {
		t.Fatalf("second suspension should be CloseConnOp, got %T", susp.Op())
	}
}

func TestReifyRecvBindChains(t *testing.T) {
	eff := urex.RecvBind(1, func(data []byte) kont.Eff[struct{}] {
		return urex.PerformClose(1)
	})
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("should suspend at Recv")
	}
	if _, ok := susp.Op().(urex.RecvDataOp); !ok {
		t.Fatalf("expected RecvDataOp, got %T", susp.Op())
	}
	// Resume with received data, should chain to Close.
	_, susp = susp.Resume([]byte("payload"))
	if susp == nil {
		t.Fatal("should suspend at Close after Recv")
	}
	if _, ok := susp.Op().(urex.CloseConnOp); !ok {
		t.Fatalf("expected CloseConnOp, got %T", susp.Op())
	}
}

func TestReifyCloseThenSequences(t *testing.T) {
	eff := urex.CloseThen(1, urex.PerformSend(2, []byte("b")))
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("should suspend at Close")
	}
	if _, ok := susp.Op().(urex.CloseConnOp); !ok {
		t.Fatalf("expected CloseConnOp, got %T", susp.Op())
	}
	_, susp = susp.Resume(struct{}{})
	if susp == nil {
		t.Fatal("should suspend at Send after Close")
	}
	if _, ok := susp.Op().(urex.SendDataOp); !ok {
		t.Fatalf("expected SendDataOp, got %T", susp.Op())
	}
}

func TestPerformDialReturnsEff(t *testing.T) {
	eff := urex.PerformDial("tcp", "127.0.0.1:8080")
	var _ kont.Eff[urex.Conn] = eff
}

func TestReifyDialStepsToSuspension(t *testing.T) {
	eff := urex.PerformDial("tcp", "127.0.0.1:9000")
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("Reified PerformDial should suspend on StepExpr")
	}
	op, ok := susp.Op().(urex.DialOp)
	if !ok {
		t.Fatalf("expected DialOp, got %T", susp.Op())
	}
	if op.Network != "tcp" {
		t.Errorf("op.Network = %q, want %q", op.Network, "tcp")
	}
	if op.Address != "127.0.0.1:9000" {
		t.Errorf("op.Address = %q, want %q", op.Address, "127.0.0.1:9000")
	}
}

func TestDialBindReturnsEff(t *testing.T) {
	eff := urex.DialBind("tcp", "127.0.0.1:8080", func(conn urex.Conn) kont.Eff[struct{}] {
		return urex.PerformClose(conn)
	})
	var _ kont.Eff[struct{}] = eff
}

func TestDialBindChains(t *testing.T) {
	eff := urex.DialBind("tcp", "127.0.0.1:8080", func(conn urex.Conn) kont.Eff[struct{}] {
		return urex.PerformClose(conn)
	})
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("should suspend at Dial")
	}
	if _, ok := susp.Op().(urex.DialOp); !ok {
		t.Fatalf("expected DialOp, got %T", susp.Op())
	}
	// Resume with connected conn, should chain to Close.
	_, susp = susp.Resume(urex.Conn(42))
	if susp == nil {
		t.Fatal("should suspend at Close after Dial")
	}
	if op, ok := susp.Op().(urex.CloseConnOp); !ok {
		t.Fatalf("expected CloseConnOp, got %T", susp.Op())
	} else if op.Conn != 42 {
		t.Errorf("CloseConnOp.Conn = %d, want 42", op.Conn)
	}
}

func TestAcceptBindReturnsEff(t *testing.T) {
	eff := urex.AcceptBind(10, func(conn urex.Conn) kont.Eff[struct{}] {
		return urex.PerformClose(conn)
	})
	var _ kont.Eff[struct{}] = eff
}

func TestAcceptBindChains(t *testing.T) {
	eff := urex.AcceptBind(10, func(conn urex.Conn) kont.Eff[struct{}] {
		return urex.CloseThen(conn, kont.Pure[struct{}](struct{}{}))
	})
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("should suspend at Accept")
	}
	if op, ok := susp.Op().(urex.AcceptConnOp); !ok {
		t.Fatalf("expected AcceptConnOp, got %T", susp.Op())
	} else if op.Listener != 10 {
		t.Errorf("AcceptConnOp.Listener = %d, want 10", op.Listener)
	}
	// Resume with accepted conn, should chain to Close.
	_, susp = susp.Resume(urex.Conn(7))
	if susp == nil {
		t.Fatal("should suspend at Close after Accept")
	}
	if op, ok := susp.Op().(urex.CloseConnOp); !ok {
		t.Fatalf("expected CloseConnOp, got %T", susp.Op())
	} else if op.Conn != 7 {
		t.Errorf("CloseConnOp.Conn = %d, want 7", op.Conn)
	}
}

func TestGuardViolationError(t *testing.T) {
	gv := &urex.GuardViolation{Conn: 5, Failed: "alive"}
	s := gv.Error()
	if s == "" {
		t.Fatal("GuardViolation.Error() should not be empty")
	}
	if !containsSubstring(s, "5") || !containsSubstring(s, "alive") {
		t.Errorf("error string %q should contain conn and rule name", s)
	}
}

func containsSubstring(s, sub string) bool {
	return len(s) >= len(sub) && searchSubstring(s, sub)
}

func searchSubstring(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestReifySuspensionStaysInExprWorld(t *testing.T) {
	// Verify that after Reify+StepExpr, resumed suspensions continue
	// producing Expr-world suspensions (the bridge is persistent).
	eff := kont.Bind[kont.Resumed, []byte, struct{}](
		urex.PerformRecv(1),
		func(data []byte) kont.Eff[struct{}] {
			return kont.Bind[kont.Resumed, int, struct{}](
				urex.PerformSend(1, data),
				func(int) kont.Eff[struct{}] {
					return urex.PerformClose(1)
				},
			)
		},
	)
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("should suspend at Recv")
	}
	// Resume through 3 effects: Recv → Send → Close.
	_, susp = susp.Resume([]byte("x"))
	if susp == nil {
		t.Fatal("should suspend at Send")
	}
	if _, ok := susp.Op().(urex.SendDataOp); !ok {
		t.Fatalf("expected SendDataOp, got %T", susp.Op())
	}
	_, susp = susp.Resume(1)
	if susp == nil {
		t.Fatal("should suspend at Close")
	}
	if _, ok := susp.Op().(urex.CloseConnOp); !ok {
		t.Fatalf("expected CloseConnOp, got %T", susp.Op())
	}
	_, susp = susp.Resume(struct{}{})
	if susp != nil {
		t.Fatal("should complete after Close")
	}
}

func TestWithConnSequencesBodyAndClose(t *testing.T) {
	// WithConn(conn, SendThen(data, done)) should produce: Send → Close.
	eff := urex.WithConn(1, urex.SendThen(1, []byte("hi"), kont.Pure[struct{}](struct{}{})))
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("should suspend at Send")
	}
	if _, ok := susp.Op().(urex.SendDataOp); !ok {
		t.Fatalf("expected SendDataOp, got %T", susp.Op())
	}
	// Resume send → should advance to close.
	_, susp = susp.Resume(2)
	if susp == nil {
		t.Fatal("should suspend at Close after body")
	}
	if op, ok := susp.Op().(urex.CloseConnOp); !ok {
		t.Fatalf("expected CloseConnOp, got %T", susp.Op())
	} else if op.Conn != 1 {
		t.Errorf("CloseConnOp.Conn=%d, want 1", op.Conn)
	}
	// Resume close → completion.
	_, susp = susp.Resume(struct{}{})
	if susp != nil {
		t.Fatal("should complete after Close")
	}
}

func TestDialWithSequences(t *testing.T) {
	// DialWith should produce: Dial → body(Send) → Close.
	eff := urex.DialWith("tcp", "127.0.0.1:80", func(conn urex.Conn) kont.Eff[struct{}] {
		return urex.SendThen(conn, []byte("req"), kont.Pure[struct{}](struct{}{}))
	})
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("should suspend at Dial")
	}
	if _, ok := susp.Op().(urex.DialOp); !ok {
		t.Fatalf("expected DialOp, got %T", susp.Op())
	}
	// Resume dial with conn 42.
	_, susp = susp.Resume(urex.Conn(42))
	if susp == nil {
		t.Fatal("should suspend at Send after Dial")
	}
	if op, ok := susp.Op().(urex.SendDataOp); !ok {
		t.Fatalf("expected SendDataOp, got %T", susp.Op())
	} else if op.Conn != 42 {
		t.Errorf("SendDataOp.Conn=%d, want 42", op.Conn)
	}
	// Resume send → close.
	_, susp = susp.Resume(3)
	if susp == nil {
		t.Fatal("should suspend at Close")
	}
	if op, ok := susp.Op().(urex.CloseConnOp); !ok {
		t.Fatalf("expected CloseConnOp, got %T", susp.Op())
	} else if op.Conn != 42 {
		t.Errorf("CloseConnOp.Conn=%d, want 42", op.Conn)
	}
}

func TestAcceptWithSequences(t *testing.T) {
	// AcceptWith should produce: Accept → body(Send) → Close.
	eff := urex.AcceptWith(10, func(conn urex.Conn) kont.Eff[struct{}] {
		return urex.SendThen(conn, []byte("welcome"), kont.Pure[struct{}](struct{}{}))
	})
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("should suspend at Accept")
	}
	if _, ok := susp.Op().(urex.AcceptConnOp); !ok {
		t.Fatalf("expected AcceptConnOp, got %T", susp.Op())
	}
	// Resume accept with conn 7.
	_, susp = susp.Resume(urex.Conn(7))
	if susp == nil {
		t.Fatal("should suspend at Send after Accept")
	}
	if op, ok := susp.Op().(urex.SendDataOp); !ok {
		t.Fatalf("expected SendDataOp, got %T", susp.Op())
	} else if op.Conn != 7 {
		t.Errorf("SendDataOp.Conn=%d, want 7", op.Conn)
	}
	// Resume send → close.
	_, susp = susp.Resume(7)
	if susp == nil {
		t.Fatal("should suspend at Close")
	}
	if op, ok := susp.Op().(urex.CloseConnOp); !ok {
		t.Fatalf("expected CloseConnOp, got %T", susp.Op())
	} else if op.Conn != 7 {
		t.Errorf("CloseConnOp.Conn=%d, want 7", op.Conn)
	}
}

func TestProtocolErrorMessage(t *testing.T) {
	pe := &urex.ProtocolError{Conn: 5, Err: urex.ErrNotStarted}
	s := pe.Error()
	if !containsSubstring(s, "5") {
		t.Errorf("error string %q should contain conn", s)
	}
	if !containsSubstring(s, "not started") {
		t.Errorf("error string %q should contain wrapped error", s)
	}
	if pe.Unwrap() != urex.ErrNotStarted {
		t.Fatal("Unwrap should return underlying error")
	}
}

func TestProtocolErrorNilErr(t *testing.T) {
	pe := &urex.ProtocolError{Conn: 3}
	s := pe.Error()
	if !containsSubstring(s, "3") {
		t.Errorf("error string %q should contain conn", s)
	}
}

func TestThrowProtocolReifiesThrow(t *testing.T) {
	eff := urex.ThrowProtocol(5, urex.ErrNotStarted)
	expr := kont.Reify(eff)
	_, susp := kont.StepExpr(expr)
	if susp == nil {
		t.Fatal("ThrowProtocol should suspend")
	}
	op := susp.Op()
	th, ok := op.(kont.Throw[urex.ProtocolError])
	if !ok {
		t.Fatalf("expected Throw[ProtocolError], got %T", op)
	}
	if th.Err.Conn != 5 {
		t.Errorf("Throw.Err.Conn=%d, want 5", th.Err.Conn)
	}
	if th.Err.Err != urex.ErrNotStarted {
		t.Errorf("Throw.Err.Err=%v, want ErrNotStarted", th.Err.Err)
	}
}
