// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"testing"

	"code.hybscloud.com/urex"
)

func TestRuntimeCloseDefersCallbackShutdown(t *testing.T) {
	for _, action := range []string{"shutdown", "stop", "nested-close"} {
		t.Run(action, func(t *testing.T) {
			var rt *urex.Runtime
			var primary, other urex.Conn
			inDisconnect := false
			disconnected, closed, stopped := 0, 0, 0
			h := new(urex.ServeMux)
			h.OnDisconnect(func(_ context.Context, conn urex.Conn) {
				if conn != primary {
					return
				}
				inDisconnect = true
				defer func() { inDisconnect = false }()
				if action == "nested-close" {
					if err := rt.Close(other); err != nil {
						t.Errorf("nested Close: %v", err)
					}
				}
				if err := rt.Poll(); !errors.Is(err, urex.ErrWouldBlock) {
					t.Errorf("Poll during disconnect = %v, want ErrWouldBlock", err)
				}
				if action == "stop" {
					rt.Stop()
				} else if err := rt.Shutdown(); !errors.Is(err, urex.ErrWouldBlock) {
					t.Errorf("Shutdown during disconnect = %v, want ErrWouldBlock", err)
				}
				if err := rt.Poll(); !errors.Is(err, urex.ErrWouldBlock) {
					t.Errorf("Poll after deferred stop = %v, want ErrWouldBlock", err)
				}
			})
			h.OnDisconnect(func(context.Context, urex.Conn) {
				disconnected++
				if closed != 0 || stopped != 0 {
					t.Errorf("teardown overtook disconnect delivery: closed=%d stopped=%d", closed, stopped)
				}
			})
			h.OnClose(func(context.Context, int32) {
				closed++
				if inDisconnect {
					t.Error("close notification interrupted a disconnect callback")
				}
			})
			h.OnStop(func(context.Context) {
				stopped++
				if inDisconnect || disconnected == 0 {
					t.Error("stop notification interrupted disconnect delivery")
				}
			})
			rt = newLifetimeRuntime(t, h)
			peer := lifetimePeer(t)
			var err error
			primary, err = rt.Connect("tcp4", peer.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			wantConnections := 1
			if action == "nested-close" {
				other, err = rt.Connect("tcp4", peer.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				wantConnections++
			}
			if err := rt.Close(primary); err != nil {
				t.Fatal(err)
			}
			if disconnected != wantConnections || closed != wantConnections || stopped != 1 {
				t.Fatalf("terminal events: disconnected=%d closed=%d stopped=%d", disconnected, closed, stopped)
			}
			if err := rt.Poll(); !errors.Is(err, urex.ErrClosed) {
				t.Fatalf("Poll after Close completed deferred shutdown = %v, want ErrClosed", err)
			}
		})
	}
}
