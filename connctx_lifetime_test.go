// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"testing"

	"code.hybscloud.com/urex"
)

func TestConnContextRetiresWithoutNotifications(t *testing.T) {
	for _, mode := range []string{"close", "peer-eof", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			contexts := urex.NewConnContextMap()
			var conn urex.Conn
			var borrowed *urex.ConnContext
			accepted, notifications := false, 0
			app := new(urex.ServeMux)
			app.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) {
				conn, accepted = c, true
				borrowed = contexts.Lookup(c)
			})
			app.OnDisconnect(func(context.Context, urex.Conn) { notifications++ })
			app.OnClose(func(context.Context, int32) { notifications++ })
			h := suppressMiddlewareRetirement(urex.WithConnContext(contexts)(app))
			retired := false
			events := new(urex.ServeMux)
			events.OnClose(func(_ context.Context, fd int32) {
				retired = retired || urex.Conn(fd) == conn
			})
			rt := newLifetimeRuntime(t, urex.CombineHandlers(events, h))
			client := lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return accepted })
			if borrowed == nil || contexts.Len() != 1 {
				t.Fatal("accepted context missing")
			}
			saved := *borrowed
			switch mode {
			case "close":
				if err := rt.Close(conn); err != nil {
					t.Fatal(err)
				}
			case "peer-eof":
				if err := client.Close(); err != nil {
					t.Fatal(err)
				}
			case "shutdown":
				if err := rt.Shutdown(); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "shutdown" {
				pollLifetimeUntil(t, rt, func() bool { return retired })
			}
			if notifications != 0 {
				t.Fatalf("suppressed notifications delivered: %d", notifications)
			}
			if contexts.Len() != 0 || contexts.Lookup(conn) != nil {
				t.Fatalf("closed connection retained context: len=%d", contexts.Len())
			}
			if *borrowed != saved {
				t.Fatal("retirement changed borrowed metadata")
			}
		})
	}
}

func TestRuntimeDisconnectPreservesContextLookup(t *testing.T) {
	contexts := urex.NewConnContextMap()
	var rt *urex.Runtime
	var borrowed *urex.ConnContext
	accepted, disconnected := false, false
	app := new(urex.ServeMux)
	app.OnAccept(func(_ context.Context, conn urex.Conn, _ urex.Listener) {
		accepted = true
		borrowed = contexts.Lookup(conn)
		if err := rt.Close(conn); err != nil {
			t.Fatal(err)
		}
		if contexts.Lookup(conn) != nil || contexts.Len() != 0 {
			t.Fatal("context survived completed Disconnect delivery")
		}
		if borrowed == nil || borrowed.Conn != conn {
			t.Fatal("closing invalidated the active callback's metadata")
		}
	})
	app.OnDisconnect(func(_ context.Context, conn urex.Conn) {
		disconnected = true
		if contexts.Lookup(conn) != borrowed || contexts.Len() != 1 {
			t.Fatal("Disconnect lost its context before returning")
		}
	})
	rt = newLifetimeRuntime(t, urex.WithConnContext(contexts)(app))
	_ = lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return accepted })
	if !disconnected {
		t.Fatal("Disconnect was not delivered")
	}
}
