// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Command session-workflow reports the first reading seen twice in a row.
package main

import (
	"context"
	"fmt"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/urex"
)

// Keep the first match even if more readings arrive before the next wake.
type readings struct {
	last    int
	seen    bool
	matched bool
}

func (r readings) Step(n int) readings {
	if r.matched {
		return r
	}
	return readings{last: n, seen: true, matched: r.seen && r.last == n}
}

func (r readings) Observe() readings { return r }

func report(history *readings) kont.Eff[struct{}] {
	read := urex.AwaitObservation(history, func(v urex.ConnView[readings]) cove.Decision {
		if v.Value.matched {
			return cove.Permit
		}
		return cove.Hold
	})
	return kont.Bind(read, func(r readings) kont.Eff[struct{}] {
		return sess.SendThen(r.last, kont.Pure(struct{}{}))
	})
}

func firstRepeat(batches ...[]int) (int, bool) {
	var history readings
	var peer *sess.Endpoint
	handler := urex.NewSessionHandler(nil, func(_ urex.Conn, p *sess.Endpoint, _ *urex.Runtime) kont.Eff[struct{}] {
		peer = p
		return report(&history)
	})
	ctx := context.Background()
	const conn urex.Conn = 1
	handler.HandleAccept(ctx, conn, 1)
	defer handler.HandleDisconnect(ctx, conn)

	_, receive := sess.Step(sess.ExprRecvBind(kont.ExprReturn[int]))
	for _, batch := range batches {
		for _, n := range batch {
			history = history.Step(n)
		}
		// A wake gives the role a turn. Only the receive confirms a reply.
		if !handler.WakeSession(ctx, conn, peer) {
			break
		}
		value, pending, err := sess.Advance(peer, receive)
		switch err {
		case nil:
			return value, true
		case iox.ErrWouldBlock:
			receive = pending
		default:
			pending.Discard()
			panic(err)
		}
	}
	receive.Discard()
	return 0, false
}

func main() {
	value, ok := firstRepeat([]int{20, 21}, []int{21, 22, 22})
	if ok {
		fmt.Println(value)
	}
}
