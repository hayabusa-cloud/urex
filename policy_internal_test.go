// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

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
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	policyCycle(p)
	runtime.ReadMemStats(&after)
	if after.Mallocs != before.Mallocs {
		t.Fatalf("fresh policy transition allocations: %d", after.Mallocs-before.Mallocs)
	}
	if n := testing.AllocsPerRun(1000, func() { policyCycle(p) }); n != 0 {
		t.Fatalf("reuse allocations: %g", n)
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
