//go:build linux

package main

import (
	"bytes"

	"code.hybscloud.com/kont"
	"code.hybscloud.com/urex"
)

func main() {
	handler := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.EffRequestReplyProtocol(conn, bytes.ToUpper)
	})
	_ = handler
}
