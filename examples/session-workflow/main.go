//go:build linux

package main

import (
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/urex"
)

func main() {
	handler := urex.NewSessionHandler(nil, func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.EchoProtocol()
	})
	_ = handler
}
