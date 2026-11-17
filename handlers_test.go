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

func TestEchoHandlerSatisfiesHandler(t *testing.T) {
	h := urex.NewEchoHandler(nil)
	var handler urex.Handler = h
	_ = handler
}

func TestDiscardHandlerSatisfiesHandler(t *testing.T) {
	h := urex.DiscardHandler{}
	var handler urex.Handler = &h
	handler.HandleAccept(context.Background(), 1, 10)
	handler.HandleData(context.Background(), 1, []byte("ignored"))
	handler.HandleDisconnect(context.Background(), 1)
}

func TestEchoAndForwardHandlersAllowNilRuntime(t *testing.T) {
	ctx := context.Background()

	echo := urex.NewEchoHandler(nil)
	echo.HandleData(ctx, 1, []byte("echo"))

	forward := urex.NewForwardHandler(nil, func(urex.Conn) urex.Conn { return 2 })
	forward.HandleData(ctx, 1, []byte("forward"))

	drop := urex.NewForwardHandler(nil, func(urex.Conn) urex.Conn { return -1 })
	drop.HandleData(ctx, 1, []byte("drop"))
}

func TestCountingHandler(t *testing.T) {
	h := &urex.CountingHandler{}
	h.HandleAccept(context.Background(), 1, 10)
	h.HandleData(context.Background(), 1, []byte("five5"))
	h.HandleData(context.Background(), 1, []byte("hi"))

	if h.Accepted != 1 {
		t.Fatalf("Accepted=%d, want 1", h.Accepted)
	}
	if h.Received != 7 {
		t.Fatalf("Received=%d, want 7", h.Received)
	}

	h.HandleAccept(context.Background(), 2, 10)
	if h.Accepted != 2 {
		t.Fatalf("Accepted=%d, want 2", h.Accepted)
	}
}

func TestCountingHandlerWritten(t *testing.T) {
	h := &urex.CountingHandler{}
	h.HandleWritten(context.Background(), 1, 100)
	if h.Sent != 100 {
		t.Fatalf("Sent=%d, want 100", h.Sent)
	}
}

func TestCountingHandlerDisconnect(t *testing.T) {
	h := &urex.CountingHandler{}
	h.HandleAccept(context.Background(), 1, 10)
	h.HandleDisconnect(context.Background(), 1)
	if h.Disconnected != 1 {
		t.Fatalf("Disconnected=%d, want 1", h.Disconnected)
	}
}

func TestForwardHandlerSatisfiesHandler(t *testing.T) {
	h := urex.NewForwardHandler(nil, func(c urex.Conn) urex.Conn { return 99 })
	var handler urex.Handler = h
	_ = handler
}
