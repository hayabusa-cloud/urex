// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package scene

import (
	"math/bits"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
	"code.hybscloud.com/urex/interest"
)

func TestViewRetirement(t *testing.T) {
	w := world(t, Config{2, 3, 3, 1})
	old := attach(t, w, 1, allow)
	reach(t, old, w.Revision())
	if v, err := w.Leave(1, 1); err != nil || v != old {
		t.Fatal("first departure", err)
	}
	if err := w.Seat(1, 1, 4); err != nil {
		t.Fatal(err)
	}

	// A terminal refusal detaches the view while the seat survives.
	region, _ := locus.Circle(0, 0, 2)
	denied, err := w.Attach(1, 4, region, func(Disclosure[int]) error { return interest.ErrDenied })
	if err != nil {
		t.Fatal(err)
	}
	for range 64 {
		if err = denied.Step(); err != nil {
			break
		}
	}
	if err != interest.ErrDenied || denied.Step() != interest.ErrClosed {
		t.Fatal("refused reset", err)
	}
	live, err := w.Attach(1, 4, region, allow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Attach(1, 4, region, allow); err != interest.ErrInvalid {
		t.Fatal("duplicate at capacity", err)
	}
	if _, err := w.Attach(2, 2, region, allow); err != iox.ErrWouldBlock {
		t.Fatal("retiring slots were reused", err)
	}

	stale := *denied
	if err := denied.Close(); err != nil {
		t.Fatal(err)
	}
	other := attach(t, w, 2, allow) // Only the refused view's slot was free.
	if stale.Close() != interest.ErrClosed || denied.Close() != nil || old.Close() != nil {
		t.Fatal("late close")
	}
	reach(t, live, w.Revision())
	reach(t, other, w.Revision())
	if v, err := w.Leave(1, 4); err != nil || v != live {
		t.Fatal("lost replacement", err)
	}
	if v, err := w.Leave(2, 2); err != nil || v != other {
		t.Fatal("lost reused slot", err)
	}
}

// Issue the same three handles in every history. Return any subset, then
// try every subset again. No Step is needed to hold a slot.
func TestViewThresholds(t *testing.T) {
	const slots = 3
	for owed := range 1 << slots {
		for closed := range 1 << slots {
			for _, shutdown := range []bool{false, true} {
				testViewThreshold(t, slots, owed, closed, shutdown)
			}
		}
	}
}

func testViewThreshold(t *testing.T, slots, owed, closed int, shutdown bool) {
	t.Helper()
	w := seated(t, Config{1, slots, 1, 1}, []Actor{actor(1, 0, true, 1)})
	region, _ := locus.Circle(0, 0, 2)
	member := 0
	issue := func(want error) *View[int, int] {
		t.Helper()
		member++
		if member > 1 {
			if err := w.Seat(1, 1, member); err != nil {
				t.Fatal(err)
			}
		}
		v, err := w.Attach(1, member, region, allow)
		if err != want || (v == nil) != (want != nil) {
			t.Fatal("attach", owed, closed, member, err, want)
		}
		if got, err := w.Leave(1, member); err != nil || got != v {
			t.Fatal("departure", owed, closed, member, err)
		}
		return v
	}
	old := make([]*View[int, int], slots)
	for i := range old {
		old[i] = issue(nil)
	}
	for _, mask := range []int{^owed, closed} {
		for i, v := range old {
			if mask&(1<<i) != 0 {
				if err := v.Close(); err != nil {
					t.Fatal(owed, closed, i, err)
				}
			}
		}
	}
	n := bits.OnesCount(uint(owed &^ closed))
	if shutdown {
		var want error
		if n > 0 {
			want = iox.ErrWouldBlock
		}
		if err := w.Close(); err != want {
			t.Fatal("shutdown", owed, closed, err, want)
		}
		return
	}
	for range slots - n {
		issue(nil)
	}
	issue(iox.ErrWouldBlock)
}
