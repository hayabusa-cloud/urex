// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sess"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func TestDefaultRuntimeOptions(t *testing.T) {
	opts := urex.DefaultRuntimeOptions()
	if opts.MaxCompletions != 2048 {
		t.Errorf("MaxCompletions = %d, want 2048", opts.MaxCompletions)
	}
	if opts.ReadBufferSize != urex.AlignBufferSize(4096) {
		t.Errorf("ReadBufferSize = %d, want %d", opts.ReadBufferSize, urex.AlignBufferSize(4096))
	}
	if opts.ListenBacklog != 128 {
		t.Errorf("ListenBacklog = %d, want 128", opts.ListenBacklog)
	}
	if opts.MaxPendingSendBytes != urex.DefaultMaxPendingSendBytes {
		t.Errorf("MaxPendingSendBytes = %d, want %d", opts.MaxPendingSendBytes, urex.DefaultMaxPendingSendBytes)
	}
	if opts.MaxPendingSends != urex.DefaultMaxPendingSends {
		t.Errorf("MaxPendingSends = %d, want %d", opts.MaxPendingSends, urex.DefaultMaxPendingSends)
	}
}

func TestNewRuntimeCreatesRing(t *testing.T) {
	rt, err := urex.NewRuntime(urex.NoopHandler{}, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	t.Cleanup(rt.Stop)
	if rt.Ring() == nil {
		t.Error("Ring() returned nil")
	}
}

func TestNewRuntimeNilHandlerUsesNoopHandler(t *testing.T) {
	rt, err := urex.NewRuntime(nil, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	rt.Stop()
}

func TestNewRuntimeNormalizesOptions(t *testing.T) {
	// Zero options should be normalized to defaults.
	rt, err := urex.NewRuntime(urex.NoopHandler{}, urex.RuntimeOptions{})
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	t.Cleanup(rt.Stop)
	if rt.Ring() == nil {
		t.Error("Ring() returned nil")
	}
}

func TestErrorSentinels(t *testing.T) {
	if urex.ErrClosed == nil {
		t.Error("ErrClosed should not be nil")
	}
	if urex.ErrNotStarted == nil {
		t.Error("ErrNotStarted should not be nil")
	}
	if urex.ErrWouldBlock == nil {
		t.Error("ErrWouldBlock should not be nil")
	}
	if urex.ErrMore == nil {
		t.Error("ErrMore should not be nil")
	}
	if urex.ErrAlreadyStarted == nil {
		t.Error("ErrAlreadyStarted should not be nil")
	}
	if urex.ErrSendQueueFull == nil {
		t.Error("ErrSendQueueFull should not be nil")
	}
	if urex.ErrConnectionAffinity == nil {
		t.Error("ErrConnectionAffinity should not be nil")
	}
	if urex.ErrDrainTimeout == nil {
		t.Error("ErrDrainTimeout should not be nil")
	}
	if urex.ErrInvalidHandlerGraph == nil {
		t.Error("ErrInvalidHandlerGraph should not be nil")
	}
}

type recursiveValueHandler struct {
	urex.NoopHandler
}

func (recursiveValueHandler) RuntimeChildren() []any {
	return []any{recursiveValueHandler{}}
}

func TestNewRuntimeRejectsValueRuntimeChildrenProvider(t *testing.T) {
	_, err := urex.NewRuntime(recursiveValueHandler{}, urex.DefaultRuntimeOptions())
	if !errors.Is(err, urex.ErrInvalidHandlerGraph) {
		t.Fatalf("NewRuntime error = %v, want ErrInvalidHandlerGraph", err)
	}
}

type nilPointerHandler struct {
	urex.NoopHandler
}

func TestNewRuntimeRejectsTypedNilHandler(t *testing.T) {
	var handler *nilPointerHandler
	_, err := urex.NewRuntime(handler, urex.DefaultRuntimeOptions())
	if !errors.Is(err, urex.ErrInvalidHandlerGraph) {
		t.Fatalf("NewRuntime error = %v, want ErrInvalidHandlerGraph", err)
	}
}

func TestShutdownError(t *testing.T) {
	rt := new(urex.Runtime)
	err := &urex.ShutdownError{
		Runtime: rt,
		Err:     errors.Join(context.Canceled, urex.ErrDrainTimeout),
	}
	if err.Runtime != rt {
		t.Fatal("ShutdownError did not retain the runtime")
	}
	if !errors.Is(err, context.Canceled) || !errors.Is(err, urex.ErrDrainTimeout) {
		t.Fatalf("ShutdownError unwrap = %v, want context.Canceled and ErrDrainTimeout", err)
	}
	if got := err.Error(); got == "" {
		t.Fatal("ShutdownError.Error returned an empty string")
	}
}

func TestRunIgnoresWouldBlockUntilContextCancel(t *testing.T) {
	rt, err := urex.NewRuntime(urex.NoopHandler{}, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()

	if err := rt.Run(ctx); err != context.Canceled {
		t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
	}
}

func TestListenAndServeReportsListenSetupError(t *testing.T) {
	handler := &listenSetupStopHandler{}
	err := urex.ListenAndServe(context.Background(), "bad-network", "127.0.0.1:0", handler)
	if !errors.Is(err, net.UnknownNetworkError("bad-network")) {
		if !handler.stopped && (errors.Is(err, uring.ErrPermission) || errors.Is(err, uring.ErrNotSupported) || errors.Is(err, iofd.ErrNoMemory)) {
			t.Skipf("default ring unavailable: %v", err)
		}
		t.Fatalf("ListenAndServe setup error = %v, want unknown network", err)
	}
	if !handler.stopped {
		t.Fatal("ListenAndServe setup error did not stop runtime")
	}
}

func TestListenAndServeRunsAfterSuccessfulListen(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var listens, stops int
	var mux urex.ServeMux
	mux.OnListen(func(context.Context, urex.Listener) {
		listens++
		cancel()
	})
	mux.OnStop(func(context.Context) { stops++ })

	err := urex.ListenAndServe(ctx, "tcp4", "127.0.0.1:0", &mux)
	if listens == 0 && stops == 0 && (errors.Is(err, uring.ErrPermission) || errors.Is(err, uring.ErrNotSupported) || errors.Is(err, iofd.ErrNoMemory)) {
		t.Skipf("default ring unavailable: %v", err)
	}
	if err != context.Canceled {
		t.Fatalf("ListenAndServe = %v, want context.Canceled", err)
	}
	if listens != 1 || stops != 1 {
		t.Fatalf("listen callbacks = %d, stop callbacks = %d, want one of each", listens, stops)
	}
}

func TestListenAndServeShutdownDuringListen(t *testing.T) {
	for _, name := range []string{"complete", "retained"} {
		t.Run(name, func(t *testing.T) {
			h := new(listenSetupStopHandler)
			released := name == "complete"
			driver, err := urex.NewDriver(urex.DriverOptions{Step: func(_ time.Time, stopping bool) urex.DriverState {
				return urex.DriverState{Retired: stopping && released}
			}})
			if err != nil {
				t.Fatal(err)
			}
			err = urex.ListenAndServe(t.Context(), "tcp4", "127.0.0.1:0", driver.Middleware()(h))
			if h.rt == nil {
				if errors.Is(err, uring.ErrPermission) || errors.Is(err, uring.ErrNotSupported) || errors.Is(err, iofd.ErrNoMemory) {
					t.Skipf("default ring unavailable: %v", err)
				}
				t.Fatalf("runtime was not bound: %v", err)
			}
			if released {
				if err != nil || !h.stopped {
					t.Fatalf("ListenAndServe = %v, stopped = %t", err, h.stopped)
				}
				return
			}
			released = true
			if err := driver.Wake(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(h.rt.Stop)
			var pending *urex.ShutdownError
			if !errors.As(err, &pending) || pending.Runtime != h.rt || !errors.Is(err, urex.ErrDrainTimeout) || h.stopped {
				t.Fatalf("ListenAndServe = %v, stopped = %t, want retained runtime and drain timeout", err, h.stopped)
			}
			if err := pending.Runtime.Shutdown(); err != nil || !h.stopped {
				t.Fatalf("shutdown retry = %v, stopped = %t", err, h.stopped)
			}
		})
	}
}

type listenSetupStopHandler struct {
	publicRuntimeBinder
	stopped bool
}

func (h *listenSetupStopHandler) HandleListen(context.Context, urex.Listener) {
	h.rt.Stop()
}

func (h *listenSetupStopHandler) HandleStop(context.Context) {
	h.stopped = true
}

func TestRuntimeCloseDeliversDisconnectBeforeClose(t *testing.T) {
	h := &runtimeLifecycleHandler{accepted: make(chan urex.Conn, 1)}
	rt, err := urex.NewRuntime(h, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)

	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	conn := pollRuntimeUntilAccept(t, rt, h)
	if err := rt.Close(conn); err != nil {
		t.Fatalf("Close: %v", err)
	}

	pollRuntimeUntilEvents(t, rt, h, 2)
	drainRuntime(t, rt, 20*time.Millisecond)

	if got := len(h.events); got != 2 {
		t.Fatalf("event count = %d, want 2 (%v)", got, h.events)
	}
	if h.events[0] != "disconnect" || h.events[1] != "close" {
		t.Fatalf("events = %v, want [disconnect close]", h.events)
	}
}

func TestRuntimeConnectUnspecifiedHost(t *testing.T) {
	h := &runtimeLifecycleHandler{connected: make(chan urex.Conn, 1)}
	opts := urex.DefaultRuntimeOptions()
	opts.Options = append(opts.Options, func(opt *uring.Options) {
		opt.Entries = uring.EntriesNano
		opt.LockedBufferMem = uring.BufferSizeLarge
		opt.ReadBufferNum = uring.EntriesNano
	})
	rt, err := urex.NewRuntime(h, opts)
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenTCP: %v", err)
	}
	defer ln.Close()

	port := ln.Addr().(*net.TCPAddr).Port
	conn, err := rt.Connect("tcp4", ":"+strconv.Itoa(port))
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if got := pollRuntimeUntilConnect(t, rt, h); got != conn {
		t.Fatalf("HandleConnect conn = %d, want %d", got, conn)
	}

	if err := ln.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	peer, err := ln.AcceptTCP()
	if err != nil {
		t.Fatalf("AcceptTCP: %v", err)
	}
	peer.Close()
}

func TestEffHandlerRuntimeClosesConnOnAcceptCompletion(t *testing.T) {
	recorder := &runtimeLifecycleHandler{accepted: make(chan urex.Conn, 1)}
	eff := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})

	rt, err := urex.NewRuntime(urex.CombineHandlers(recorder, eff), urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	pollRuntimeUntilAccept(t, rt, recorder)
	pollRuntimeUntilEvents(t, rt, recorder, 2)

	if got := recorder.events; len(got) != 2 || got[0] != "disconnect" || got[1] != "close" {
		t.Fatalf("events = %v, want [disconnect close]", got)
	}
}

func TestEffMiddlewareAutoBoundRuntimeSkipsDownstreamAcceptAfterImmediateClose(t *testing.T) {
	recorder := &runtimeLifecycleHandler{accepted: make(chan urex.Conn, 1)}
	handler := urex.EffMiddleware(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return kont.Pure[struct{}](struct{}{})
	})(recorder)

	rt, err := urex.NewRuntime(handler, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	pollRuntimeUntilEvents(t, rt, recorder, 2)

	select {
	case conn := <-recorder.accepted:
		t.Fatalf("closed connection should not reach downstream accept handler: %d", conn)
	default:
	}
	if got := recorder.events; len(got) != 2 || got[0] != "disconnect" || got[1] != "close" {
		t.Fatalf("events = %v, want [disconnect close]", got)
	}
}

func TestEffHandlerRuntimeClosesConnOnDataCompletion(t *testing.T) {
	recorder := &runtimeLifecycleHandler{accepted: make(chan urex.Conn, 1)}
	eff := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.RecvBind(conn, nil, func(data []byte) kont.Eff[struct{}] {
			return kont.Pure[struct{}](struct{}{})
		})
	})

	rt, err := urex.NewRuntime(urex.CombineHandlers(recorder, eff), urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	pollRuntimeUntilAccept(t, rt, recorder)
	if _, err := client.Write([]byte("done")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	pollRuntimeUntilEvents(t, rt, recorder, 2)

	if got := recorder.events; len(got) != 2 || got[0] != "disconnect" || got[1] != "close" {
		t.Fatalf("events = %v, want [disconnect close]", got)
	}
}

func TestEffHandlerRuntimeRejectsDialOp(t *testing.T) {
	recorder := &runtimeLifecycleHandler{accepted: make(chan urex.Conn, 1)}
	eff := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.DialBind("tcp", "127.0.0.1:1", func(urex.Conn) kont.Eff[struct{}] {
			return kont.Pure[struct{}](struct{}{})
		})
	})

	rt, err := urex.NewRuntime(urex.CombineHandlers(recorder, eff), urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	pollRuntimeUntilAccept(t, rt, recorder)
	pollRuntimeUntilEvents(t, rt, recorder, 2)

	if got := recorder.events; len(got) != 2 || got[0] != "disconnect" || got[1] != "close" {
		t.Fatalf("events = %v, want [disconnect close]", got)
	}
	found := false
	for _, err := range recorder.errors {
		if errors.Is(err, urex.ErrUnsupportedEffect) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("errors = %v, want ErrUnsupportedEffect", recorder.errors)
	}
}

func TestEffHandlerRuntimeRejectsAcceptOp(t *testing.T) {
	recorder := &runtimeLifecycleHandler{accepted: make(chan urex.Conn, 1)}
	eff := urex.NewEffHandler(nil, func(conn urex.Conn, rt *urex.Runtime) kont.Eff[struct{}] {
		return urex.AcceptBind(urex.Listener(99), func(urex.Conn) kont.Eff[struct{}] {
			return kont.Pure[struct{}](struct{}{})
		})
	})

	rt, err := urex.NewRuntime(urex.CombineHandlers(recorder, eff), urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	pollRuntimeUntilAccept(t, rt, recorder)
	pollRuntimeUntilEvents(t, rt, recorder, 2)

	if got := recorder.events; len(got) != 2 || got[0] != "disconnect" || got[1] != "close" {
		t.Fatalf("events = %v, want [disconnect close]", got)
	}
	found := false
	for _, err := range recorder.errors {
		if errors.Is(err, urex.ErrUnsupportedEffect) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("errors = %v, want ErrUnsupportedEffect", recorder.errors)
	}
}

func TestSessionHandlerRuntimeClosesConnOnAcceptCompletion(t *testing.T) {
	recorder := &runtimeLifecycleHandler{accepted: make(chan urex.Conn, 1)}
	sessionHandler := urex.NewSessionHandler(nil, func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
		return sess.CloseDone[struct{}](struct{}{})
	})

	rt, err := urex.NewRuntime(urex.CombineHandlers(recorder, sessionHandler), urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	pollRuntimeUntilAccept(t, rt, recorder)
	pollRuntimeUntilEvents(t, rt, recorder, 2)

	if got := recorder.events; len(got) != 2 || got[0] != "disconnect" || got[1] != "close" {
		t.Fatalf("events = %v, want [disconnect close]", got)
	}
}

func TestSessionHandlerRuntimeClosesConnOnDataCompletion(t *testing.T) {
	recorder := &runtimeLifecycleHandler{accepted: make(chan urex.Conn, 1)}
	peers := make(chan *sess.Endpoint, 1)
	sessionHandler := urex.NewSessionHandler(nil, func(conn urex.Conn, peer *sess.Endpoint, rt *urex.Runtime) kont.Eff[struct{}] {
		peers <- peer
		return sess.RecvBind[[]byte, struct{}](func(data []byte) kont.Eff[struct{}] {
			return sess.CloseDone[struct{}](struct{}{})
		})
	})

	rt, err := urex.NewRuntime(urex.CombineHandlers(recorder, sessionHandler), urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	pollRuntimeUntilAccept(t, rt, recorder)
	select {
	case peer := <-peers:
		sess.Exec(peer, sess.SendThen([]byte("done"), kont.Pure(struct{}{})))
	default:
		t.Fatal("session peer was not published")
	}
	if _, err := client.Write([]byte("done")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	pollRuntimeUntilEvents(t, rt, recorder, 2)

	if got := recorder.events; len(got) != 2 || got[0] != "disconnect" || got[1] != "close" {
		t.Fatalf("events = %v, want [disconnect close]", got)
	}
}

func TestAcceptFilterMiddlewareAutoBoundRuntimeClosesRejectedConn(t *testing.T) {
	recorder := &runtimeLifecycleHandler{accepted: make(chan urex.Conn, 1)}
	handler := urex.AcceptFilterMiddleware(nil, func(conn urex.Conn, listener urex.Listener) bool {
		return false
	})(recorder)

	rt, err := urex.NewRuntime(handler, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	pollRuntimeUntilEvents(t, rt, recorder, 2)

	select {
	case conn := <-recorder.accepted:
		t.Fatalf("rejected connection should not reach downstream accept handler: %d", conn)
	default:
	}
	if got := recorder.events; len(got) != 2 || got[0] != "disconnect" || got[1] != "close" {
		t.Fatalf("events = %v, want [disconnect close]", got)
	}
}

type runtimeLifecycleHandler struct {
	urex.NoopHandler
	accepted  chan urex.Conn
	connected chan urex.Conn
	data      chan []byte
	written   chan int
	events    []string
	errors    []error
	listens   int
}

func (h *runtimeLifecycleHandler) HandleListen(ctx context.Context, listener urex.Listener) {
	h.listens++
}

func (h *runtimeLifecycleHandler) HandleAccept(ctx context.Context, conn urex.Conn, listener urex.Listener) {
	h.accepted <- conn
}

func (h *runtimeLifecycleHandler) HandleConnect(ctx context.Context, conn urex.Conn) {
	if h.connected == nil {
		return
	}
	select {
	case h.connected <- conn:
	default:
	}
}

func (h *runtimeLifecycleHandler) HandleData(ctx context.Context, conn urex.Conn, data []byte) {
	if h.data == nil {
		return
	}
	buf := append([]byte(nil), data...)
	select {
	case h.data <- buf:
	default:
	}
}

func (h *runtimeLifecycleHandler) HandleWritten(ctx context.Context, conn urex.Conn, n int) {
	if h.written == nil {
		return
	}
	select {
	case h.written <- n:
	default:
	}
}

func (h *runtimeLifecycleHandler) HandleDisconnect(ctx context.Context, conn urex.Conn) {
	h.events = append(h.events, "disconnect")
}

func (h *runtimeLifecycleHandler) HandleClose(ctx context.Context, fd int32) {
	h.events = append(h.events, "close")
}

func (h *runtimeLifecycleHandler) HandleError(ctx context.Context, err error) {
	h.errors = append(h.errors, err)
}

func pollRuntimeUntilAccept(t *testing.T, rt *urex.Runtime, h *runtimeLifecycleHandler) urex.Conn {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case conn := <-h.accepted:
			return conn
		default:
		}

		err := rt.Poll()
		if err == urex.ErrWouldBlock {
			time.Sleep(time.Millisecond)
			continue
		}
		if err != nil {
			t.Fatalf("Poll: %v", err)
		}
	}

	t.Fatalf("timed out waiting for accept (errors=%v)", h.errors)
	return 0
}

func pollRuntimeUntilConnect(t *testing.T, rt *urex.Runtime, h *runtimeLifecycleHandler) urex.Conn {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case conn := <-h.connected:
			return conn
		default:
		}

		err := rt.Poll()
		if err == urex.ErrWouldBlock {
			time.Sleep(time.Millisecond)
			continue
		}
		if err != nil {
			t.Fatalf("Poll: %v", err)
		}
	}

	t.Fatalf("timed out waiting for connect (errors=%v)", h.errors)
	return 0
}

func pollRuntimeUntilEvents(t *testing.T, rt *urex.Runtime, h *runtimeLifecycleHandler, want int) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(h.events) >= want {
			return
		}

		err := rt.Poll()
		if err == urex.ErrWouldBlock {
			time.Sleep(time.Millisecond)
			continue
		}
		if err != nil {
			t.Fatalf("Poll: %v", err)
		}
	}

	t.Fatalf("timed out waiting for %d events, got %v", want, h.events)
}

func drainRuntime(t *testing.T, rt *urex.Runtime, d time.Duration) {
	t.Helper()

	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		err := rt.Poll()
		if err == urex.ErrWouldBlock {
			time.Sleep(time.Millisecond)
			continue
		}
		if err != nil {
			t.Fatalf("Poll: %v", err)
		}
	}
}

func pollRuntimeUntilData(t *testing.T, rt *urex.Runtime, h *runtimeLifecycleHandler) []byte {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case data := <-h.data:
			return data
		default:
		}

		err := rt.Poll()
		if err == urex.ErrWouldBlock {
			time.Sleep(time.Millisecond)
			continue
		}
		if err != nil {
			t.Fatalf("Poll: %v", err)
		}
	}

	t.Fatalf("timed out waiting for data (errors=%v)", h.errors)
	return nil
}

func pollRuntimeUntilWritten(t *testing.T, rt *urex.Runtime, h *runtimeLifecycleHandler) int {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case n := <-h.written:
			return n
		default:
		}

		err := rt.Poll()
		if err == urex.ErrWouldBlock {
			time.Sleep(time.Millisecond)
			continue
		}
		if err != nil {
			t.Fatalf("Poll: %v", err)
		}
	}

	t.Fatalf("timed out waiting for write completion (errors=%v)", h.errors)
	return 0
}

func listenerFD(t testing.TB, ln *net.TCPListener) int32 {
	t.Helper()

	rawConn, err := ln.SyscallConn()
	if err != nil {
		t.Fatalf("SyscallConn: %v", err)
	}
	var fd int32
	if err := rawConn.Control(func(raw uintptr) {
		fd = int32(raw)
	}); err != nil {
		t.Fatalf("Control: %v", err)
	}
	return fd
}

func attachRuntimeListener(t testing.TB, rt *urex.Runtime) string {
	t.Helper()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}

	addr := ln.Addr().String()
	sourceFD := iofd.FD(listenerFD(t, ln.(*net.TCPListener)))
	runtimeFD, err := sourceFD.Dup()
	if err != nil {
		_ = ln.Close()
		t.Fatalf("Dup listener FD: %v", err)
	}
	if err := ln.Close(); err != nil {
		_ = runtimeFD.Close()
		t.Fatalf("Close source listener: %v", err)
	}
	if err := rt.ListenFD(int32(runtimeFD)); err != nil {
		_ = runtimeFD.Close()
		t.Fatalf("ListenFD: %v", err)
	}
	return addr
}

func TestRuntimeDeliversPartialStreamReadWithoutPeerClose(t *testing.T) {
	h := &runtimeLifecycleHandler{
		accepted: make(chan urex.Conn, 1),
		data:     make(chan []byte, 1),
	}
	rt, err := urex.NewRuntime(h, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()

	pollRuntimeUntilAccept(t, rt, h)
	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if got := string(pollRuntimeUntilData(t, rt, h)); got != "ping" {
		t.Fatalf("received = %q, want %q", got, "ping")
	}
}

func TestRuntimeSendOwnsCallerSlice(t *testing.T) {
	h := &runtimeLifecycleHandler{
		accepted: make(chan urex.Conn, 1),
		written:  make(chan int, 1),
	}
	rt, err := urex.NewRuntime(h, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	addr := attachRuntimeListener(t, rt)
	if err := rt.Poll(); err != urex.ErrWouldBlock {
		if err != nil {
			t.Fatalf("prime Poll: %v", err)
		}
	}

	client, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()
	if err := client.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}

	conn := pollRuntimeUntilAccept(t, rt, h)

	want := bytes.Repeat([]byte{'a'}, 64)
	buf := append([]byte(nil), want...)
	if err := rt.Send(conn, buf); err != nil {
		t.Fatalf("Send: %v", err)
	}
	for i := range buf {
		buf[i] = 'b'
	}

	if written := pollRuntimeUntilWritten(t, rt, h); written != len(want) {
		t.Fatalf("written = %d, want %d", written, len(want))
	}

	got := make([]byte, len(want))
	if _, err := io.ReadFull(client, got); err != nil {
		t.Fatalf("ReadFull: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("received %q, want %q", got, want)
	}
}

func TestListenFDDoesNotNotifyWhenSetupFails(t *testing.T) {
	h := &runtimeLifecycleHandler{}
	rt, err := urex.NewRuntime(h, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if err := rt.ListenFD(-1); err == nil {
		t.Fatal("ListenFD should fail for an invalid listener fd")
	}
	if h.listens != 0 {
		t.Fatalf("listen notifications = %d, want 0", h.listens)
	}
}
