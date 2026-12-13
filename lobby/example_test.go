// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby_test

import (
	"fmt"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/urex/lobby"
)

// Prefer the least occupied open room. An empty slot is considered
// only when no live room can admit the player.
func ExamplePolicy() {
	quiet := lobby.Prefer(func(c lobby.Candidate) uint64 { return uint64(c.Occupied) })
	l, err := lobby.NewWithPolicy(5, []lobby.Pool{{Rooms: 3, Seats: 3}}, quiet)
	if err != nil {
		panic(err)
	}
	fill := func(slot uint32) lobby.Membership {
		s := lobby.Session{Slot: slot, Generation: 1}
		if result := l.Claim(s, lobby.Player(slot+1)); result != lobby.OK {
			panic(result)
		}
		d, _ := l.Decide(s, lobby.Request{Sequence: 1, Op: lobby.Fill})
		if d.Result != lobby.OK {
			panic(d.Result)
		}
		return d.Membership
	}

	fill(0)
	fill(1)
	third := fill(2)
	fill(3)
	l.Retire(third.Session) // Room 0 has two players, room 1 has one.

	m := fill(4)
	fmt.Println("room", m.Room.Slot, "seat", m.Seat)
	// Output: room 1 seat 1
}

type latency struct{ kont.Phantom[uint64] }

// Rank rooms using a snapshot of round-trip times supplied by the application.
func ExamplePreferOp() {
	micros := [3]uint64{40_000, 12_000, 25_000}
	near := lobby.PreferOp(latency{},
		lobby.Handle(func(v cove.View[lobby.Candidate, latency]) uint64 {
			return micros[v.Ctx.Room.Slot]
		}),
	)
	l, err := lobby.NewWithPolicy(1, []lobby.Pool{{Rooms: len(micros), Seats: 2}}, near)
	if err != nil {
		panic(err)
	}
	s := lobby.Session{Slot: 0, Generation: 1}
	if result := l.Claim(s, 7); result != lobby.OK {
		panic(result)
	}
	d, _ := l.Decide(s, lobby.Request{Sequence: 1, Op: lobby.Fill})
	fmt.Println("room", d.Membership.Room.Slot)
	// Output: room 1
}

// seated counts memberships across all rooms on one lobby owner.
type seated int

func (n seated) Observe() seated { return n }

func (n seated) Step(x lobby.Change) seated {
	if x.Before.Generation != 0 {
		n--
	}
	if x.After.Generation != 0 {
		n++
	}
	return n
}

type invited struct{ kont.Phantom[bool] }

// Once a player is seated, further admissions require an invitation.
func ExampleRequireEffects() {
	check := kont.ExprBind(kont.ExprPerform(kont.Ask[seated]{}), func(n seated) kont.Expr[bool] {
		if n == 0 {
			return kont.ExprReturn(true)
		}
		return kont.ExprPerform(invited{})
	})
	rule := lobby.RequireEffects(
		func(lobby.Candidate) kont.Expr[bool] { return check },
		lobby.History(seated(0)),
		lobby.Handle(func(v cove.View[lobby.Candidate, invited]) bool {
			return v.Ctx.Player == 9
		}),
	)
	l, err := lobby.NewWithPolicy(3, []lobby.Pool{{Rooms: 2, Seats: 2}}, rule)
	if err != nil {
		panic(err)
	}
	for slot, player := range []lobby.Player{7, 8, 9} {
		s := lobby.Session{Slot: uint32(slot), Generation: 1}
		if result := l.Claim(s, player); result != lobby.OK {
			panic(result)
		}
		d, _ := l.Decide(s, lobby.Request{Sequence: 1, Op: lobby.Fill})
		fmt.Println(player, d.Result == lobby.OK)
	}
	// Output:
	// 7 true
	// 8 false
	// 9 true
}
