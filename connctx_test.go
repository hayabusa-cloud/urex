// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"maps"
	"testing"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/cove/expr"
	cworld "code.hybscloud.com/cove/world"
	"code.hybscloud.com/urex"
)

func TestConnContextCreation(t *testing.T) {
	before := time.Now()
	cc := urex.NewConnContext(5, 10)
	after := time.Now()

	if cc.Conn != 5 {
		t.Fatalf("Conn=%d, want 5", cc.Conn)
	}
	if cc.Listener != 10 {
		t.Fatalf("Listener=%d, want 10", cc.Listener)
	}
	if cc.AcceptedAt.Before(before) || cc.AcceptedAt.After(after) {
		t.Fatal("AcceptedAt out of range")
	}
	if cc.LastDataAt.Before(before) || cc.LastDataAt.After(after) {
		t.Fatal("LastDataAt out of range")
	}
}

func TestIsAlive(t *testing.T) {
	req := urex.IsAlive()
	cc := urex.NewConnContext(5, 10)
	if !req(cc) {
		t.Fatal("valid conn should be alive")
	}
	cc.Conn = -1
	if req(cc) {
		t.Fatal("Conn=-1 should not be alive")
	}
}

func TestIdleLessThan(t *testing.T) {
	req := urex.IdleLessThan(time.Hour)
	cc := urex.NewConnContext(5, 10)
	if !req(cc) {
		t.Fatal("just-created conn should be idle < 1h")
	}
}

func TestConnRule(t *testing.T) {
	rule := urex.RequireConn("alive", urex.IsAlive())
	_ = rule
}

func TestObserve(t *testing.T) {
	cc := urex.NewConnContext(1, 2)
	view := urex.Observe(cc, 42)
	_ = view
}

func TestRuntimeWorldPreorder(t *testing.T) {
	before := urex.RuntimeWorld{
		Step:      1,
		OpenConns: map[urex.Conn]struct{}{3: {}},
		Listeners: map[urex.Listener]struct{}{7: {}},
		Started:   true,
	}
	after := urex.RuntimeWorld{
		Step:      2,
		OpenConns: map[urex.Conn]struct{}{3: {}},
		Listeners: map[urex.Listener]struct{}{7: {}},
		Started:   true,
	}

	if !urex.RuntimeWorldExtends(before, after) {
		t.Fatal("runtime world should extend across valid runtime snapshots")
	}
	if !urex.RuntimeWorldPreorder().ReflexiveAt(before) {
		t.Fatal("runtime world preorder should be reflexive")
	}

	backward := urex.RuntimeWorld{
		Step:      0,
		OpenConns: map[urex.Conn]struct{}{3: {}},
		Listeners: map[urex.Listener]struct{}{7: {}},
		Started:   true,
	}
	if urex.RuntimeWorldExtends(before, backward) {
		t.Fatal("runtime world must not extend when Step moves backwards")
	}

	invalid := urex.RuntimeWorld{
		Step:         2,
		OpenConns:    map[urex.Conn]struct{}{3: {}},
		PendingConns: map[urex.Conn]struct{}{3: {}},
		SendConns:    map[urex.Conn]struct{}{3: {}},
		Started:      true,
	}
	if urex.RuntimeWorldValid(invalid) {
		t.Fatal("pending connection must not also have send state")
	}
}

func TestRuntimeWorldObservation(t *testing.T) {
	world := urex.RuntimeWorld{
		Step:      7,
		OpenConns: map[urex.Conn]struct{}{3: {}},
		Started:   true,
	}
	view := urex.ObserveRuntimeWorld(world, "value")
	got := view.Ask()
	if got.Step != world.Step || !maps.Equal(got.OpenConns, world.OpenConns) ||
		!got.Started || got.Stopping || got.Stopped || got.ServiceObligations != 0 || view.Extract() != "value" {
		t.Fatal("runtime world view should preserve world and value")
	}
	if got.ClosingConns != nil || got.ReadingConns != nil || got.PendingConns != nil ||
		got.PendingSubmit != nil || got.PendingRecv != nil || got.SendConns != nil ||
		got.ConnHasReadBuffer != nil || got.Listeners != nil || got.PendingAccept != nil ||
		got.Routes != nil || got.Timers != nil || got.PendingTimerReads != nil {
		t.Fatal("runtime world view populated an absent set")
	}

	indexed := urex.ObserveIndexedRuntimeWorld(world, 2, 5)
	relation := cworld.Relate(urex.RuntimeWorldPreorder(), func(v cove.View[cworld.Point[urex.RuntimeWorld], int]) bool {
		w, n, value := v.Ctx.World, v.Ctx.Index, v.Value
		_, ok := w.OpenConns[3]
		return ok && n <= 2 && value == 5
	})
	if !relation.Holds(indexed) {
		t.Fatal("indexed runtime world should satisfy relation")
	}
}

func TestConnContextFromMissing(t *testing.T) {
	ctx := context.Background()
	_, ok := urex.ConnContextFrom(ctx)
	if ok {
		t.Fatal("empty context should not contain ConnContext")
	}
}

func TestConnContextMapLookup(t *testing.T) {
	m := urex.NewConnContextMap()
	if cc := m.Lookup(1); cc != nil {
		t.Fatal("Lookup on empty map should return nil")
	}
}

func TestWithConnContextAcceptInjectsGoContext(t *testing.T) {
	m := urex.NewConnContextMap()
	mw := urex.WithConnContext(m)
	var captured context.Context
	inner := &testCaptureHandler{
		onAccept: func(ctx context.Context, conn urex.Conn, listener urex.Listener) {
			captured = ctx
		},
	}
	h := mw(inner)

	h.HandleAccept(context.Background(), 5, 10)
	if captured == nil {
		t.Fatal("HandleAccept not called")
	}
	cc, ok := urex.ConnContextFrom(captured)
	if !ok {
		t.Fatal("ConnContext not found in context after accept")
	}
	if cc.Conn != 5 {
		t.Errorf("ConnContext.Conn = %d, want 5", cc.Conn)
	}
	if cc.Listener != 10 {
		t.Errorf("ConnContext.Listener = %d, want 10", cc.Listener)
	}
}

func TestWithConnContextMapLookupAfterAccept(t *testing.T) {
	m := urex.NewConnContextMap()
	mw := urex.WithConnContext(m)
	inner := &testCaptureHandler{
		onAccept: func(ctx context.Context, conn urex.Conn, listener urex.Listener) {},
	}
	h := mw(inner)

	h.HandleAccept(context.Background(), 3, 7)
	cc := m.Lookup(3)
	if cc == nil {
		t.Fatal("map should contain ConnContext after accept")
	}
	if cc.Conn != 3 || cc.Listener != 7 {
		t.Errorf("ConnContext = {Conn:%d, Listener:%d}, want {3, 7}", cc.Conn, cc.Listener)
	}
}

func TestWithConnContextUpdatesLastDataAt(t *testing.T) {
	m := urex.NewConnContextMap()
	mw := urex.WithConnContext(m)
	inner := &testCaptureHandler{
		onAccept: func(ctx context.Context, conn urex.Conn, listener urex.Listener) {},
		onData:   func(ctx context.Context, conn urex.Conn, data []byte) {},
	}
	h := mw(inner)

	h.HandleAccept(context.Background(), 3, 7)
	before := m.Lookup(3).AcceptedAt

	time.Sleep(time.Millisecond)
	h.HandleData(context.Background(), 3, []byte("x"))

	after := m.Lookup(3).LastDataAt
	if !after.After(before) {
		t.Error("LastDataAt should be updated after data event")
	}
}

func TestWithConnContextDisconnectCleansMap(t *testing.T) {
	m := urex.NewConnContextMap()
	mw := urex.WithConnContext(m)
	inner := &testCaptureHandler{
		onAccept:     func(ctx context.Context, conn urex.Conn, listener urex.Listener) {},
		onDisconnect: func(ctx context.Context, conn urex.Conn) {},
		onData:       func(ctx context.Context, conn urex.Conn, data []byte) {},
	}
	h := mw(inner)

	h.HandleAccept(context.Background(), 1, 2)
	if m.Lookup(1) == nil {
		t.Fatal("map should have entry after accept")
	}

	h.HandleDisconnect(context.Background(), 1)
	if m.Lookup(1) != nil {
		t.Fatal("map should be empty after disconnect")
	}
}

func TestWithConnContextKeepsEntryDuringDisconnectHandler(t *testing.T) {
	m := urex.NewConnContextMap()
	mw := urex.WithConnContext(m)

	var seenDuringDisconnect bool
	inner := &testCaptureHandler{
		onAccept: func(ctx context.Context, conn urex.Conn, listener urex.Listener) {},
		onDisconnect: func(ctx context.Context, conn urex.Conn) {
			seenDuringDisconnect = m.Lookup(conn) != nil
		},
	}
	h := mw(inner)

	h.HandleAccept(context.Background(), 11, 3)
	h.HandleDisconnect(context.Background(), 11)

	if !seenDuringDisconnect {
		t.Fatal("disconnect handler should see ConnContext before cleanup")
	}
	if m.Lookup(11) != nil {
		t.Fatal("map should be empty after downstream disconnect returns")
	}
}

func TestStandaloneContextReplacement(t *testing.T) {
	m := urex.NewConnContextMap()
	app := new(urex.ServeMux)
	h := urex.WithConnContext(m)(app)
	app.OnDisconnect(func(ctx context.Context, conn urex.Conn) {
		h.HandleAccept(ctx, conn, 4)
	})
	h.HandleAccept(t.Context(), 11, 3)
	old := m.Lookup(11)
	h.HandleDisconnect(t.Context(), 11)
	if got := m.Lookup(11); got == nil || got == old || got.Listener != 4 {
		t.Fatalf("replacement after disconnect = %+v", got)
	}
}

func TestConnSuspensionViewTypeAlias(t *testing.T) {
	var sv urex.ConnSuspensionView
	if sv.Suspension != nil {
		t.Fatal("zero value should have nil suspension")
	}
}

func TestIsAliveExpr(t *testing.T) {
	cc := urex.NewConnContext(5, 10)
	req := urex.IsAliveExpr()
	if !req.Eval(cc) {
		t.Fatal("valid conn should satisfy IsAliveExpr")
	}
	cc.Conn = -1
	if req.Eval(cc) {
		t.Fatal("Conn=-1 should fail IsAliveExpr")
	}
}

func TestIdleLessThanExpr(t *testing.T) {
	cc := urex.NewConnContext(5, 10)
	req := urex.IdleLessThanExpr(time.Hour)
	if !req.Eval(cc) {
		t.Fatal("just-created conn should satisfy IdleLessThanExpr(1h)")
	}
}

func TestConnReqExprComposition(t *testing.T) {
	cc := urex.NewConnContext(5, 10)
	both := expr.All(urex.IsAliveExpr(), urex.IdleLessThanExpr(time.Hour))
	if !both.Eval(cc) {
		t.Fatal("composed expr.All should hold for valid, fresh conn")
	}
	cc.Conn = -1
	if both.Eval(cc) {
		t.Fatal("expr.All should fail when one child fails")
	}
}

func TestRequireConnExpr(t *testing.T) {
	rule := urex.RequireConnExpr("alive", urex.IsAliveExpr())
	cc := urex.NewConnContext(5, 10)
	report := cove.CheckRule(cc, rule)
	if !report.OK() {
		t.Fatal("valid conn should pass alive rule")
	}
}

func TestMissingGuardRejectedAtSetup(t *testing.T) {
	var unset urex.ConnReqExpr
	for name, setup := range map[string]func(){
		"RequireConn":           func() { urex.RequireConn("listener", nil) },
		"RequireConnExpr":       func() { urex.RequireConnExpr("listener", unset) },
		"CheckConn":             func() { urex.CheckConn(nil, 5) },
		"CheckConnExpr":         func() { urex.CheckConnExpr(unset, 5) },
		"GuardConn":             func() { urex.GuardConn(urex.ConnRule{Name: "listener"}, 5) },
		"effect":                func() { urex.WithEffGuard(nil) },
		"session":               func() { urex.WithSessionGuard(nil) },
		"session middleware":    func() { urex.WithSessionMwGuard(nil) },
		"effect expression":     func() { urex.WithEffGuardExpr(unset) },
		"session expression":    func() { urex.WithSessionGuardExpr(unset) },
		"middleware expression": func() { urex.WithSessionMwGuardExpr(unset) },
		"rule":                  func() { urex.GuardMiddleware(nil, urex.NewConnContextMap(), urex.ConnRule{}) },
		"tree":                  func() { new(urex.HandlerTree).UseGuard(0, 0, unset) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted an explicit missing guard")
				}
			}()
			setup()
		})
	}
}

func TestGuardInputs(t *testing.T) {
	m := urex.NewConnContextMap()
	check := func(cc urex.ConnContext) bool { return cc.Listener == 10 }
	rules := []urex.ConnRule{urex.RequireConn("listener", check)}
	exprs := []urex.ConnRule{urex.RequireConnExpr("listener", expr.Atom(check))}
	closure := urex.GuardMiddleware(nil, m, rules...)
	fromExpr := urex.GuardMiddleware(nil, m, exprs...)
	rules[0] = urex.RequireConn("allow", urex.IsAlive())
	exprs[0] = urex.RequireConnExpr("allow", urex.IsAliveExpr())

	verify := func(guard urex.Middleware) {
		t.Helper()
		seen := 0
		h := urex.WithConnContext(m)(guard(&testCaptureHandler{
			onData: func(context.Context, urex.Conn, []byte) { seen++ },
		}))
		ctx := t.Context()
		h.HandleAccept(ctx, 5, 9)
		h.HandleData(ctx, 5, nil)
		if seen != 0 {
			t.Fatal("replacing the input rule changed the guard")
		}
		m.Lookup(5).Listener = 10
		h.HandleData(ctx, 5, nil)
		if seen != 1 {
			t.Fatal("guard did not read the current connection context")
		}
		h.HandleDisconnect(ctx, 5)
	}
	verify(closure)
	verify(fromExpr)
}

func TestGuardMiddlewareExpressionPasses(t *testing.T) {
	m := urex.NewConnContextMap()
	rule := urex.RequireConnExpr("alive", urex.IsAliveExpr())
	mw := urex.GuardMiddleware(nil, m, rule)

	var dataSeen bool
	inner := &testCaptureHandler{
		onAccept: func(ctx context.Context, conn urex.Conn, listener urex.Listener) {},
		onData: func(ctx context.Context, conn urex.Conn, data []byte) {
			dataSeen = true
		},
	}
	// WithConnContext populates the map; chain it with our guard.
	ctxMw := urex.WithConnContext(m)
	h := ctxMw(mw(inner))

	h.HandleAccept(context.Background(), 5, 10)
	h.HandleData(context.Background(), 5, []byte("hello"))
	if !dataSeen {
		t.Fatal("data should pass through when rule holds")
	}
}

func TestGuardMiddlewarePasses(t *testing.T) {
	m := urex.NewConnContextMap()
	rule := urex.RequireConn("alive", urex.IsAlive())
	mw := urex.GuardMiddleware(nil, m, rule)

	var dataSeen bool
	inner := &testCaptureHandler{
		onData: func(ctx context.Context, conn urex.Conn, data []byte) {
			dataSeen = true
		},
	}
	h := urex.WithConnContext(m)(mw(inner))

	h.HandleAccept(context.Background(), 5, 10)
	h.HandleData(context.Background(), 5, []byte("hello"))
	if !dataSeen {
		t.Fatal("data should pass through when closure-form rule holds")
	}
}

func TestGuardMiddlewareBlocksWithoutRuntime(t *testing.T) {
	m := urex.NewConnContextMap()
	rule := urex.RequireConn("never", func(cc urex.ConnContext) bool { return false })
	mw := urex.GuardMiddleware(nil, m, rule)

	var dataSeen bool
	inner := &testCaptureHandler{
		onData: func(ctx context.Context, conn urex.Conn, data []byte) {
			dataSeen = true
		},
	}
	h := urex.WithConnContext(m)(mw(inner))

	h.HandleAccept(context.Background(), 5, 10)
	h.HandleData(context.Background(), 5, []byte("hello"))
	if dataSeen {
		t.Fatal("data should be suppressed when closure-form rule fails")
	}
}

// testCaptureHandler captures context.Context for verification.
type testCaptureHandler struct {
	urex.NoopHandler
	onAccept     func(context.Context, urex.Conn, urex.Listener)
	onData       func(context.Context, urex.Conn, []byte)
	onWritten    func(context.Context, urex.Conn, int)
	onDisconnect func(context.Context, urex.Conn)
}

func (h *testCaptureHandler) HandleAccept(ctx context.Context, conn urex.Conn, listener urex.Listener) {
	if h.onAccept != nil {
		h.onAccept(ctx, conn, listener)
	}
}

func (h *testCaptureHandler) HandleData(ctx context.Context, conn urex.Conn, data []byte) {
	if h.onData != nil {
		h.onData(ctx, conn, data)
	}
}

func (h *testCaptureHandler) HandleWritten(ctx context.Context, conn urex.Conn, n int) {
	if h.onWritten != nil {
		h.onWritten(ctx, conn, n)
	}
}

func (h *testCaptureHandler) HandleDisconnect(ctx context.Context, conn urex.Conn) {
	if h.onDisconnect != nil {
		h.onDisconnect(ctx, conn)
	}
}

func TestConnContextMapLen(t *testing.T) {
	m := urex.NewConnContextMap()
	if m.Len() != 0 {
		t.Fatalf("Len()=%d, want 0", m.Len())
	}

	ctxMw := urex.WithConnContext(m)
	h := ctxMw(urex.NoopHandler{})

	h.HandleAccept(context.Background(), 1, 10)
	if m.Len() != 1 {
		t.Fatalf("Len()=%d after 1 accept, want 1", m.Len())
	}

	h.HandleAccept(context.Background(), 2, 10)
	if m.Len() != 2 {
		t.Fatalf("Len()=%d after 2 accepts, want 2", m.Len())
	}

	h.HandleDisconnect(context.Background(), 1)
	if m.Len() != 1 {
		t.Fatalf("Len()=%d after disconnect, want 1", m.Len())
	}
}

func TestConnCountGuardExpr(t *testing.T) {
	m := urex.NewConnContextMap()
	guard := urex.ConnCountGuardExpr(m, 2)

	ctxMw := urex.WithConnContext(m)
	h := ctxMw(urex.NoopHandler{})

	cc := urex.NewConnContext(1, 10)

	// 0 conns: guard passes
	if !guard.Eval(cc) {
		t.Fatal("guard should pass with 0 conns, max 2")
	}

	h.HandleAccept(context.Background(), 1, 10)
	h.HandleAccept(context.Background(), 2, 10)
	// 2 conns: guard passes (at limit)
	if !guard.Eval(cc) {
		t.Fatal("guard should pass with 2 conns, max 2")
	}

	h.HandleAccept(context.Background(), 3, 10)
	// 3 conns: guard fails (over limit)
	if guard.Eval(cc) {
		t.Fatal("guard should fail with 3 conns, max 2")
	}

	h.HandleDisconnect(context.Background(), 3)
	// 2 conns: guard passes again
	if !guard.Eval(cc) {
		t.Fatal("guard should pass after disconnect back to 2")
	}
}

func TestAcceptFilterMiddlewarePassThrough(t *testing.T) {
	var accepted bool
	inner := &testCaptureHandler{
		onAccept: func(_ context.Context, conn urex.Conn, _ urex.Listener) {
			accepted = true
			if conn != 5 {
				t.Fatalf("conn=%d, want 5", conn)
			}
		},
	}

	mw := urex.AcceptFilterMiddleware(nil, func(conn urex.Conn, l urex.Listener) bool {
		return true
	})
	h := mw(inner)
	h.HandleAccept(context.Background(), 5, 10)
	if !accepted {
		t.Fatal("accept should pass through when filter returns true")
	}
}

func TestAcceptFilterMiddlewareBlocks(t *testing.T) {
	var accepted bool
	inner := &testCaptureHandler{
		onAccept: func(_ context.Context, _ urex.Conn, _ urex.Listener) {
			accepted = true
		},
	}

	mw := urex.AcceptFilterMiddleware(nil, func(conn urex.Conn, l urex.Listener) bool {
		return false
	})
	h := mw(inner)
	h.HandleAccept(context.Background(), 5, 10)
	if accepted {
		t.Fatal("accept should be blocked when filter returns false")
	}
}

func TestAcceptFilterMiddlewareSelectiveFilter(t *testing.T) {
	var accepts []urex.Conn
	inner := &testCaptureHandler{
		onAccept: func(_ context.Context, conn urex.Conn, _ urex.Listener) {
			accepts = append(accepts, conn)
		},
	}

	// Only allow even-numbered connections
	mw := urex.AcceptFilterMiddleware(nil, func(conn urex.Conn, l urex.Listener) bool {
		return conn%2 == 0
	})
	h := mw(inner)

	h.HandleAccept(context.Background(), 1, 10)
	h.HandleAccept(context.Background(), 2, 10)
	h.HandleAccept(context.Background(), 3, 10)
	h.HandleAccept(context.Background(), 4, 10)

	if len(accepts) != 2 {
		t.Fatalf("got %d accepts, want 2", len(accepts))
	}
	if accepts[0] != 2 || accepts[1] != 4 {
		t.Fatalf("accepted conns=%v, want [2 4]", accepts)
	}
}

func TestAcceptFilterMiddlewareForwardsNonAcceptEvents(t *testing.T) {
	var dataSeen bool
	inner := &testCaptureHandler{
		onData: func(_ context.Context, _ urex.Conn, _ []byte) {
			dataSeen = true
		},
	}

	mw := urex.AcceptFilterMiddleware(nil, func(conn urex.Conn, l urex.Listener) bool {
		return false
	})
	h := mw(inner)
	h.HandleData(context.Background(), 5, []byte("hello"))
	if !dataSeen {
		t.Fatal("data events should pass through accept filter unchanged")
	}
}

func TestPullbackConnGuard(t *testing.T) {
	type narrowCtx struct {
		alive bool
	}

	narrowGuard := expr.Atom(func(nc narrowCtx) bool {
		return nc.alive
	})

	connGuard := urex.PullbackConnGuard(narrowGuard, func(cc urex.ConnContext) narrowCtx {
		return narrowCtx{alive: cc.Conn >= 0}
	})

	// Valid connection
	cc := urex.ConnContext{Conn: 5}
	if !connGuard.Eval(cc) {
		t.Fatal("pullback guard should pass for valid conn")
	}

	// Invalid connection (negative Conn)
	cc = urex.ConnContext{Conn: -1}
	if connGuard.Eval(cc) {
		t.Fatal("pullback guard should fail for negative conn")
	}
}

func TestPullbackConnGuardComposesWithExprAll(t *testing.T) {
	type narrowCtx struct {
		listener urex.Listener
	}

	listenerGuard := expr.Atom(func(nc narrowCtx) bool {
		return nc.listener > 0
	})

	pullbackGuard := urex.PullbackConnGuard(listenerGuard, func(cc urex.ConnContext) narrowCtx {
		return narrowCtx{listener: cc.Listener}
	})

	aliveGuard := urex.IsAliveExpr()
	combined := expr.All(aliveGuard, pullbackGuard)

	// Both pass
	cc := urex.ConnContext{Conn: 5, Listener: 10}
	if !combined.Eval(cc) {
		t.Fatal("combined guard should pass")
	}

	// Conn fails
	cc = urex.ConnContext{Conn: -1, Listener: 10}
	if combined.Eval(cc) {
		t.Fatal("combined guard should fail with invalid conn")
	}

	// Listener fails
	cc = urex.ConnContext{Conn: 5, Listener: 0}
	if combined.Eval(cc) {
		t.Fatal("combined guard should fail with zero listener")
	}
}

func TestCheckedConnCheck(t *testing.T) {
	checked := urex.CheckConn(urex.IsAlive(), 5)
	cc := urex.NewConnContext(5, 10)
	if !checked.Check(cc) {
		t.Fatal("CheckedConn should pass for alive conn")
	}
	cc.Conn = -1
	if checked.Check(cc) {
		t.Fatal("CheckedConn should fail for dead conn")
	}
}

func TestCheckedConnIntoView(t *testing.T) {
	checked := urex.CheckConn(urex.IsAlive(), 7)
	cc := urex.NewConnContext(7, 10)

	v, ok := checked.IntoView(cc)
	if !ok {
		t.Fatal("IntoView should succeed for alive conn")
	}
	if v.Value != 7 {
		t.Fatalf("IntoView value=%d, want 7", v.Value)
	}

	cc.Conn = -1
	_, ok = checked.IntoView(cc)
	if ok {
		t.Fatal("IntoView should fail for dead conn")
	}
}

func TestGuardedConnCheck(t *testing.T) {
	rule := urex.RequireConn("alive", urex.IsAlive())
	guarded := urex.GuardConn(rule, 5)

	cc := urex.NewConnContext(5, 10)
	report := guarded.Check(cc)
	if !report.OK() {
		t.Fatal("GuardedConn should pass for alive conn")
	}

	cc.Conn = -1
	report = guarded.Check(cc)
	if report.OK() {
		t.Fatal("GuardedConn should fail for dead conn")
	}
}

func TestGuardedConnIntoView(t *testing.T) {
	rule := urex.RequireConn("alive", urex.IsAlive())
	guarded := urex.GuardConn(rule, 3)

	cc := urex.NewConnContext(3, 10)
	v, report := guarded.IntoView(cc)
	if !report.OK() {
		t.Fatal("IntoView should succeed for alive conn")
	}
	if v.Value != 3 {
		t.Fatalf("IntoView value=%d, want 3", v.Value)
	}

	cc.Conn = -1
	_, report = guarded.IntoView(cc)
	if report.OK() {
		t.Fatal("IntoView should fail for dead conn")
	}
}

func TestCheckedConnFromExpression(t *testing.T) {
	checked := urex.CheckConnExpr(urex.IsAliveExpr(), 5)
	cc := urex.NewConnContext(5, 10)
	if !checked.Check(cc) {
		t.Fatal("expression check should pass for alive conn")
	}
	cc.Conn = -1
	if checked.Check(cc) {
		t.Fatal("expression check should fail for dead conn")
	}
}

func TestGuardedConnFromExpression(t *testing.T) {
	rule := urex.RequireConnExpr("alive", urex.IsAliveExpr())
	guarded := urex.GuardConn(rule, 5)

	cc := urex.NewConnContext(5, 10)
	report := guarded.Check(cc)
	if !report.OK() {
		t.Fatal("expression rule should pass for alive conn")
	}

	cc.Conn = -1
	report = guarded.Check(cc)
	if report.OK() {
		t.Fatal("expression rule should fail for dead conn")
	}
}
