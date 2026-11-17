// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"testing"
	"time"

	"code.hybscloud.com/urex"
)

func TestMaxConnectionsMiddlewareAllows(t *testing.T) {
	var accepted int
	base := &testCountHandler{accept: func() { accepted++ }}
	mw := urex.MaxConnectionsMiddleware(2, nil)
	h := mw(base)
	ctx := context.Background()

	h.HandleAccept(ctx, 1, 10)
	h.HandleAccept(ctx, 2, 10)
	if accepted != 2 {
		t.Fatalf("accepted=%d, want 2", accepted)
	}
}

func TestMaxConnectionsMiddlewareRejectsNonPositiveLimit(t *testing.T) {
	tests := []struct {
		name  string
		limit int
	}{
		{name: "zero", limit: 0},
		{name: "negative", limit: -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic")
				}
			}()

			_ = urex.MaxConnectionsMiddleware(tt.limit, nil)
		})
	}
}

func TestMaxConnectionsMiddlewareRejects(t *testing.T) {
	var accepted int
	base := &testCountHandler{accept: func() { accepted++ }}
	mw := urex.MaxConnectionsMiddleware(1, nil)
	h := mw(base)
	ctx := context.Background()

	h.HandleAccept(ctx, 1, 10)
	h.HandleAccept(ctx, 2, 10)
	if accepted != 1 {
		t.Fatalf("accepted=%d, want 1", accepted)
	}
}

func TestMaxConnectionsMiddlewareRelease(t *testing.T) {
	var accepted int
	base := &testCountHandler{accept: func() { accepted++ }}
	mw := urex.MaxConnectionsMiddleware(1, nil)
	h := mw(base)
	ctx := context.Background()

	h.HandleAccept(ctx, 1, 10)
	h.HandleDisconnect(ctx, 1)
	h.HandleAccept(ctx, 2, 10)
	if accepted != 2 {
		t.Fatalf("accepted=%d, want 2 (slot freed by disconnect)", accepted)
	}
}

func TestMaxConnectionsMiddlewareCloseReleasesSlot(t *testing.T) {
	var accepted int
	base := &testCountHandler{accept: func() { accepted++ }}
	mw := urex.MaxConnectionsMiddleware(1, nil)
	h := mw(base)
	ctx := context.Background()

	h.HandleAccept(ctx, 1, 10)
	h.HandleClose(ctx, 1)
	h.HandleAccept(ctx, 2, 10)
	if accepted != 2 {
		t.Fatalf("accepted=%d, want 2 (slot freed by close)", accepted)
	}
}

type testCountHandler struct {
	urex.NoopHandler
	accept  func()
	connect func()
	ticked  func() bool
}

func (h *testCountHandler) HandleAccept(_ context.Context, _ urex.Conn, _ urex.Listener) {
	if h.accept != nil {
		h.accept()
	}
}

func (h *testCountHandler) HandleConnect(_ context.Context, _ urex.Conn) {
	if h.connect != nil {
		h.connect()
	}
}

func TestMaxConnectionsMiddlewareCountsOutboundConnections(t *testing.T) {
	var connected int
	base := &testCountHandler{connect: func() { connected++ }}
	h := urex.MaxConnectionsMiddleware(1, nil)(base)
	ctx := context.Background()

	h.HandleConnect(ctx, 1)
	h.HandleConnect(ctx, 2)
	if connected != 1 {
		t.Fatalf("connected = %d, want 1", connected)
	}

	h.HandleDisconnect(ctx, 1)
	h.HandleConnect(ctx, 2)
	if connected != 2 {
		t.Fatalf("connected after release = %d, want 2", connected)
	}
}

func (h *testCountHandler) HandleTicked(_ context.Context, _ int, _ time.Time) bool {
	if h.ticked != nil {
		return h.ticked()
	}
	return true
}

func TestIdleTimeoutMiddlewareRejectsNonPositiveDuration(t *testing.T) {
	tests := []struct {
		name    string
		maxIdle time.Duration
	}{
		{name: "zero", maxIdle: 0},
		{name: "negative", maxIdle: -time.Nanosecond},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic")
				}
			}()

			_ = urex.IdleTimeoutMiddleware(tt.maxIdle, nil)
		})
	}
}

func TestIdleTimeoutMiddlewareAllowsNilRuntimeOnExpiry(t *testing.T) {
	var ticked int
	base := &testCountHandler{
		ticked: func() bool {
			ticked++
			return false
		},
	}
	mw := urex.IdleTimeoutMiddleware(time.Nanosecond, nil)
	h := mw(base)
	ctx := context.Background()

	h.HandleAccept(ctx, 1, 10)
	if keep := h.HandleTicked(ctx, 1, time.Now().Add(time.Second)); keep {
		t.Fatal("HandleTicked()=true, want false")
	}
	if ticked != 1 {
		t.Fatalf("ticked=%d, want 1", ticked)
	}
}

func TestIdleTimeoutMiddlewareCoversActivityAndRemovalEvents(t *testing.T) {
	base := newEventCounter()
	mw := urex.IdleTimeoutMiddleware(time.Hour, nil)
	h := mw(base)
	ctx := context.Background()

	h.HandleConnect(ctx, 1)
	h.HandleData(ctx, 1, []byte("x"))
	h.HandleWritten(ctx, 1, 1)
	h.HandleDisconnect(ctx, 1)
	h.HandleAccept(ctx, 2, 10)
	h.HandleClose(ctx, 2)

	if keep := h.HandleTicked(ctx, 1, time.Now().Add(2*time.Hour)); !keep {
		t.Fatal("HandleTicked()=false, want delegated true")
	}
	for _, name := range []string{"connect", "data", "written", "disconnect", "accept", "close", "ticked"} {
		if base.calls[name] != 1 {
			t.Fatalf("%s calls = %d, want 1; calls=%v", name, base.calls[name], base.calls)
		}
	}
}
