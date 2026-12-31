// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"testing"
	"time"

	"code.hybscloud.com/cove/expr"
	"code.hybscloud.com/urex"
)

func TestHandlerTreeRegisterAndSearch(t *testing.T) {
	tree := new(urex.HandlerTree)
	var called bool
	h := &dataRecorder{fn: func() { called = true }}
	tree.Register(0x0001, h)
	tree.Build()

	found := tree.Search(0x0001)
	if found == nil {
		t.Fatal("Search(0x0001) returned nil")
	}
	found.HandleData(context.Background(), 1, []byte("x"))
	if !called {
		t.Error("handler was not invoked")
	}
}

func TestHandlerTreeSearchMiss(t *testing.T) {
	tree := new(urex.HandlerTree)
	h := &dataRecorder{fn: func() {}}
	tree.Register(0x0001, h)
	tree.Build()

	found := tree.Search(0x0002)
	if found != nil {
		t.Error("Search(0x0002) should return nil for unregistered code")
	}
}

func TestHandlerTreeMiddlewareInheritance(t *testing.T) {
	tree := new(urex.HandlerTree)

	var mwCalled bool
	tree.Use(0x00, 8, func(next urex.Handler) urex.Handler {
		mwCalled = true
		return next
	})

	var hCalled bool
	tree.Register(0x0042, &dataRecorder{fn: func() { hCalled = true }})
	tree.Build()

	found := tree.Search(0x0042)
	if found == nil {
		t.Fatal("Search returned nil")
	}
	if !mwCalled {
		t.Error("middleware at prefix 0x00/8 should be applied to 0x0042")
	}
	found.HandleData(context.Background(), 1, nil)
	if !hCalled {
		t.Error("handler not invoked through middleware")
	}
}

func TestHandlerTreeMultipleHandlers(t *testing.T) {
	tree := new(urex.HandlerTree)
	var order []int
	tree.Register(0x0010, &dataRecorder{fn: func() { order = append(order, 1) }})
	tree.Register(0x0010, &dataRecorder{fn: func() { order = append(order, 2) }})
	tree.Build()

	found := tree.Search(0x0010)
	if found == nil {
		t.Fatal("Search returned nil")
	}
	found.HandleData(context.Background(), 1, nil)
	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Errorf("order = %v, want [1 2]", order)
	}
}

func TestHandlerTreeRootMiddleware(t *testing.T) {
	tree := new(urex.HandlerTree)

	var mwCalled bool
	tree.Use(0, 0, func(next urex.Handler) urex.Handler {
		mwCalled = true
		return next
	})

	tree.Register(0xFFFF, &dataRecorder{fn: func() {}})
	tree.Build()

	found := tree.Search(0xFFFF)
	if found == nil {
		t.Fatal("Search returned nil")
	}
	if !mwCalled {
		t.Error("root middleware (bits=0) should apply to all codes")
	}
}

func TestCodeDispatcherRoutes(t *testing.T) {
	tree := new(urex.HandlerTree)
	var routed bool
	tree.Register(0x01, &dataRecorder{fn: func() { routed = true }})
	tree.Build()

	var fallbackCalled bool
	fallback := &dataRecorder{fn: func() { fallbackCalled = true }}

	// codeFunc extracts first byte as event code.
	d := urex.NewCodeDispatcher(tree, fallback, func(data []byte) urex.EventCode {
		if len(data) > 0 {
			return urex.EventCode(data[0])
		}
		return 0
	})

	d.HandleData(context.Background(), 1, []byte{0x01, 0x02})
	if !routed {
		t.Error("data with code 0x01 should route to registered handler")
	}
	if fallbackCalled {
		t.Error("fallback should not be called when handler found")
	}
}

func TestCodeDispatcherFallback(t *testing.T) {
	tree := new(urex.HandlerTree)
	var fallbackCalled bool
	fallback := &dataRecorder{fn: func() { fallbackCalled = true }}

	d := urex.NewCodeDispatcher(tree, fallback, func(data []byte) urex.EventCode {
		return 0xFF
	})

	d.HandleData(context.Background(), 1, []byte("x"))
	if !fallbackCalled {
		t.Error("unmatched code should fall back")
	}
}

func TestCodeDispatcherNonDataEvents(t *testing.T) {
	tree := new(urex.HandlerTree)
	fallback := newEventCounter()
	d := urex.NewCodeDispatcher(tree, fallback, func([]byte) urex.EventCode { return 0 })

	d.HandleAccept(context.Background(), 1, 2)
	d.HandleConnect(context.Background(), 1)
	d.HandleWritten(context.Background(), 1, 3)
	d.HandleDisconnect(context.Background(), 1)
	d.HandleClose(context.Background(), 1)
	d.HandleListen(context.Background(), 2)
	if !d.HandleTicked(context.Background(), 7, time.Now()) {
		t.Fatal("tick fallback returned false, want true")
	}
	d.HandleError(context.Background(), context.Canceled)
	d.HandleStop(context.Background())

	if fallback.calls["accept"] != 1 {
		t.Errorf("accept fallback calls = %d, want 1", fallback.calls["accept"])
	}
	for _, name := range []string{"connect", "written", "disconnect", "close", "listen", "ticked", "error", "stop"} {
		if fallback.calls[name] != 1 {
			t.Errorf("%s fallback calls = %d, want 1", name, fallback.calls[name])
		}
	}
}

func TestCombineHandlersEmpty(t *testing.T) {
	h := urex.CombineHandlers()
	h.HandleData(context.Background(), 0, nil)
}

func TestCombineHandlersSingle(t *testing.T) {
	var called bool
	h := &dataRecorder{fn: func() { called = true }}
	combined := urex.CombineHandlers(h)
	combined.HandleData(context.Background(), 1, []byte("x"))
	if !called {
		t.Error("single combined handler not invoked")
	}
}

func TestCombineHandlersMultiple(t *testing.T) {
	var order []int
	a := &dataRecorder{fn: func() { order = append(order, 1) }}
	b := &dataRecorder{fn: func() { order = append(order, 2) }}
	c := &dataRecorder{fn: func() { order = append(order, 3) }}
	combined := urex.CombineHandlers(a, b, c)
	combined.HandleData(context.Background(), 1, []byte("x"))
	if len(order) != 3 || order[0] != 1 || order[1] != 2 || order[2] != 3 {
		t.Errorf("order = %v, want [1 2 3]", order)
	}
}

func TestCombineHandlersTickedInvokesAllAndCombines(t *testing.T) {
	var order []int
	a := &tickRecorder{ret: true, fn: func() { order = append(order, 1) }}
	b := &tickRecorder{ret: false, fn: func() { order = append(order, 2) }}
	c := &tickRecorder{ret: true, fn: func() { order = append(order, 3) }}

	combined := urex.CombineHandlers(a, b, c)
	if combined.HandleTicked(context.Background(), 1, time.Now()) {
		t.Fatal("HandleTicked = true, want false when any handler returns false")
	}
	if len(order) != 3 || order[0] != 1 || order[1] != 2 || order[2] != 3 {
		t.Fatalf("order = %v, want [1 2 3]", order)
	}
}

type dataRecorder struct {
	urex.NoopHandler
	fn func()
}

func (d *dataRecorder) HandleData(_ context.Context, _ urex.Conn, _ []byte) {
	d.fn()
}

type tickRecorder struct {
	urex.NoopHandler
	ret bool
	fn  func()
}

func (t *tickRecorder) HandleTicked(_ context.Context, _ int, _ time.Time) bool {
	if t.fn != nil {
		t.fn()
	}
	return t.ret
}

func TestHandlerTreeUseGuardAccumulates(t *testing.T) {
	tree := new(urex.HandlerTree)

	// Register a guard at prefix 0x00/8 that always passes.
	tree.UseGuard(0x00, 8, urex.IsAliveExpr())

	var called bool
	tree.Register(0x0042, &dataRecorder{fn: func() { called = true }})
	tree.Build()

	h, guard := tree.SearchGuarded(0x0042)
	if h == nil {
		t.Fatal("SearchGuarded returned nil handler")
	}
	// Guard should pass for a valid ConnContext.
	cc := urex.NewConnContext(1, 2)
	if !guard.Eval(cc) {
		t.Error("guard should pass for valid conn")
	}
	h.HandleData(context.Background(), 1, nil)
	if !called {
		t.Error("handler not invoked")
	}
}

func TestHandlerTreeUseGuardBlocks(t *testing.T) {
	tree := new(urex.HandlerTree)

	// Register a guard at root that always fails.
	tree.UseGuard(0, 0, expr.False[urex.ConnContext]())

	tree.Register(0x0001, &dataRecorder{fn: func() {}})
	tree.Build()

	_, guard := tree.SearchGuarded(0x0001)
	cc := urex.NewConnContext(1, 2)
	if guard.Eval(cc) {
		t.Error("ExprFalse guard should block")
	}
}

func TestHandlerTreeGuardInheritance(t *testing.T) {
	tree := new(urex.HandlerTree)

	// Root guard: alive
	tree.UseGuard(0, 0, urex.IsAliveExpr())
	// Prefix 0x00/8 guard: additional false (blocks everything)
	tree.UseGuard(0x00, 8, expr.False[urex.ConnContext]())

	tree.Register(0x0042, &dataRecorder{fn: func() {}})
	// Also register at 0x8001 which is NOT under prefix 0x00/8.
	tree.Register(0x8001, &dataRecorder{fn: func() {}})
	tree.Build()

	cc := urex.NewConnContext(1, 2)

	// 0x0042 is under 0x00/8 prefix: inherits both guards and is blocked.
	_, guard42 := tree.SearchGuarded(0x0042)
	if guard42.Eval(cc) {
		t.Error("0x0042 should be blocked by inherited ExprFalse guard")
	}

	// 0x8001 is NOT under 0x00/8: inherits only root IsAlive and passes.
	_, guard8001 := tree.SearchGuarded(0x8001)
	if !guard8001.Eval(cc) {
		t.Error("0x8001 should pass with only IsAlive guard")
	}
}

func TestHandlerTreeGuardOrder(t *testing.T) {
	const code = urex.EventCode(0x1234)
	tree := new(urex.HandlerTree)
	order := 0
	stop := 0
	guard := func(id int) urex.ConnReqExpr {
		return expr.Atom(func(urex.ConnContext) bool {
			order = order*10 + id
			return id != stop
		})
	}
	tree.UseGuard(code, 16, guard(4))
	tree.UseGuard(code, 8, guard(2))
	tree.UseGuard(code, 0, guard(1))
	tree.UseGuard(code, 8, guard(3))
	tree.Register(code, &dataRecorder{fn: func() { order = order*10 + 5 }})
	tree.Build()
	_, all := tree.SearchGuarded(code)
	m := urex.NewConnContextMap()
	d := urex.NewGuardedCodeDispatcher(tree, urex.NoopHandler{}, func([]byte) urex.EventCode { return code }, m, nil)
	h := urex.WithConnContext(m)(d)
	h.HandleAccept(t.Context(), 1, 2)

	for id, want := range []int{1234, 1, 12, 123, 1234} {
		order, stop = 0, id
		if ok := all.Eval(*m.Lookup(1)); ok != (id == 0) || order != want {
			t.Fatalf("guard %d: projection returned %t after %d", id, ok, order)
		}
		order = 0
		h.HandleData(t.Context(), 1, nil)
		if id == 0 {
			want = 12345
		}
		if order != want {
			t.Fatalf("guard %d: dispatch order %d, want %d", id, order, want)
		}
	}
}

func TestSearchGuardedReturnsTrueForNoGuard(t *testing.T) {
	tree := new(urex.HandlerTree)
	tree.Register(0x0001, &dataRecorder{fn: func() {}})
	tree.Build()

	if h, guard := tree.SearchGuarded(0x0001); h == nil || guard.IsZero() || !guard.Eval(urex.NewConnContext(1, 2)) {
		t.Fatal("unguarded match must admit the connection")
	}
	if h, guard := tree.SearchGuarded(0x0002); h != nil || !guard.IsZero() {
		t.Fatal("missing route must return no handler and no guard")
	}
}

func TestGuardedCodeDispatcherBlocksOnGuard(t *testing.T) {
	tree := new(urex.HandlerTree)
	tree.UseGuard(0, 0, expr.False[urex.ConnContext]())

	var routed bool
	tree.Register(0x01, &dataRecorder{fn: func() { routed = true }})
	tree.Build()

	m := urex.NewConnContextMap()
	// Simulate accept: insert ConnContext manually.
	mw := urex.WithConnContext(m)
	inner := urex.NoopHandler{}
	h := mw(inner)
	h.HandleAccept(context.Background(), 1, 2)

	var fallbackCalled bool
	fallback := &dataRecorder{fn: func() { fallbackCalled = true }}

	d := urex.NewGuardedCodeDispatcher(tree, fallback,
		func(data []byte) urex.EventCode {
			if len(data) > 0 {
				return urex.EventCode(data[0])
			}
			return 0
		}, m, nil)

	d.HandleData(context.Background(), 1, []byte{0x01})
	if routed {
		t.Error("handler should not be invoked when guard fails")
	}
	if fallbackCalled {
		t.Error("fallback should not be called when handler matched but guard blocked")
	}
}

func TestGuardedCodeDispatcherPassesWithoutGuard(t *testing.T) {
	tree := new(urex.HandlerTree)
	var routed bool
	tree.Register(0x01, &dataRecorder{fn: func() { routed = true }})
	tree.Build()

	m := urex.NewConnContextMap()
	mw := urex.WithConnContext(m)
	inner := urex.NoopHandler{}
	h := mw(inner)
	h.HandleAccept(context.Background(), 1, 2)

	fallback := &dataRecorder{fn: func() {}}
	d := urex.NewGuardedCodeDispatcher(tree, fallback,
		func(data []byte) urex.EventCode {
			if len(data) > 0 {
				return urex.EventCode(data[0])
			}
			return 0
		}, m, nil)

	d.HandleData(context.Background(), 1, []byte{0x01})
	if !routed {
		t.Error("handler should be invoked when no guard is set")
	}
}

func TestGuardedCodeDispatcherNoMapPassesThrough(t *testing.T) {
	tree := new(urex.HandlerTree)
	tree.UseGuard(0, 0, expr.False[urex.ConnContext]())

	var routed bool
	tree.Register(0x01, &dataRecorder{fn: func() { routed = true }})
	tree.Build()

	// NewCodeDispatcher has no ConnContextMap, so guard check is skipped.
	d := urex.NewCodeDispatcher(tree, &dataRecorder{fn: func() {}},
		func(data []byte) urex.EventCode {
			if len(data) > 0 {
				return urex.EventCode(data[0])
			}
			return 0
		})

	d.HandleData(context.Background(), 1, []byte{0x01})
	if !routed {
		t.Error("without ConnContextMap, guards should be skipped")
	}
}
