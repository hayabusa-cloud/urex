// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobbytcp

import (
	"strconv"
	"testing"

	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/examples/match"
	"code.hybscloud.com/urex/lobby"
	"code.hybscloud.com/urex/lobby/bridge"
)

func TestReturnPath(t *testing.T) {
	const slots = 3
	l, err := lobby.New(2*slots, []lobby.Pool{{Rooms: 1, Seats: 1}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := bridge.New(l, 2, slots, 1)
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(owner.Origin(1), Access{Permit: func(lobby.Player, lobby.Session) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	var live [slots]binding
	var sent lobby.Session
	h.send = func(c urex.Conn, frame []byte) error {
		d, ok := match.ReadReply(frame[1:])
		if !ok || d.Result != lobby.OK || h.lookup(d.Session) != h.connection(c) {
			t.Fatal("misdirected reply", c, d)
		}
		sent = d.Session
		return nil
	}
	if len(h.slots) != slots || h.lookup(lobby.Session{}) != nil {
		t.Fatal("empty table")
	}
	// A single exchange can establish all three grants. Rotate descriptors
	// independently of slots, including descriptor zero.
	for round := range slots {
		for i, old := range live {
			c := urex.Conn((i + round) % slots)
			b := bindPlayer(t, h, owner, c, lobby.Player(i+1))
			foreign := b.session
			foreign.Slot -= slots
			if sent != b.session || b.session.Slot != uint32(slots+i) ||
				h.lookup(foreign) != nil || h.lookup(old.session) != nil {
				t.Fatal("wrong origin or generation", b, old)
			}
			live[i] = b
		}
		for _, b := range live {
			if !h.current(b) {
				t.Fatal("lost binding", b)
			}
			request(h, b, lobby.Request{Op: lobby.Status, Sequence: 1}, round%2 != 0)
			if !owner.Step(nil) || !h.advance() || sent != b.session || h.connection(b.conn).sent != 1 {
				t.Fatal("wrong status delivery", b)
			}
			h.FinalizeConn(b.conn)
			if h.lookup(b.session) != nil || h.connection(b.conn) != nil || !owner.Step(nil) || !h.advance() {
				t.Fatal("incomplete retirement", b)
			}
		}
		if !h.origin.Settled() {
			t.Fatal("outstanding work")
		}
	}
}

func TestRefusedReturnPath(t *testing.T) {
	h, owner := lobbyFixture(t, 2, 1)
	a := bindPlayer(t, h, owner, 1, 7)
	dup, err := h.origin.Claim(a.player)
	if err != nil {
		t.Fatal(err)
	}
	h.bind(0, dup, a.player)
	// Refusal closes the duplicate during the offer. No retirement
	// acknowledgment will arrive to clear its record.
	if !owner.Step(nil) || !h.advance() || owner.Step(nil) || h.origin.Pending() ||
		h.lookup(dup) != nil || h.connection(0) != nil || !h.current(a) {
		t.Fatal("incorrect duplicate retirement")
	}
	b := bindPlayer(t, h, owner, 0, 8)
	if b.session.Slot != dup.Slot || b.session.Generation <= dup.Generation ||
		h.lookup(dup) != nil || !h.current(a) {
		t.Fatal("reused refused binding", b, dup)
	}
	for _, c := range []urex.Conn{a.conn, b.conn} {
		h.FinalizeConn(c)
		if !owner.Step(nil) || !h.advance() {
			t.Fatal("missing retirement", c)
		}
	}
	if !h.origin.Settled() {
		t.Fatal("outstanding grants")
	}
}

// Both lookups return a pointer to the same prepared delivery or nil.
func BenchmarkReturnPath(b *testing.B) {
	for _, n := range []int{1, 4097} {
		h := handler{slots: make([]delivery, n)}
		index := make(map[lobby.Session]*delivery, n)
		keys := make([]lobby.Session, n)
		for i := range keys {
			s := lobby.Session{Slot: uint32(n + i), Generation: 2}
			p := &h.slots[i]
			p.session = s
			index[s], keys[i] = p, s
		}
		for _, result := range []string{"live", "stale"} {
			live := result == "live"
			if !live {
				for i := range keys {
					keys[i].Generation--
				}
			}
			for _, s := range keys {
				if h.lookup(s) != index[s] {
					b.Fatal("lookup mismatch", s)
				}
			}
			name := strconv.Itoa(n) + "/" + result + "/"
			b.Run(name+"slot", func(b *testing.B) {
				b.ReportAllocs()
				i := 0
				for b.Loop() {
					if (h.lookup(keys[i]) != nil) != live {
						b.Fatal("wrong slot result")
					}
					if i++; i == n {
						i = 0
					}
				}
			})
			b.Run(name+"map", func(b *testing.B) {
				b.ReportAllocs()
				i := 0
				for b.Loop() {
					if (index[keys[i]] != nil) != live {
						b.Fatal("wrong map result")
					}
					if i++; i == n {
						i = 0
					}
				}
			})
		}
	}
}
