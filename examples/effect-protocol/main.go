//go:build linux

package main

import (
	"code.hybscloud.com/kont"
	"code.hybscloud.com/urex"
)

func main() {
	handler := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
			return urex.SendThen(conn, data, urex.PerformClose(conn))
		})
	})
	_ = handler
}
