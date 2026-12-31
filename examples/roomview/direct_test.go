// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package roomview

import (
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/locus"
	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/examples/scene"
	"code.hybscloud.com/urex/lobby"
)

// One pending intent per player. A blocked watch never occupies a reply slot.
type game struct {
	rooms   *lobby.Lobby
	world   *scene.World[lobby.Room, lobby.Membership]
	seats   [2]lobby.Membership
	views   [2]*view
	closing [2]*view
	region  locus.Shape
}

func newGame(t testing.TB) *game {
	t.Helper()
	point, _ := locus.Point(0, 0)
	w, err := scene.New[lobby.Room, lobby.Membership](scene.Config{History: 3, Views: 2, Watches: 2, Payload: 1}, []scene.Actor{
		{Key: 1, Shape: point, Visible: true, Data: []byte{'A'}},
		{Key: 2, Shape: point, Visible: true, Data: []byte{'B'}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rooms, err := lobby.New(2, []lobby.Pool{{Rooms: 1, Seats: 2}}, func(p lobby.Player, _ lobby.Room, _ bool) bool { return w.CanSeat(uint64(p)) })
	if err != nil {
		t.Fatal(err)
	}
	region, _ := locus.Circle(0, 0, 10)
	return &game{rooms: rooms, world: w, region: region}
}

func (g *game) change(x lobby.Change) {
	if x == (lobby.Change{}) {
		return
	}
	key := uint64(x.Player)
	i := key - 1
	if x.Before.Generation != 0 {
		old, err := g.world.Leave(key, x.Before)
		if err != nil {
			panic(err)
		}
		if old != nil {
			g.closing[i] = old
		}
		g.views[i] = nil
	} else if err := g.world.Seat(key, x.After.Room, x.After); err != nil {
		panic(err)
	}
	g.seats[i] = x.After
}

func (g *game) step() bool {
	ready := true
	for i, m := range g.seats {
		if old := g.closing[i]; old != nil {
			if err := old.Close(); err == iox.ErrWouldBlock {
				ready = false
				continue
			} else if err != nil {
				panic(err)
			}
			g.closing[i] = nil
		}
		if m.Generation == 0 {
			continue
		}
		v := g.views[i]
		if v == nil {
			var err error
			v, err = g.world.Attach(uint64(i+1), m, g.region, func(scene.Disclosure[lobby.Membership]) error { return nil })
			if err == iox.ErrWouldBlock {
				ready = false
				continue
			}
			if err != nil {
				panic(err)
			}
			g.views[i] = v
		}
		if v.Position().Revision != g.world.Revision() {
			ready = false
			if err := v.Step(); err != nil && err != iox.ErrWouldBlock {
				panic(err)
			}
		}
	}
	return ready
}

func (g *game) sync(t testing.TB) {
	for range 256 {
		if g.step() {
			return
		}
	}
	t.Helper()
	t.Fatal("views did not converge")
}

// Compare published values across executions at a common world revision.
// Observation numbers and reset generations belong to one view. In this
// fixture the only payloads are 'A' and 'B', so zero denotes absence.
type publication struct {
	revision uint64
	seats    [2]lobby.Membership
	values   [2][2]byte
}

func (g *game) check(t testing.TB) publication {
	t.Helper()
	g.sync(t)
	return g.published(t)
}

// Inspect exactly the sampled checkpoint without driving another step.
func (g *game) published(t testing.TB) publication {
	out := publication{revision: g.world.Revision(), seats: g.seats}
	for i, v := range g.views {
		if g.closing[i] != nil {
			t.Fatal("view still closing", i)
		}
		if (v == nil) != (g.seats[i].Generation == 0) {
			t.Fatal("view disagrees with seat", i, g.seats[i])
		}
		if v == nil {
			continue
		}
		if v.Position().Revision != out.revision {
			t.Fatal("wrong revision", i, v.Position(), out.revision)
		}
		for j, m := range g.seats {
			obs, data, found := v.Lookup(uint64(j + 1))
			if found != (m.Generation != 0 && m.Room == g.seats[i].Room) {
				t.Fatal("visibility", i, j, found)
			}
			if found {
				if obs == 0 || len(data) != 1 || data[0] != byte('A'+j) {
					t.Fatal("observation", i, j, obs, data)
				}
				out.values[i][j] = data[0]
			}
		}
	}
	return out
}

func claimedGame(t testing.TB) (*game, lobby.Session, lobby.Session) {
	t.Helper()
	g := newGame(t)
	a, b := lobby.Session{Generation: 1}, lobby.Session{Slot: 1, Generation: 1}
	if g.rooms.Claim(a, 1) != lobby.OK || g.rooms.Claim(b, 2) != lobby.OK {
		t.Fatal("claim")
	}
	t.Cleanup(func() {
		g.change(g.rooms.Retire(a))
		g.change(g.rooms.Retire(b))
		g.check(t)
		if err := g.world.Close(); err != nil || !g.world.Settled() {
			t.Fatal(err)
		}
	})
	return g, a, b
}

func (g *game) decide(t *testing.T, s lobby.Session, r lobby.Request) lobby.Decision {
	t.Helper()
	d, x := g.rooms.Decide(s, r)
	if d.Result != lobby.OK {
		t.Fatal(d)
	}
	g.change(x)
	return d
}

func TestStationaryPlayers(t *testing.T) {
	g, a, b := claimedGame(t)
	q := lobby.Request{Sequence: 1, Op: lobby.Fill}
	play := func(s lobby.Session, r lobby.Request) lobby.Decision {
		d := g.decide(t, s, r)
		g.check(t)
		return d
	}
	first := play(a, q)
	v := g.views[0]
	rev := v.Position()
	if again := play(a, q); again != first || g.views[0] != v || v.Position() != rev {
		t.Fatal("replay restarted projection")
	}
	second := play(b, q)
	waiting := capture{seat: second.Membership, revision: g.world.Revision()}
	before, _, _ := v.Lookup(2)
	old := g.views[1]
	play(b, lobby.Request{Op: lobby.Leave, Sequence: 2, Seat: second.Membership})
	if old.Step() != interest.ErrClosed {
		t.Fatal("old view still valid")
	}
	q.Sequence = 3
	play(b, q)
	if after, _, _ := v.Lookup(2); after == before || g.views[1] == old {
		t.Fatal("reused observation")
	}
	if waiting.Step(sample(g.views[1], g.seats[1], 1)) != waiting {
		t.Fatal("new seat answered a query for the old one")
	}
}

func TestRetainedReplayWindow(t *testing.T) {
	g, a, b := claimedGame(t)
	join := lobby.Request{Op: lobby.Fill, Sequence: 1}
	g.decide(t, a, join)
	g.check(t)
	v := g.views[0]

	// Stop at each change of position. Checking only the final roster would
	// miss a retired membership exposed for one intermediate checkpoint.
	next := func(want interest.Position, hasB bool) uint64 {
		t.Helper()
		before := v.Position()
		for range 64 {
			if err := v.Step(); err != nil && err != iox.ErrWouldBlock {
				t.Fatal(err)
			}
			if v.Position() == before {
				continue
			}
			obs, data, found := v.Lookup(2)
			if v.Position() != want || found != hasB || found && (obs == 0 || len(data) != 1 || data[0] != 'B') {
				t.Fatal("from", before, "got", v.Position(), obs, data, found, "want", want, hasB)
			}
			return obs
		}
		t.Fatal("no transition", before, want)
		return 0
	}

	// Both revisions fit. Replaying the first would introduce a retired seat.
	pos := v.Position()
	transient := g.decide(t, b, join).Membership
	g.decide(t, b, lobby.Request{Op: lobby.Leave, Sequence: 2, Seat: transient})
	next(interest.Position{Generation: pos.Generation + 1}, false)
	next(interest.Position{Generation: pos.Generation + 1, Revision: pos.Revision + 2}, false)

	// Same lag, but A has already seen B. The first step removes that seat.
	join.Sequence = 3
	old := g.decide(t, b, join).Membership
	g.check(t)
	pos = v.Position()
	previous, _, _ := v.Lookup(2)
	g.decide(t, b, lobby.Request{Op: lobby.Leave, Sequence: 4, Seat: old})
	join.Sequence = 5
	current := g.decide(t, b, join).Membership
	pos.Revision++
	next(pos, false)
	pos.Revision++
	if obs := next(pos, true); current == old || obs == previous {
		t.Fatal("reused membership or observation", old, current, previous, obs)
	}
	g.check(t)
}

func TestDeparturePermissionAfterRejoin(t *testing.T) {
	g, a, b := claimedGame(t)
	join := lobby.Request{Sequence: 1, Op: lobby.Fill}
	observer := g.decide(t, a, join).Membership
	old := g.decide(t, b, join).Membership
	type disclosure = scene.Disclosure[lobby.Membership]
	var removal, reset disclosure
	attempts, resets := 0, 0
	permit := func(d disclosure) error {
		switch d.Kind {
		case interest.Leave:
			removal = d
			attempts++
			if attempts == 1 {
				return iox.ErrWouldBlock
			}
			if d.Member == old {
				return interest.ErrDenied
			}
		case interest.Reset:
			reset = d
			resets++
		}
		return nil
	}
	v, err := g.world.Attach(1, observer, g.region, permit)
	if err != nil {
		t.Fatal(err)
	}
	g.views[0] = v
	g.check(t)
	pos := v.Position()
	obs, _, ok := v.Lookup(2)
	g.decide(t, b, lobby.Request{Op: lobby.Leave, Sequence: 2, Seat: old})
	want := disclosure{Observer: observer, Kind: interest.Leave, Key: 2, Member: old, Version: 1, Observation: obs,
		Position: interest.Position{Generation: pos.Generation, Revision: g.world.Revision()}}
	for range 64 {
		g.step()
		if attempts != 0 {
			break
		}
	}
	if !ok || obs == 0 || attempts != 1 || removal != want || v.Position() != pos {
		t.Fatal(attempts, removal, want, v.Position())
	}

	// B has a new seat before A retries. Only the old removal is denied.
	join.Sequence = 3
	next := g.decide(t, b, join).Membership
	g.check(t)
	if next == old || attempts != 2 || removal != want {
		t.Fatal(old, next, attempts, removal, want)
	}
	fresh := interest.Position{Generation: pos.Generation + 1}
	anonymous := disclosure{Observer: observer, Kind: interest.Reset, Position: fresh}
	if resets != 1 || reset != anonymous || v.Position().Generation != fresh.Generation {
		t.Fatal(resets, reset, v.Position())
	}
}
