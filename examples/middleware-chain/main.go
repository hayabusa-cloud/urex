//go:build linux

package main

import (
	"context"

	"code.hybscloud.com/urex"
)

func main() {
	nonEmpty := urex.DataMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, []byte) {
		return func(ctx context.Context, conn urex.Conn, data []byte) {
			if len(data) == 0 {
				return
			}
			next.HandleData(ctx, conn, data)
		}
	})

	handler := urex.Chain(nonEmpty, urex.MiddlewareIdentity)(urex.DiscardHandler{})
	_ = handler
}
