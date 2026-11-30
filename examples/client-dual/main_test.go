//go:build linux

package main

import "testing"

func TestClientDualExampleConstructsProtocols(t *testing.T) {
	main()
	_ = clientProtocol(1)
	_ = serverProtocol(1, nil)
}
