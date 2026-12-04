// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"net"
	"testing"
	"time"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/iox"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/spin"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/urex/examples/workflow"
)

type workflowHarness struct {
	rt            *urex.Runtime
	f             *urex.Framed
	p             *urex.Policy[int]
	e             urex.Endpoint
	peer          *sock.NetSocket
	lowered       workflow.Echo
	direct        directEcho
	source        *sourceWorkflow
	mode          string
	input, output [33]byte
	backoff       iox.Backoff
}

func newWorkflowHarness(t testing.TB, mode string) *workflowHarness {
	t.Helper()
	h := &workflowHarness{mode: mode, input: [33]byte{32, 1, 2, 3}}
	if mode == "Interpreted" {
		h.source = newSourceWorkflow(t)
	}
	mux := new(urex.ServeMux)
	mux.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) {
		fd := iofd.NewFD(int(c))
		if err := sock.SetTCPNoDelay(&fd, true); err != nil {
			t.Fatal(err)
		}
		h.e, _ = h.rt.Endpoint(c)
	})
	h.rt, h.f, h.p = nativeFixture(t, urex.FramedOptions{Residents: 1, Messages: 1}, mux)
	addr := attachRuntimeListener(t, h.rt)
	tcp, err := net.ResolveTCPAddr("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	h.peer, err = sock.NewNetTCPSocket(false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.peer.Close() })
	if err = sock.SetTCPNoDelay(h.peer.FD(), true); err != nil {
		t.Fatal(err)
	}
	if err = h.peer.Connect(sock.NewSockaddrInet4([4]byte{127, 0, 0, 1}, uint16(tcp.Port))); err != nil && err != sock.ErrInProgress {
		t.Fatal(err)
	}
	h.backoff.SetMax(100 * time.Microsecond)
	due := time.Now().Add(time.Second)
	for h.e == (urex.Endpoint{}) && time.Now().Before(due) {
		if err = h.rt.Poll(); err != nil && err != urex.ErrWouldBlock {
			t.Fatal(err)
		}
	}
	if h.e == (urex.Endpoint{}) {
		t.Fatal("accept timed out")
	}
	t.Cleanup(func() {
		_ = h.f.Abort(h.e)
		for range 1000 {
			_ = h.rt.Poll()
			err := h.step()
			if err != urex.ErrMore && err != urex.ErrWouldBlock {
				return
			}
		}
		t.Error("workflow cleanup stalled")
	})
	return h
}

func (h *workflowHarness) step() error {
	if h.mode == "Direct" {
		return h.direct.step(h.f, h.p, h.e)
	}
	if h.mode == "Interpreted" {
		return h.source.Step(h.f, h.p, h.e)
	}
	return h.lowered.Step(h.f, h.p, h.e)
}

func (h *workflowHarness) cycle() {
	sent, received, advances, idle := 0, 0, 0, 0
	for sent < 33 || received < 33 || advances < 5 {
		progress := false
		if sent < 33 {
			n, err := h.peer.Write(h.input[sent:])
			if n > 0 {
				sent += n
			}
			progress = n > 0
			if err != nil && err != iox.ErrWouldBlock {
				panic(err)
			}
		}
		poll := h.rt.Poll()
		if poll != nil && poll != urex.ErrWouldBlock {
			panic(poll)
		}
		if advances < 5 {
			err := h.step()
			if err == urex.ErrMore {
				advances++
				progress = true
			} else if err != urex.ErrWouldBlock {
				panic("workflow result")
			}
		}
		if received < 33 {
			n, err := h.peer.Read(h.output[received:])
			if n > 0 {
				received += n
			}
			progress = progress || n > 0
			if err != nil && err != iox.ErrWouldBlock {
				panic(err)
			}
		}
		if progress || poll == nil {
			idle = 0
			h.backoff.Reset()
		} else if idle < 32 {
			spin.Pause()
			idle++
		} else {
			h.backoff.Wait()
		}
	}
	if h.input != h.output {
		panic("workflow wire mismatch")
	}
}

func BenchmarkWorkflowRoundTrip32(b *testing.B) {
	for _, mode := range []string{"Lowered", "Direct", "Interpreted"} {
		b.Run(mode, func(b *testing.B) {
			h := newWorkflowHarness(b, mode)
			b.ReportAllocs()
			b.SetBytes(32)
			b.ResetTimer()
			for range b.N {
				h.cycle()
			}
		})
	}
}

func TestWorkflowFirstAndReusedIOAllocations(t *testing.T) {
	for _, mode := range []string{"Lowered", "Direct", "Interpreted"} {
		t.Run(mode, func(t *testing.T) { workflowAllocations(t, mode) })
	}
}
func workflowAllocations(t *testing.T, mode string) {
	h := newWorkflowHarness(t, mode)
	// The test peer sleeps when I/O is delayed. Provision its goroutine's
	// sleep timer before measuring the first request on the fresh workflow.
	h.backoff.Wait()
	h.backoff.Reset()
	if n := urex.FirstUseAllocs(h.cycle); n != 0 {
		t.Fatalf("first I/O allocations %v", n)
	}
	if n := testing.AllocsPerRun(100, h.cycle); n != 0 {
		t.Fatalf("reused I/O allocations %v", n)
	}
}
