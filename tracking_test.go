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

func TestConnectionTrackingMiddlewareLifecycle(t *testing.T) {
	var downstream trackingRecorder
	mw, participants := urex.ConnectionTrackingMiddleware(func(conn urex.Conn) string {
		return "conn"
	})
	h := urex.Apply(&downstream, mw)
	ctx := context.Background()

	h.HandleAccept(ctx, 42, 7)
	if downstream.accepts != 1 {
		t.Fatalf("downstream accept calls = %d, want 1", downstream.accepts)
	}
	if participants.Len() != 1 {
		t.Fatalf("participants len = %d, want 1", participants.Len())
	}
	p, ok := participants.Get(42)
	if !ok {
		t.Fatal("participant for conn 42 missing")
	}
	if got := p.Userdata(); got != "conn" {
		t.Fatalf("userdata = %q, want conn", got)
	}

	h.HandleDisconnect(ctx, 42)
	if downstream.disconnects != 1 {
		t.Fatalf("downstream disconnect calls = %d, want 1", downstream.disconnects)
	}
	if participants.Len() != 0 {
		t.Fatalf("participants len after disconnect = %d, want 0", participants.Len())
	}
	if _, ok := participants.Get(42); ok {
		t.Fatal("participant for conn 42 still present after disconnect")
	}
}

func TestConnectionTrackingMiddlewareCloseReleasesParticipant(t *testing.T) {
	var downstream trackingRecorder
	mw, participants := urex.ConnectionTrackingMiddleware(func(conn urex.Conn) string {
		return "conn"
	})
	h := urex.Apply(&downstream, mw)
	ctx := context.Background()

	h.HandleAccept(ctx, 42, 7)
	if participants.Len() != 1 {
		t.Fatalf("participants len after accept = %d, want 1", participants.Len())
	}

	h.HandleClose(ctx, 42)
	if downstream.closes != 1 {
		t.Fatalf("downstream close calls = %d, want 1", downstream.closes)
	}
	if participants.Len() != 0 {
		t.Fatalf("participants len after close = %d, want 0", participants.Len())
	}
	if _, ok := participants.Get(42); ok {
		t.Fatal("participant for conn 42 still present after close")
	}
}

type trackingRecorder struct {
	urex.NoopHandler
	accepts     int
	disconnects int
	closes      int
}

func (h *trackingRecorder) HandleAccept(context.Context, urex.Conn, urex.Listener) {
	h.accepts++
}

func (h *trackingRecorder) HandleDisconnect(context.Context, urex.Conn) {
	h.disconnects++
}

func (h *trackingRecorder) HandleClose(context.Context, int32) {
	h.closes++
}
