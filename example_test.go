// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"fmt"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/tempo"
	"code.hybscloud.com/urex"
)

// Drive one connection by hand. The application keeps the peer while
// the handler runs EchoProtocol on the other endpoint.
func ExampleSessionHandler() {
	var peer *sess.Endpoint
	handler := urex.NewSessionHandler(nil, func(_ urex.Conn, p *sess.Endpoint, _ *urex.Runtime) kont.Eff[struct{}] {
		peer = p
		return urex.EchoProtocol()
	})
	ctx := context.Background()
	const conn urex.Conn = 42
	handler.HandleAccept(ctx, conn, 1)
	defer handler.HandleDisconnect(ctx, conn)

	// Queue the request once. Only the receive may need a retry.
	request := sess.ExprSendThen([]byte("hello"), sess.ExprRecvBind(kont.ExprReturn[[]byte]))
	_, send := sess.Step(request)
	_, pending, err := sess.Advance(peer, send)
	if err != nil {
		pending.Discard()
		panic(err)
	}
	reply, pending, err := sess.Advance(peer, pending)
	if iox.IsWouldBlock(err) {
		fmt.Println("waiting for echo")
		// Let EchoProtocol process the queued value between socket events.
		if !handler.WakeSession(ctx, conn, peer) {
			pending.Discard()
			return
		}
		reply, pending, err = sess.Advance(peer, pending)
	}
	if err != nil {
		pending.Discard()
		panic(err)
	}
	fmt.Println(string(reply))
	// Output:
	// waiting for echo
	// hello
}

type balance int

func (b balance) Step(delta int) balance { return b + balance(delta) }
func (b balance) Observe() int           { return int(b) }

type purchases int

func (n purchases) Step(delta int) purchases {
	if delta < 0 {
		return n + 1
	}
	return n
}

func (n purchases) Observe() int { return int(n) }

// Spend two credits when available. Both observations include the proposed
// purchase. Only an approved purchase enters either history.
func ExampleAwaitTransition() {
	account := tempo.Both(balance(1), purchases(0))
	var peer *sess.Endpoint
	h := urex.NewSessionHandler(nil, func(_ urex.Conn, p *sess.Endpoint, _ *urex.Runtime) kont.Eff[struct{}] {
		peer = p
		spend := urex.AwaitTransition(&account, -2, func(v urex.ConnView[tempo.Pair[int, int]]) cove.Decision {
			if v.Value.Left < 0 {
				return cove.Hold
			}
			return cove.Permit
		})
		return kont.Bind(spend, func(result tempo.Pair[int, int]) kont.Eff[struct{}] {
			return sess.SendThen(result.Right, sess.CloseDone(struct{}{}))
		})
	})
	ctx := context.Background()
	h.HandleAccept(ctx, 1, 1)
	defer h.HandleDisconnect(ctx, 1)
	fmt.Println("pending", account.Observe())
	account = account.Step(4)
	h.WakeSession(ctx, 1, peer)
	fmt.Println("settled", account.Observe())
	_, receive := sess.Step(sess.ExprRecvBind(kont.ExprReturn[int]))
	n, pending, err := sess.Advance(peer, receive)
	if err != nil {
		pending.Discard()
		panic(err)
	}
	fmt.Println("purchase", n)
	// Output:
	// pending {1 0}
	// settled {3 1}
	// purchase 1
}
