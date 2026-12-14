// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"runtime"
	"testing"
	"time"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/zcall"
)

//go:noinline
func runtimeWithFinalizedRead(finalized chan<- struct{}) *Runtime {
	backing := new([8192]byte)
	runtime.SetFinalizer(backing, func(*[8192]byte) { finalized <- struct{}{} })
	rt := &Runtime{
		handler:  NoopHandler{},
		connBufs: map[Conn][]byte{-1: backing[:]},
		closing:  make(map[Conn]struct{}),
		sends:    map[Conn]*connSendState{-1: {receiving: inputInFlight}},
		cancelStarter: func(takt.Token) (takt.Token, error) {
			return 124, nil
		},
	}
	rt.rememberRoute(123, runtimeRouteRecv, -1)
	return rt
}

func TestCloseRetainsUnpooledReadUntilTargetCompletion(t *testing.T) {
	finalized := make(chan struct{}, 1)
	rt := runtimeWithFinalizedRead(finalized)
	if err := rt.Close(-1); err != nil {
		t.Fatal(err)
	}
	if !RuntimeWorldValid(rt.snapshotWorld()) {
		t.Fatal("closing receive must retain its backing witness")
	}
	checkRetained := func() {
		t.Helper()
		for range 3 {
			runtime.GC()
			select {
			case <-finalized:
				t.Fatal("receive backing reclaimed before target completion")
			default:
			}
		}
	}
	checkRetained()
	rt.handleExtCQE(context.Background(), tokenExtCQE(124, 0, 0))
	checkRetained()
	rt.handleExtCQE(context.Background(), tokenExtCQE(123, -int32(zcall.ECANCELED), 0))
	if !RuntimeWorldValid(rt.snapshotWorld()) {
		t.Fatal("terminal receive must retire its backing witness")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		select {
		case <-finalized:
			runtime.KeepAlive(rt)
			return
		default:
		}
	}
	t.Fatal("receive backing remained rooted after target retirement")
}

func TestRuntimeWorldRejectsReceiveWithoutBacking(t *testing.T) {
	world := RuntimeWorld{
		ClosingConns: map[Conn]struct{}{-1: {}},
		ReadingConns: map[Conn]struct{}{-1: {}},
		Routes: map[takt.Token]RuntimeRoute{
			123: {Kind: RuntimeRouteRecv, Conn: -1},
		},
	}
	if RuntimeWorldValid(world) {
		t.Fatal("a live receive without a backing witness must be invalid")
	}
	world.Routes[123] = RuntimeRoute{Kind: RuntimeRouteRecv, Conn: -1, ReadBufferRetained: true}
	if !RuntimeWorldValid(world) {
		t.Fatal("a retiring receive with backing must remain valid")
	}
}
