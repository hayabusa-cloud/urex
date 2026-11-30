//go:build linux

package main

import (
	"code.hybscloud.com/kont"
	"code.hybscloud.com/urex"
)

func serverProtocol(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
	return urex.RecvBind(conn, nil, func(req []byte) kont.Eff[struct{}] {
		reply := append([]byte("reply:"), req...)
		return urex.SendThen(conn, reply, urex.PerformClose(conn))
	})
}
