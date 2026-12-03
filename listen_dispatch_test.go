// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func waitForQueuedCQEs(t *testing.T, ring *uring.Uring, count int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for ring.CQPending() < count {
		if time.Now().After(deadline) {
			t.Fatalf("queued %d of %d completions", ring.CQPending(), count)
		}
		if _, err := ring.WaitExtended(nil); err != nil && !errors.Is(err, urex.ErrWouldBlock) {
			t.Fatal(err)
		}
	}
}

func TestRuntimeShutdownClosesQueuedAccepts(t *testing.T) {
	for _, profile := range []string{"default", "policy"} {
		for _, stop := range []struct {
			when     string
			admitted int
		}{{"direct", 0}, {"first-accept", 1}} {
			t.Run(profile+"/"+stop.when, func(t *testing.T) {
				var clients [2]net.Conn
				var rt *urex.Runtime
				var policy urex.RuntimePolicy
				filtered, accepted, disconnected, closed, stopped := 0, 0, 0, 0, 0
				if profile == "policy" {
					p, err := urex.NewPolicy(urex.PolicyOptions[int]{
						Residents: len(clients), Inbound: len(clients),
						Filter: func(urex.Admission) bool { filtered++; return true },
					})
					if err != nil {
						t.Fatal(err)
					}
					policy = p
				}
				h := new(urex.ServeMux)
				h.OnAccept(func(context.Context, urex.Conn, urex.Listener) {
					accepted++
					if stop.when == "first-accept" && accepted == 1 {
						if err := rt.Shutdown(); !errors.Is(err, urex.ErrWouldBlock) {
							t.Errorf("Shutdown from HandleAccept = %v, want ErrWouldBlock", err)
						}
					}
				})
				h.OnDisconnect(func(context.Context, urex.Conn) { disconnected++ })
				h.OnClose(func(context.Context, int32) { closed++ })
				h.OnStop(func(context.Context) { stopped++ })
				h.OnError(func(_ context.Context, err error) { t.Errorf("runtime error: %v", err) })
				rt = policyRuntime(t, policy, h, true)
				addr := attachRuntimeListener(t, rt)
				for i := range clients {
					client, err := net.DialTimeout("tcp4", addr, time.Second)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { client.Close() })
					clients[i] = client
				}
				// Only accepts are armed. Drive submissions without consuming either
				// completion so shutdown must settle both accepted descriptors.
				waitForQueuedCQEs(t, rt.Ring(), len(clients))
				if stop.when == "direct" {
					if err := rt.Shutdown(); err != nil {
						t.Fatal(err)
					}
				} else {
					pollLifetimeUntil(t, rt, func() bool { return stopped != 0 })
				}
				if accepted != stop.admitted || disconnected != stop.admitted || closed != stop.admitted || stopped != 1 {
					t.Errorf("accept/disconnect/close/stop = %d/%d/%d/%d, want %d/%d/%d/1",
						accepted, disconnected, closed, stopped, stop.admitted, stop.admitted, stop.admitted)
				}
				if profile == "policy" && filtered != stop.admitted {
					t.Errorf("policy saw %d admissions, want %d", filtered, stop.admitted)
				}
				for _, client := range clients {
					if err := client.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
						t.Fatal(err)
					}
					var b [1]byte
					if n, err := client.Read(b[:]); n != 0 || err != io.EOF {
						t.Errorf("peer read = (%d, %v), want (0, EOF)", n, err)
					}
				}
				if err := rt.Poll(); !errors.Is(err, urex.ErrClosed) {
					t.Errorf("Poll after shutdown = %v, want ErrClosed", err)
				}
			})
		}
	}
}

func TestRuntimeListenDefersCallbackShutdown(t *testing.T) {
	for _, entry := range []string{"Listen", "ListenFD"} {
		for _, phase := range []string{"before-start", "after-start"} {
			for _, action := range []string{"shutdown", "stop", "nested-listen", "nested-close"} {
				t.Run(entry+"/"+phase+"/"+action, func(t *testing.T) {
					var rt *urex.Runtime
					var conn urex.Conn
					var listeners []urex.Listener
					depth, delivered, stopped := 0, 0, 0
					checkPoll := func() {
						t.Helper()
						want := urex.ErrNotStarted
						if phase == "after-start" {
							want = urex.ErrWouldBlock
						}
						if err := rt.Poll(); !errors.Is(err, want) {
							t.Errorf("Poll during listener notification = %v, want %v", err, want)
						}
					}
					requestShutdown := func() {
						t.Helper()
						if err := rt.Shutdown(); !errors.Is(err, urex.ErrWouldBlock) {
							t.Errorf("Shutdown during listener notification = %v, want ErrWouldBlock", err)
						}
					}
					h := new(urex.ServeMux)
					h.OnDisconnect(func(context.Context, urex.Conn) {
						requestShutdown()
					})
					h.OnListen(func(_ context.Context, listener urex.Listener) {
						depth++
						defer func() { depth-- }()
						listeners = append(listeners, listener)
						checkPoll()
						switch {
						case action == "stop":
							rt.Stop()
						case action == "nested-listen" && len(listeners) == 1:
							if err := rt.Listen("tcp4", "127.0.0.1:0"); err != nil {
								t.Errorf("nested Listen: %v", err)
							}
						case action == "nested-close":
							if err := rt.Close(conn); err != nil {
								t.Errorf("nested Close: %v", err)
							}
						default:
							requestShutdown()
						}
						checkPoll()
						if stopped != 0 {
							t.Error("shutdown interrupted the listener callback")
						}
					})
					h.OnListen(func(_ context.Context, listener urex.Listener) {
						delivered++
						if stopped != 0 {
							t.Error("stop notification overtook listener delivery")
						}
						_, errno := zcall.Syscall4(iofd.SYS_FCNTL, uintptr(listener.Fd()), iofd.F_GETFL, 0, 0)
						if errno != 0 {
							t.Errorf("listener retired before notification finished: %v", zcall.Errno(errno))
						}
					})
					h.OnStop(func(context.Context) {
						stopped++
						if depth != 0 || delivered != len(listeners) {
							t.Errorf("stop during listener delivery: depth=%d delivered=%d listeners=%d", depth, delivered, len(listeners))
						}
					})
					h.OnError(func(_ context.Context, err error) { t.Errorf("runtime error: %v", err) })
					opts := urex.DefaultRuntimeOptions()
					opts.MaxPendingSendBytes, opts.MaxPendingSends = 1024, 8
					opts.Options = []func(*uring.Options){func(o *uring.Options) {
						o.Entries, o.LockedBufferMem = uring.EntriesPico, 1<<18
					}}
					var err error
					rt, err = urex.NewRuntime(h, opts)
					if err != nil {
						t.Skipf("io_uring runtime unavailable: %v", err)
					}
					t.Cleanup(func() {
						if err := rt.Shutdown(); err != nil {
							t.Error(err)
						}
					})
					if phase == "after-start" {
						if err := rt.Start(context.Background()); err != nil {
							t.Fatal(err)
						}
					}
					if action == "nested-close" {
						conn, err = rt.Connect("tcp4", lifetimePeer(t).Addr().String())
						if err != nil {
							t.Fatal(err)
						}
					}
					if entry == "Listen" {
						if err := rt.Listen("tcp4", "127.0.0.1:0"); err != nil {
							t.Fatal(err)
						}
					} else {
						attachRuntimeListener(t, rt)
					}
					wantListeners := 1
					if action == "nested-listen" {
						wantListeners = 2
					}
					if len(listeners) != wantListeners || delivered != wantListeners || stopped != 1 {
						t.Fatalf("terminal events: listeners=%d delivered=%d stopped=%d", len(listeners), delivered, stopped)
					}
					if err := rt.Start(context.Background()); !errors.Is(err, urex.ErrClosed) {
						t.Fatalf("Start after listener callback shutdown = %v, want ErrClosed", err)
					}
				})
			}
		}
	}
}
