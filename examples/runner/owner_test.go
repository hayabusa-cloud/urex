// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.
//go:build linux

package main

import (
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func testOwner(t *testing.T, n int) *owner {
	t.Helper()
	r, err := newRing()
	if err != nil {
		t.Fatal(err)
	}
	o, err := newOwner(r, n)
	if err != nil {
		r.Stop()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		o.stop()
		deadline := time.Now().Add(3 * time.Second)
		var bo iox.Backoff
		for !o.settled() && time.Now().Before(deadline) {
			progress, err := o.service()
			if err != nil {
				t.Error(err)
				return
			}
			if progress {
				bo.Reset()
			} else {
				bo.Wait()
			}
		}
		if !o.settled() {
			t.Error("native settlement timeout; custody retained")
			return
		}
		if err := o.release(); err != nil {
			t.Error(err)
			return
		}
		if err := r.Stop(); err != nil {
			t.Error(err)
		}
	})
	return o
}
func sockets(t *testing.T) [2]int32 {
	t.Helper()
	var fds [2]int32
	if e := zcall.Socketpair(zcall.AF_UNIX, zcall.SOCK_STREAM, 0, &fds); e != 0 {
		t.Fatalf("socketpair errno=%d", e)
	}
	// Register before owner cleanup, so settlement occurs before fd close.
	t.Cleanup(func() {
		for _, fd := range fds {
			zcall.Close(uintptr(fd))
		}
	})
	return fds
}
func waitResults(t *testing.T, o *owner, count int) []result {
	t.Helper()
	out := make([]result, 0, count)
	var batch [8]result
	var bo iox.Backoff
	deadline := time.Now().Add(3 * time.Second)
	for len(out) < count && time.Now().Before(deadline) {
		n, err := o.poll(batch[:])
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, batch[:n]...)
		if n > 0 {
			bo.Reset()
		} else {
			bo.Wait()
		}
	}
	if len(out) != count {
		t.Fatalf("received %d of %d replies", len(out), count)
	}
	return out
}
func TestNativeRoundTripAndCapacity(t *testing.T) {
	fds := sockets(t)
	o := testOwner(t, 2)
	input := []byte{1, 2, 3, 4}
	output := make([]byte, 4)
	if _, err := o.submit(operation{kind: 1, fd: fds[0], buffer: output}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.submit(operation{kind: 2, fd: fds[1], buffer: input}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.submit(operation{}); err != iox.ErrWouldBlock {
		t.Fatal("over-admitted native capacity", err)
	}
	for _, r := range waitResults(t, o, 2) {
		if r.value != 4 {
			t.Fatal(r)
		}
	}
	for i := range input {
		if input[i] != output[i] {
			t.Fatal("wrong bytes")
		}
	}
	for range 20 {
		if _, err := o.submit(operation{}); err != nil {
			t.Fatal(err)
		}
		waitResults(t, o, 1)
	}
}
func TestNativeTargetControlOrders(t *testing.T) {
	for _, targetFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "target_first", false: "control_first"}[targetFirst], func(t *testing.T) {
			fds := sockets(t)
			o := testOwner(t, 1)
			// Occupy every unreserved context. Cancellation must use the context
			// the owner actually held at construction, not a fresh pool borrow.
			var held []*uring.ExtSQE
			for {
				e := o.ring.ExtSQE()
				if e == nil {
					break
				}
				held = append(held, e)
			}
			defer func() {
				for _, e := range held {
					o.ring.PutExtSQE(e)
				}
			}()
			if _, err := o.submit(operation{kind: 1, fd: fds[0], buffer: make([]byte, 4)}); err != nil {
				t.Fatal(err)
			}
			o.stop()
			if err := o.cancelOne(); err != nil {
				t.Fatal(err)
			}
			var got [2]uring.ExtCQE
			n := 0
			var bo iox.Backoff
			deadline := time.Now().Add(3 * time.Second)
			for n < 2 && time.Now().Before(deadline) {
				k, err := o.ring.WaitExtended(got[n:])
				if err != nil && !iox.IsWouldBlock(err) {
					t.Fatal(err)
				}
				n += k
				if k == 0 {
					bo.Wait()
				}
			}
			if n != 2 {
				t.Fatal("missing target/control terminal evidence")
			}
			if (got[0].Ext != o.control) != targetFirst {
				got[0], got[1] = got[1], got[0]
			}
			o.observe(got[0])
			if o.settled() || !o.records[0].used || o.records[0].buffer == nil {
				t.Fatal("released after only one observation")
			}
			o.observe(got[1])
			if !o.settled() || o.records[0].buffer != nil {
				t.Fatal("joint retirement did not release borrow")
			}
		})
	}
}
func TestNativeAbandonmentKeepsCustody(t *testing.T) {
	fds := sockets(t)
	o := testOwner(t, 1)
	l := takt.NewLoop[*adapter, int32](newAdapter(o), 1, takt.WithMaxCompletions(1))
	l.SubmitExpr(kont.ExprPerform(operation{kind: 1, fd: fds[0], buffer: make([]byte, 16)}))
	if _, err := l.Poll(); err != nil {
		t.Fatal(err)
	}
	if l.Drain() != 1 || l.Pending() != 0 || o.settled() {
		t.Fatal("logical drain lost native custody")
	}
	if err := o.release(); err != iox.ErrWouldBlock {
		t.Fatal("premature release", err)
	}
}
func TestNativeConstructionRollback(t *testing.T) {
	o := testOwner(t, 1)
	var held []*uring.ExtSQE
	for {
		e := o.ring.ExtSQE()
		if e == nil {
			break
		}
		held = append(held, e)
	}
	if len(held) < 2 {
		t.Fatal("insufficient test contexts")
	}
	o.ring.PutExtSQE(held[len(held)-1])
	held = held[:len(held)-1]
	if _, err := newOwner(o.ring, 1); err != iox.ErrWouldBlock {
		t.Fatal("construction should reject without cancel reserve", err)
	}
	e := o.ring.ExtSQE()
	if e == nil {
		t.Fatal("failed construction leaked ordinary context")
	}
	o.ring.PutExtSQE(e)
	for _, e := range held {
		o.ring.PutExtSQE(e)
	}
}
func TestNativeInterpreterResult(t *testing.T) {
	o := testOwner(t, 1)
	l := takt.NewLoop[*adapter, int32](newAdapter(o), 1, takt.WithMaxCompletions(1))
	defer l.Drain()
	l.SubmitExpr(kont.ExprPerform(operation{}))
	values, err := l.Run()
	if err != nil || len(values) != 1 || values[0] != 0 {
		t.Fatalf("%v %v", values, err)
	}
}

func TestNativeFirstUseAllocations(t *testing.T) {
	var owners [5]*owner
	for i := range owners {
		owners[i] = testOwner(t, 1)
	}
	i := 0
	allocs := testing.AllocsPerRun(4, func() {
		o := owners[i]
		i++
		if _, err := o.submit(operation{}); err != nil {
			panic(err)
		}
		var out [1]result
		var bo iox.Backoff
		for {
			n, err := o.poll(out[:])
			if err != nil {
				panic(err)
			}
			if n > 0 {
				break
			}
			bo.Wait()
		}
	})
	if allocs != 0 {
		t.Fatalf("fresh native owner: %g allocations", allocs)
	}
}

// An external step driver retains accepted work inside its dispatcher until
// the corresponding reply is available. WouldBlock never repeats acceptance.
type stepDispatcher struct {
	o        *owner
	accepted bool
	token    takt.Token
	replies  [1]result
}

func (d *stepDispatcher) Dispatch(op kont.Operation) (kont.Resumed, error) {
	if !d.accepted {
		var err error
		d.token, err = d.o.submit(op.(operation))
		if err != nil {
			return nil, err
		}
		d.accepted = true
	}
	n, err := d.o.poll(d.replies[:])
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, iox.ErrWouldBlock
	}
	if d.replies[0].token != d.token {
		panic("unexpected native lineage")
	}
	d.accepted = false
	return d.replies[0].value, nil
}
func TestNativeEquivalentExecutionPaths(t *testing.T) {
	for _, mode := range []string{"direct", "step", "loop"} {
		t.Run(mode, func(t *testing.T) {
			fds := sockets(t)
			o := testOwner(t, 1)
			if _, errno := zcall.Write(uintptr(fds[1]), []byte{3}); errno != 0 {
				t.Fatal(errno)
			}
			buffer := make([]byte, 1)
			op := operation{kind: 1, fd: fds[0], buffer: buffer}
			var got int32
			switch mode {
			case "direct":
				if _, err := o.submit(op); err != nil {
					t.Fatal(err)
				}
				got = waitResults(t, o, 1)[0].value
			case "step":
				_, s := takt.Step(kont.ExprPerform(op))
				d := &stepDispatcher{o: o}
				var bo iox.Backoff
				deadline := time.Now().Add(time.Second)
				for s != nil && time.Now().Before(deadline) {
					var err error
					got, s, err = takt.Advance(d, s)
					if err == iox.ErrWouldBlock {
						bo.Wait()
					} else if err != nil {
						t.Fatal(err)
					}
				}
				if s != nil {
					s.Discard()
					t.Fatal("step stalled")
				}
			case "loop":
				l := takt.NewLoop[*adapter, int32](newAdapter(o), 1)
				defer l.Drain()
				if _, _, err := l.SubmitExpr(kont.ExprPerform(op)); err != nil {
					t.Fatal(err)
				}
				values, err := l.Run()
				if err != nil || len(values) != 1 {
					t.Fatal(values, err)
				}
				got = values[0]
			}
			if got != 1 || buffer[0] != 3 || o.next != 1 || !o.settled() {
				t.Fatal("observation/custody mismatch", got, o.next)
			}
		})
	}
}
