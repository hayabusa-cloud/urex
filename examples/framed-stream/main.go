//go:build linux

package main

import "code.hybscloud.com/urex"

func newHandler(next urex.Handler) urex.Handler {
	return urex.Apply(
		next,
		urex.MessageBoundaryMiddleware(urex.LineBoundary()),
	)
}

func main() {
	handler := newHandler(urex.DiscardHandler{})
	_ = handler
}
