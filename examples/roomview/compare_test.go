// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package roomview

import (
	"testing"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/locus"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/interest"
	"code.hybscloud.com/urex/interest/examples/scene"
	"code.hybscloud.com/urex/lobby"
)

func TestComparePublishedViews(t *testing.T) {
	for _, mode := range []string{"staggered", "missed", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			g, a, b := claimedGame(t)
			q := lobby.Request{Sequence: 1, Op: lobby.Fill}
			g.decide(t, a, q)
			g.decide(t, b, q)
			g.sync(t)
			revision := g.world.Revision()

			const conn = urex.Conn(1)
			var requester *sess.Endpoint
			r := reader{left: cove.Permit, right: cove.Permit}
			h := urex.NewSessionHandler(nil, func(_ urex.Conn, p *sess.Endpoint, _ *urex.Runtime) kont.Eff[struct{}] {
				requester = p
				return sess.Reflect(r.server(g.seats[0], g.seats[1]))
			})
			h.HandleAccept(t.Context(), conn, 1)
			defer h.HandleStop(t.Context())
			_, ask := sess.Step(client(revision))
			_, ask, err := sess.Advance(requester, ask)
			if err != nil {
				t.Fatal(err)
			}
			wake := func(pending bool) {
				t.Helper()
				if !h.WakeSession(t.Context(), conn, requester) {
					t.Fatal("lost the pending session")
				}
				if _, live := h.ConnCtx(conn); live != pending {
					t.Fatalf("pending = %t, want %t", live, pending)
				}
			}
			wake(true) // receive the revision and start the local read
			if mode != "missed" {
				r.history = r.Step(sample(g.views[0], g.seats[0], 2))
				wake(true)
			}
			// Only A sees the new revision. B still has the requested one.
			point, _ := locus.Point(100, 100)
			if err := g.world.Update(scene.Actor{Key: 2, Shape: point, Visible: true, Data: []byte{'B'}}); err != nil {
				t.Fatal(err)
			}
			for range 256 {
				if g.views[0].Position().Revision == g.world.Revision() {
					break
				}
				if err := g.views[0].Step(); err != nil && err != iox.ErrWouldBlock {
					t.Fatal(err)
				}
			}
			newA := sample(g.views[0], g.seats[0], 2)
			oldB := sample(g.views[1], g.seats[1], 1)
			if newA.revision <= revision || newA.seesPeer || oldB.revision != revision || !oldB.seesPeer {
				t.Fatalf("expected views on opposite sides of the move, got %+v and %+v", newA, oldB)
			}
			r.left = cove.Hold
			r.history = r.Step(newA)
			if mode != "missed" {
				r.history = r.Step(oldB)
			}
			wake(true)
			if mode == "revoked" {
				r.right = cove.Reject
				wake(false)
				if _, next, err := sess.Advance(requester, ask); err != iox.ErrWouldBlock || next != ask {
					t.Fatalf("revoked comparison produced a reply: %v", err)
				}
				ask.Discard()
				return
			}
			r.left = cove.Permit
			wake(false)
			var got comparison
			for ask != nil {
				got, ask, err = sess.Advance(requester, ask)
				if err != nil {
					t.Fatal(err)
				}
			}
			want := comparison{mutual: true}
			if mode == "missed" {
				want = comparison{err: interest.ErrGap}
			}
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}
