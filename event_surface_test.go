// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"code.hybscloud.com/urex"
)

type eventCounter struct {
	urex.NoopHandler
	calls   map[string]int
	tickRet bool
	errs    []error
}

func newEventCounter() *eventCounter {
	return &eventCounter{calls: make(map[string]int), tickRet: true}
}

func (r *eventCounter) HandleAccept(context.Context, urex.Conn, urex.Listener) {
	r.calls["accept"]++
}

func (r *eventCounter) HandleConnect(context.Context, urex.Conn) {
	r.calls["connect"]++
}

func (r *eventCounter) HandleData(context.Context, urex.Conn, []byte) {
	r.calls["data"]++
}

func (r *eventCounter) HandleWritten(context.Context, urex.Conn, int) {
	r.calls["written"]++
}

func (r *eventCounter) HandleDisconnect(context.Context, urex.Conn) {
	r.calls["disconnect"]++
}

func (r *eventCounter) HandleClose(context.Context, int32) {
	r.calls["close"]++
}

func (r *eventCounter) HandleListen(context.Context, urex.Listener) {
	r.calls["listen"]++
}

func (r *eventCounter) HandleTicked(context.Context, int, time.Time) bool {
	r.calls["ticked"]++
	return r.tickRet
}

func (r *eventCounter) HandleError(_ context.Context, err error) {
	r.calls["error"]++
	r.errs = append(r.errs, err)
}

func (r *eventCounter) HandleStop(context.Context) {
	r.calls["stop"]++
}

func TestEventSpecificMiddlewareConstructors(t *testing.T) {
	ctx := context.Background()
	errBoom := errors.New("boom")

	t.Run("accept", func(t *testing.T) {
		base := newEventCounter()
		h := urex.AcceptMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, urex.Listener) {
			return func(ctx context.Context, conn urex.Conn, listener urex.Listener) {
				base.calls["mwAccept"]++
				next.HandleAccept(ctx, conn, listener)
			}
		})(base)
		h.HandleAccept(ctx, 1, 2)
		if base.calls["mwAccept"] != 1 || base.calls["accept"] != 1 {
			t.Fatalf("calls = %v, want middleware and accept delegation", base.calls)
		}
	})

	t.Run("connect", func(t *testing.T) {
		base := newEventCounter()
		h := urex.ConnectMiddleware(func(next urex.Handler) func(context.Context, urex.Conn) {
			return func(ctx context.Context, conn urex.Conn) {
				base.calls["mwConnect"]++
				next.HandleConnect(ctx, conn)
			}
		})(base)
		h.HandleConnect(ctx, 1)
		if base.calls["mwConnect"] != 1 || base.calls["connect"] != 1 {
			t.Fatalf("calls = %v, want middleware and connect delegation", base.calls)
		}
	})

	t.Run("data", func(t *testing.T) {
		base := newEventCounter()
		h := urex.DataMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, []byte) {
			return func(ctx context.Context, conn urex.Conn, data []byte) {
				base.calls["mwData"]++
				next.HandleData(ctx, conn, data)
			}
		})(base)
		h.HandleData(ctx, 1, []byte("x"))
		if base.calls["mwData"] != 1 || base.calls["data"] != 1 {
			t.Fatalf("calls = %v, want middleware and data delegation", base.calls)
		}
	})

	t.Run("written", func(t *testing.T) {
		base := newEventCounter()
		h := urex.WrittenMiddleware(func(next urex.Handler) func(context.Context, urex.Conn, int) {
			return func(ctx context.Context, conn urex.Conn, n int) {
				base.calls["mwWritten"]++
				next.HandleWritten(ctx, conn, n)
			}
		})(base)
		h.HandleWritten(ctx, 1, 9)
		if base.calls["mwWritten"] != 1 || base.calls["written"] != 1 {
			t.Fatalf("calls = %v, want middleware and written delegation", base.calls)
		}
	})

	t.Run("disconnect", func(t *testing.T) {
		base := newEventCounter()
		h := urex.DisconnectMiddleware(func(next urex.Handler) func(context.Context, urex.Conn) {
			return func(ctx context.Context, conn urex.Conn) {
				base.calls["mwDisconnect"]++
				next.HandleDisconnect(ctx, conn)
			}
		})(base)
		h.HandleDisconnect(ctx, 1)
		if base.calls["mwDisconnect"] != 1 || base.calls["disconnect"] != 1 {
			t.Fatalf("calls = %v, want middleware and disconnect delegation", base.calls)
		}
	})

	t.Run("close", func(t *testing.T) {
		base := newEventCounter()
		h := urex.CloseMiddleware(func(next urex.Handler) func(context.Context, int32) {
			return func(ctx context.Context, fd int32) {
				base.calls["mwClose"]++
				next.HandleClose(ctx, fd)
			}
		})(base)
		h.HandleClose(ctx, 1)
		if base.calls["mwClose"] != 1 || base.calls["close"] != 1 {
			t.Fatalf("calls = %v, want middleware and close delegation", base.calls)
		}
	})

	t.Run("listen", func(t *testing.T) {
		base := newEventCounter()
		h := urex.ListenMiddleware(func(next urex.Handler) func(context.Context, urex.Listener) {
			return func(ctx context.Context, listener urex.Listener) {
				base.calls["mwListen"]++
				next.HandleListen(ctx, listener)
			}
		})(base)
		h.HandleListen(ctx, 1)
		if base.calls["mwListen"] != 1 || base.calls["listen"] != 1 {
			t.Fatalf("calls = %v, want middleware and listen delegation", base.calls)
		}
	})

	t.Run("ticked", func(t *testing.T) {
		base := newEventCounter()
		h := urex.TickedMiddleware(func(next urex.Handler) func(context.Context, int, time.Time) bool {
			return func(ctx context.Context, id int, at time.Time) bool {
				base.calls["mwTicked"]++
				return next.HandleTicked(ctx, id, at)
			}
		})(base)
		if !h.HandleTicked(ctx, 1, time.Now()) {
			t.Fatal("tick middleware returned false, want delegated true")
		}
		if base.calls["mwTicked"] != 1 || base.calls["ticked"] != 1 {
			t.Fatalf("calls = %v, want middleware and ticked delegation", base.calls)
		}
	})

	t.Run("error", func(t *testing.T) {
		base := newEventCounter()
		h := urex.ErrorMiddleware(func(next urex.Handler) func(context.Context, error) {
			return func(ctx context.Context, err error) {
				base.calls["mwError"]++
				next.HandleError(ctx, err)
			}
		})(base)
		h.HandleError(ctx, errBoom)
		if base.calls["mwError"] != 1 || base.calls["error"] != 1 || !errors.Is(base.errs[0], errBoom) {
			t.Fatalf("calls = %v errs = %v, want middleware and error delegation", base.calls, base.errs)
		}
	})

	t.Run("stop", func(t *testing.T) {
		base := newEventCounter()
		h := urex.StopMiddleware(func(next urex.Handler) func(context.Context) {
			return func(ctx context.Context) {
				base.calls["mwStop"]++
				next.HandleStop(ctx)
			}
		})(base)
		h.HandleStop(ctx)
		if base.calls["mwStop"] != 1 || base.calls["stop"] != 1 {
			t.Fatalf("calls = %v, want middleware and stop delegation", base.calls)
		}
	})
}
