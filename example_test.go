// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"fmt"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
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

	// Queue the request once. The peer can now wait for the reply.
	request := sess.ExprSendThen([]byte("hello"), sess.ExprRecvBind(kont.ExprReturn[[]byte]))
	_, send := sess.Step(request)
	_, receive, err := sess.Advance(peer, send)
	if err != nil {
		panic(err)
	}
	reply, pending, err := sess.Advance(peer, receive)
	if err == iox.ErrWouldBlock {
		fmt.Println("waiting for echo")
		// Simulate a data callback so EchoProtocol can process the queued value.
		handler.HandleData(ctx, conn, []byte("socket input"))
		reply, _, err = sess.Advance(peer, pending)
	}
	if err != nil {
		panic(err)
	}
	fmt.Println(string(reply))
	// Output:
	// waiting for echo
	// hello
}
