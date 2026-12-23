// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/iofd"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func tokenExtCQE(tok takt.Token, res int32, flags uint32) *uring.ExtCQE {
	ext := &uring.ExtSQE{}
	storeToken(ext, tok)
	return &uring.ExtCQE{Res: res, Flags: flags, Ext: ext}
}

func TestRuntimeReadPoolFollowsInputProvider(t *testing.T) {
	f, err := NewFramed(FramedOptions{Residents: 1})
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewByteStream(ByteStreamOptions{Residents: 1})
	if err != nil {
		t.Fatal(err)
	}
	for name, opts := range map[string]RuntimeOptions{"handler": {}, "framed": {Framed: f}, "stream": {Stream: s}} {
		t.Run(name, func(t *testing.T) {
			opts.Policy, err = NewPolicy(PolicyOptions[int]{Residents: 1})
			if err != nil {
				t.Fatal(err)
			}
			opts.MaxConnections = 2
			opts.Options = []func(*uring.Options){func(o *uring.Options) {
				o.LockedBufferMem = uring.BufferSizeLarge
			}}
			rt, err := NewRuntime(nil, opts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := rt.Shutdown(); err != nil {
					t.Error(err)
				}
			})
			if (rt.readPool != nil) != (name == "handler") {
				t.Fatalf("raw read pool present: %t", rt.readPool != nil)
			}
		})
	}
}

func TestTokenFromContextUsesRawSQEContext(t *testing.T) {
	ctx := uring.ForFD(17).WithOp(uring.IORING_OP_RECV).WithBufGroup(9)
	if got := tokenFromContext(ctx); uint64(got) != ctx.Raw() {
		t.Fatalf("tokenFromContext = %#x, want raw context %#x", uint64(got), ctx.Raw())
	}
}

func TestRememberRouteInitializesRouteTable(t *testing.T) {
	t.Parallel()

	var rt Runtime
	const tok = takt.Token(123)
	rt.rememberRoute(tok, runtimeRouteSend, 45)

	route, ok := rt.routes.Load(tok)
	if !ok {
		t.Fatal("rememberRoute should initialize and store route table entry")
	}
	if route.kind != runtimeRouteSend || route.fd != 45 {
		t.Fatalf("route = %#v, want send fd 45", route)
	}
}

func TestNewRuntimeAlignsConfiguredReadBufferSize(t *testing.T) {
	opts := DefaultRuntimeOptions()
	opts.ReadBufferSize = 1000
	opts.MaxConnections = 1
	opts.Options = []func(*uring.Options){
		func(o *uring.Options) {
			o.LockedBufferMem = 1 << 18
			o.Entries = uring.EntriesPico
		},
	}

	rt, err := NewRuntime(NoopHandler{}, opts)
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	t.Cleanup(rt.Stop)

	const want = 2048
	if rt.opts.ReadBufferSize != want {
		t.Fatalf("ReadBufferSize = %d, want %d", rt.opts.ReadBufferSize, want)
	}
	if rt.readPool == nil || rt.readPool.Size() != want {
		t.Fatalf("read pool size = %v, want %d", rt.readPool, want)
	}
}

func newInternalTestRuntime(t *testing.T, handler Handler) *Runtime {
	t.Helper()

	opts := DefaultRuntimeOptions()
	opts.MaxCompletions = 16
	opts.Options = []func(*uring.Options){
		func(o *uring.Options) {
			o.LockedBufferMem = 1 << 18
		},
		func(o *uring.Options) {
			o.Entries = uring.EntriesPico
		},
	}
	rt, err := NewRuntime(handler, opts)
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	t.Cleanup(rt.Stop)
	return rt
}

type runtimeFailureHandler struct {
	NoopHandler
	errors       []error
	disconnected []Conn
}

func (h *runtimeFailureHandler) HandleError(_ context.Context, err error) {
	h.errors = append(h.errors, err)
}

func (h *runtimeFailureHandler) HandleDisconnect(_ context.Context, conn Conn) {
	h.disconnected = append(h.disconnected, conn)
}

type runtimeReentrantCloseHandler struct {
	NoopHandler
	rt                  *Runtime
	conn                Conn
	closeOnError        bool
	closeOnDisconnect   bool
	errors              int
	disconnects         int
	closingOnDisconnect bool
	closeErr            error
}

func (h *runtimeReentrantCloseHandler) HandleError(context.Context, error) {
	h.errors++
	if h.closeOnError {
		h.closeErr = h.rt.Close(h.conn)
	}
}

func (h *runtimeReentrantCloseHandler) HandleDisconnect(_ context.Context, conn Conn) {
	h.disconnects++
	h.closingOnDisconnect = h.closingOnDisconnect || h.rt.isClosing(conn)
	if h.closeOnDisconnect {
		h.closeErr = h.rt.Close(conn)
	}
}

func TestRuntimeTerminalPathsBeginCloseBeforeDisconnectExactlyOnce(t *testing.T) {
	const conn = Conn(72)
	errSentinel := errors.New("terminal failure")

	tests := []struct {
		name              string
		closeOnError      bool
		closeOnDisconnect bool
		wantErrors        int
		invoke            func(*Runtime)
	}{
		{
			name:              "recv EOF",
			closeOnDisconnect: true,
			invoke: func(rt *Runtime) {
				rt.onRecv(context.Background(), &uring.CQEView{}, int32(conn))
			},
		},
		{
			name:         "recv completion failure",
			closeOnError: true,
			wantErrors:   1,
			invoke: func(rt *Runtime) {
				rt.onRecv(context.Background(), &uring.CQEView{Res: -int32(zcall.EINVAL)}, int32(conn))
			},
		},
		{
			name:         "recv arm failure",
			closeOnError: true,
			wantErrors:   1,
			invoke: func(rt *Runtime) {
				rt.handleRecvArmError(context.Background(), conn, errSentinel)
			},
		},
		{
			name:         "connect failure",
			closeOnError: true,
			wantErrors:   1,
			invoke: func(rt *Runtime) {
				rt.failConnect(context.Background(), conn, errSentinel)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := &runtimeReentrantCloseHandler{
				conn:              conn,
				closeOnError:      tt.closeOnError,
				closeOnDisconnect: tt.closeOnDisconnect,
			}
			rt := withTestSendStorage(&Runtime{
				handler:             handler,
				connBufs:            map[Conn][]byte{conn: make([]byte, 8)},
				closing:             make(map[Conn]struct{}),
				pendingConns:        map[Conn]struct{}{conn: {}},
				pendingConnectAddrs: make(map[Conn]*net.TCPAddr),
				pendingConnectRetry: make(map[Conn]struct{}),
				closeStarter:        func(Conn) error { return nil },
			})
			rt.sends[conn].receiving = inputInFlight
			handler.rt = rt

			tt.invoke(rt)

			if handler.closeErr != nil {
				t.Fatalf("reentrant Close: %v", handler.closeErr)
			}
			if handler.errors != tt.wantErrors {
				t.Fatalf("error callbacks = %d, want %d", handler.errors, tt.wantErrors)
			}
			if handler.disconnects != 1 {
				t.Fatalf("disconnect callbacks = %d, want 1", handler.disconnects)
			}
			if !handler.closingOnDisconnect {
				t.Fatal("HandleDisconnect observed a connection that was not closing")
			}
		})
	}
}

func TestRuntimePollIdleReturnsWouldBlock(t *testing.T) {
	rt := newInternalTestRuntime(t, NoopHandler{})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if err := rt.Poll(); !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("idle Poll err = %v, want %v", err, ErrWouldBlock)
	}
}

func TestRuntimePollRetirementProgress(t *testing.T) {
	newConn := func(t *testing.T, rt *Runtime) Conn {
		t.Helper()
		pair, err := sock.UnixSocketPair()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pair[1].Close() })
		conn := Conn(pair[0].FD().Raw())
		rt.openConn(conn)
		return conn
	}

	for _, resource := range []string{"connection", "timer"} {
		t.Run(resource, func(t *testing.T) {
			rt := newInternalTestRuntime(t, NoopHandler{})
			if err := rt.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			var retire func() error
			if resource == "connection" {
				conn := newConn(t, rt)
				if err := rt.startRecv(conn, rt.sends[conn]); err != nil {
					t.Fatal(err)
				}
				retire = func() error { return rt.Close(conn) }
			} else {
				id, err := rt.RegisterTimer(time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				retire = func() error {
					rt.RemoveTimer(id)
					return nil
				}
			}

			// Hold CQE delivery so only the owner's close work can advance a poll.
			cqes := rt.backend.cqes
			rt.backend.cqes = cqes[:0]
			defer func() { rt.backend.cqes = cqes }()
			holdSpareContexts(t, rt.backend)
			rt.cancelStarter = func(takt.Token) (takt.Token, error) { return 0, ErrWouldBlock }
			retireErr := retire()
			blocked := rt.Poll()
			rt.cancelStarter = nil
			if retireErr != nil {
				t.Fatal(retireErr)
			}
			if blocked != ErrWouldBlock || rt.routes.Len() != 1 {
				t.Fatalf("refused cancel: Poll = %v, routes = %d", blocked, rt.routes.Len())
			}
			if err := rt.Poll(); err != nil || rt.routes.Len() != 2 {
				t.Errorf("new cancel: Poll = %v, routes = %d", err, rt.routes.Len())
			}
			if err := rt.Poll(); err != ErrWouldBlock || rt.routes.Len() != 2 {
				t.Errorf("pending cancel: Poll = %v, routes = %d", err, rt.routes.Len())
			}
		})
	}

	t.Run("cleanup", func(t *testing.T) {
		handler := &runtimeCloseHandler{}
		rt := newInternalTestRuntime(t, handler)
		if err := rt.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		conn := newConn(t, rt)
		rt.beginClose(conn)
		if err := rt.Poll(); err != nil || rt.isClosing(conn) || len(handler.closed) != 1 || handler.closed[0] != int32(conn) {
			t.Errorf("connection cleanup: Poll = %v, closing = %v, closed = %v", err, rt.isClosing(conn), handler.closed)
		}
		id, _, err := rt.timers.register(time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		rt.beginTimerClose(t.Context(), id)
		if err := rt.Poll(); err != nil || rt.timers.timers[id] != nil {
			t.Errorf("timer cleanup: Poll = %v, timer = %v", err, rt.timers.timers[id])
		}
		if err := rt.Poll(); err != ErrWouldBlock {
			t.Fatalf("Poll after cleanup = %v", err)
		}
	})
}

func TestRuntimePollRejectsReentrantCall(t *testing.T) {
	t.Parallel()

	rt := &Runtime{
		ctx:            context.Background(),
		dispatchActive: true,
	}
	if err := rt.Poll(); !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("reentrant Poll err = %v, want ErrWouldBlock", err)
	}
}

func TestRuntimePollReportsRetryProgress(t *testing.T) {
	t.Run("send", func(t *testing.T) {
		const conn = Conn(401)
		calls := 0
		rt := &Runtime{
			backend: &Backend{},
			handler: NoopHandler{},
			closing: make(map[Conn]struct{}),
			sends:   map[Conn]*connSendState{conn: testSendState("payload")},
			sendStarter: func(got Conn) error {
				calls++
				if got != conn {
					t.Fatalf("send conn = %d, want %d", got, conn)
				}
				return nil
			},
			ctx: context.Background(),
		}

		rt.queueRaw(rawSend, conn, rt.sends[conn])
		if err := rt.Poll(); err != nil {
			t.Fatalf("Poll after send retry progress: %v", err)
		}
		if calls != 1 || rt.pending[rawSend].count != 0 {
			t.Fatalf("send retry = calls:%d pending:%d, want 1 and 0", calls, rt.pending[rawSend].count)
		}
	})

	t.Run("route-arm", func(t *testing.T) {
		const conn = Conn(402)
		calls := 0
		rt := withTestSendStorage(&Runtime{
			backend:  &Backend{},
			handler:  NoopHandler{},
			connBufs: map[Conn][]byte{conn: make([]byte, 8)},
			closing:  make(map[Conn]struct{}),
			recvStarter: func(got Conn) error {
				calls++
				if got != conn {
					t.Fatalf("recv conn = %d, want %d", got, conn)
				}
				return nil
			},
			ctx: context.Background(),
		})
		rt.queueRaw(rawRecv, conn, rt.sends[conn])

		if err := rt.Poll(); err != nil {
			t.Fatalf("Poll after route-arm retry progress: %v", err)
		}
		if calls != 1 || rt.pending[rawRecv].count != 0 {
			t.Fatalf("route-arm retry = calls:%d pending:%d, want 1 and 0", calls, rt.pending[rawRecv].count)
		}
	})
}

func TestRuntimePollRetiresFailedRetries(t *testing.T) {
	// No CQEs. The only possible progress is retirement of the deferred work.
	// Negative descriptors keep the close paths independent of live sockets.
	const conn = Conn(-1)
	const listener = Listener(-1)
	for _, op := range []string{"send", "connect", "recv", "accept", "timer"} {
		t.Run(op, func(t *testing.T) {
			h := &runtimeCloseHandler{}
			rt := &Runtime{ctx: t.Context(), backend: &Backend{}, handler: h}
			var wantDisconnects []Conn
			var wantCloses []int32
			if op == "send" || op == "connect" || op == "recv" {
				rt.opts = RuntimeOptions{MaxPendingSends: 1, MaxPendingSendBytes: 8}
				rt.connBufs = make(map[Conn][]byte)
				rt.closing = make(map[Conn]struct{})
				rt.openConn(conn)
				wantDisconnects = []Conn{conn}
				wantCloses = []int32{int32(conn)}
			}

			calls := 0
			var result error = ErrWouldBlock
			start := func() error {
				calls++
				return result
			}
			switch op {
			case "send":
				rt.sendStarter = func(Conn) error { return start() }
				if err := rt.Send(conn, []byte("payload")); err != ErrWouldBlock {
					t.Fatalf("Send = %v, want ErrWouldBlock", err)
				}
			case "connect":
				rt.pendingConnectAddrs = map[Conn]*net.TCPAddr{conn: {IP: net.IPv4(127, 0, 0, 1), Port: 80}}
				rt.connectStarter = func(Conn) error { return start() }
				rt.handleConnectWouldBlock(rt.ctx, conn)
			case "recv":
				rt.recvStarter = func(Conn) error { return start() }
				rt.handleRecvArmError(rt.ctx, conn, rt.startRecv(conn, rt.sends[conn]))
			case "accept":
				rt.listeners = map[Listener]struct{}{listener: {}}
				rt.acceptStarter = func(Listener) error { return start() }
				rt.rearmAccept(rt.ctx, listener)
			case "timer":
				entry := &timerEntry{id: 1}
				rt.timers = &timerState{timers: map[int]*timerEntry{entry.id: entry}}
				rt.timerReadStarter = func(*timerEntry) error { return start() }
				rt.handleTimerReadArmError(rt.ctx, entry, rt.submitTimerRead(entry))
			}

			if calls != 1 {
				t.Fatalf("initial submissions = %d, want 1", calls)
			}
			if err := rt.Poll(); err != ErrWouldBlock || calls != 2 || len(h.errors) != 0 {
				t.Fatalf("blocked retry: Poll = %v, submissions = %d, errors = %v", err, calls, h.errors)
			}
			if len(h.disconnected) != 0 || len(h.closed) != 0 {
				t.Fatalf("blocked retry: disconnects = %v, closes = %v", h.disconnected, h.closed)
			}
			result = errors.New("retry failed")
			if err := rt.Poll(); err != nil || calls != 3 || !rt.shutdownReady() {
				t.Fatalf("failed retry: Poll = %v, submissions = %d, world = %+v", err, calls, rt.snapshotWorld())
			}
			if !slices.Equal(h.errors, []error{result}) {
				t.Fatalf("errors = %v, want one retry failure", h.errors)
			}
			if !slices.Equal(h.disconnected, wantDisconnects) || !slices.Equal(h.closed, wantCloses) {
				t.Fatalf("disconnects = %v, closes = %v", h.disconnected, h.closed)
			}
			if err := rt.Poll(); err != ErrWouldBlock || calls != 3 || len(h.errors) != 1 {
				t.Fatalf("after retirement: Poll = %v, submissions = %d, errors = %v", err, calls, h.errors)
			}
		})
	}
}

func TestRuntimeStartBindsContextOnce(t *testing.T) {
	t.Parallel()

	first := context.WithValue(context.Background(), struct{ name string }{"ctx"}, "first")
	second := context.WithValue(context.Background(), struct{ name string }{"ctx"}, "second")
	rt := &Runtime{}

	if err := rt.Start(first); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	firstCtx, firstCancel := rt.ctx, rt.cancel
	if err := rt.Start(second); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("second Start err = %v, want %v", err, ErrAlreadyStarted)
	}
	if rt.ctx != firstCtx || rt.cancel == nil || firstCancel == nil {
		t.Fatal("second Start replaced the bound context or cancellation function")
	}
	firstCancel()
}

func TestRuntimeSendRejectsBeforeCopyAtConfiguredBounds(t *testing.T) {
	t.Parallel()

	const conn = Conn(75)
	handler := &runtimeSendHandler{}
	starts := 0
	rt := withTestSendStorage(&Runtime{
		handler: handler,
		opts: RuntimeOptions{
			MaxPendingSendBytes: 4,
			MaxPendingSends:     1,
		},
		connBufs: map[Conn][]byte{conn: nil},
		closing:  make(map[Conn]struct{}),
		sends:    make(map[Conn]*connSendState),
		sendStarter: func(Conn) error {
			starts++
			return nil
		},
	})

	data := []byte("abcde")
	if err := rt.Send(conn, data); !errors.Is(err, ErrSendQueueFull) {
		t.Fatalf("oversized Send on idle connection = %v, want %v", err, ErrSendQueueFull)
	}
	if starts != 0 || rt.sends[conn].items != 0 {
		t.Fatalf("oversized Send started %d writes and queued %d items", starts, rt.sends[conn].items)
	}

	if err := rt.Send(conn, data[:4]); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	if err := rt.Send(conn, data[4:]); !errors.Is(err, ErrSendQueueFull) {
		t.Fatalf("second Send err = %v, want %v", err, ErrSendQueueFull)
	}
	data[0] = 'x'
	if got := string(rt.sends[conn].remaining()); got != "abcd" {
		t.Fatalf("accepted send copy = %q, want %q", got, "abcd")
	}
	if rt.sends[conn].bytes != 4 || rt.sends[conn].items != 1 {
		t.Fatalf("send accounting = (%d bytes,%d items), want (4,1)", rt.sends[conn].bytes, rt.sends[conn].items)
	}

	rt.onSend(t.Context(), &uring.CQEView{Res: 4}, int32(conn))
	if err := rt.Send(conn, data[4:]); err != nil {
		t.Fatalf("retry after HandleWritten: %v", err)
	}
	rt.onSend(t.Context(), &uring.CQEView{Res: 1}, int32(conn))
	if starts != 2 || !slices.Equal(handler.written, []int{4, 1}) {
		t.Fatalf("starts = %d, written = %v, want 2 and [4 1]", starts, handler.written)
	}
}

func TestFailSendClosingSuppressesTerminalCallbacks(t *testing.T) {
	t.Parallel()

	const conn = Conn(70)
	handler := &runtimeFailureHandler{}
	rt := &Runtime{
		handler: handler,
		closing: map[Conn]struct{}{conn: {}},
		sends: map[Conn]*connSendState{
			conn: testSendState("x"),
		},
	}

	admission := rt.sends[conn]
	rt.failSend(context.Background(), conn, uring.ErrInvalidParam)

	if rt.sends[conn] != admission {
		t.Fatal("failSend lost the admission identity before physical close")
	}
	if len(handler.errors) != 0 {
		t.Fatalf("errors = %v, want none while closing", handler.errors)
	}
	if len(handler.disconnected) != 0 {
		t.Fatalf("disconnects = %v, want none while closing", handler.disconnected)
	}
}

func TestFailConnectCleansPendingAndDisconnectsOpenConn(t *testing.T) {
	t.Parallel()

	const conn = Conn(71)
	errSentinel := errors.New("connect failed")
	handler := &runtimeFailureHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:             handler,
		connBufs:            map[Conn][]byte{conn: nil},
		closing:             make(map[Conn]struct{}),
		pendingConns:        map[Conn]struct{}{conn: {}},
		pendingConnectAddrs: map[Conn]*net.TCPAddr{conn: {IP: net.IPv4(127, 0, 0, 1), Port: 80}},
		pendingConnectRetry: map[Conn]struct{}{conn: {}},
		closeStarter:        func(Conn) error { return nil },
	})

	rt.failConnect(context.Background(), conn, errSentinel)

	if _, ok := rt.pendingConns[conn]; ok {
		t.Fatal("failConnect should clear pending connect marker")
	}
	if _, ok := rt.pendingConnectAddrs[conn]; ok {
		t.Fatal("failConnect should clear pending connect address")
	}
	if _, ok := rt.pendingConnectRetry[conn]; ok {
		t.Fatal("failConnect should clear pending connect retry")
	}
	if len(handler.errors) != 1 || handler.errors[0] != errSentinel {
		t.Fatalf("errors = %v, want [%v]", handler.errors, errSentinel)
	}
	if len(handler.disconnected) != 1 || handler.disconnected[0] != conn {
		t.Fatalf("disconnects = %v, want [%d]", handler.disconnected, conn)
	}
}

func TestFramedConnectReportsSecondaryCloseError(t *testing.T) {
	f, _, e := nativeState(t)
	rt := f.runtime
	conn := e.owner.slots[e.slot].admission.Conn
	rt.closing = make(map[Conn]struct{})
	rt.pendingConns = map[Conn]struct{}{conn: {}}
	rt.dispatchActive = true
	connectErr, closeErr := errors.New("connect failed"), errors.New("close failed")
	rt.closeStarter = func(Conn) error { return closeErr }
	handler := new(runtimeFailureHandler)
	rt.handler = handler

	rt.failConnect(context.Background(), conn, connectErr)
	if got := handler.errors; len(got) != 2 || got[0] != connectErr || got[1] != closeErr {
		t.Fatalf("reported errors = %v, want [%v %v]", got, connectErr, closeErr)
	}
}

func TestSubmitConnectMissingAddress(t *testing.T) {
	t.Parallel()

	rt := &Runtime{pendingConnectAddrs: make(map[Conn]*net.TCPAddr)}
	if err := rt.submitConnect(Conn(72)); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("submitConnect missing address: err = %v, want ErrNotConnected", err)
	}
}

func TestSubmitSendWithoutCurrentIsNoop(t *testing.T) {
	t.Parallel()

	const conn = Conn(73)
	rt := &Runtime{
		sends: map[Conn]*connSendState{
			conn: {},
		},
	}
	if err := rt.submitSend(conn, rt.sends[conn]); err != nil {
		t.Fatalf("submitSend without current send: err = %v, want nil", err)
	}
}

func TestSendRetryWithdrawalAndReuse(t *testing.T) {
	t.Parallel()

	rt := &Runtime{handler: NoopHandler{}, connBufs: make(map[Conn][]byte), closing: make(map[Conn]struct{}),
		opts:        RuntimeOptions{MaxPendingSends: 1, MaxPendingSendBytes: 1},
		sendStarter: func(Conn) error { return ErrWouldBlock },
	}
	rt.closeStarter = func(c Conn) error {
		delete(rt.closing, c)
		delete(rt.sends, c)
		return nil
	}
	add := func(c Conn) {
		t.Helper()
		rt.openConn(c)
		if err := rt.Send(c, []byte{byte(c)}); err != ErrWouldBlock {
			t.Fatalf("Send(%d) = %v", c, err)
		}
	}
	for _, c := range []Conn{1, 0, 2, 3} {
		add(c)
	}
	// Withdraw the middle, head and tail. Reuse the middle fd at the end.
	for _, c := range []Conn{0, 1, 3} {
		old := rt.sends[c]
		if err := rt.Close(c); err != nil || old.waiting[rawSend] {
			t.Fatalf("Close(%d) = %v, queued = %t", c, err, old.waiting[rawSend])
		}
	}
	add(0)
	var posted []Conn
	rt.sendStarter = func(c Conn) error {
		posted = append(posted, c)
		return nil
	}
	if !rt.flushPendingWork(t.Context()) || !slices.Equal(posted, []Conn{2, 0}) || rt.pending[rawSend] != (retryQueue{}) {
		t.Fatalf("posted %v, remaining %+v", posted, rt.pending[rawSend])
	}
}

func testRuntimeRoutes(entries map[takt.Token]runtimeCompletionRoute) *tokenRouteTable[runtimeCompletionRoute] {
	routes := newTokenRouteTable[runtimeCompletionRoute]()
	for tok, route := range entries {
		routes.Store(tok, route)
	}
	return routes
}

type runtimeCloseHandler struct {
	NoopHandler
	disconnected []Conn
	closed       []int32
	errors       []error
}

func (h *runtimeCloseHandler) HandleDisconnect(_ context.Context, conn Conn) {
	h.disconnected = append(h.disconnected, conn)
}

func (h *runtimeCloseHandler) HandleClose(_ context.Context, fd int32) {
	h.closed = append(h.closed, fd)
}

func (h *runtimeCloseHandler) HandleError(_ context.Context, err error) {
	h.errors = append(h.errors, err)
}

type runtimeListenHandler struct {
	NoopHandler
	listened []Listener
}

func (h *runtimeListenHandler) HandleListen(_ context.Context, listener Listener) {
	h.listened = append(h.listened, listener)
}

type runtimeSendHandler struct {
	NoopHandler
	written      []int
	errors       []error
	disconnected []Conn
}

func (h *runtimeSendHandler) HandleWritten(_ context.Context, _ Conn, n int) {
	h.written = append(h.written, n)
}

func (h *runtimeSendHandler) HandleError(_ context.Context, err error) {
	h.errors = append(h.errors, err)
}

func (h *runtimeSendHandler) HandleDisconnect(_ context.Context, conn Conn) {
	h.disconnected = append(h.disconnected, conn)
}

// The caller owns the socket until a successful ListenFD transfers it.
func testTCPListener(t *testing.T) *sock.TCPListener {
	t.Helper()

	ln, err := sock.ListenTCP4(&sock.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenTCP4: %v", err)
	}
	return ln
}

func TestRuntimeListenRejectsResolveError(t *testing.T) {
	t.Parallel()

	rt := &Runtime{}
	if err := rt.Listen("tcp", "127.0.0.1:not-a-port"); err == nil {
		t.Fatal("Listen with invalid address returned nil error")
	}
}

func TestNormalizeListenTCPAddr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		network string
		addr    *net.TCPAddr
		wantIP  net.IP
		wantV6  bool
	}{
		{name: "tcp wildcard", network: "tcp", addr: &net.TCPAddr{}, wantIP: net.IPv6unspecified, wantV6: true},
		{name: "tcp4 wildcard", network: "tcp4", addr: &net.TCPAddr{}, wantIP: net.IPv4zero},
		{name: "tcp6 wildcard", network: "tcp6", addr: &net.TCPAddr{}, wantIP: net.IPv6unspecified, wantV6: true},
		{name: "explicit IPv4", network: "tcp", addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}, wantIP: net.IPv4(127, 0, 0, 1)},
		{name: "explicit IPv6", network: "tcp", addr: &net.TCPAddr{IP: net.IPv6loopback}, wantIP: net.IPv6loopback, wantV6: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotV6 := normalizeListenTCPAddr(tt.network, tt.addr)
			if !tt.addr.IP.Equal(tt.wantIP) {
				t.Fatalf("normalized IP = %v, want %v", tt.addr.IP, tt.wantIP)
			}
			if gotV6 != tt.wantV6 {
				t.Fatalf("IPv6 = %t, want %t", gotV6, tt.wantV6)
			}
		})
	}
}

func TestRuntimeConnectRejectsResolveError(t *testing.T) {
	t.Parallel()

	rt := &Runtime{}
	if _, err := rt.Connect("tcp", "127.0.0.1:not-a-port"); err == nil {
		t.Fatal("Connect with invalid address returned nil error")
	}
}

func TestNormalizeConnectTCPAddr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		network string
		addr    *net.TCPAddr
		wantIP  net.IP
		wantV6  bool
	}{
		{name: "tcp unspecified", network: "tcp", addr: &net.TCPAddr{}, wantIP: net.IPv4zero},
		{name: "tcp4 unspecified", network: "tcp4", addr: &net.TCPAddr{}, wantIP: net.IPv4zero},
		{name: "tcp6 unspecified", network: "tcp6", addr: &net.TCPAddr{}, wantIP: net.IPv6unspecified, wantV6: true},
		{name: "explicit IPv4 unspecified", network: "tcp", addr: &net.TCPAddr{IP: net.IPv4zero}, wantIP: net.IPv4zero},
		{name: "explicit IPv6 unspecified", network: "tcp", addr: &net.TCPAddr{IP: net.IPv6unspecified}, wantIP: net.IPv6unspecified, wantV6: true},
		{name: "explicit IPv4", network: "tcp", addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}, wantIP: net.IPv4(127, 0, 0, 1)},
		{name: "explicit IPv6", network: "tcp", addr: &net.TCPAddr{IP: net.IPv6loopback}, wantIP: net.IPv6loopback, wantV6: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotV6 := normalizeConnectTCPAddr(tt.network, tt.addr)
			if !tt.addr.IP.Equal(tt.wantIP) {
				t.Fatalf("normalized IP = %v, want %v", tt.addr.IP, tt.wantIP)
			}
			if gotV6 != tt.wantV6 {
				t.Fatalf("IPv6 = %t, want %t", gotV6, tt.wantV6)
			}
		})
	}
}

func TestRuntimeConnectUnspecifiedAddressReachesSubmit(t *testing.T) {
	for _, network := range []string{"tcp", "tcp4", "tcp6"} {
		t.Run(network, func(t *testing.T) {
			var submitted *net.TCPAddr
			rt := withTestSendStorage(&Runtime{
				handler:             NoopHandler{},
				connBufs:            make(map[Conn][]byte),
				pendingConns:        make(map[Conn]struct{}),
				pendingConnectAddrs: make(map[Conn]*net.TCPAddr),
			})
			rt.connectStarter = func(conn Conn) error {
				submitted = rt.pendingConnectAddrs[conn]
				return ErrWouldBlock
			}

			_, err := rt.Connect(network, ":1")
			if errors.Is(err, uring.ErrPermission) || errors.Is(err, sock.ErrAddressFamilyNotSupported) {
				t.Skipf("socket setup unavailable: %v", err)
			}
			if !errors.Is(err, ErrWouldBlock) {
				t.Fatalf("Connect unspecified address err = %v, want ErrWouldBlock", err)
			}
			if submitted == nil || len(submitted.IP) == 0 {
				t.Fatalf("submitted address = %v, want concrete unspecified IP", submitted)
			}
		})
	}
}

func TestRuntimeRegisterTimerStopped(t *testing.T) {
	t.Parallel()

	rt := &Runtime{stopped: true}
	if _, err := rt.RegisterTimer(time.Second); !errors.Is(err, ErrClosed) {
		t.Fatalf("RegisterTimer stopped err = %v, want ErrClosed", err)
	}
}

func TestRuntimeRegisterTimerRejectsNonPositiveInterval(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		interval time.Duration
	}{
		{name: "zero", interval: 0},
		{name: "negative", interval: -time.Nanosecond},
	} {
		t.Run(tt.name, func(t *testing.T) {
			timers := newTimerState()
			rt := &Runtime{
				timers:       timers,
				pendingTimer: make(map[int]struct{}),
				timerReadStarter: func(*timerEntry) error {
					return nil
				},
			}
			t.Cleanup(timers.closeAll)

			id, err := rt.RegisterTimer(tt.interval)
			if !errors.Is(err, ErrInvalidParam) {
				t.Fatalf("RegisterTimer(%v) err = %v, want ErrInvalidParam", tt.interval, err)
			}
			if id != 0 {
				t.Fatalf("RegisterTimer(%v) id = %d, want 0", tt.interval, id)
			}
			if got := len(timers.timers); got != 0 {
				t.Fatalf("registered timers = %d, want 0", got)
			}
		})
	}
}

func TestRuntimeRegisterTimerSubmitErrorRemovesTimer(t *testing.T) {
	timers := newTimerState()
	rt := &Runtime{
		handler:      NoopHandler{},
		timers:       timers,
		pendingTimer: make(map[int]struct{}),
		timerReadStarter: func(*timerEntry) error {
			return ErrWouldBlock
		},
	}
	t.Cleanup(timers.closeAll)

	id, err := rt.RegisterTimer(time.Second)
	if !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("RegisterTimer submit err = %v, want ErrWouldBlock", err)
	}
	if id != 0 {
		t.Fatalf("RegisterTimer id = %d, want 0 on submit error", id)
	}
	if got := len(timers.timers); got != 0 {
		t.Fatalf("timer count = %d, want 0 after submit failure", got)
	}
	if got := len(rt.pendingTimer); got != 0 {
		t.Fatalf("pending timer count = %d, want 0 after submit failure cleanup", got)
	}
}

func TestRuntimeListenFDStartAcceptErrorCleansListener(t *testing.T) {
	var fds [2]int32
	if errno := zcall.Pipe2(&fds, zcall.O_CLOEXEC); errno != 0 {
		t.Fatalf("Pipe2: %v", zcall.Errno(errno))
	}
	fd := fds[0]
	t.Cleanup(func() {
		zcall.Close(uintptr(fds[0]))
		zcall.Close(uintptr(fds[1]))
	})

	handler := &runtimeListenHandler{}
	rt := &Runtime{
		handler:       handler,
		listeners:     make(map[Listener]struct{}),
		pendingAccept: make(map[Listener]struct{}),
		acceptStarter: func(Listener) error {
			return ErrWouldBlock
		},
	}

	if err := rt.ListenFD(fd); !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("ListenFD start accept err = %v, want ErrWouldBlock", err)
	}
	if got := len(rt.listeners); got != 0 {
		t.Fatalf("listeners = %d, want 0 after start accept failure", got)
	}
	if got := len(handler.listened); got != 0 {
		t.Fatalf("listened = %v, want no HandleListen on start failure", handler.listened)
	}
	flags, errno := zcall.Syscall4(iofd.SYS_FCNTL, uintptr(fd), iofd.F_GETFL, 0, 0)
	if errno != 0 {
		t.Fatalf("fcntl(F_GETFL): %v", zcall.Errno(errno))
	}
	if flags&iofd.O_NONBLOCK != 0 {
		t.Fatal("ListenFD start failure did not restore the listener's blocking mode")
	}
}

func TestRuntimeListenSetupStartAcceptErrorCleansSocket(t *testing.T) {
	handler := &runtimeListenHandler{}
	rt := &Runtime{
		handler:       handler,
		opts:          DefaultRuntimeOptions(),
		listeners:     make(map[Listener]struct{}),
		pendingAccept: make(map[Listener]struct{}),
		acceptStarter: func(Listener) error {
			return ErrWouldBlock
		},
	}

	err := rt.Listen("tcp4", "127.0.0.1:0")
	if errors.Is(err, uring.ErrPermission) {
		t.Skipf("socket setup unavailable: %v", err)
	}
	if !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("Listen start accept err = %v, want ErrWouldBlock", err)
	}
	if got := len(rt.listeners); got != 0 {
		t.Fatalf("listeners = %d, want 0 after Listen start failure", got)
	}
	if got := len(handler.listened); got != 0 {
		t.Fatalf("listened = %v, want no HandleListen on Listen failure", handler.listened)
	}
}

func TestRuntimeListenWildcardReachesAcceptArm(t *testing.T) {
	for _, network := range []string{"tcp", "tcp4", "tcp6"} {
		t.Run(network, func(t *testing.T) {
			handler := &runtimeListenHandler{}
			rt := &Runtime{
				handler:       handler,
				opts:          DefaultRuntimeOptions(),
				listeners:     make(map[Listener]struct{}),
				pendingAccept: make(map[Listener]struct{}),
				acceptStarter: func(listener Listener) error {
					if network == "tcp6" {
						fd := iofd.NewFD(listener.Fd())
						only, err := sock.GetIPv6Only(&fd)
						if err != nil || !only {
							t.Errorf("tcp6 wildcard IPV6_V6ONLY = %t, err = %v, want true", only, err)
						}
					}
					return ErrWouldBlock
				},
			}

			err := rt.Listen(network, ":0")
			if errors.Is(err, uring.ErrPermission) || errors.Is(err, sock.ErrAddressFamilyNotSupported) {
				t.Skipf("socket setup unavailable: %v", err)
			}
			if !errors.Is(err, ErrWouldBlock) {
				t.Fatalf("Listen wildcard err = %v, want ErrWouldBlock", err)
			}
		})
	}
}

func TestFatalAcceptArmErrorClosesOwnedListener(t *testing.T) {
	fd := testTCPListener(t).FD().Raw()
	handler := &runtimeCloseHandler{}
	rt := &Runtime{
		handler:       handler,
		listeners:     map[Listener]struct{}{Listener(fd): {}},
		pendingAccept: make(map[Listener]struct{}),
	}

	rt.handleAcceptArmError(context.Background(), Listener(fd), uring.ErrInvalidParam)

	if _, ok := rt.listeners[Listener(fd)]; ok {
		t.Fatal("fatal accept arm error retained listener bookkeeping")
	}
	if _, errno := zcall.Syscall4(iofd.SYS_FCNTL, uintptr(fd), iofd.F_GETFL, 0, 0); errno != uintptr(zcall.EBADF) {
		t.Fatalf("retired listener F_GETFL errno = %d, want EBADF", errno)
	}
}

func TestRuntimeConnectSubmitErrorCleansPendingState(t *testing.T) {
	rt := withTestSendStorage(&Runtime{
		handler:             NoopHandler{},
		connBufs:            make(map[Conn][]byte),
		closing:             make(map[Conn]struct{}),
		pendingConns:        make(map[Conn]struct{}),
		pendingConnectAddrs: make(map[Conn]*net.TCPAddr),
		pendingConnectRetry: make(map[Conn]struct{}),
		connectStarter: func(Conn) error {
			return ErrWouldBlock
		},
	})

	_, err := rt.Connect("tcp4", "127.0.0.1:1")
	if errors.Is(err, uring.ErrPermission) {
		t.Skipf("socket setup unavailable: %v", err)
	}
	if !errors.Is(err, ErrWouldBlock) {
		t.Fatalf("Connect submit err = %v, want ErrWouldBlock", err)
	}
	if got := len(rt.connBufs); got != 0 {
		t.Fatalf("connBufs = %d, want 0 after connect submit failure", got)
	}
	if got := len(rt.pendingConns); got != 0 {
		t.Fatalf("pendingConns = %d, want 0 after connect submit failure", got)
	}
	if got := len(rt.pendingConnectAddrs); got != 0 {
		t.Fatalf("pendingConnectAddrs = %d, want 0 after connect submit failure", got)
	}
	if got := len(rt.pendingConnectRetry); got != 0 {
		t.Fatalf("pendingConnectRetry = %d, want 0 after connect submit failure", got)
	}
}

func TestRuntimeRegisterTimerSuccessWithStarter(t *testing.T) {
	timers := newTimerState()
	calls := 0
	rt := &Runtime{
		handler:      NoopHandler{},
		timers:       timers,
		pendingTimer: make(map[int]struct{}),
		timerReadStarter: func(*timerEntry) error {
			calls++
			return nil
		},
	}
	t.Cleanup(timers.closeAll)

	id, err := rt.RegisterTimer(time.Second)
	if err != nil {
		t.Fatalf("RegisterTimer: %v", err)
	}
	if id == 0 {
		t.Fatal("RegisterTimer id = 0, want non-zero timer id")
	}
	if calls != 1 {
		t.Fatalf("timer read starter calls = %d, want 1", calls)
	}
	if _, ok := timers.timers[id]; !ok {
		t.Fatal("timer should remain registered after successful submit hook")
	}
}

// Pending connects, accepts and timer reads share ordinary capacity.
// The order of keys within each map is deliberately unspecified.
func pendingRouteArms(n int, post func(byte, int) error) *Runtime {
	rt := &Runtime{
		handler:             NoopHandler{},
		backend:             &Backend{},
		opts:                RuntimeOptions{MaxPendingSends: 1, MaxPendingSendBytes: 1},
		connBufs:            make(map[Conn][]byte),
		closing:             make(map[Conn]struct{}),
		pendingConns:        make(map[Conn]struct{}),
		pendingConnectRetry: make(map[Conn]struct{}),
		listeners:           make(map[Listener]struct{}),
		pendingAccept:       make(map[Listener]struct{}),
		timers:              newTimerState(),
		pendingTimer:        make(map[int]struct{}),
		connectStarter:      func(c Conn) error { return post('C', int(c)) },
		acceptStarter:       func(l Listener) error { return post('A', int(l)) },
		timerReadStarter:    func(e *timerEntry) error { return post('T', e.id) },
	}
	for i := range n {
		c, l, id := Conn(n+i), Listener(2*n+i), i+1
		rt.openConn(c)
		rt.pendingConns[c] = struct{}{}
		rt.pendingConnectRetry[c] = struct{}{}
		rt.listeners[l] = struct{}{}
		rt.pendingAccept[l] = struct{}{}
		rt.timers.timers[id] = &timerEntry{id: id}
		rt.pendingTimer[id] = struct{}{}
	}
	return rt
}

func TestRuntimeRetryStopsAtFirstRefusal(t *testing.T) {
	const order = "SSCCRRAATT"
	blocked := errors.Join(ErrWouldBlock)
	for cut := range len(order) {
		var attempts []byte
		type arm struct {
			kind byte
			id   int
		}
		posted := make(map[arm]bool)
		post := func(kind byte, id int) error {
			attempts = append(attempts, kind)
			if len(attempts) == cut+1 {
				return blocked
			}
			a := arm{kind, id}
			if posted[a] {
				t.Fatalf("cut %d repeated %c%d", cut, kind, id)
			}
			posted[a] = true
			return nil
		}
		rt := pendingRouteArms(2, post)
		rt.ctx = t.Context()
		rt.sendStarter = func(Conn) error { return ErrWouldBlock }
		for c := range Conn(2) {
			rt.openConn(c)
			if err := rt.Send(c, []byte{1}); err != ErrWouldBlock {
				t.Fatalf("Send(%d) = %v", c, err)
			}
			rt.handleRecvArmError(rt.ctx, c, rt.startRecv(c, rt.sends[c]))
		}
		rt.sendStarter = func(c Conn) error { return post('S', int(c)) }
		rt.recvStarter = func(c Conn) error { return post('R', int(c)) }

		var want error
		if cut == 0 {
			want = ErrWouldBlock
		}
		if err := rt.Poll(); err != want || string(attempts) != order[:cut+1] {
			t.Fatalf("cut %d Poll=%v, attempts %q", cut, err, attempts)
		}
		// The second pass must post the refused arm and every unvisited
		// arm exactly once, even if a map iteration starts elsewhere.
		if err := rt.Poll(); err != nil || string(attempts[cut+1:]) != order[cut:] || len(posted) != len(order) {
			t.Fatalf("cut %d Poll=%v, attempts %q, posted %v", cut, err, attempts, posted)
		}
		if err := rt.Poll(); err != ErrWouldBlock || len(attempts) != len(order)+1 || len(rt.pendingConns) != 2 {
			t.Fatalf("cut %d replayed a post or lost an outstanding connect", cut)
		}
	}
}

func TestRuntimeRetryTerminalCallback(t *testing.T) {
	for _, stop := range []bool{false, true} {
		var later []byte
		rt := pendingRouteArms(1, func(kind byte, _ int) error {
			if kind == 'C' {
				return ErrNotConnected
			}
			later = append(later, kind)
			return nil
		})
		rt.closeStarter = func(Conn) error { return nil }
		called := false
		rt.handler = &reentrantSendHandler{failed: func() {
			if len(rt.pendingConnectRetry) != 0 || len(rt.pendingConns) != 0 {
				t.Fatal("failed connect still pending during callback")
			}
			called = true
			if stop {
				rt.Stop()
			}
		}}
		rt.dispatchActive = true
		if !rt.flushPendingWork(t.Context()) || !called || rt.stopRequested != stop ||
			(stop && len(later) != 0) || (!stop && string(later) != "AT") {
			t.Fatalf("stop %t, callback %t, later attempts %q", stop, called, later)
		}
	}
}

func TestRuntimeHandleConnectWouldBlockTerminalSubmitFailure(t *testing.T) {
	t.Parallel()

	const conn = Conn(313)
	errSentinel := errors.New("connect retry failed")
	handler := &runtimeFailureHandler{}
	rt := withTestSendStorage(&Runtime{
		handler: handler,
		connBufs: map[Conn][]byte{
			conn: nil,
		},
		closing:             make(map[Conn]struct{}),
		pendingConns:        map[Conn]struct{}{conn: {}},
		pendingConnectAddrs: map[Conn]*net.TCPAddr{conn: {IP: net.IPv4(127, 0, 0, 1), Port: 80}},
		pendingConnectRetry: map[Conn]struct{}{conn: {}},
		connectStarter: func(Conn) error {
			return errSentinel
		},
		closeStarter: func(Conn) error { return nil },
	})

	rt.handleConnectWouldBlock(context.Background(), conn)

	if _, ok := rt.pendingConns[conn]; ok {
		t.Fatal("terminal connect retry failure should clear pending connect marker")
	}
	if _, ok := rt.pendingConnectAddrs[conn]; ok {
		t.Fatal("terminal connect retry failure should clear address witness")
	}
	if _, ok := rt.pendingConnectRetry[conn]; ok {
		t.Fatal("terminal connect retry failure should clear retry marker")
	}
	if len(handler.errors) != 1 || handler.errors[0] != errSentinel {
		t.Fatalf("errors = %v, want [%v]", handler.errors, errSentinel)
	}
	if len(handler.disconnected) != 1 || handler.disconnected[0] != conn {
		t.Fatalf("disconnects = %v, want [%d]", handler.disconnected, conn)
	}
}

func TestRuntimeHandleRecvArmTerminalFailureReportsAndDisconnects(t *testing.T) {
	t.Parallel()

	const conn = Conn(314)
	errSentinel := errors.New("recv arm failed")
	handler := &runtimeFailureHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:      handler,
		connBufs:     map[Conn][]byte{conn: nil},
		closing:      make(map[Conn]struct{}),
		closeStarter: func(Conn) error { return nil },
	})

	rt.handleRecvArmError(context.Background(), conn, errSentinel)

	if len(handler.errors) != 1 || handler.errors[0] != errSentinel {
		t.Fatalf("errors = %v, want [%v]", handler.errors, errSentinel)
	}
	if len(handler.disconnected) != 1 || handler.disconnected[0] != conn {
		t.Fatalf("disconnects = %v, want [%d]", handler.disconnected, conn)
	}
}

func TestRuntimeHandleTimerReadArmTerminalFailureRemovesTimer(t *testing.T) {
	timers := newTimerState()
	id, entry, err := timers.register(time.Second)
	if err != nil {
		t.Skipf("timerfd unavailable: %v", err)
	}
	t.Cleanup(timers.closeAll)

	errSentinel := errors.New("timer read arm failed")
	handler := &runtimeCloseHandler{}
	rt := &Runtime{
		handler:      handler,
		timers:       timers,
		routes:       newTokenRouteTable[runtimeCompletionRoute](),
		pendingTimer: map[int]struct{}{id: {}},
	}

	rt.handleTimerReadArmError(context.Background(), entry, errSentinel)

	if _, ok := timers.timers[id]; ok {
		t.Fatal("terminal timer read arm failure should remove timer")
	}
	if _, ok := rt.pendingTimer[id]; ok {
		t.Fatal("terminal timer read arm failure should clear pending timer marker")
	}
	if len(handler.errors) != 1 || handler.errors[0] != errSentinel {
		t.Fatalf("errors = %v, want [%v]", handler.errors, errSentinel)
	}
}

func TestRuntimeFlushPendingRouteArmsDropsStaleMarkers(t *testing.T) {
	t.Parallel()

	const (
		closingConn = Conn(305)
		missingConn = Conn(306)
		listener    = Listener(308)
		timerID     = 309
	)
	rt := withTestSendStorage(&Runtime{
		handler:             NoopHandler{},
		closing:             map[Conn]struct{}{closingConn: {}},
		pendingConnectRetry: map[Conn]struct{}{closingConn: {}, missingConn: {}},
		listeners:           make(map[Listener]struct{}),
		pendingAccept:       map[Listener]struct{}{listener: {}},
		timers:              &timerState{timers: make(map[int]*timerEntry)},
		pendingTimer:        map[int]struct{}{timerID: {}},
	})

	rt.flushPendingWork(context.Background())

	if got := len(rt.pendingConnectRetry); got != 0 {
		t.Fatalf("pendingConnectRetry = %d, want 0 stale markers", got)
	}
	if got := len(rt.pendingAccept); got != 0 {
		t.Fatalf("pendingAccept = %d, want 0 stale markers", got)
	}
	if got := len(rt.pendingTimer); got != 0 {
		t.Fatalf("pendingTimer = %d, want 0 stale markers", got)
	}
}

func TestRuntimeOnSendReportsErrorWithoutState(t *testing.T) {
	t.Parallel()

	const conn = Conn(310)
	handler := &runtimeSendHandler{}
	rt := &Runtime{
		handler: handler,
		closing: make(map[Conn]struct{}),
		sends:   make(map[Conn]*connSendState),
	}

	rt.onSend(context.Background(), &uring.CQEView{Res: -int32(zcall.EINVAL)}, int32(conn))

	if len(handler.errors) != 1 {
		t.Fatalf("errors = %v, want one terminal send error", handler.errors)
	}
	if len(handler.disconnected) != 0 {
		t.Fatalf("disconnects = %v, want none without open conn state", handler.disconnected)
	}
}

func TestRuntimeOnSendFullCompletionDeliversWritten(t *testing.T) {
	t.Parallel()

	const conn = Conn(311)
	handler := &runtimeSendHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		connBufs: map[Conn][]byte{conn: nil},
		closing:  make(map[Conn]struct{}),
		sends: map[Conn]*connSendState{
			conn: testSendState("hello"),
		},
	})

	rt.onSend(context.Background(), &uring.CQEView{Res: 5}, int32(conn))

	if rt.sends[conn].items != 0 {
		t.Fatal("completed send should return its reusable storage")
	}
	if len(handler.written) != 1 || handler.written[0] != 5 {
		t.Fatalf("written = %v, want [5]", handler.written)
	}
}

func TestRuntimeOnSendAfterStopRetainsQueuedSuccessorForShutdown(t *testing.T) {
	t.Parallel()

	const conn = Conn(313)
	handler := &runtimeSendHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		stopped:  true,
		connBufs: map[Conn][]byte{conn: nil},
		closing:  make(map[Conn]struct{}),
		sends: map[Conn]*connSendState{
			conn: testSendState("hello", "next"),
		},
	})

	rt.onSend(context.Background(), &uring.CQEView{Res: 5}, int32(conn))

	if state := rt.sends[conn]; state == nil || state.items != 1 || string(state.remaining()) != "next" {
		t.Fatal("stop should leave queued successor for shutdown without submitting it")
	}
	if len(handler.written) != 1 || handler.written[0] != 5 {
		t.Fatalf("written = %v, want [5]", handler.written)
	}
	if len(handler.errors) != 0 {
		t.Fatalf("errors = %v, want none", handler.errors)
	}
	if len(handler.disconnected) != 0 {
		t.Fatalf("disconnects = %v, want none", handler.disconnected)
	}
}

func TestRuntimeOnSendZeroResultClearsCurrentWithoutOpenConn(t *testing.T) {
	t.Parallel()

	const conn = Conn(312)
	handler := &runtimeSendHandler{}
	rt := &Runtime{
		handler: handler,
		closing: make(map[Conn]struct{}),
		sends: map[Conn]*connSendState{
			conn: testSendState("hello"),
		},
	}

	rt.onSend(context.Background(), &uring.CQEView{Res: 0}, int32(conn))

	if _, ok := rt.sends[conn]; ok {
		t.Fatal("zero-result send failure should clear send state")
	}
	if len(handler.errors) != 0 {
		t.Fatalf("errors = %v, want none for nil failSend error", handler.errors)
	}
	if len(handler.disconnected) != 0 {
		t.Fatalf("disconnects = %v, want none without open conn state", handler.disconnected)
	}
}

func TestRuntimeDrainReturnsWhenNoRoutesRemain(t *testing.T) {
	handler := &runtimeCloseHandler{}
	rt := newInternalTestRuntime(t, handler)

	if err := rt.Shutdown(); err != nil {
		t.Fatal(err)
	}

	if len(handler.errors) != 0 {
		t.Fatalf("drain errors = %v, want none", handler.errors)
	}
}

func TestRuntimeSubmitDrainCancelsRemembersCancelRoute(t *testing.T) {
	handler := &runtimeCloseHandler{}
	rt := newInternalTestRuntime(t, handler)

	const original = takt.Token(123)
	rt.rememberRoute(original, runtimeRouteRecv, 44)

	if submitted, err := rt.submitDrainCancels(); !submitted || err != nil {
		t.Fatalf("new drain cancel = %v, %v", submitted, err)
	}
	if submitted, err := rt.submitDrainCancels(); submitted || err != nil {
		t.Fatalf("existing drain cancel = %v, %v", submitted, err)
	}

	target, ok := rt.routes.Load(original)
	if !ok || target.cancelPeer == 0 {
		t.Fatal("submitDrainCancels should record the accepted cancel on its target")
	}
	if control, ok := rt.routes.Load(target.cancelPeer); !ok || control.kind != runtimeRouteCancel || control.cancelPeer != original {
		t.Fatal("submitDrainCancels should record the target on its cancel")
	}
	if len(handler.errors) != 0 {
		t.Fatalf("submitDrainCancels errors = %v, want none", handler.errors)
	}

	rt.routes.Clear()
}

func TestSubmitDrainCancelsFailureDoesNotPoisonRetry(t *testing.T) {
	t.Parallel()

	const (
		targetTok = takt.Token(201)
		cancelTok = takt.Token(202)
	)
	handler := &runtimeCloseHandler{}
	attempts := 0
	rt := &Runtime{
		handler: handler,
		routes:  testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{targetTok: {kind: runtimeRouteRecv, fd: 17}}),
		cancelStarter: func(target takt.Token) (takt.Token, error) {
			attempts++
			if attempts == 1 {
				return 0, ErrInvalidParam
			}
			return cancelTok, nil
		},
	}

	if submitted, err := rt.submitDrainCancels(); submitted || err != ErrInvalidParam {
		t.Fatalf("failed drain cancel = %v, %v", submitted, err)
	}
	if target, ok := rt.routes.Load(targetTok); !ok || target.cancelPeer != 0 {
		t.Fatal("failed cancellation must not poison a later Stop retry")
	}
	if submitted, err := rt.submitDrainCancels(); !submitted || err != nil {
		t.Fatalf("retried drain cancel = %v, %v", submitted, err)
	}
	if target, ok := rt.routes.Load(targetTok); !ok || target.cancelPeer != cancelTok {
		t.Fatal("successful cancellation should mark the target")
	}
	if _, ok := rt.routes.Load(cancelTok); !ok {
		t.Fatal("successful cancellation should remember its completion route")
	}
}

func TestCloseFallbackReturnsNilAfterSynchronousClose(t *testing.T) {
	handler := &runtimeCloseHandler{}
	rt, err := NewRuntime(handler, DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	exhaustExtSQEs(t, rt)

	const conn = Conn(123456791)
	rt.connBufs[conn] = nil

	if err := rt.Close(conn); err != nil {
		t.Fatalf("Close fallback: err = %v, want nil", err)
	}
	if _, ok := rt.closing[conn]; ok {
		t.Fatal("synchronous close fallback should clear closing state")
	}
	if len(handler.disconnected) != 1 || handler.disconnected[0] != conn {
		t.Fatalf("disconnected = %v, want [%d]", handler.disconnected, conn)
	}
	if len(handler.closed) != 1 || handler.closed[0] != int32(conn) {
		t.Fatalf("closed = %v, want [%d]", handler.closed, conn)
	}
}

func TestCloseRetainsDescriptorAndReadSlotUntilTargetCompletion(t *testing.T) {
	t.Parallel()

	const (
		conn      = Conn(-1)
		nextConn  = Conn(-2)
		targetTok = takt.Token(41)
		cancelTok = takt.Token(42)
	)
	handler := &runtimeCloseHandler{}
	readPool := NewReadPool(1, TierSmall)
	if idx := readPool.Acquire(conn); idx < 0 {
		t.Fatal("Acquire(conn) = -1, want pooled slot")
	}
	rt := withTestSendStorage(&Runtime{
		handler:             handler,
		routes:              testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{targetTok: {kind: runtimeRouteRecv, fd: int32(conn)}}),
		connBufs:            map[Conn][]byte{conn: readPool.Buffer(conn)},
		closing:             make(map[Conn]struct{}),
		sends:               make(map[Conn]*connSendState),
		readPool:            readPool,
		pendingConns:        make(map[Conn]struct{}),
		pendingConnectAddrs: make(map[Conn]*net.TCPAddr),
		pendingConnectRetry: make(map[Conn]struct{}),
		cancelStarter: func(target takt.Token) (takt.Token, error) {
			if target != targetTok {
				t.Fatalf("cancel target = %d, want %d", target, targetTok)
			}
			return cancelTok, nil
		},
	})
	rt.sends[conn].receiving = inputInFlight

	if err := rt.Close(conn); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, ok := rt.closing[conn]; !ok {
		t.Fatal("connection should remain retiring while receive target is live")
	}
	if len(handler.closed) != 0 {
		t.Fatalf("closed = %v, want none before target completion", handler.closed)
	}
	if idx := readPool.Acquire(nextConn); idx >= 0 {
		t.Fatalf("Acquire(nextConn) = %d, want no reuse before target completion", idx)
	}

	rt.handleExtCQE(context.Background(), tokenExtCQE(cancelTok, 0, 0))
	if len(handler.closed) != 0 {
		t.Fatalf("closed = %v, cancellation CQE alone must not close descriptor", handler.closed)
	}
	if _, ok := rt.routes.Load(targetTok); !ok {
		t.Fatal("cancellation CQE must not consume the target route")
	}

	rt.handleExtCQE(context.Background(), tokenExtCQE(targetTok, -int32(zcall.ECANCELED), 0))
	if _, ok := rt.closing[conn]; ok {
		t.Fatal("target completion should finish connection retirement")
	}
	if len(handler.closed) != 1 || handler.closed[0] != int32(conn) {
		t.Fatalf("closed = %v, want [%d]", handler.closed, conn)
	}
	if idx := readPool.Acquire(nextConn); idx < 0 {
		t.Fatal("read slot should become reusable after target completion")
	}
}

func TestStopListenerRetainsDescriptorUntilAcceptTargetCompletion(t *testing.T) {
	t.Parallel()

	const (
		listener  = Listener(-1)
		targetTok = takt.Token(51)
		cancelTok = takt.Token(52)
	)
	handler := &runtimeCloseHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:             handler,
		stopped:             true,
		listeners:           map[Listener]struct{}{listener: {}},
		pendingAccept:       make(map[Listener]struct{}),
		routes:              testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{targetTok: {kind: runtimeRouteAccept, fd: int32(listener)}}),
		connBufs:            make(map[Conn][]byte),
		closing:             make(map[Conn]struct{}),
		pendingConns:        make(map[Conn]struct{}),
		pendingConnectAddrs: make(map[Conn]*net.TCPAddr),
		pendingConnectRetry: make(map[Conn]struct{}),
		sends:               make(map[Conn]*connSendState),
		cancelStarter: func(target takt.Token) (takt.Token, error) {
			if target != targetTok {
				t.Fatalf("cancel target = %d, want %d", target, targetTok)
			}
			return cancelTok, nil
		},
	})

	rt.closeListeners(context.Background())
	if _, ok := rt.listeners[listener]; !ok {
		t.Fatal("listener must remain owned while accept target is live")
	}

	rt.handleExtCQE(context.Background(), tokenExtCQE(cancelTok, 0, 0))
	if _, ok := rt.listeners[listener]; !ok {
		t.Fatal("cancellation CQE alone must not retire listener")
	}

	rt.handleExtCQE(context.Background(), tokenExtCQE(targetTok, -int32(zcall.ECANCELED), 0))
	if _, ok := rt.listeners[listener]; ok {
		t.Fatal("terminal accept target should retire listener")
	}
	if len(handler.errors) != 0 {
		t.Fatalf("expected shutdown cancellation should not report errors: %v", handler.errors)
	}
}

func TestShutdownRetainsOwnershipAfterCancelSubmissionFailureAndCanRetry(t *testing.T) {
	const (
		conn      = Conn(-1)
		targetTok = takt.Token(61)
	)
	handler := &runtimeCloseHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		routes:   newTokenRouteTable[runtimeCompletionRoute](),
		connBufs: map[Conn][]byte{conn: {0}},
		closing:  make(map[Conn]struct{}),
		sends:    make(map[Conn]*connSendState),
	})
	rt.sends[conn].receiving = inputInFlight
	rt.rememberRoute(targetTok, runtimeRouteRecv, int32(conn))
	rt.cancelStarter = func(takt.Token) (takt.Token, error) {
		return 0, ErrInvalidParam
	}

	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := rt.Shutdown(); !errors.Is(err, ErrDrainTimeout) {
		t.Fatalf("first Shutdown error = %v, want ErrDrainTimeout", err)
	}
	if err := rt.Poll(); err != ErrClosed {
		t.Fatalf("Poll after explicit shutdown timeout = %v", err)
	}

	if rt.stopComplete {
		t.Fatal("failed target cancellation must not complete Shutdown")
	}
	if _, ok := rt.closing[conn]; !ok {
		t.Fatal("incomplete Shutdown must retain connection ownership")
	}
	if target, ok := rt.routes.Load(targetTok); !ok || target.cancelPeer != 0 {
		t.Fatal("failed cancellation must remain retryable")
	}
	if world := rt.snapshotWorld(); !world.Stopping || !RuntimeWorldValid(world) {
		t.Fatalf("incomplete Shutdown world = %#v, want valid Stopping state", world)
	}

	// Model the terminal target completion, then retry the retained shutdown.
	rt.routes.Delete(targetTok)
	if err := rt.Shutdown(); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}

	if !rt.stopComplete {
		t.Fatal("later Shutdown should complete after the target settles")
	}
	if world := rt.snapshotWorld(); !world.Stopped || !RuntimeWorldValid(world) {
		t.Fatalf("completed Shutdown world = %#v, want valid Stopped state", world)
	}
}

type runtimeReentrantShutdownHandler struct {
	NoopHandler
	rt              *Runtime
	dataCalls       int
	stopCalls       int
	dataShutdownErr error
	stopShutdownErr error
}

func (h *runtimeReentrantShutdownHandler) HandleData(context.Context, Conn, []byte) {
	h.dataCalls++
	h.dataShutdownErr = h.rt.Shutdown()
}

func (h *runtimeReentrantShutdownHandler) HandleStop(context.Context) {
	h.stopCalls++
	h.stopShutdownErr = h.rt.Shutdown()
}

func TestHandlerShutdownDefersToPollBoundary(t *testing.T) {
	t.Parallel()

	const (
		conn = Conn(-1)
		tok  = takt.Token(62)
	)
	handler := &runtimeReentrantShutdownHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:        handler,
		routes:         testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{tok: {kind: runtimeRouteRecv, fd: int32(conn)}}),
		connBufs:       map[Conn][]byte{conn: {'x'}},
		closing:        make(map[Conn]struct{}),
		ctx:            context.Background(),
		dispatchActive: true,
	})
	rt.sends[conn].receiving = inputInFlight
	handler.rt = rt

	rt.handleExtCQE(rt.ctx, tokenExtCQE(tok, 1, 0))

	if handler.dataCalls != 1 {
		t.Fatalf("HandleData calls = %d, want 1", handler.dataCalls)
	}
	if !errors.Is(handler.dataShutdownErr, ErrWouldBlock) {
		t.Fatalf("handler Shutdown err = %v, want ErrWouldBlock", handler.dataShutdownErr)
	}
	if !rt.stopRequested || rt.stopped || rt.stopComplete {
		t.Fatalf("deferred stop state = requested:%t stopped:%t complete:%t", rt.stopRequested, rt.stopped, rt.stopComplete)
	}
	if world := rt.snapshotWorld(); !world.Stopping || !RuntimeWorldValid(world) {
		t.Fatalf("deferred Shutdown world = %#v, want valid Stopping state", world)
	}

	if err := rt.finishDispatch(nil); err != nil {
		t.Fatalf("finishDispatch: %v", err)
	}
	if rt.dispatchActive || rt.stopRequested || !rt.stopped || !rt.stopComplete {
		t.Fatalf("terminal stop state = dispatch:%t requested:%t stopped:%t complete:%t", rt.dispatchActive, rt.stopRequested, rt.stopped, rt.stopComplete)
	}
	if handler.stopCalls != 1 {
		t.Fatalf("HandleStop calls = %d, want 1", handler.stopCalls)
	}
	if !errors.Is(handler.stopShutdownErr, ErrWouldBlock) {
		t.Fatalf("recursive Shutdown err = %v, want ErrWouldBlock", handler.stopShutdownErr)
	}
}

func TestRetainRuntimeOnIncompleteShutdown(t *testing.T) {
	rt := &Runtime{}
	cause := errors.Join(context.Canceled, ErrDrainTimeout)
	err := retainRuntimeOnIncompleteShutdown(rt, cause)
	var shutdownErr *ShutdownError
	if !errors.As(err, &shutdownErr) {
		t.Fatalf("error = %T, want *ShutdownError", err)
	}
	if shutdownErr.Runtime != rt || !errors.Is(shutdownErr, context.Canceled) || !errors.Is(shutdownErr, ErrDrainTimeout) {
		t.Fatalf("shutdown error = %#v, want retained runtime and joined causes", shutdownErr)
	}

	rt.stopComplete = true
	if got := retainRuntimeOnIncompleteShutdown(rt, cause); got != cause {
		t.Fatalf("completed shutdown error = %v, want original cause", got)
	}
}

func TestCloseListenersClearsListenerAndPendingAccept(t *testing.T) {
	t.Parallel()

	const listener = Listener(-1)
	handler := &runtimeCloseHandler{}
	rt := &Runtime{
		handler:       handler,
		listeners:     map[Listener]struct{}{listener: {}},
		pendingAccept: map[Listener]struct{}{listener: {}},
	}

	rt.closeListeners(context.Background())

	if got := len(rt.listeners); got != 0 {
		t.Fatalf("listeners length = %d, want 0", got)
	}
	if got := len(rt.pendingAccept); got != 0 {
		t.Fatalf("pendingAccept length = %d, want 0", got)
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("errors = %v, want none for EBADF listener cleanup", handler.errors)
	}
}

func TestSubmitDrainCancelsWouldBlockPreservesRoutes(t *testing.T) {
	handler := &runtimeCloseHandler{}
	rt, err := NewRuntime(handler, DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	exhaustExtSQEs(t, rt)

	const (
		targetTok  = takt.Token(31)
		alreadyTok = takt.Token(33)
	)
	// Keep the private cancel in flight while the ordinary pool is exhausted.
	cancelTok, err := rt.submitCancel(alreadyTok)
	if err != nil {
		t.Fatal(err)
	}
	rt.routes = testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{
		targetTok:  {kind: runtimeRouteRecv, fd: 41},
		cancelTok:  {kind: runtimeRouteCancel, fd: 42, cancelPeer: alreadyTok},
		alreadyTok: {kind: runtimeRouteSend, fd: 42, cancelPeer: cancelTok},
	})
	defer rt.routes.Delete(targetTok)
	defer rt.routes.Delete(alreadyTok)

	if submitted, err := rt.submitDrainCancels(); submitted || err != nil {
		t.Fatalf("refused drain cancel = %v, %v", submitted, err)
	}

	if target, ok := rt.routes.Load(targetTok); !ok || target.cancelPeer != 0 {
		t.Fatal("ErrWouldBlock should leave the original target eligible for cancellation")
	}
	if control, ok := rt.routes.Load(cancelTok); !ok || control.cancelPeer != alreadyTok {
		t.Fatal("existing cancel route should be skipped and preserved")
	}
	if target, ok := rt.routes.Load(alreadyTok); !ok || target.cancelPeer != cancelTok {
		t.Fatal("pre-cancelled target should retain its cancel token")
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("errors = %v, want none for ErrWouldBlock drain cancel", handler.errors)
	}
}

func TestHandleExtCQEAcceptKeepsRouteWhileMore(t *testing.T) {
	t.Parallel()

	const (
		listener = Listener(7)
		conn     = Conn(41)
		tok      = takt.Token(2)
		cancel   = takt.Token(3)
	)
	rearms := 0
	rt := withTestSendStorage(&Runtime{
		handler: NoopHandler{},
		routes: testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{
			tok:    {kind: runtimeRouteAccept, fd: int32(listener), cancelPeer: cancel},
			cancel: {kind: runtimeRouteCancel, fd: int32(listener), cancelPeer: tok},
		}),
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
		acceptStarter: func(Listener) error {
			rearms++
			return nil
		},
		recvStarter: func(Conn) error { return nil },
	})

	rt.handleExtCQE(context.Background(), tokenExtCQE(tok, int32(conn), uring.IORING_CQE_F_MORE))

	if target, ok := rt.routes.Load(tok); !ok || target.cancelPeer != cancel {
		t.Fatal("multishot accept route should remain live while MORE is set")
	}
	if control, ok := rt.routes.Load(cancel); !ok || control.retiredTarget != nil {
		t.Fatal("a nonterminal accept must keep its own context")
	}
	if _, ok := rt.connBufs[conn]; !ok {
		t.Fatal("accept completion should register the new connection")
	}
	if rearms != 0 {
		t.Fatalf("rearms = %d, want 0 while multishot subscription remains live", rearms)
	}
}

type runtimeShutdownDisconnectHandler struct {
	NoopHandler
	disconnects int
}

func (h *runtimeShutdownDisconnectHandler) HandleDisconnect(context.Context, Conn) {
	h.disconnects++
}

func TestCloseOpenConnectionsDeliversDisconnectCleanup(t *testing.T) {
	t.Parallel()

	const conn = Conn(123456)

	ctxMap := NewConnContextMap()
	base := &runtimeShutdownDisconnectHandler{}
	handler := Apply(base, WithConnContext(ctxMap))
	handler.HandleAccept(context.Background(), conn, 7)

	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		connBufs: map[Conn][]byte{conn: nil},
		closing:  make(map[Conn]struct{}),
	})

	rt.closeOpenConnections(context.Background())

	if got := base.disconnects; got != 1 {
		t.Fatalf("disconnect count = %d, want 1", got)
	}
	if got := ctxMap.Len(); got != 0 {
		t.Fatalf("ConnContextMap.Len() = %d, want 0 after shutdown cleanup", got)
	}
	if got := len(rt.connBufs); got != 0 {
		t.Fatalf("len(connBufs) = %d, want 0", got)
	}
	if got := len(rt.closing); got != 0 {
		t.Fatalf("len(closing) = %d, want 0", got)
	}
}

func TestCloseOpenConnectionsReleasesReadPoolSlotWhileReadPending(t *testing.T) {
	t.Parallel()

	const conn = Conn(123457)
	readPool := NewReadPool(1, TierSmall)
	if idx := readPool.Acquire(conn); idx < 0 {
		t.Fatal("Acquire(conn) = -1, want pooled slot")
	}

	rt := withTestSendStorage(&Runtime{
		handler:  NoopHandler{},
		connBufs: map[Conn][]byte{conn: readPool.Buffer(conn)},
		closing:  make(map[Conn]struct{}),
		readPool: readPool,
	})
	rt.sends[conn].receiving = inputInFlight

	rt.closeOpenConnections(context.Background())

	if _, ok := readPool.inFlight[conn]; ok {
		t.Fatal("readPool.inFlight still owns conn after forced shutdown cleanup")
	}
	const next = Conn(123458)
	if idx := readPool.Acquire(next); idx < 0 {
		t.Fatal("Acquire(next) = -1, want released pooled slot")
	}
}

type timerRemovingHandler struct {
	NoopHandler
	rt *Runtime
}

func (h *timerRemovingHandler) HandleTicked(ctx context.Context, id int, at time.Time) bool {
	h.rt.RemoveTimer(id)
	return true
}

func TestOnTimerReadSkipsResubmitAfterRemove(t *testing.T) {
	timerState := newTimerState()
	id, entry, err := timerState.register(time.Second)
	if err != nil {
		t.Fatalf("register timer: %v", err)
	}
	defer timerState.remove(id)

	handler := &timerRemovingHandler{}
	rt := &Runtime{
		handler: handler,
		timers:  timerState,
	}
	handler.rt = rt

	rt.onTimerRead(context.Background(), nil, entry.fd.Raw())

	if _, ok := timerState.timers[id]; ok {
		t.Fatal("timer should remain removed after HandleTicked removes it")
	}
}

func TestRemoveTimerRetainsTimerUntilTargetCompletion(t *testing.T) {
	timers := newTimerState()
	t.Cleanup(timers.closeAll)
	id, entry, err := timers.register(time.Second)
	if err != nil {
		t.Skipf("timerfd unavailable: %v", err)
	}
	otherID, otherEntry, err := timers.register(2 * time.Second)
	if err != nil {
		t.Skipf("second timerfd unavailable: %v", err)
	}

	const (
		tok       = takt.Token(11)
		otherTok  = takt.Token(12)
		cancelTok = takt.Token(13)
	)
	rt := &Runtime{
		handler: NoopHandler{},
		timers:  timers,
		routes: testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{
			tok:      {kind: runtimeRouteTimerRead, fd: entry.fd.Raw()},
			otherTok: {kind: runtimeRouteTimerRead, fd: otherEntry.fd.Raw()},
		}),
		retiringTimers: make(map[int]struct{}),
		cancelStarter: func(target takt.Token) (takt.Token, error) {
			if target != tok {
				t.Fatalf("cancel target = %d, want %d", target, tok)
			}
			return cancelTok, nil
		},
	}

	rt.RemoveTimer(id)

	if _, ok := timers.timers[id]; !ok {
		t.Fatal("timer must remain owned while its read target is live")
	}
	if _, ok := rt.routes.Load(tok); !ok {
		t.Fatal("timer read route must remain until its target completion")
	}
	if _, ok := rt.routes.Load(cancelTok); !ok {
		t.Fatal("RemoveTimer should route the cancellation completion")
	}
	if !rt.isTimerRetiring(id) {
		t.Fatal("timer should be marked retiring until target completion")
	}
	if _, ok := timers.timers[otherID]; !ok {
		t.Fatal("unrelated timer should remain registered")
	}
	if _, ok := rt.routes.Load(otherTok); !ok {
		t.Fatal("unrelated timer route should remain registered")
	}

	targetCQE := tokenExtCQE(tok, -int32(zcall.ECANCELED), 0)
	rt.handleExtCQE(t.Context(), targetCQE)

	if _, ok := timers.timers[id]; ok {
		t.Fatal("timer should close after its target completion is observed")
	}
	if _, ok := rt.routes.Load(tok); ok {
		t.Fatal("terminal timer target route should be consumed")
	}
	if rt.isTimerRetiring(id) {
		t.Fatal("terminal timer target should clear retirement state")
	}
	if control, ok := rt.routes.Load(cancelTok); !ok || control.retiredTarget != targetCQE.Ext {
		t.Fatal("late timer cancellation should still hold the target token")
	}
	rt.handleExtCQE(t.Context(), tokenExtCQE(cancelTok, 0, 0))
	if _, ok := rt.routes.Load(cancelTok); ok || rt.routes.Len() != 1 {
		t.Fatal("only the unrelated timer route should remain")
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("snapshot after timer retirement should remain valid: %#v", world)
	}
}

type timerErrorHandler struct {
	NoopHandler
	errors []error
	ticks  int
}

func (h *timerErrorHandler) HandleTicked(context.Context, int, time.Time) bool {
	h.ticks++
	return true
}

func (h *timerErrorHandler) HandleError(ctx context.Context, err error) {
	h.errors = append(h.errors, err)
}

type routeArmWouldBlockHandler struct {
	NoopHandler
	accepted     []Conn
	connected    []Conn
	data         []string
	disconnected []Conn
	errors       []error
	ticks        int
}

func (h *routeArmWouldBlockHandler) HandleAccept(_ context.Context, conn Conn, _ Listener) {
	h.accepted = append(h.accepted, conn)
}

func (h *routeArmWouldBlockHandler) HandleConnect(_ context.Context, conn Conn) {
	h.connected = append(h.connected, conn)
}

func (h *routeArmWouldBlockHandler) HandleData(_ context.Context, conn Conn, data []byte) {
	h.data = append(h.data, string(data))
}

func (h *routeArmWouldBlockHandler) HandleDisconnect(_ context.Context, conn Conn) {
	h.disconnected = append(h.disconnected, conn)
}

func (h *routeArmWouldBlockHandler) HandleError(_ context.Context, err error) {
	h.errors = append(h.errors, err)
}

func (h *routeArmWouldBlockHandler) HandleTicked(context.Context, int, time.Time) bool {
	h.ticks++
	return true
}

func TestOnTimerReadReportsErrorInsteadOfTick(t *testing.T) {
	t.Parallel()

	timerState := newTimerState()
	id, entry, err := timerState.register(time.Second)
	if err != nil {
		t.Fatalf("register timer: %v", err)
	}
	defer timerState.remove(id)

	handler := &timerErrorHandler{}
	rt := &Runtime{
		handler: handler,
		timers:  timerState,
	}

	rt.onTimerRead(context.Background(), &uring.CQEView{Res: -int32(1)}, entry.fd.Raw())

	if handler.ticks != 0 {
		t.Fatalf("tick count = %d, want 0", handler.ticks)
	}
	if got := len(handler.errors); got != 1 {
		t.Fatalf("error count = %d, want 1", got)
	}
	if _, ok := timerState.timers[id]; ok {
		t.Fatal("timer should be removed after timer read error")
	}
}

func TestOnAcceptCQEWouldBlockRetainsListener(t *testing.T) {
	t.Parallel()

	const listener = Listener(7)
	handler := &routeArmWouldBlockHandler{}
	rt := &Runtime{
		handler:       handler,
		listeners:     map[Listener]struct{}{listener: {}},
		pendingAccept: make(map[Listener]struct{}),
	}

	rt.onAccept(context.Background(), &uring.CQEView{Res: -int32(zcall.EAGAIN)}, int32(listener))

	if _, ok := rt.pendingAccept[listener]; !ok {
		t.Fatal("accept CQE would block should be retained as pending accept")
	}
	if got := len(handler.accepted); got != 0 {
		t.Fatalf("accepted count = %d, want 0", got)
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if got := len(handler.disconnected); got != 0 {
		t.Fatalf("disconnect count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after accept CQE would block: %#v", world)
	}
}

func TestOnRecvCQEWouldBlockRetainsConnection(t *testing.T) {
	t.Parallel()

	const conn = Conn(43)
	handler := &routeArmWouldBlockHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		connBufs: map[Conn][]byte{conn: []byte("abcd")},
		closing:  make(map[Conn]struct{}),
	})
	rt.sends[conn].receiving = inputInFlight

	rt.onRecv(context.Background(), &uring.CQEView{Res: -int32(zcall.EAGAIN)}, int32(conn))

	if _, ok := rt.connBufs[conn]; !ok {
		t.Fatal("conn should stay open after recv CQE would block")
	}
	if !rt.sends[conn].waiting[rawRecv] {
		t.Fatal("recv CQE would block should be retained as pending recv")
	}
	if rt.sends[conn].isReading() {
		t.Fatal("recv CQE should clear in-flight read bit before pending retry")
	}
	if got := len(handler.data); got != 0 {
		t.Fatalf("data count = %d, want 0", got)
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if got := len(handler.disconnected); got != 0 {
		t.Fatalf("disconnect count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after recv CQE would block: %#v", world)
	}
}

func TestOnSendCQEWouldBlockRetainsCurrentSend(t *testing.T) {
	t.Parallel()

	const conn = Conn(44)
	handler := &routeArmWouldBlockHandler{}
	sendState := testSendState("hello")
	current := &sendState.records[sendState.head]
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		connBufs: map[Conn][]byte{conn: nil},
		closing:  make(map[Conn]struct{}),
		sends:    map[Conn]*connSendState{conn: sendState},
	})

	rt.onSend(context.Background(), &uring.CQEView{Res: -int32(zcall.EAGAIN)}, int32(conn))

	state := rt.sends[conn]
	if state == nil || state.items != 1 || &state.records[state.head] != current || string(state.remaining()) != "hello" {
		t.Fatal("send CQE would block should retain current pending send")
	}
	if !state.waiting[rawSend] {
		t.Fatal("send CQE would block should be retained as pending submit")
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if got := len(handler.disconnected); got != 0 {
		t.Fatalf("disconnect count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after send CQE would block: %#v", world)
	}
}

func TestOnSendCQEWouldBlockAfterBeginCloseDoesNotCreatePendingSubmit(t *testing.T) {
	t.Parallel()

	const conn = Conn(55)
	handler := &routeArmWouldBlockHandler{}
	sendState := testSendState("hello")
	current := &sendState.records[sendState.head]
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		connBufs: map[Conn][]byte{conn: nil},
		closing:  make(map[Conn]struct{}),
		sends:    map[Conn]*connSendState{conn: sendState},
	})

	if !rt.beginClose(conn) {
		t.Fatal("beginClose should succeed")
	}

	rt.onSend(context.Background(), &uring.CQEView{Res: -int32(zcall.EAGAIN)}, int32(conn))

	if state := rt.sends[conn]; state == nil || state.items != 1 || &state.records[state.head] != current || string(state.remaining()) != "hello" {
		t.Fatal("late send CQE would block during close should retain current pending send")
	}
	if sendState.waiting[rawSend] {
		t.Fatal("late send CQE would block during close should not recreate pending submit")
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if got := len(handler.disconnected); got != 0 {
		t.Fatalf("disconnect count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after late send CQE would block during close: %#v", world)
	}
}

func TestOnConnectCQEWouldBlockRetainsPendingConnection(t *testing.T) {
	t.Parallel()

	const conn = Conn(45)
	handler := &routeArmWouldBlockHandler{}
	attempts := 0
	rt := withTestSendStorage(&Runtime{
		handler:             handler,
		connBufs:            map[Conn][]byte{conn: nil},
		closing:             make(map[Conn]struct{}),
		pendingConns:        map[Conn]struct{}{conn: {}},
		pendingConnectAddrs: map[Conn]*net.TCPAddr{conn: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}},
		pendingConnectRetry: make(map[Conn]struct{}),
		connectStarter: func(Conn) error {
			attempts++
			return ErrWouldBlock
		},
	})

	rt.onConnect(context.Background(), &uring.CQEView{Res: -int32(zcall.EAGAIN)}, int32(conn))

	if attempts != 1 {
		t.Fatalf("connect retry attempts = %d, want 1", attempts)
	}
	if _, ok := rt.pendingConns[conn]; !ok {
		t.Fatal("connect CQE would block should retain pending connect marker")
	}
	if _, ok := rt.pendingConnectAddrs[conn]; !ok {
		t.Fatal("connect CQE would block should retain remote address witness")
	}
	if _, ok := rt.pendingConnectRetry[conn]; !ok {
		t.Fatal("connect CQE would block should be retained as pending connect retry")
	}
	if got := len(handler.connected); got != 0 {
		t.Fatalf("connected count = %d, want 0", got)
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if got := len(handler.disconnected); got != 0 {
		t.Fatalf("disconnect count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after connect CQE would block: %#v", world)
	}
}

func TestOnTimerReadCQEWouldBlockRetainsTimer(t *testing.T) {
	t.Parallel()

	timers := newTimerState()
	id, entry, err := timers.register(time.Second)
	if err != nil {
		t.Skipf("timerfd unavailable: %v", err)
	}
	t.Cleanup(timers.closeAll)

	handler := &routeArmWouldBlockHandler{}
	rt := &Runtime{
		handler:      handler,
		timers:       timers,
		pendingTimer: make(map[int]struct{}),
	}

	rt.onTimerRead(context.Background(), &uring.CQEView{Res: -int32(zcall.EAGAIN)}, entry.fd.Raw())

	if _, ok := timers.timers[id]; !ok {
		t.Fatal("timer should stay registered after timer read CQE would block")
	}
	if _, ok := rt.pendingTimer[id]; !ok {
		t.Fatal("timer read CQE would block should be retained as pending timer")
	}
	if got := handler.ticks; got != 0 {
		t.Fatalf("ticks = %d, want 0", got)
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after timer read CQE would block: %#v", world)
	}
}

func TestOnAcceptRecvWouldBlockRetainsConnection(t *testing.T) {
	t.Parallel()

	const (
		listener = Listener(7)
		conn     = Conn(42)
	)
	handler := &routeArmWouldBlockHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
		recvStarter: func(Conn) error {
			return ErrWouldBlock
		},
	})

	rt.onAccept(context.Background(), &uring.CQEView{Res: int32(conn), Flags: uring.IORING_CQE_F_MORE}, int32(listener))

	if _, ok := rt.connBufs[conn]; !ok {
		t.Fatal("accepted conn should stay open after recv arm would block")
	}
	if !rt.sends[conn].waiting[rawRecv] {
		t.Fatal("recv arm would block should be retained as pending recv")
	}
	if got := len(handler.accepted); got != 1 || handler.accepted[0] != conn {
		t.Fatalf("accepted = %v, want [%d]", handler.accepted, conn)
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if got := len(handler.disconnected); got != 0 {
		t.Fatalf("disconnect count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after recv arm would block: %#v", world)
	}
}

func TestOnRecvRearmWouldBlockRetainsConnection(t *testing.T) {
	t.Parallel()

	const conn = Conn(43)
	handler := &routeArmWouldBlockHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		connBufs: map[Conn][]byte{conn: []byte("abcd")},
		closing:  make(map[Conn]struct{}),
		recvStarter: func(Conn) error {
			return ErrWouldBlock
		},
	})
	rt.sends[conn].receiving = inputInFlight

	rt.onRecv(context.Background(), &uring.CQEView{Res: 3}, int32(conn))

	if _, ok := rt.connBufs[conn]; !ok {
		t.Fatal("conn should stay open after recv rearm would block")
	}
	if !rt.sends[conn].waiting[rawRecv] {
		t.Fatal("recv rearm would block should be retained as pending recv")
	}
	if got := handler.data; len(got) != 1 || got[0] != "abc" {
		t.Fatalf("data = %v, want [abc]", got)
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if got := len(handler.disconnected); got != 0 {
		t.Fatalf("disconnect count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after recv rearm would block: %#v", world)
	}
}

func TestOnConnectRecvWouldBlockRetainsConnection(t *testing.T) {
	t.Parallel()

	const conn = Conn(44)
	handler := &routeArmWouldBlockHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:      handler,
		connBufs:     map[Conn][]byte{conn: nil},
		closing:      make(map[Conn]struct{}),
		pendingConns: map[Conn]struct{}{conn: {}},
		recvStarter: func(Conn) error {
			return ErrWouldBlock
		},
	})

	rt.onConnect(context.Background(), &uring.CQEView{Res: 0}, int32(conn))

	if _, ok := rt.pendingConns[conn]; ok {
		t.Fatal("successful connect should clear pending connect marker")
	}
	if _, ok := rt.connBufs[conn]; !ok {
		t.Fatal("connected conn should stay open after recv arm would block")
	}
	if !rt.sends[conn].waiting[rawRecv] {
		t.Fatal("connect recv arm would block should be retained as pending recv")
	}
	if got := len(handler.connected); got != 1 || handler.connected[0] != conn {
		t.Fatalf("connected = %v, want [%d]", handler.connected, conn)
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if got := len(handler.disconnected); got != 0 {
		t.Fatalf("disconnect count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after connect recv arm would block: %#v", world)
	}
}

func TestOnTimerReadWouldBlockRetainsTimer(t *testing.T) {
	t.Parallel()

	timers := newTimerState()
	id, entry, err := timers.register(time.Second)
	if err != nil {
		t.Skipf("timerfd unavailable: %v", err)
	}
	t.Cleanup(timers.closeAll)

	handler := &routeArmWouldBlockHandler{}
	rt := &Runtime{
		handler: handler,
		timers:  timers,
		timerReadStarter: func(*timerEntry) error {
			return ErrWouldBlock
		},
	}

	rt.onTimerRead(context.Background(), nil, entry.fd.Raw())

	if _, ok := timers.timers[id]; !ok {
		t.Fatal("timer should stay registered after timer read rearm would block")
	}
	if _, ok := rt.pendingTimer[id]; !ok {
		t.Fatal("timer read would block should be retained as pending timer")
	}
	if got := handler.ticks; got != 1 {
		t.Fatalf("ticks = %d, want 1", got)
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after timer read would block: %#v", world)
	}
}

func TestOnAcceptRearmsBeforeRecvWhenMultishotEnds(t *testing.T) {
	t.Parallel()

	calls := make([]string, 0, 2)
	rt := withTestSendStorage(&Runtime{
		handler:  NoopHandler{},
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
		acceptStarter: func(Listener) error {
			calls = append(calls, "accept")
			return nil
		},
		recvStarter: func(Conn) error {
			calls = append(calls, "recv")
			return nil
		},
	})

	rt.onAccept(context.Background(), &uring.CQEView{Res: int32(41)}, 7)

	if len(calls) != 2 || calls[0] != "accept" || calls[1] != "recv" {
		t.Fatalf("call order = %v, want [accept recv]", calls)
	}
}

type acceptClosingHandler struct {
	NoopHandler
	rt     *Runtime
	errors []error
}

func (h *acceptClosingHandler) HandleAccept(_ context.Context, conn Conn, _ Listener) {
	delete(h.rt.connBufs, conn)
}

func (h *acceptClosingHandler) HandleError(ctx context.Context, err error) {
	h.errors = append(h.errors, err)
}

func TestOnAcceptRearmsAndReportsFailureAfterHandlerClose(t *testing.T) {
	t.Parallel()

	const conn = Conn(42)

	handler := &acceptClosingHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		connBufs: make(map[Conn][]byte),
		closing:  make(map[Conn]struct{}),
		acceptStarter: func(Listener) error {
			return uring.ErrInvalidParam
		},
	})
	handler.rt = rt

	rt.onAccept(context.Background(), &uring.CQEView{Res: int32(conn)}, -1)

	if got := len(handler.errors); got != 1 {
		t.Fatalf("error count = %d, want 1", got)
	}
	if handler.errors[0] != uring.ErrInvalidParam {
		t.Fatalf("error = %v, want %v", handler.errors[0], uring.ErrInvalidParam)
	}
}

func TestPendingSendCopiesCallerBuffer(t *testing.T) {
	t.Parallel()

	src := []byte("hello")
	state := newConnSendState(1, len(src))
	state.enqueue(src, nil, 0)
	src[0] = 'j'

	if got := string(state.remaining()); got != "hello" {
		t.Fatalf("pending send = %q, want %q", got, "hello")
	}
}

func TestPendingSendAdvance(t *testing.T) {
	t.Parallel()

	ps := testSendState("hello")
	if done := ps.advance(2); done {
		t.Fatal("advance(2) should not complete the send")
	}
	if got := string(ps.remaining()); got != "llo" {
		t.Fatalf("remaining = %q, want %q", got, "llo")
	}
	if done := ps.advance(3); !done {
		t.Fatal("advance(3) should complete the send")
	}
	if got := len(ps.remaining()); got != 0 {
		t.Fatalf("remaining length = %d, want 0", got)
	}
}

func TestBeginCloseDropsQueuedSends(t *testing.T) {
	t.Parallel()

	const conn = Conn(41)

	rt := withTestSendStorage(&Runtime{
		connBufs: map[Conn][]byte{conn: nil},
		closing:  make(map[Conn]struct{}),
		sends: map[Conn]*connSendState{
			conn: testSendState("a", "b"),
		},
	})

	if !rt.beginClose(conn) {
		t.Fatal("beginClose should mark an open connection as closing")
	}

	state := rt.sends[conn]
	if state == nil || state.items == 0 {
		t.Fatal("in-flight send should remain tracked while close completes")
	}
	if got := max(0, state.items-1); got != 0 {
		t.Fatalf("queued sends = %d, want 0", got)
	}
}

func TestBeginCloseKeepsReadPoolSlotWhileReadPending(t *testing.T) {
	t.Parallel()

	const conn = Conn(52)

	rp := NewReadPool(1, TierSmall)
	if idx := rp.Acquire(conn); idx < 0 {
		t.Fatal("Acquire should return a pool slot")
	}

	rt := withTestSendStorage(&Runtime{
		connBufs: map[Conn][]byte{conn: rp.Buffer(conn)},
		closing:  make(map[Conn]struct{}),
		readPool: rp,
	})
	rt.sends[conn].receiving = inputInFlight

	if !rt.beginClose(conn) {
		t.Fatal("beginClose should mark an open connection as closing")
	}
	if _, ok := rp.inFlight[conn]; !ok {
		t.Fatal("read pool slot should remain held while a read CQE is still pending")
	}
}

type sendZeroDisconnectHandler struct {
	NoopHandler
	disconnects int
	closes      int
	errors      []error
}

func (h *sendZeroDisconnectHandler) HandleDisconnect(context.Context, Conn) {
	h.disconnects++
}

func (h *sendZeroDisconnectHandler) HandleError(_ context.Context, err error) {
	h.errors = append(h.errors, err)
}

func (h *sendZeroDisconnectHandler) HandleClose(context.Context, int32) {
	h.closes++
}

func TestOnSendZeroResultDisconnectsAndCloses(t *testing.T) {
	handler := &sendZeroDisconnectHandler{}
	rt, err := NewRuntime(handler, DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	const conn = Conn(-54)
	rt.connBufs[conn] = nil
	rt.sends[conn] = testSendState("hello")

	rt.onSend(context.Background(), &uring.CQEView{Res: 0}, int32(conn))

	if got := handler.disconnects; got != 1 {
		t.Fatalf("disconnect count = %d, want 1", got)
	}
	if got := handler.closes; got != 1 {
		t.Fatalf("close count = %d, want 1", got)
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if _, ok := rt.sends[conn]; ok {
		t.Fatal("send state should be cleared after zero-result send completion")
	}
	if _, ok := rt.connBufs[conn]; ok {
		t.Fatal("connection should be removed from connBufs after zero-result send completion")
	}
	if _, ok := rt.closing[conn]; ok {
		t.Fatal("synchronously closed connection remained in closing state")
	}
}

func TestOnSendResubmitFailureDisconnectsAndCloses(t *testing.T) {
	handler := &sendZeroDisconnectHandler{}
	rt, err := NewRuntime(handler, DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	const conn = Conn(-55)
	rt.connBufs[conn] = nil
	rt.sends[conn] = testSendState("hello")

	rt.sendStarter = func(Conn) error { return uring.ErrClosed }

	rt.onSend(context.Background(), &uring.CQEView{Res: 2}, int32(conn))

	if got := handler.disconnects; got != 1 {
		t.Fatalf("disconnect count = %d, want 1", got)
	}
	if got := handler.closes; got != 1 {
		t.Fatalf("close count = %d, want 1", got)
	}
	if len(handler.errors) == 0 {
		t.Fatal("error count = 0, want at least 1")
	}
	foundClosed := false
	for _, err := range handler.errors {
		if errors.Is(err, uring.ErrClosed) {
			foundClosed = true
			break
		}
	}
	if !foundClosed {
		t.Fatalf("errors = %v, want at least one ErrClosed", handler.errors)
	}
	if _, ok := rt.sends[conn]; ok {
		t.Fatal("send state should be cleared after send resubmit failure")
	}
	if _, ok := rt.connBufs[conn]; ok {
		t.Fatal("connection should be removed from connBufs after send resubmit failure")
	}
	if _, ok := rt.closing[conn]; ok {
		t.Fatal("synchronously closed connection remained in closing state")
	}
}

func TestOnSendNegativeResultDisconnectsAndCloses(t *testing.T) {
	handler := &sendZeroDisconnectHandler{}
	rt, err := NewRuntime(handler, DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	const conn = Conn(-56)
	rt.connBufs[conn] = nil
	rt.sends[conn] = testSendState("hello")

	rt.onSend(context.Background(), &uring.CQEView{Res: -1}, int32(conn))

	if got := handler.disconnects; got != 1 {
		t.Fatalf("disconnect count = %d, want 1", got)
	}
	if got := handler.closes; got != 1 {
		t.Fatalf("close count = %d, want 1", got)
	}
	if len(handler.errors) == 0 {
		t.Fatal("error count = 0, want at least 1")
	}
	if _, ok := rt.sends[conn]; ok {
		t.Fatal("send state should be cleared after negative send completion")
	}
	if _, ok := rt.connBufs[conn]; ok {
		t.Fatal("connection should be removed from connBufs after negative send completion")
	}
	if _, ok := rt.closing[conn]; ok {
		t.Fatal("synchronously closed connection remained in closing state")
	}
}

func TestOnRecvClosedConnReleasesReadPoolSlot(t *testing.T) {
	t.Parallel()

	const conn = Conn(53)

	rp := NewReadPool(1, TierSmall)
	if idx := rp.Acquire(conn); idx < 0 {
		t.Fatal("Acquire should return a pool slot")
	}

	rt := &Runtime{
		handler:  NoopHandler{},
		sends:    map[Conn]*connSendState{conn: {receiving: inputInFlight}},
		readPool: rp,
	}

	rt.onRecv(context.Background(), &uring.CQEView{}, int32(conn))

	if _, ok := rp.inFlight[conn]; ok {
		t.Fatal("read pool slot should be released once the stale read CQE arrives")
	}
	if rt.sends[conn].isReading() {
		t.Fatal("read should no longer be marked in-flight after CQE handling")
	}
}

type closeDuringReadHandler struct {
	NoopHandler
	rt        *Runtime
	beginning bool
}

func (h *closeDuringReadHandler) HandleData(_ context.Context, conn Conn, _ []byte) {
	h.beginning = h.rt.beginClose(conn)
}

func TestOnRecvHandlerCloseReleasesReadPoolSlot(t *testing.T) {
	t.Parallel()

	const conn = Conn(57)

	rp := NewReadPool(1, TierSmall)
	if idx := rp.Acquire(conn); idx < 0 {
		t.Fatal("Acquire should return a pool slot")
	}

	handler := &closeDuringReadHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:  handler,
		connBufs: map[Conn][]byte{conn: rp.Buffer(conn)},
		closing:  make(map[Conn]struct{}),
		readPool: rp,
	})
	rt.sends[conn].receiving = inputInFlight
	handler.rt = rt

	rt.onRecv(context.Background(), &uring.CQEView{Res: 1}, int32(conn))

	if !handler.beginning {
		t.Fatal("HandleData should be able to begin closing the connection")
	}
	if _, ok := rp.inFlight[conn]; ok {
		t.Fatal("read pool slot should be released when HandleData closes the connection")
	}
	if _, ok := rt.connBufs[conn]; ok {
		t.Fatal("beginClose should remove the connection buffer")
	}
	if _, ok := rt.closing[conn]; !ok {
		t.Fatal("beginClose should leave the connection in closing state")
	}
	if rt.sends[conn].isReading() {
		t.Fatal("read should no longer be marked in-flight after CQE handling")
	}
}

func TestRunUsesIdleBackoffHook(t *testing.T) {
	rt, err := NewRuntime(NoopHandler{}, DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	ctx, cancel := context.WithCancel(context.Background())
	waits := 0
	rt.idleWait = func(*runtimeWait) {
		waits++
		cancel()
	}

	if err := rt.Run(ctx); err != context.Canceled {
		t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
	}
	if waits == 0 {
		t.Fatal("Run should invoke idle backoff on ErrWouldBlock")
	}
}

type runBackoffAcceptHandler struct {
	NoopHandler
	accepts int
}

func (h *runBackoffAcceptHandler) HandleAccept(context.Context, Conn, Listener) {
	h.accepts++
}

func TestRunResetsIdleBackoffAfterProgress(t *testing.T) {
	handler := &runBackoffAcceptHandler{}
	rt, err := NewRuntime(handler, DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	ln := testTCPListener(t)
	addr := ln.Addr().String()
	if err := rt.ListenFD(ln.FD().Raw()); err != nil {
		_ = ln.Close()
		t.Fatalf("ListenFD: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	postProgressBlock := 0
	postProgressYield := true
	dialed := false
	dialErr := make(chan error, 1)
	rt.idleWait = func(wait *runtimeWait) {
		wait.backoff.SetBase(time.Microsecond)
		wait.backoff.SetMax(time.Microsecond)
		if !dialed {
			for !wait.spin.WillYield() {
				wait.wait()
			}
			dialed = true
			go func() {
				conn, err := net.DialTimeout("tcp4", addr, 2*time.Second)
				if err == nil {
					_ = conn.Close()
				} else {
					cancel()
				}
				dialErr <- err
			}()
			wait.wait()
			return
		}
		if handler.accepts == 0 {
			wait.wait()
			return
		}
		postProgressBlock = wait.backoff.Block()
		postProgressYield = wait.spin.WillYield()
		cancel()
	}

	if err := rt.Run(ctx); err != context.Canceled {
		t.Fatalf("Run() error = %v, want %v", err, context.Canceled)
	}
	select {
	case err := <-dialErr:
		if err != nil {
			t.Fatalf("DialTimeout: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for dial completion")
	}
	if handler.accepts == 0 {
		t.Fatal("expected accept progress before cancellation")
	}
	if postProgressBlock != 1 {
		t.Fatalf("idle backoff block after progress = %d, want 1", postProgressBlock)
	}
	if postProgressYield {
		t.Fatal("idle wait did not restore its pause phase after progress")
	}
}

func TestRearmAcceptDropsListenerOnFailure(t *testing.T) {
	t.Parallel()

	rt := &Runtime{
		handler:   NoopHandler{},
		listeners: map[Listener]struct{}{Listener(-1): {}},
		acceptStarter: func(Listener) error {
			return uring.ErrInvalidParam
		},
	}

	rt.rearmAccept(context.Background(), Listener(-1))

	if _, ok := rt.listeners[Listener(-1)]; ok {
		t.Fatal("listener should be removed after rearm failure")
	}
}

func TestRearmAcceptWouldBlockRetainsListener(t *testing.T) {
	t.Parallel()

	const listener = Listener(7)
	handler := &routeArmWouldBlockHandler{}
	rt := &Runtime{
		handler:   handler,
		listeners: map[Listener]struct{}{listener: {}},
		acceptStarter: func(Listener) error {
			return ErrWouldBlock
		},
	}

	rt.rearmAccept(context.Background(), listener)

	if _, ok := rt.listeners[listener]; !ok {
		t.Fatal("listener should stay active after accept rearm would block")
	}
	if _, ok := rt.pendingAccept[listener]; !ok {
		t.Fatal("accept rearm would block should be retained as pending accept")
	}
	if got := len(handler.errors); got != 0 {
		t.Fatalf("error count = %d, want 0", got)
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after accept rearm would block: %#v", world)
	}
}

func TestLifecycleRejectsAfterStop(t *testing.T) {
	t.Parallel()

	rt := &Runtime{stopped: true, timers: newTimerState()}

	if _, err := rt.Connect("tcp", "127.0.0.1:0"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Connect after stop: err = %v, want ErrClosed", err)
	}
	if err := rt.Listen("tcp", "127.0.0.1:0"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Listen after stop: err = %v, want ErrClosed", err)
	}
	if err := rt.ListenFD(3); !errors.Is(err, ErrClosed) {
		t.Fatalf("ListenFD after stop: err = %v, want ErrClosed", err)
	}
	if _, err := rt.RegisterTimer(time.Second); !errors.Is(err, ErrClosed) {
		t.Fatalf("RegisterTimer after stop: err = %v, want ErrClosed", err)
	}
	if err := rt.Send(Conn(7), []byte("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Send after stop: err = %v, want ErrClosed", err)
	}
}

// TestStartRejectsAfterStop pins K-LIFE-01: Runtime.Stop documents the
// runtime as permanently unusable, and Start must not erase that terminal
// bit. A Stopped runtime that observes Start (or Run, which delegates to
// Start) must surface ErrClosed and leave the stopped guard intact so the
// downstream Listen/ListenFD/Connect/Send/RegisterTimer rejections from
// TestLifecycleRejectsAfterStop continue to hold.
func TestStartRejectsAfterStop(t *testing.T) {
	t.Parallel()

	rt := &Runtime{stopped: true, timers: newTimerState()}

	if err := rt.Start(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Start after stop: err = %v, want ErrClosed", err)
	}
	if !rt.stopped {
		t.Fatal("Start after stop must preserve the terminal stopped bit")
	}
	if rt.ctx != nil {
		t.Fatal("Start after stop must not bind a new context")
	}

	if err := rt.Run(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Run after stop: err = %v, want ErrClosed", err)
	}
	if !rt.stopped {
		t.Fatal("Run after stop must preserve the terminal stopped bit")
	}

	// Downstream operations must still reject because the terminal bit
	// survived both Start and Run.
	if err := rt.Listen("tcp", "127.0.0.1:0"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Listen after Stop;Start;Run: err = %v, want ErrClosed", err)
	}
	if _, err := rt.Connect("tcp", "127.0.0.1:0"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Connect after Stop;Start;Run: err = %v, want ErrClosed", err)
	}
	if _, err := rt.RegisterTimer(time.Second); !errors.Is(err, ErrClosed) {
		t.Fatalf("RegisterTimer after Stop;Start;Run: err = %v, want ErrClosed", err)
	}
	if err := rt.Send(Conn(11), []byte("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Send after Stop;Start;Run: err = %v, want ErrClosed", err)
	}
}

func TestSnapshotWorldCopiesRuntimeState(t *testing.T) {
	t.Parallel()

	const (
		openConn    = Conn(10)
		readConn    = Conn(20)
		closingConn = Conn(30)
		pendingConn = Conn(40)
		listener    = Listener(50)
	)

	rt := withTestSendStorage(&Runtime{
		connBufs: map[Conn][]byte{
			openConn:    nil,
			readConn:    []byte("buffer"),
			pendingConn: nil,
		},
		closing:       map[Conn]struct{}{closingConn: {}},
		pendingConns:  map[Conn]struct{}{pendingConn: {}},
		sends:         map[Conn]*connSendState{readConn: testSendState("x")},
		listeners:     map[Listener]struct{}{listener: {}, Listener(51): {}},
		pendingAccept: map[Listener]struct{}{Listener(51): {}},
		routes: testRuntimeRoutes(map[takt.Token]runtimeCompletionRoute{
			1: {kind: runtimeRouteAccept, fd: int32(listener)},
			2: {kind: runtimeRouteRecv, fd: int32(readConn)},
			3: {kind: runtimeRouteSend, fd: int32(readConn)},
			5: {kind: runtimeRouteConnect, fd: int32(pendingConn)},
			6: {kind: runtimeRouteCancel},
		}),
		timers: &timerState{timers: map[int]*timerEntry{1: nil}},
		pendingTimer: map[int]struct{}{
			1: {},
		},
		ctx: context.Background(),
	})
	rt.sends[readConn].receiving = inputInFlight
	rt.queueRaw(rawRecv, openConn, rt.sends[openConn])

	rt.queueRaw(rawSend, readConn, rt.sends[readConn])
	rt.rememberRoute(2, runtimeRouteRecv, int32(readConn))
	world := rt.snapshotWorld()
	rt.removeRaw(rawSend, readConn, rt.sends[readConn])
	rt.removeRaw(rawRecv, openConn, rt.sends[openConn])
	if _, ok := world.PendingSubmit[readConn]; !ok {
		t.Fatal("snapshot lost a pending writer after it left the queue")
	}
	if !RuntimeWorldValid(world) {
		t.Fatalf("snapshot world should be valid: %#v", world)
	}
	if !ExtendsRuntimeWorld(world, world) {
		t.Fatal("snapshot world should extend itself")
	}
	if _, ok := world.OpenConns[openConn]; !ok {
		t.Fatal("open connection missing from snapshot")
	}
	if _, ok := world.ConnHasReadBuffer[readConn]; !ok {
		t.Fatal("read buffer presence missing from snapshot")
	}
	if got := world.Routes[5]; got.Kind != RuntimeRouteConnect || got.Conn != pendingConn {
		t.Fatalf("connect route = %#v, want pending conn route", got)
	}
	if _, ok := world.Routes[6]; ok {
		t.Fatal("cancel route should remain internal to drain and stay out of RuntimeWorld")
	}
	if _, ok := world.PendingRecv[openConn]; !ok {
		t.Fatal("pending recv missing from snapshot")
	}
	if _, ok := world.PendingAccept[Listener(51)]; !ok {
		t.Fatal("pending accept missing from snapshot")
	}
	if _, ok := world.PendingTimerReads[1]; !ok {
		t.Fatal("pending timer read missing from snapshot")
	}

	delete(rt.connBufs, openConn)
	if _, ok := world.OpenConns[openConn]; !ok {
		t.Fatal("snapshot should not alias Runtime maps")
	}
}

func TestRuntimeWorldValidRejectsInvalidCombinations(t *testing.T) {
	t.Parallel()

	pendingSend := RuntimeWorld{
		OpenConns:    map[Conn]struct{}{1: {}},
		PendingConns: map[Conn]struct{}{1: {}},
		SendConns:    map[Conn]struct{}{1: {}},
		Started:      true,
	}
	if RuntimeWorldValid(pendingSend) {
		t.Fatal("pending connect cannot also have send state")
	}

	stoppedWithLiveConn := RuntimeWorld{
		OpenConns: map[Conn]struct{}{1: {}},
		Stopped:   true,
	}
	if RuntimeWorldValid(stoppedWithLiveConn) {
		t.Fatal("stopped world must not retain live runtime resources")
	}

	timerRouteWithoutTimer := RuntimeWorld{
		Routes: map[takt.Token]RuntimeRoute{1: {Kind: RuntimeRouteTimerRead, TimerID: 1}},
	}
	if RuntimeWorldValid(timerRouteWithoutTimer) {
		t.Fatal("timer route must correspond to a live timer")
	}

	pendingRecvWithoutConn := RuntimeWorld{
		PendingRecv: map[Conn]struct{}{1: {}},
	}
	if RuntimeWorldValid(pendingRecvWithoutConn) {
		t.Fatal("pending recv must correspond to an open conn")
	}

	pendingAcceptWithoutListener := RuntimeWorld{
		PendingAccept: map[Listener]struct{}{1: {}},
	}
	if RuntimeWorldValid(pendingAcceptWithoutListener) {
		t.Fatal("pending accept must correspond to a live listener")
	}

	pendingTimerWithoutTimer := RuntimeWorld{
		PendingTimerReads: map[int]struct{}{1: {}},
	}
	if RuntimeWorldValid(pendingTimerWithoutTimer) {
		t.Fatal("pending timer read must correspond to a live timer")
	}
}

func TestRuntimeWorldForcingTransition(t *testing.T) {
	t.Parallel()

	before := RuntimeWorld{
		Step:      1,
		OpenConns: map[Conn]struct{}{1: {}},
		Started:   true,
	}
	after := RuntimeWorld{
		Step:      2,
		OpenConns: map[Conn]struct{}{1: {}},
		Started:   true,
	}
	transition := cove.Transition[RuntimeWorld]{Before: before, After: after}
	if !cove.CheckInvariantTransition(RuntimeWorldPreorder(), RuntimeWorldValid, transition) {
		t.Fatal("valid runtime transition should satisfy cove invariant check")
	}

	backward := cove.Transition[RuntimeWorld]{Before: after, After: before}
	if cove.CheckInvariantTransition(RuntimeWorldPreorder(), RuntimeWorldValid, backward) {
		t.Fatal("backward runtime step should fail cove transition check")
	}
}

func TestSendRejectsPendingConnectConn(t *testing.T) {
	t.Parallel()

	const conn = Conn(99)
	rt := withTestSendStorage(&Runtime{
		connBufs:     map[Conn][]byte{conn: nil},
		closing:      make(map[Conn]struct{}),
		pendingConns: map[Conn]struct{}{conn: {}},
		sends:        make(map[Conn]*connSendState),
	})

	if err := rt.Send(conn, []byte("hello")); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Send pending connect: err = %v, want ErrNotConnected", err)
	}
	if rt.sends[conn].items != 0 {
		t.Fatal("pending connect send should not enqueue data")
	}
}

type pendingConnectHandler struct {
	NoopHandler
	rt                   *Runtime
	pendingDuringConnect bool
}

func (h *pendingConnectHandler) HandleConnect(_ context.Context, conn Conn) {
	_, h.pendingDuringConnect = h.rt.pendingConns[conn]
}

func TestOnConnectClearsPendingBeforeHandleConnect(t *testing.T) {
	t.Parallel()

	const conn = Conn(101)
	h := &pendingConnectHandler{}
	rt := withTestSendStorage(&Runtime{
		handler:      h,
		connBufs:     map[Conn][]byte{conn: nil},
		closing:      make(map[Conn]struct{}),
		pendingConns: map[Conn]struct{}{conn: {}},
		recvStarter:  func(Conn) error { return nil },
	})
	h.rt = rt

	rt.onConnect(context.Background(), &uring.CQEView{Res: 0}, int32(conn))

	if h.pendingDuringConnect {
		t.Fatal("HandleConnect should observe conn as established, not pending")
	}
	if _, ok := rt.pendingConns[conn]; ok {
		t.Fatal("successful connect should clear pending marker")
	}
}

func TestStoppedSendRetriesWithdrawOnClose(t *testing.T) {
	t.Parallel()

	rt := withTestSendStorage(&Runtime{
		handler: NoopHandler{}, closing: make(map[Conn]struct{}),
		connBufs:    map[Conn][]byte{0: nil, 1: nil},
		sendStarter: func(Conn) error { return ErrWouldBlock },
	})
	for c := range rt.connBufs {
		if err := rt.Send(c, []byte("a")); err != ErrWouldBlock {
			t.Fatal(err)
		}
	}
	rt.stopRequested = true
	rt.sendStarter = func(Conn) error { t.Fatal("submitted after stop"); return nil }
	if rt.flushPendingWork(t.Context()) || rt.pending[rawSend].count != 2 {
		t.Fatal("stop must leave the waiting sends for close")
	}
	if !rt.beginClose(0) || !rt.beginClose(1) || rt.pending[rawSend].count != 0 || rt.flushPendingWork(t.Context()) {
		t.Fatal("close left work in the retry queue")
	}
}

func TestFlushPendingRouteArmsRetriesAndClearsResolvedEntries(t *testing.T) {
	t.Parallel()

	const (
		conn     = Conn(10)
		listener = Listener(20)
		timerID  = 30
	)
	var recvCount, acceptCount, timerCount int
	rt := withTestSendStorage(&Runtime{
		handler:       NoopHandler{},
		connBufs:      map[Conn][]byte{conn: nil},
		closing:       make(map[Conn]struct{}),
		listeners:     map[Listener]struct{}{listener: {}},
		pendingAccept: map[Listener]struct{}{listener: {}},
		timers:        &timerState{timers: map[int]*timerEntry{timerID: &timerEntry{id: timerID}}},
		pendingTimer:  map[int]struct{}{timerID: {}},
		recvStarter: func(Conn) error {
			recvCount++
			return nil
		},
		acceptStarter: func(Listener) error {
			acceptCount++
			return nil
		},
		timerReadStarter: func(*timerEntry) error {
			timerCount++
			return nil
		},
	})
	rt.queueRaw(rawRecv, conn, rt.sends[conn])

	rt.flushPendingWork(context.Background())

	if recvCount != 1 || acceptCount != 1 || timerCount != 1 {
		t.Fatalf("retry counts = recv:%d accept:%d timer:%d, want all 1", recvCount, acceptCount, timerCount)
	}
	if rt.pending[rawRecv].count != 0 {
		t.Fatalf("pendingRecv = %v, want empty", rt.pending[rawRecv])
	}
	if len(rt.pendingAccept) != 0 {
		t.Fatalf("pendingAccept = %v, want empty", rt.pendingAccept)
	}
	if len(rt.pendingTimer) != 0 {
		t.Fatalf("pendingTimer = %v, want empty", rt.pendingTimer)
	}
}

func TestRuntimePollServicesDriverAfterRetryRefusal(t *testing.T) {
	attempts, steps := 0, 0
	d, err := NewDriver(DriverOptions{Step: func(time.Time, bool) DriverState {
		steps++
		return DriverState{}
	}})
	if err != nil {
		t.Fatal(err)
	}
	rt := pendingRouteArms(1, func(kind byte, _ int) error {
		if kind != 'C' {
			t.Fatalf("tried %c after refused connect", kind)
		}
		attempts++
		return ErrWouldBlock
	})
	rt.ctx = t.Context()
	bindRuntimeGraph(d, rt)
	rt.openConn(0)
	rt.queueRaw(rawRecv, 0, rt.sends[0])
	rt.recvStarter = func(Conn) error { t.Fatal("tried read after refused connect"); return nil }

	if err := rt.Poll(); err != nil || steps != 1 || attempts != 1 {
		t.Fatalf("ready driver: Poll=%v steps=%d attempts=%d", err, steps, attempts)
	}
	if err := rt.Poll(); err != ErrWouldBlock || steps != 1 || attempts != 2 {
		t.Fatalf("idle driver: Poll=%v steps=%d attempts=%d", err, steps, attempts)
	}
	if !rt.sends[0].waiting[rawRecv] || rt.sends[0].isReading() || len(rt.pendingConnectRetry) != 1 ||
		len(rt.pendingAccept) != 1 || len(rt.pendingTimer) != 1 {
		t.Fatal("refusal dropped pending work")
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("invalid world after refusal: %#v", world)
	}
}

func TestFlushPendingConnectRetryClearsResolvedEntry(t *testing.T) {
	t.Parallel()

	const conn = Conn(12)
	attempts := 0
	rt := withTestSendStorage(&Runtime{
		handler:             NoopHandler{},
		connBufs:            map[Conn][]byte{conn: nil},
		closing:             make(map[Conn]struct{}),
		pendingConns:        map[Conn]struct{}{conn: {}},
		pendingConnectAddrs: map[Conn]*net.TCPAddr{conn: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}},
		pendingConnectRetry: map[Conn]struct{}{conn: {}},
		connectStarter: func(Conn) error {
			attempts++
			return nil
		},
	})

	rt.flushPendingWork(context.Background())

	if attempts != 1 {
		t.Fatalf("connect retry attempts = %d, want 1", attempts)
	}
	if _, ok := rt.pendingConnectRetry[conn]; ok {
		t.Fatal("resolved connect retry should be cleared")
	}
	if _, ok := rt.pendingConns[conn]; !ok {
		t.Fatal("successful connect resubmit should keep pending connect marker until CQE")
	}
	if world := rt.snapshotWorld(); !RuntimeWorldValid(world) {
		t.Fatalf("world should remain valid after connect retry resubmit: %#v", world)
	}
}

func TestBeginCloseClearsPendingSubmitAndRecv(t *testing.T) {
	t.Parallel()

	const conn = Conn(7)
	rt := withTestSendStorage(&Runtime{
		connBufs:            map[Conn][]byte{conn: nil},
		closing:             make(map[Conn]struct{}),
		sends:               make(map[Conn]*connSendState),
		pendingConns:        map[Conn]struct{}{conn: {}},
		pendingConnectAddrs: map[Conn]*net.TCPAddr{conn: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}},
		pendingConnectRetry: map[Conn]struct{}{conn: {}},
	})
	rt.queueRaw(rawRecv, conn, rt.sends[conn])
	rt.sends[conn].enqueue([]byte("a"), nil, 0)
	rt.queueRaw(rawSend, conn, rt.sends[conn])

	if !rt.beginClose(conn) {
		t.Fatal("beginClose should succeed")
	}
	if rt.sends[conn].waiting[rawSend] || rt.pending[rawSend].count != 0 {
		t.Fatal("beginClose should clear pendingSubmit entry")
	}
	if rt.sends[conn].waiting[rawRecv] || rt.pending[rawRecv].count != 0 {
		t.Fatal("beginClose should clear pendingRecv entry")
	}
	if _, ok := rt.pendingConns[conn]; ok {
		t.Fatal("beginClose should clear pendingConns entry")
	}
	if _, ok := rt.pendingConnectAddrs[conn]; ok {
		t.Fatal("beginClose should clear pendingConnectAddrs entry")
	}
	if _, ok := rt.pendingConnectRetry[conn]; ok {
		t.Fatal("beginClose should clear pendingConnectRetry entry")
	}
}
