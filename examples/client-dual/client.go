//go:build linux

package main

import (
	"code.hybscloud.com/kont"
	"code.hybscloud.com/urex"
)

func clientProtocol(conn urex.Conn) kont.Eff[struct{}] {
	return urex.SendThen(conn, []byte("ping"),
		urex.RecvBind(conn, nil, func([]byte) kont.Eff[struct{}] {
			return urex.PerformClose(conn)
		}),
	)
}

func main() {
	_ = serverProtocol
	_ = clientProtocol
}
