// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/uring"
)

func TestPolicyDirectionsShareResidentCapacity(t *testing.T) {
	probe := func(residents int, outbound []bool) []bool {
		t.Helper()
		p, err := NewPolicy(PolicyOptions[int]{Residents: residents, Inbound: 1, Outbound: 1})
		if err != nil {
			t.Fatal(err)
		}
		var accepted []bool
		for _, direction := range outbound {
			_, err := p.admit(Admission{Outbound: direction})
			if err != nil && err != ErrWouldBlock {
				t.Fatal(err)
			}
			accepted = append(accepted, err == nil)
		}
		return accepted
	}
	for _, first := range []bool{false, true} {
		for _, second := range []bool{first, !first} {
			ds := []bool{first, second}
			few, spare := probe(1, ds), probe(2, ds)
			if !slices.Equal(few, []bool{true, false}) || !slices.Equal(spare, []bool{true, first != second}) {
				t.Fatalf("outbound %v: one resident %v, two residents %v", ds, few, spare)
			}
		}
	}
}

// Supply the earlier of two monotonic observations to the send guard. The
// subsequent submission check reads the real clock after the fixed deadline.
type policyAtSendGuard struct {
	RuntimePolicy
	sampled time.Time
}

func (p policyAtSendGuard) check(e Endpoint, at Frontier, now time.Time) error {
	if at == SendFrontier {
		now = p.sampled
	}
	return p.RuntimePolicy.check(e, at, now)
}

func TestPolicyExpiryAtRawSubmission(t *testing.T) {
	for _, phase := range []string{"first send", "connect retry"} {
		t.Run(phase, func(t *testing.T) {
			p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Outbound: 1})
			if err != nil {
				t.Fatal(err)
			}
			h := new(ServeMux)
			opts := DefaultRuntimeOptions()
			opts.Policy = p
			opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18 }}
			rt, err := NewRuntime(h, opts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := rt.Shutdown(); err != nil {
					t.Error(err)
				}
			})
			if err := rt.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			peer, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = peer.Close() })
			conn, err := rt.Connect("tcp4", peer.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			endpoint, ok := rt.Endpoint(conn)
			if !ok {
				t.Fatal("missing published endpoint")
			}
			notifications := 0
			h.OnError(func(_ context.Context, err error) {
				if err != ErrDeadline {
					t.Errorf("unexpected failure: %v", err)
					return
				}
				notifications++
				if _, live := rt.Endpoint(conn); live || p.Stats().Expired != 1 {
					t.Errorf("error handler saw live endpoint %t and %d expiries", live, p.Stats().Expired)
				}
			})
			if phase == "first send" {
				pollNativeUntil(t, rt, func() bool { _, pending := rt.pendingConns[conn]; return !pending })
			}
			due := time.Now()
			if err := p.Deadline(endpoint, due); err != nil {
				t.Fatal(err)
			}
			if phase == "first send" {
				rt.opts.Policy = policyAtSendGuard{p, due.Add(-time.Millisecond)}
				err := rt.Send(conn, []byte{'x'})
				rt.opts.Policy = p
				if err != ErrDeadline {
					t.Fatalf("Send returned %v", err)
				}
			} else {
				// Select the retry while the original connect target is pending.
				// Expiry precedes any second kernel submission.
				rt.handleConnectWouldBlock(t.Context(), conn)
			}
			if notifications != 1 || p.Stats().Expired != 1 {
				t.Fatalf("on return: notifications %d, expiries %d", notifications, p.Stats().Expired)
			}
			pollNativeUntil(t, rt, func() bool { return p.Stats().Residents == 0 })
			if notifications != 1 || p.Stats().Expired != 1 {
				t.Fatal("retirement reported the deadline again")
			}
		})
	}
}

// Internal tests distinguish descriptive transitions, heap indexing and cold
// activation from the actual Linux owner integration in policy_test.go.
func TestPolicyResidualLaws(t *testing.T) {
	states := []policyLife{policyVacant}
	seen := map[policyLife]bool{policyVacant: true}
	want := [5][5]policyLife{
		{policyReserved, policyVacant, policyVacant, policyVacant, policyVacant},
		{policyReserved, policyLive, policyStopped, policyReserved, policyReserved},
		{policyLive, policyLive, policyStopped, policyLive, policyLive},
		{policyStopped, policyStopped, policyStopped, policySettled, policyStopped},
		{policySettled, policySettled, policySettled, policySettled, policySettled},
	}
	for i := 0; i < len(states); i++ {
		s := states[i]
		for event := policyReserve; event <= policySettle+1; event++ {
			before := s
			next := s.Step(event)
			if next != want[s][event] {
				t.Fatal("lifecycle quotient changed a transition")
			}
			if s != before || s.Step(event) != next {
				t.Fatal("impure transition")
			}
			if next.live() && (!next.reserved() || next.stopped()) || next.settled() && !next.stopped() {
				t.Fatalf("invalid successor: %+v", next)
			}
			if s.stopped() && next.live() || s.settled() && !next.settled() {
				t.Fatal("terminal state revived")
			}
			if !seen[next] {
				seen[next] = true
				states = append(states, next)
			}
		}
	}
	if len(states) != 5 {
		t.Fatal("unreachable or extra lifecycle state")
	}
}

func TestPolicyRollbackAndGuardOrder(t *testing.T) {
	for _, fail := range []string{"filter", "initialize", "first", "second", "none"} {
		t.Run(fail, func(t *testing.T) {
			order := 0
			finalized := 0
			p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1,
				Filter: func(Admission) bool { return fail != "filter" },
				Initialize: func(s *int, _ Admission) error {
					*s = 9
					if fail == "initialize" {
						return ErrAdmission
					}
					return nil
				},
				Finalize: func(s *int) {
					if *s != 9 {
						t.Fatal("lost partial state")
					}
					finalized++
				},
				Rules: []PolicyRule[int]{
					{At: AdmissionFrontier, Check: func(v PolicyView[int]) bool {
						if *v.Local != 9 || order != 0 {
							t.Fatal("first guard order")
						}
						order++
						return fail != "first"
					}},
					{At: AdmissionFrontier, Check: func(v PolicyView[int]) bool {
						if order != 1 {
							t.Fatal("second guard order")
						}
						order++
						return fail != "second"
					}},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			e, err := p.admit(Admission{Conn: 4})
			if fail == "none" {
				if err != nil {
					t.Fatal(err)
				}
				p.state.stop(e)
				p.state.settle(e)
			} else if err == nil {
				t.Fatal("accepted failed transaction")
			}
			want := 1
			if fail == "filter" {
				want = 0
			}
			if finalized != want || p.Stats().Residents != 0 || p.Stats().Inbound != 0 {
				t.Fatal("unbalanced rollback")
			}
		})
	}
}

func TestPolicyTicketsAndRetirement(t *testing.T) {
	p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1,
		Reservations: 2, ControlReservations: 1,
		Budget: Resources{Bytes: 10, Requests: 2}, ControlReserve: Resources{Bytes: 2, Requests: 1}})
	if err != nil {
		t.Fatal(err)
	}
	e, err := p.admit(Admission{Conn: 7})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := p.Reserve(e, Resources{Bytes: 8, Requests: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Reserve(e, Resources{Bytes: 1}); err != ErrWouldBlock {
		t.Fatal(err)
	}
	p.state.stop(e)
	if _, ok := p.Local(e); ok {
		t.Fatal("stopped lookup remained live")
	}
	control, err := p.ReserveControl(e, Resources{Bytes: 2, Requests: 1})
	if err != nil {
		t.Fatal(err)
	}
	p.state.settle(e)
	if _, err := p.admit(Admission{Conn: 7}); err != ErrWouldBlock {
		t.Fatal("reused retained resident")
	}
	if p.Stats().Inbound != 0 || p.Stats().Residents != 1 {
		t.Fatal("logical and resident capacity collapsed")
	}
	if err := control.Return(); err != nil {
		t.Fatal(err)
	}
	if p.Stats().Residents != 1 {
		t.Fatal("ordinary claim retired early")
	}
	if err := claim.Return(); err != nil {
		t.Fatal(err)
	}
	if err := claim.Return(); err != ErrClosed {
		t.Fatal("duplicate return credited quota")
	}
	fresh, err := p.admit(Admission{Conn: 7})
	if err != nil {
		t.Fatal(err)
	}
	if fresh == e {
		t.Fatal("reused endpoint identity")
	}
	if _, ok := p.Local(e); ok {
		t.Fatal("stale endpoint looked up successor")
	}
	if err := p.Deadline(e, time.Now()); err != ErrClosed {
		t.Fatal("stale deadline reached successor")
	}
	if p.Stats().Used != (Resources{}) {
		t.Fatal("resource charges leaked")
	}
}

func TestPolicyRetirementWaitsForCallback(t *testing.T) {
	finalized := false
	p, _ := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1,
		Initialize: func(s *int, _ Admission) error { *s = 42; return nil },
		Finalize:   func(*int) { finalized = true }})
	e, _ := p.admit(Admission{})
	borrow, _ := p.Local(e)
	p.state.depth++
	p.state.stop(e)
	p.state.settle(e)
	if finalized || *borrow != 42 {
		t.Fatal("active borrow invalidated")
	}
	p.state.finish()
	if finalized {
		t.Fatal("nested finish invalidated borrow")
	}
	p.state.depth--
	p.state.finish()
	if !finalized || p.Stats().Residents != 0 {
		t.Fatal("callback return did not retire")
	}
}

func TestPolicyIndexedDeadlines(t *testing.T) {
	p, _ := NewPolicy(PolicyOptions[int]{Residents: 16, Inbound: 16})
	var endpoints [16]Endpoint
	var expected [32]time.Time
	for i := range endpoints {
		endpoints[i], _ = p.admit(Admission{Conn: Conn(i)})
	}
	base := time.Now()
	seed := uint64(7)
	for range 4000 {
		seed = seed*6364136223846793005 + 1
		i := int(seed>>32) % 32
		if seed&3 == 0 {
			expected[i] = time.Time{}
		} else {
			expected[i] = base.Add(time.Duration(seed % 10000))
		}
		p.state.arm(endpoints[i/2], i%2, expected[i])
		var earliest time.Time
		count := 0
		for _, due := range expected {
			if !due.IsZero() {
				count++
				if earliest.IsZero() || due.Before(earliest) {
					earliest = due
				}
			}
		}
		if len(p.state.heap) != count || !p.state.nextDeadline().Equal(earliest) {
			t.Fatal("heap differs from independent scan")
		}
		for index, key := range p.state.heap {
			if p.state.deadlines[key].index != index {
				t.Fatal("broken inverse index")
			}
		}
	}
	for _, e := range endpoints {
		p.state.stop(e)
		p.state.settle(e)
	}
	if len(p.state.heap) != 0 {
		t.Fatal("retirement retained deadlines")
	}
}

func TestPolicyProgressDomainsAndCounters(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		p, _ := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1, IdleTimeout: time.Second, ExplicitProgress: explicit})
		e, _ := p.admit(Admission{})
		now := time.Now()
		p.state.arm(e, 1, now.Add(-time.Second))
		p.progress(e, now)
		if p.state.expired(e, now) != explicit {
			t.Fatal("raw and explicit progress collapsed")
		}
		p.state.counts.Admitted = ^uint64(0)
		p.state.increment(&p.state.counts.Admitted)
		if !p.Stats().Overflow || p.Stats().Admitted != ^uint64(0) {
			t.Fatal("overflow lost exactness signal")
		}
	}
}

func policyCycle(p *Policy[int]) {
	e, err := p.admit(Admission{})
	if err != nil {
		panic(err)
	}
	r, err := p.Reserve(e, Resources{Bytes: 1})
	if err != nil {
		panic(err)
	}
	if err := p.Deadline(e, time.Now().Add(time.Hour)); err != nil {
		panic(err)
	}
	p.state.stop(e)
	p.state.settle(e)
	if err := r.Return(); err != nil {
		panic(err)
	}
}

func TestPolicyFreshAndReuseAllocations(t *testing.T) {
	p, err := NewPolicy(PolicyOptions[int]{Residents: 1, Inbound: 1, Reservations: 1, Budget: Resources{Bytes: 1}})
	if err != nil {
		t.Fatal(err)
	}
	cycle := func() { policyCycle(p) }
	if n := FirstUseAllocs(cycle); n != 0 {
		t.Fatalf("fresh policy transition allocations: %v", n)
	}
	if n := testing.AllocsPerRun(1000, cycle); n != 0 {
		t.Fatalf("reuse allocations: %g", n)
	}
}

func TestPolicyExpiryAtRawSendRetry(t *testing.T) {
	testPolicyExpiryAtRawRetry(t, rawSend)
}

func TestPolicyExpiryAtRawReceiveRetry(t *testing.T) {
	testPolicyExpiryAtRawRetry(t, rawRecv)
}

func testPolicyExpiryAtRawRetry(t *testing.T, dir rawDirection) {
	t.Helper()
	p, err := NewPolicy(PolicyOptions[int]{Residents: 2, Inbound: 2})
	if err != nil {
		t.Fatal(err)
	}
	h := new(runtimeSendHandler)
	rt := &Runtime{ctx: t.Context(), handler: h, opts: RuntimeOptions{Policy: p},
		connBufs: make(map[Conn][]byte), closing: make(map[Conn]struct{}),
		sendStarter: func(Conn) error { return ErrWouldBlock }}
	rt.recvStarter = rt.sendStarter
	p.state.runtime = rt
	rt.closeStarter = func(c Conn) error {
		p.state.settle(rt.sends[c].endpoint)
		delete(rt.sends, c)
		delete(rt.closing, c)
		return nil
	}
	for _, c := range []Conn{1, 2} {
		e, err := p.admit(Admission{Conn: c})
		if err != nil {
			t.Fatal(err)
		}
		rt.openConn(c)
		rt.attachEndpoint(c, e)
		if dir == rawRecv {
			rt.handleRecvArmError(rt.ctx, c, rt.startRecv(c, rt.sends[c]))
		} else if err := rt.Send(c, []byte("a")); err != ErrWouldBlock {
			t.Fatalf("Send(%d) = %v", c, err)
		}
	}
	// The head expires between the deadline sweep and submission.
	if err := p.Deadline(rt.sends[1].endpoint, time.Now()); err != nil {
		t.Fatal(err)
	}
	var posted []Conn
	rt.sendStarter = func(c Conn) error { posted = append(posted, c); return nil }
	rt.recvStarter = rt.sendStarter
	if !rt.flushPendingWork(rt.ctx) || !slices.Equal(h.errors, []error{ErrDeadline}) ||
		len(posted) != 0 || rt.pending[dir].first != 2 || p.Stats().Expired != 1 {
		t.Fatalf("expiry pass posted %v, errors %v, queue %+v", posted, h.errors, rt.pending[dir])
	}
	if !rt.flushPendingWork(rt.ctx) || !slices.Equal(posted, []Conn{2}) || rt.pending[dir].count != 0 {
		t.Fatalf("next pass posted %v, queue %+v", posted, rt.pending[dir])
	}
}

func TestPolicyExpiryBacklogAndWaitBound(t *testing.T) {
	p, _ := NewPolicy(PolicyOptions[int]{Residents: 3, Inbound: 3, MaxExpired: 1, IdleCeiling: time.Millisecond})
	rt := &Runtime{opts: RuntimeOptions{Policy: p}, handler: NoopHandler{}, ctx: context.Background(), sends: make(map[Conn]*connSendState), connBufs: make(map[Conn][]byte), closing: make(map[Conn]struct{})}
	p.state.runtime = rt
	now := time.Now()
	var es [3]Endpoint
	for i := range es {
		es[i], _ = p.admit(Admission{Conn: Conn(i + 10000)})
		rt.openConn(Conn(i + 10000))
		rt.attachEndpoint(Conn(i+10000), es[i])
		p.state.arm(es[i], 0, now.Add(-time.Second))
	}
	rt.closeStarter = func(conn Conn) error {
		e := rt.sends[conn].endpoint
		delete(rt.sends, conn)
		delete(rt.closing, conn)
		p.state.settle(e)
		return nil
	}
	if rt.idleDeadline().After(now) {
		t.Fatal("due backlog allowed parking")
	}
	if !p.state.expire(now) || p.Stats().Expired != 1 || len(p.state.heap) != 2 {
		t.Fatal("unbounded expiry service")
	}
	for _, e := range es {
		if _, ok := p.Local(e); ok && !errors.Is(p.check(e, DeliveryFrontier, now), ErrDeadline) {
			t.Fatal("expired backlog remained eligible")
		}
	}
	for range 2 {
		p.state.expire(now)
	}
	before := time.Now()
	due := rt.idleDeadline()
	if due.Before(before) || due.After(time.Now().Add(time.Millisecond)) {
		t.Fatal("idle ceiling lost")
	}
}

func TestPolicyResidentGenerationExhaustion(t *testing.T) {
	for _, capacity := range []int{0, 4} {
		p, err := NewPolicy(PolicyOptions[int]{Residents: 2, Outbound: 2, Observations: capacity})
		if err != nil {
			t.Fatal(err)
		}
		// Establish the word boundary on an otherwise unused free head.
		p.state.slots[0].generation = ^uint64(0)
		if e, err := p.admit(Admission{Outbound: true}); err != ErrWouldBlock || e != (Endpoint{}) {
			t.Fatalf("exhausted head issued %v, %v", e, err)
		}
		if s := p.Stats(); s.Rejected != 1 || s.Residents != 0 || s.Outbound != 0 || s.Admitted != 0 || s.Retired != 0 {
			t.Errorf("observation capacity %d: exhausted admission stats %+v", capacity, s)
		}
		var records [4]Observation
		n := p.DrainObservations(records[:])
		if capacity == 0 && n != 0 || capacity > 0 && (n != 1 ||
			records[0] != (Observation{Kind: RejectedObservation, Slot: -1, Count: 1})) {
			t.Errorf("observation capacity %d: exhausted admission events %+v", capacity, records[:n])
		}
		for gen := uint64(1); gen <= 2; gen++ {
			e, err := p.admit(Admission{Outbound: true})
			if err != nil || e.slot != 1 || e.generation != gen {
				t.Fatalf("following head: %+v, %v", e, err)
			}
			p.state.stop(e)
			p.state.settle(e)
		}
		if p.state.free != 1 || p.state.slots[1].next != -1 {
			t.Fatal("exhausted resident reentered the free list")
		}
	}
}
