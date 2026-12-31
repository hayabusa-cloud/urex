// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/cove/expr"
	cworld "code.hybscloud.com/cove/world"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

type RuntimeTrace struct {
	Worlds []RuntimeWorld
	Labels []string
}

func (trace RuntimeTrace) Check() error {
	if len(trace.Worlds) == 0 {
		return errors.New("urex: empty runtime world trace")
	}
	for i, world := range trace.Worlds {
		if !RuntimeWorldValid(world) {
			return fmt.Errorf("urex: invalid runtime world at %d: world=%#v", i, world)
		}
	}
	invariant := cworld.Force(RuntimeWorldPreorder(), RuntimeWorldValid)
	for i := 0; i+1 < len(trace.Worlds); i++ {
		before, after := trace.Worlds[i], trace.Worlds[i+1]
		if !invariant.HoldsAcross(before, after) {
			return fmt.Errorf("urex: invalid runtime transition %q at %d: before=%#v after=%#v",
				trace.label(i), i, before, after)
		}
	}
	return nil
}

func (trace RuntimeTrace) label(i int) string {
	if i < len(trace.Labels) && trace.Labels[i] != "" {
		return trace.Labels[i]
	}
	return fmt.Sprintf("step-%d", i)
}

func checkRuntimeWorldTransition(t *testing.T, label string, before, after RuntimeWorld) {
	t.Helper()
	trace := RuntimeTrace{
		Worlds: []RuntimeWorld{before, after},
		Labels: []string{label},
	}
	if err := trace.Check(); err != nil {
		t.Fatal(err)
	}
}

func newRuntimeWorldTestRuntime(t *testing.T, handler Handler) *Runtime {
	t.Helper()
	rt, err := NewRuntime(handler, DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	t.Cleanup(rt.Stop)
	return rt
}

func TestRuntimeTraceCheck(t *testing.T) {
	trace := RuntimeTrace{
		Worlds: []RuntimeWorld{
			{Step: 1, OpenConns: map[Conn]struct{}{1: {}}, Started: true},
			{Step: 2, OpenConns: map[Conn]struct{}{1: {}}, Started: true},
			{Step: 3, Stopped: true},
		},
		Labels: []string{"Send", "Stop"},
	}
	if err := trace.Check(); err != nil {
		t.Fatalf("valid trace rejected: %v", err)
	}

	backward := RuntimeTrace{
		Worlds: []RuntimeWorld{
			{Step: 2, Started: true},
			{Step: 1, Started: true},
		},
		Labels: []string{"backward"},
	}
	err := backward.Check()
	if err == nil {
		t.Fatal("backward trace should fail")
	}
	if !strings.Contains(err.Error(), "backward") {
		t.Fatalf("trace error = %q, want label", err)
	}
}

func TestRuntimeWorldValidRejectsInvalidStateCombinations(t *testing.T) {
	const (
		conn     = Conn(6101)
		listener = Listener(6102)
		timerID  = 6103
		tok      = takt.Token(6104)
	)

	cases := []struct {
		name  string
		world RuntimeWorld
	}{
		{
			name:  "started_and_stopped",
			world: RuntimeWorld{Started: true, Stopped: true},
		},
		{
			name:  "stopped_with_open_conn",
			world: RuntimeWorld{Stopped: true, OpenConns: map[Conn]struct{}{conn: {}}},
		},
		{
			name:  "stopped_with_listener",
			world: RuntimeWorld{Stopped: true, Listeners: map[Listener]struct{}{listener: {}}},
		},
		{
			name:  "stopped_with_route",
			world: RuntimeWorld{Stopped: true, Routes: map[takt.Token]RuntimeRoute{tok: {Kind: RuntimeRouteRecv, Conn: conn}}},
		},
		{
			name:  "stopped_with_timer",
			world: RuntimeWorld{Stopped: true, Timers: map[int]struct{}{timerID: {}}},
		},
		{
			name:  "stopped_with_pending_timer",
			world: RuntimeWorld{Stopped: true, PendingTimerReads: map[int]struct{}{timerID: {}}},
		},
		{
			name: "open_and_closing",
			world: RuntimeWorld{
				OpenConns:    map[Conn]struct{}{conn: {}},
				ClosingConns: map[Conn]struct{}{conn: {}},
			},
		},
		{
			name:  "reading_without_open_or_closing",
			world: RuntimeWorld{ReadingConns: map[Conn]struct{}{conn: {}}},
		},
		{
			name: "reading_pending_conn",
			world: RuntimeWorld{
				OpenConns:    map[Conn]struct{}{conn: {}},
				ReadingConns: map[Conn]struct{}{conn: {}},
				PendingConns: map[Conn]struct{}{conn: {}},
			},
		},
		{
			name:  "pending_conn_without_open",
			world: RuntimeWorld{PendingConns: map[Conn]struct{}{conn: {}}},
		},
		{
			name: "pending_conn_while_closing",
			world: RuntimeWorld{
				OpenConns:    map[Conn]struct{}{conn: {}},
				ClosingConns: map[Conn]struct{}{conn: {}},
				PendingConns: map[Conn]struct{}{conn: {}},
			},
		},
		{
			name: "pending_submit_without_send",
			world: RuntimeWorld{
				OpenConns:     map[Conn]struct{}{conn: {}},
				PendingSubmit: map[Conn]struct{}{conn: {}},
			},
		},
		{
			name: "pending_recv_while_reading",
			world: RuntimeWorld{
				OpenConns:    map[Conn]struct{}{conn: {}},
				ReadingConns: map[Conn]struct{}{conn: {}},
				PendingRecv:  map[Conn]struct{}{conn: {}},
			},
		},
		{
			name:  "send_without_open_or_closing",
			world: RuntimeWorld{SendConns: map[Conn]struct{}{conn: {}}},
		},
		{
			name: "send_pending_conn",
			world: RuntimeWorld{
				OpenConns:    map[Conn]struct{}{conn: {}},
				PendingConns: map[Conn]struct{}{conn: {}},
				SendConns:    map[Conn]struct{}{conn: {}},
			},
		},
		{
			name:  "read_buffer_without_open",
			world: RuntimeWorld{ConnHasReadBuffer: map[Conn]struct{}{conn: {}}},
		},
		{
			name:  "pending_accept_without_listener",
			world: RuntimeWorld{PendingAccept: map[Listener]struct{}{listener: {}}},
		},
		{
			name: "pending_accept_with_existing_route",
			world: RuntimeWorld{
				Listeners:     map[Listener]struct{}{listener: {}},
				PendingAccept: map[Listener]struct{}{listener: {}},
				Routes:        map[takt.Token]RuntimeRoute{tok: {Kind: RuntimeRouteAccept, Listener: listener}},
			},
		},
		{
			name:  "pending_timer_without_timer",
			world: RuntimeWorld{PendingTimerReads: map[int]struct{}{timerID: {}}},
		},
		{
			name: "pending_timer_with_existing_route",
			world: RuntimeWorld{
				Timers:            map[int]struct{}{timerID: {}},
				PendingTimerReads: map[int]struct{}{timerID: {}},
				Routes:            map[takt.Token]RuntimeRoute{tok: {Kind: RuntimeRouteTimerRead, TimerID: timerID}},
			},
		},
		{
			name:  "recv_route_without_reading",
			world: RuntimeWorld{Routes: map[takt.Token]RuntimeRoute{tok: {Kind: RuntimeRouteRecv, Conn: conn}}},
		},
		{
			name:  "send_route_without_send",
			world: RuntimeWorld{Routes: map[takt.Token]RuntimeRoute{tok: {Kind: RuntimeRouteSend, Conn: conn}}},
		},
		{
			name:  "connect_route_without_pending",
			world: RuntimeWorld{Routes: map[takt.Token]RuntimeRoute{tok: {Kind: RuntimeRouteConnect, Conn: conn}}},
		},
		{
			name:  "timer_route_without_timer",
			world: RuntimeWorld{Routes: map[takt.Token]RuntimeRoute{tok: {Kind: RuntimeRouteTimerRead, TimerID: timerID}}},
		},
		{
			name:  "unknown_route_kind",
			world: RuntimeWorld{Routes: map[takt.Token]RuntimeRoute{tok: {}}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if RuntimeWorldValid(tc.world) {
				t.Fatal("RuntimeWorldValid accepted invalid world")
			}
		})
	}
}

func TestRuntimeWorldExtendsRejectsInvalidAndLifecycleRegression(t *testing.T) {
	validStarted := RuntimeWorld{Step: 1, Started: true}
	invalidBefore := RuntimeWorld{
		Step:      1,
		Stopped:   true,
		OpenConns: map[Conn]struct{}{1: {}},
	}
	invalidAfter := RuntimeWorld{Step: 2, Started: true, Stopped: true}
	stopped := RuntimeWorld{Step: 2, Stopped: true}
	resurrected := RuntimeWorld{Step: 3, Started: true}
	unstarted := RuntimeWorld{Step: 2}
	stillStopped := RuntimeWorld{Step: 3, Stopped: true}

	if RuntimeWorldExtends(invalidBefore, validStarted) {
		t.Fatal("RuntimeWorldExtends accepted invalid before world")
	}
	if RuntimeWorldExtends(validStarted, invalidAfter) {
		t.Fatal("RuntimeWorldExtends accepted invalid after world")
	}
	if RuntimeWorldExtends(stopped, resurrected) {
		t.Fatal("RuntimeWorldExtends accepted stopped-to-started regression")
	}
	if RuntimeWorldExtends(validStarted, unstarted) {
		t.Fatal("RuntimeWorldExtends accepted started-to-unstarted regression")
	}
	if !RuntimeWorldExtends(stopped, stillStopped) {
		t.Fatal("RuntimeWorldExtends rejected stopped-to-stopped successor")
	}
}

func TestRuntimeSnapshotRouteFallbacks(t *testing.T) {
	rt := &Runtime{timers: newTimerState()}

	timerNoEntry := rt.snapshotRoute(runtimeCompletionRoute{
		kind: runtimeRouteTimerRead,
		fd:   12345,
	})
	wantTimerNoEntry := RuntimeRoute{Kind: RuntimeRouteTimerRead}
	if timerNoEntry != wantTimerNoEntry {
		t.Fatalf("snapshotRoute(timer no entry) = %#v, want %#v", timerNoEntry, wantTimerNoEntry)
	}

	rt.timers = nil
	timerNoState := rt.snapshotRoute(runtimeCompletionRoute{
		kind: runtimeRouteTimerRead,
		fd:   12345,
	})
	if timerNoState != wantTimerNoEntry {
		t.Fatalf("snapshotRoute(timer no state) = %#v, want %#v", timerNoState, wantTimerNoEntry)
	}

	unknown := rt.snapshotRoute(runtimeCompletionRoute{kind: runtimeRouteCancel})
	if unknown != (RuntimeRoute{}) {
		t.Fatalf("snapshotRoute(cancel route) = %#v, want zero route", unknown)
	}
}

func TestRuntimeWorldLifecycleTrace(t *testing.T) {
	rt := newRuntimeWorldTestRuntime(t, NoopHandler{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	trace := RuntimeTrace{
		Worlds: []RuntimeWorld{rt.snapshotWorld()},
		Labels: []string{"Start", "Poll", "Stop"},
	}
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	trace.Worlds = append(trace.Worlds, rt.snapshotWorld())
	if err := rt.Poll(); !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("Poll: err = %v, want ErrWouldBlock", err)
	}
	trace.Worlds = append(trace.Worlds, rt.snapshotWorld())
	rt.Stop()
	trace.Worlds = append(trace.Worlds, rt.snapshotWorld())

	if err := trace.Check(); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeWorldSendAndCloseTransitions(t *testing.T) {
	rt := newRuntimeWorldTestRuntime(t, NoopHandler{})
	const conn = Conn(9001)
	rt.openConn(conn)

	beforeSend := rt.snapshotWorld()
	if err := rt.Send(conn, []byte("hello")); err != nil && !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("Send: %v", err)
	}
	afterSend := rt.snapshotWorld()
	checkRuntimeWorldTransition(t, "Send", beforeSend, afterSend)
	if _, ok := afterSend.SendConns[conn]; !ok {
		t.Fatal("send transition should expose send state")
	}

	beforeClose := afterSend
	if err := rt.Close(conn); err != nil {
		t.Fatalf("Close: %v", err)
	}
	afterClose := rt.snapshotWorld()
	checkRuntimeWorldTransition(t, "Close", beforeClose, afterClose)
	if _, ok := afterClose.OpenConns[conn]; ok {
		t.Fatal("close transition should remove conn from open set")
	}
}

func TestRuntimeWorldPendingConnectCloseTransition(t *testing.T) {
	const (
		conn       = Conn(9002)
		connectTok = takt.Token(9003)
		cancelTok  = takt.Token(9004)
	)
	rt := withTestSendStorage(&Runtime{
		handler:      NoopHandler{},
		connBufs:     map[Conn][]byte{conn: nil},
		closing:      make(map[Conn]struct{}),
		pendingConns: map[Conn]struct{}{conn: {}},
		routes: testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{
			connectTok: {kind: runtimeRouteConnect, fd: int32(conn)},
		}),
	})
	rt.cancelStarter = func(target takt.Token) (takt.Token, error) {
		if target != connectTok {
			t.Fatalf("cancel target = %d, want %d", target, connectTok)
		}
		return cancelTok, nil
	}

	before := rt.snapshotWorld()
	if err := rt.Close(conn); err != nil {
		t.Fatalf("Close: %v", err)
	}
	after := rt.snapshotWorld()
	checkRuntimeWorldTransition(t, "Close pending connect", before, after)

	if _, ok := after.PendingConns[conn]; ok {
		t.Fatal("close transition should remove pending conn")
	}
	if _, ok := after.ClosingConns[conn]; !ok {
		t.Fatal("close transition should retain closing conn")
	}
	if route, ok := after.Routes[connectTok]; !ok || route.Kind != RuntimeRouteConnect || route.Conn != conn {
		t.Fatalf("connect route = %#v, present=%v; want retained route for conn %d", route, ok, conn)
	}
}

func TestRuntimeWorldAcceptRecvConnectTransitions(t *testing.T) {
	const (
		listener    = Listener(7)
		accepted    = Conn(41)
		readConn    = Conn(42)
		pendingConn = Conn(43)
	)

	rt := withTestSendStorage(&Runtime{
		handler:      NoopHandler{},
		connBufs:     map[Conn][]byte{readConn: []byte("abc"), pendingConn: nil},
		closing:      make(map[Conn]struct{}),
		pendingConns: map[Conn]struct{}{pendingConn: {}},
		listeners:    map[Listener]struct{}{listener: {}},
		routes: testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{
			1: {kind: runtimeRouteAccept, fd: int32(listener)},
		}),
	})
	rt.sends[readConn].receiving = inputInFlight
	rt.recvStarter = func(conn Conn) error {
		rt.sends[conn].receiving = inputInFlight
		return nil
	}

	beforeAccept := rt.snapshotWorld()
	rt.onAccept(context.Background(), &uring.CQEView{Res: int32(accepted), Flags: uring.IORING_CQE_F_MORE}, int32(listener))
	afterAccept := rt.snapshotWorld()
	checkRuntimeWorldTransition(t, "onAccept", beforeAccept, afterAccept)
	if _, ok := afterAccept.OpenConns[accepted]; !ok {
		t.Fatal("accept transition should add open conn")
	}
	if _, ok := afterAccept.ReadingConns[accepted]; !ok {
		t.Fatal("accept transition should arm read observation")
	}

	beforeRecv := rt.snapshotWorld()
	rt.onRecv(context.Background(), &uring.CQEView{Res: 1}, int32(readConn))
	afterRecv := rt.snapshotWorld()
	checkRuntimeWorldTransition(t, "onRecv", beforeRecv, afterRecv)
	if _, ok := afterRecv.ReadingConns[readConn]; !ok {
		t.Fatal("positive recv transition should rearm read observation")
	}

	beforeConnect := rt.snapshotWorld()
	rt.onConnect(context.Background(), &uring.CQEView{Res: 0}, int32(pendingConn))
	afterConnect := rt.snapshotWorld()
	checkRuntimeWorldTransition(t, "onConnect", beforeConnect, afterConnect)
	if _, ok := afterConnect.PendingConns[pendingConn]; ok {
		t.Fatal("connect transition should clear pending conn")
	}
	if _, ok := afterConnect.ReadingConns[pendingConn]; !ok {
		t.Fatal("connect transition should arm read observation")
	}
}

type runtimeWorldTimerHandler struct {
	NoopHandler
	ticks int
}

func (h *runtimeWorldTimerHandler) HandleTicked(context.Context, int, time.Time) bool {
	h.ticks++
	return false
}

func TestRuntimeWorldTimerTransition(t *testing.T) {
	handler := &runtimeWorldTimerHandler{}
	timers := newTimerState()
	_, entry, err := timers.register(time.Second)
	if err != nil {
		t.Skipf("timerfd unavailable: %v", err)
	}
	t.Cleanup(timers.closeAll)

	const tok = takt.Token(77)
	rt := &Runtime{
		handler: handler,
		routes: testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{
			tok: {kind: runtimeRouteTimerRead, fd: entry.fd.Raw()},
		}),
		timers: timers,
	}

	before := rt.snapshotWorld()
	rt.handleExtCQE(context.Background(), tokenExtCQE(tok, 0, 0))
	after := rt.snapshotWorld()
	checkRuntimeWorldTransition(t, "onTimerRead", before, after)
	if handler.ticks != 1 {
		t.Fatalf("ticks = %d, want 1", handler.ticks)
	}
	if len(after.Timers) != 0 || len(after.Routes) != 0 {
		t.Fatalf("timer transition should remove timer and route: timers=%v routes=%v", after.Timers, after.Routes)
	}
}

func TestRuntimeWorldIndexedRelationWeakeningLaterAndMonotonicity(t *testing.T) {
	const conn = Conn(7101)
	world := RuntimeWorld{
		Step:      3,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}
	relation := cworld.Relate[RuntimeWorld, Conn](RuntimeWorldPreorder(), func(v cove.View[cworld.Point[RuntimeWorld], Conn]) bool {
		w, index, value := v.Ctx.World, v.Ctx.Index, v.Value
		if !RuntimeWorldValid(w) || !w.Started || w.Stopped {
			return false
		}
		_, open := w.OpenConns[value]
		return open && w.Step >= uint64(index)
	})

	view := ObserveIndexedRuntimeWorld(world, 2, conn)
	if !relation.Holds(view) {
		t.Fatal("indexed runtime-world relation should hold for an open connection")
	}
	point, ok := view.Ctx.Weaken(1)
	weakened := cove.WithContext(view, point)
	if !ok || weakened.Ctx.Index != 1 || !relation.Holds(weakened) {
		t.Fatalf("indexed runtime-world view weakening failed: index=%d ok=%v", weakened.Ctx.Index, ok)
	}
	if _, ok := view.Ctx.Weaken(3); ok {
		t.Fatal("indexed runtime-world view must not weaken to a larger index")
	}

	next := RuntimeWorld{
		Step:      4,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}
	if !relation.MonotoneAt(ObserveIndexedRuntimeWorld(world, 2, conn), next) {
		t.Fatal("runtime-world relation should be monotone across an extending world")
	}
	later := cworld.Later(relation)
	if !later.Holds(ObserveIndexedRuntimeWorld(world, 0, Conn(9999))) {
		t.Fatal("later runtime-world relation should be guarded at zero")
	}
	if !later.Holds(ObserveIndexedRuntimeWorld(world, 3, conn)) {
		t.Fatal("later runtime-world relation at n+1 should check the base relation at n")
	}

	invalid := RuntimeWorld{
		Step:      5,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
		Stopped:   true,
	}
	if relation.Holds(ObserveIndexedRuntimeWorld(invalid, 0, conn)) {
		t.Fatal("invalid runtime world must not satisfy indexed relation")
	}
}

func TestRuntimeWorldProofCreditWeakeningDoesNotAdvanceWorld(t *testing.T) {
	const (
		timerID = 7120
		tok     = takt.Token(7121)
	)
	world := RuntimeWorld{
		Step:    12,
		Routes:  map[takt.Token]RuntimeRoute{tok: {Kind: RuntimeRouteTimerRead, TimerID: timerID}},
		Timers:  map[int]struct{}{timerID: {}},
		Started: true,
	}
	relation := cworld.Relate[RuntimeWorld, takt.Token](RuntimeWorldPreorder(), func(v cove.View[cworld.Point[RuntimeWorld], takt.Token]) bool {
		w, index, token := v.Ctx.World, v.Ctx.Index, v.Value
		route, routed := w.Routes[token]
		_, timer := w.Timers[route.TimerID]
		return RuntimeWorldValid(w) && routed && timer && route.Kind == RuntimeRouteTimerRead && w.Step == 12 && index <= 3
	})

	view := ObserveIndexedRuntimeWorld(world, 3, tok)
	point, ok := view.Ctx.Weaken(1)
	weakened := cove.WithContext(view, point)
	if !ok {
		t.Fatal("indexed runtime-world view should weaken to smaller proof credit")
	}
	if weakened.Ctx.World.Step != world.Step {
		t.Fatalf("proof-credit weakening advanced runtime step: got %d want %d", weakened.Ctx.World.Step, world.Step)
	}
	if !relation.Holds(weakened) {
		t.Fatal("weakened proof credit should preserve the same observed runtime world")
	}

	progressOnly := cworld.Relate[RuntimeWorld, takt.Token](RuntimeWorldPreorder(), func(v cove.View[cworld.Point[RuntimeWorld], takt.Token]) bool {
		w, index, token := v.Ctx.World, v.Ctx.Index, v.Value
		_, routed := w.Routes[token]
		return RuntimeWorldValid(w) && routed && w.Step > 12 && index <= 1
	})
	if progressOnly.Holds(weakened) {
		t.Fatal("proof-credit weakening must not imply endpoint or runtime progress")
	}
}

func TestRuntimeWorldForcingExprMonotonicity(t *testing.T) {
	const conn = Conn(7151)
	before := RuntimeWorld{
		Step:      4,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}
	after := RuntimeWorld{
		Step:      5,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}
	req := expr.All(
		expr.Atom(func(w RuntimeWorld) bool { return RuntimeWorldValid(w) }),
		expr.Atom(func(w RuntimeWorld) bool {
			_, ok := w.OpenConns[conn]
			return ok
		}),
		expr.Atom(func(w RuntimeWorld) bool { return w.Step >= 4 }),
	)
	forcing := cworld.Force(RuntimeWorldPreorder(), req.Predicate())
	if !forcing.Holds(before) {
		t.Fatal("runtime-world forcing expression should hold at the initial world")
	}
	if !forcing.Preorder()(before, after) {
		t.Fatal("runtime-world preorder should accept the successor world")
	}
	if !forcing.MonotoneAt(before, after) {
		t.Fatal("runtime-world forcing expression should be monotone across an extending world")
	}

	stopped := RuntimeWorld{Step: 6, Stopped: true}
	if forcing.Holds(stopped) {
		t.Fatal("stopped runtime world should not satisfy an open-connection forcing expression")
	}
	invalid := RuntimeWorld{
		Step:      6,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
		Stopped:   true,
	}
	if forcing.Holds(invalid) {
		t.Fatal("invalid runtime world must not satisfy forcing expression")
	}
	if !forcing.MonotoneAt(after, before) {
		t.Fatal("non-extending runtime-world pair should satisfy monotonicity vacuously")
	}
}

func TestRuntimeWorldPreorderLawsAndClosureForcingTransition(t *testing.T) {
	const conn = Conn(7161)
	w0 := RuntimeWorld{
		Step:      1,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}
	w1 := RuntimeWorld{
		Step:         2,
		OpenConns:    map[Conn]struct{}{conn: {}},
		ReadingConns: map[Conn]struct{}{conn: {}},
		Started:      true,
	}
	w2 := RuntimeWorld{
		Step:      3,
		OpenConns: map[Conn]struct{}{conn: {}},
		SendConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}

	leq := RuntimeWorldPreorder()
	if !leq.ReflexiveAt(w0) {
		t.Fatal("valid runtime world should be reflexive under the runtime preorder")
	}
	if !leq.TransitiveAt(w0, w1, w2) {
		t.Fatal("runtime preorder should be transitive across valid extending worlds")
	}
	invalid := RuntimeWorld{
		Step:      4,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
		Stopped:   true,
	}
	if leq.ReflexiveAt(invalid) {
		t.Fatal("invalid runtime world must not be reflexive under the runtime preorder")
	}

	openConn := cworld.Force[RuntimeWorld](leq, func(w RuntimeWorld) bool {
		_, ok := w.OpenConns[conn]
		return RuntimeWorldValid(w) && ok
	})
	if !openConn.HoldsAcross(w0, w1) {
		t.Fatal("closure-form open-connection forcing should hold across an open successor")
	}

	dropped := RuntimeWorld{Step: 2, Started: true}
	if !leq(w0, dropped) {
		t.Fatal("runtime preorder should remain conservative and leave app invariants to forcing checks")
	}
	if openConn.HoldsAcross(w0, dropped) {
		t.Fatal("closure-form forcing transition must reject a successor that drops the required open connection")
	}
}

func TestRuntimeWorldRouteIndexedRelationAndForcing(t *testing.T) {
	const (
		conn = Conn(7331)
		tok  = takt.Token(7332)
	)
	before := RuntimeWorld{
		Step:         8,
		OpenConns:    map[Conn]struct{}{conn: {}},
		ReadingConns: map[Conn]struct{}{conn: {}},
		Routes: map[takt.Token]RuntimeRoute{
			tok: {Kind: RuntimeRouteRecv, Conn: conn, ReadBufferRetained: true},
		},
		Started: true,
	}
	after := RuntimeWorld{
		Step:         9,
		OpenConns:    map[Conn]struct{}{conn: {}},
		ReadingConns: map[Conn]struct{}{conn: {}},
		Routes: map[takt.Token]RuntimeRoute{
			tok: {Kind: RuntimeRouteRecv, Conn: conn, ReadBufferRetained: true},
		},
		Started: true,
	}
	routeRelation := cworld.Relate[RuntimeWorld, takt.Token](RuntimeWorldPreorder(), func(v cove.View[cworld.Point[RuntimeWorld], takt.Token]) bool {
		w, index, token := v.Ctx.World, v.Ctx.Index, v.Value
		route, ok := w.Routes[token]
		return RuntimeWorldValid(w) &&
			ok &&
			route.Kind == RuntimeRouteRecv &&
			route.Conn == conn &&
			w.Step >= uint64(index)
	})

	view := ObserveIndexedRuntimeWorld(before, 3, tok)
	if !routeRelation.Holds(view) {
		t.Fatal("indexed runtime-world route relation should hold for a live recv route")
	}
	if !routeRelation.MonotoneAt(ObserveIndexedRuntimeWorld(before, 3, tok), after) {
		t.Fatal("route relation should be monotone across a successor that preserves the route")
	}
	if !routeRelation.WeakensAt(ObserveIndexedRuntimeWorld(before, 3, tok), 1) {
		t.Fatal("route relation should weaken to a smaller step index")
	}

	routePresent := cworld.Force[RuntimeWorld](RuntimeWorldPreorder(), func(w RuntimeWorld) bool {
		route, ok := w.Routes[tok]
		return RuntimeWorldValid(w) && ok && route.Kind == RuntimeRouteRecv && route.Conn == conn
	})
	if !routePresent.HoldsAcross(before, after) {
		t.Fatal("route forcing should hold across a successor that preserves the recv route")
	}

	dropped := RuntimeWorld{
		Step:         9,
		OpenConns:    map[Conn]struct{}{conn: {}},
		ReadingConns: map[Conn]struct{}{conn: {}},
		Started:      true,
	}
	if !RuntimeWorldPreorder()(before, dropped) {
		t.Fatal("runtime preorder should remain conservative; route preservation belongs to forcing")
	}
	if routePresent.HoldsAcross(before, dropped) {
		t.Fatal("route forcing must reject a successor that drops the remembered token route")
	}

	invalid := RuntimeWorld{
		Step:      8,
		OpenConns: map[Conn]struct{}{conn: {}},
		Routes: map[takt.Token]RuntimeRoute{
			tok: {Kind: RuntimeRouteRecv, Conn: conn},
		},
		Started: true,
	}
	if RuntimeWorldValid(invalid) {
		t.Fatal("recv route without a reading connection must be invalid")
	}
	if routeRelation.Holds(ObserveIndexedRuntimeWorld(invalid, 0, tok)) {
		t.Fatal("invalid runtime world must not satisfy the route relation")
	}
}

type runtimeWorldDataHandler struct {
	NoopHandler
	conns []Conn
	data  [][]byte
}

func (h *runtimeWorldDataHandler) HandleData(_ context.Context, conn Conn, data []byte) {
	h.conns = append(h.conns, conn)
	h.data = append(h.data, append([]byte(nil), data...))
}

func TestRuntimeWorldErrMoreAcceptRouteLivenessRelation(t *testing.T) {
	const (
		listener = Listener(7401)
		connMore = Conn(7402)
		connDone = Conn(7403)
		tok      = takt.Token(7404)
	)

	rt := withTestSendStorage(&Runtime{
		handler:       NoopHandler{},
		connBufs:      make(map[Conn][]byte),
		closing:       make(map[Conn]struct{}),
		listeners:     map[Listener]struct{}{listener: {}},
		routes:        testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{tok: {kind: runtimeRouteAccept, fd: int32(listener)}}),
		ctx:           context.Background(),
		acceptStarter: func(Listener) error { return nil },
	})
	rt.recvStarter = func(conn Conn) error {
		rt.sends[conn].receiving = inputInFlight
		return nil
	}

	before := rt.snapshotWorld()
	before.Step = 1
	rt.handleExtCQE(context.Background(), tokenExtCQE(tok, int32(connMore), uring.IORING_CQE_F_MORE))
	afterMore := rt.snapshotWorld()
	afterMore.Step = 2
	checkRuntimeWorldTransition(t, "accept MORE", before, afterMore)

	liveAccept := cworld.Relate[RuntimeWorld, takt.Token](RuntimeWorldPreorder(), func(v cove.View[cworld.Point[RuntimeWorld], takt.Token]) bool {
		w, index, token := v.Ctx.World, v.Ctx.Index, v.Value
		route, routed := w.Routes[token]
		_, accepted := w.OpenConns[connMore]
		_, reading := w.ReadingConns[connMore]
		return RuntimeWorldValid(w) &&
			routed &&
			route.Kind == RuntimeRouteAccept &&
			route.Listener == listener &&
			accepted &&
			reading &&
			w.Step >= uint64(index)
	})

	view := ObserveIndexedRuntimeWorld(afterMore, 2, tok)
	if !liveAccept.Holds(view) {
		t.Fatal("accept MORE should preserve the route under the indexed runtime-world relation")
	}
	if !liveAccept.WeakensAt(ObserveIndexedRuntimeWorld(afterMore, 2, tok), 1) {
		t.Fatal("accept MORE route relation should weaken to smaller proof credit")
	}

	routePresent := cworld.Force[RuntimeWorld](RuntimeWorldPreorder(), func(w RuntimeWorld) bool {
		route, ok := w.Routes[tok]
		return RuntimeWorldValid(w) && ok && route.Kind == RuntimeRouteAccept && route.Listener == listener
	})
	if !routePresent.HoldsAcross(before, afterMore) {
		t.Fatal("accept MORE forcing should preserve the live accept route")
	}

	rt.handleExtCQE(context.Background(), tokenExtCQE(tok, int32(connDone), 0))
	afterDone := rt.snapshotWorld()
	afterDone.Step = 3
	checkRuntimeWorldTransition(t, "accept terminal", afterMore, afterDone)
	if _, ok := afterDone.Routes[tok]; ok {
		t.Fatal("terminal accept completion should remove the remembered route")
	}
	if liveAccept.Holds(ObserveIndexedRuntimeWorld(afterDone, 1, tok)) {
		t.Fatal("terminal accept completion must not satisfy the live accept route relation")
	}
	if routePresent.HoldsAcross(afterMore, afterDone) {
		t.Fatal("terminal accept transition must not satisfy route-preservation forcing")
	}
}

func TestRuntimeWorldErrMoreRecvRearmWithoutRouteOwnership(t *testing.T) {
	const (
		conn = Conn(7411)
		tok  = takt.Token(7412)
	)

	handler := &runtimeWorldDataHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		connBufs: map[Conn][]byte{conn: []byte("abc")},
		closing:  make(map[Conn]struct{}),
		routes:   testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{tok: {kind: runtimeRouteRecv, fd: int32(conn)}}),
		ctx:      context.Background(),
	})
	rt.sends[conn].receiving = inputInFlight
	rt.recvStarter = func(c Conn) error {
		rt.sends[c].receiving = inputInFlight
		return nil
	}
	rt.rememberRoute(tok, runtimeRouteRecv, int32(conn))

	before := rt.snapshotWorld()
	before.Step = 1
	rt.handleExtCQE(context.Background(), tokenExtCQE(tok, 2, uring.IORING_CQE_F_MORE))
	afterMore := rt.snapshotWorld()
	afterMore.Step = 2
	checkRuntimeWorldTransition(t, "recv MORE", before, afterMore)

	if len(handler.data) != 1 || string(handler.data[0]) != "ab" || handler.conns[0] != conn {
		t.Fatalf("HandleData = conns %v data %q, want conn %d data %q", handler.conns, handler.data, conn, "ab")
	}
	if _, ok := afterMore.Routes[tok]; ok {
		t.Fatal("recv MORE should not preserve the consumed one-shot recv route")
	}
	if _, ok := afterMore.OpenConns[conn]; !ok {
		t.Fatal("recv MORE should preserve the open connection")
	}
	if _, ok := afterMore.ReadingConns[conn]; !ok {
		t.Fatal("recv MORE should expose the rearmed read observation")
	}

	recvProgress := cworld.Relate[RuntimeWorld, Conn](RuntimeWorldPreorder(), func(v cove.View[cworld.Point[RuntimeWorld], Conn]) bool {
		w, index, value := v.Ctx.World, v.Ctx.Index, v.Value
		_, routed := w.Routes[tok]
		_, open := w.OpenConns[value]
		_, reading := w.ReadingConns[value]
		return RuntimeWorldValid(w) &&
			!routed &&
			open &&
			reading &&
			w.Step >= uint64(index)
	})
	view := ObserveIndexedRuntimeWorld(afterMore, 2, conn)
	if !recvProgress.Holds(view) {
		t.Fatal("recv MORE should satisfy the no-old-route rearm relation")
	}
	if !recvProgress.WeakensAt(ObserveIndexedRuntimeWorld(afterMore, 2, conn), 1) {
		t.Fatal("recv MORE rearm relation should weaken to smaller proof credit")
	}

	oldRoutePresent := cworld.Force[RuntimeWorld](RuntimeWorldPreorder(), func(w RuntimeWorld) bool {
		route, ok := w.Routes[tok]
		return RuntimeWorldValid(w) && ok && route.Kind == RuntimeRouteRecv && route.Conn == conn
	})
	if oldRoutePresent.HoldsAcross(before, afterMore) {
		t.Fatal("recv MORE must not satisfy old-route preservation forcing")
	}
}

func TestRuntimeWorldIndexedSuspensionResumeToCompletedRelation(t *testing.T) {
	const conn = Conn(7201)
	data := []byte("hello")
	before := RuntimeWorld{
		Step:      10,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}

	_, pending := kont.StepExpr(kont.ExprPerform(SendDataOp{Conn: conn, Data: data}))
	step := cworld.Observe(RuntimeWorldPreorder(), cworld.Point[RuntimeWorld]{World: before, Index: 1}, pending)
	if step.Point().Index != 1 || step.Completed() {
		t.Fatalf("unexpected initial indexed runtime suspension: index=%d completed=%v", step.Point().Index, step.Completed())
	}
	op, ok := step.Op().(SendDataOp)
	if !ok || op.Conn != conn || string(op.Data) != string(data) {
		t.Fatalf("unexpected suspended operation: %#v", step.Op())
	}

	after := RuntimeWorld{
		Step:      11,
		OpenConns: map[Conn]struct{}{conn: {}},
		SendConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}
	result, done := step.ResumeTo(len(data), after)
	if result != len(data) || done.Point().Index != 0 || !done.Completed() || done.Point().World.Step != after.Step {
		t.Fatalf("unexpected completed runtime suspension: result=%d index=%d world=%#v completed=%v",
			result, done.Point().Index, done.Point().World, done.Completed())
	}

	relation := cworld.Relate[RuntimeWorld, int](RuntimeWorldPreorder(), func(v cove.View[cworld.Point[RuntimeWorld], int]) bool {
		w, index, value := v.Ctx.World, v.Ctx.Index, v.Value
		_, sending := w.SendConns[conn]
		return RuntimeWorldValid(w) && index == 0 && sending && value == len(data)
	})
	if !relation.CheckCompleted(done, result) {
		t.Fatal("completed indexed runtime-world frontier should satisfy the final relation")
	}
}

func TestRuntimeWorldContIndexedSuspensionResumeToCompletedRelation(t *testing.T) {
	const conn = Conn(7211)
	data := []byte("cont")
	before := RuntimeWorld{
		Step:      20,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}

	_, pending := kont.Step(PerformSend(conn, data))
	step := cworld.Observe(RuntimeWorldPreorder(), cworld.Point[RuntimeWorld]{World: before, Index: 1}, pending)
	if step.Point().Index != 1 || step.Completed() {
		t.Fatalf("unexpected initial Cont indexed runtime suspension: index=%d completed=%v", step.Point().Index, step.Completed())
	}
	op, ok := step.Op().(SendDataOp)
	if !ok || op.Conn != conn || string(op.Data) != string(data) {
		t.Fatalf("unexpected Cont suspended operation: %#v", step.Op())
	}

	after := RuntimeWorld{
		Step:      21,
		OpenConns: map[Conn]struct{}{conn: {}},
		SendConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}
	result, done := step.ResumeTo(len(data), after)
	if result != len(data) || done.Point().Index != 0 || !done.Completed() || done.Point().World.Step != after.Step {
		t.Fatalf("unexpected completed Cont runtime suspension: result=%d index=%d world=%#v completed=%v",
			result, done.Point().Index, done.Point().World, done.Completed())
	}

	relation := cworld.Relate[RuntimeWorld, int](RuntimeWorldPreorder(), func(v cove.View[cworld.Point[RuntimeWorld], int]) bool {
		w, index, value := v.Ctx.World, v.Ctx.Index, v.Value
		_, sending := w.SendConns[conn]
		return RuntimeWorldValid(w) && index == 0 && sending && value == len(data)
	})
	if !relation.CheckCompleted(done, result) {
		t.Fatal("completed Cont indexed runtime-world frontier should satisfy the final relation")
	}
}

func TestRuntimeWorldIndexedSuspensionWeakeningPreservesResumeTo(t *testing.T) {
	const conn = Conn(7221)
	before := RuntimeWorld{
		Step:      30,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}

	_, pending := kont.StepExpr(kont.ExprPerform(SendDataOp{Conn: conn, Data: []byte("x")}))
	step := cworld.Observe(RuntimeWorldPreorder(), cworld.Point[RuntimeWorld]{World: before, Index: 3}, pending)
	weakened, ok := step.Weaken(2)
	if !ok || weakened.Point().Index != 2 {
		t.Fatalf("indexed suspension weakening failed: index=%d ok=%v", weakened.Point().Index, ok)
	}
	if _, ok := step.Weaken(4); ok {
		t.Fatal("indexed suspension must not weaken to a larger index")
	}

	after := RuntimeWorld{
		Step:      31,
		OpenConns: map[Conn]struct{}{conn: {}},
		SendConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}
	result, done := weakened.ResumeTo(1, after)
	if result != 1 || done.Point().Index != 1 || !done.Completed() {
		t.Fatalf("unexpected weakened completion: result=%d index=%d completed=%v", result, done.Point().Index, done.Completed())
	}

	relation := cworld.Relate[RuntimeWorld, int](RuntimeWorldPreorder(), func(v cove.View[cworld.Point[RuntimeWorld], int]) bool {
		w, index, value := v.Ctx.World, v.Ctx.Index, v.Value
		_, sending := w.SendConns[conn]
		return RuntimeWorldValid(w) && index == 1 && sending && value == 1
	})
	if !relation.CheckCompleted(done, result) {
		t.Fatal("weakened indexed suspension should satisfy the completed relation")
	}
}

func TestRuntimeWorldIndexedSuspensionResumeToRejectsBackwardWorld(t *testing.T) {
	const conn = Conn(7301)
	before := RuntimeWorld{
		Step:      7,
		OpenConns: map[Conn]struct{}{conn: {}},
		Started:   true,
	}
	_, pending := kont.StepExpr(kont.ExprPerform(SendDataOp{Conn: conn}))
	step := cworld.Observe(RuntimeWorldPreorder(), cworld.Point[RuntimeWorld]{World: before, Index: 1}, pending)
	expectRuntimeWorldPanic(t, func() {
		step.ResumeTo(1, RuntimeWorld{
			Step:      6,
			OpenConns: map[Conn]struct{}{conn: {}},
			Started:   true,
		})
	})
	step.Discard()
}

func expectRuntimeWorldPanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	fn()
}
