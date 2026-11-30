// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"runtime"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/urex"
)

func workflowDrive(t *testing.T, rt *urex.Runtime, step func() error) error {
	t.Helper()
	due := time.Now().Add(2 * time.Second)
	var backoff iox.Backoff
	backoff.SetMax(100 * time.Microsecond)
	for time.Now().Before(due) {
		poll := rt.Poll()
		if poll != nil && poll != urex.ErrWouldBlock {
			t.Fatal(poll)
		}
		err := step()
		if err != urex.ErrMore && err != urex.ErrWouldBlock {
			return err
		}
		if err == urex.ErrMore || poll == nil {
			backoff.Reset()
		} else {
			backoff.Wait()
		}
	}
	t.Fatal("workflow stalled")
	return nil
}

func TestWorkflowEchoAndEOF(t *testing.T) {
	for _, mode := range []string{"lowered", "direct", "interpreted"} {
		t.Run(mode, func(t *testing.T) {
			var rt *urex.Runtime
			var e urex.Endpoint
			h := new(urex.ServeMux)
			h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
			var f *urex.Framed
			var p *urex.Policy[int]
			rt, f, p = nativeFixture(t, urex.FramedOptions{Residents: 1, Messages: 2, InboxSlots: 1}, h)
			peer := lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
			payloads := [][]byte{nil, []byte("request"), bytes.Repeat([]byte{0xa7}, 8192)}
			var wire []byte
			for _, payload := range payloads {
				wire = append(wire, assemblyWire(payload)...)
			}
			if _, err := peer.Write(wire); err != nil {
				t.Fatal(err)
			}
			if err := peer.(*net.TCPConn).CloseWrite(); err != nil {
				t.Fatal(err)
			}
			step := workflowStep(t, mode, f, p, e)
			if err := workflowDrive(t, rt, step); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return p.Stats().Residents == 0 })
			_ = peer.SetReadDeadline(time.Now().Add(time.Second))
			got, err := io.ReadAll(peer)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, wire) {
				t.Fatal("wire/order changed")
			}
			if step() != nil || p.Stats().Used != (urex.Resources{}) {
				t.Fatal("terminal ownership")
			}
		})
	}
}

func TestWorkflowLengthBranch(t *testing.T) {
	for _, mode := range []string{"lowered", "direct", "interpreted"} {
		t.Run(mode, func(t *testing.T) {
			var rt *urex.Runtime
			var e urex.Endpoint
			h := new(urex.ServeMux)
			h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
			var f *urex.Framed
			var p *urex.Policy[int]
			rt, f, p = nativeFixture(t, urex.FramedOptions{Residents: 1, Messages: 1}, h)
			peer := lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
			if _, err := peer.Write(assemblyWire(bytes.Repeat([]byte{'x'}, 8193))); err != nil {
				t.Fatal(err)
			}
			step := workflowStep(t, mode, f, p, e)
			pollLifetimeUntil(t, rt, func() bool { return step() == urex.ErrMore })
			if err := step(); err != urex.ErrMore {
				t.Fatalf("length branch: %v", err)
			}
			if err := step(); err != urex.ErrClosed {
				t.Fatalf("branch abort: %v", err)
			}
			pollLifetimeUntil(t, rt, func() bool { return p.Stats().Residents == 0 })
			if p.Stats().Used != (urex.Resources{}) || step() != urex.ErrClosed {
				t.Fatal("branch cleanup lost ownership or terminal outcome")
			}
		})
	}
}

func TestWorkflowExpiryWithAcceptedSend(t *testing.T) {
	for _, mode := range []string{"lowered", "direct", "interpreted"} {
		t.Run(mode, func(t *testing.T) { workflowExpiry(t, mode) })
	}
}
func workflowExpiry(t *testing.T, mode string) {
	for _, submitted := range []bool{false, true} {
		t.Run(map[bool]string{false: "queued", true: "host"}[submitted], func(t *testing.T) {
			var rt *urex.Runtime
			var e urex.Endpoint
			h := new(urex.ServeMux)
			h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
			var f *urex.Framed
			var p *urex.Policy[int]
			rt, f, p = nativeFixture(t, urex.FramedOptions{Residents: 1, Messages: 1}, h)
			peer := lifetimeClient(t, rt)
			pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
			step := workflowStep(t, mode, f, p, e)
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			if err := step(); err != urex.ErrWouldBlock {
				t.Fatal(err)
			}
			runtime.ReadMemStats(&after)
			if before.Mallocs != after.Mallocs {
				t.Fatal("first workflow activation allocated")
			}
			if n := testing.AllocsPerRun(100, func() {
				if step() != urex.ErrWouldBlock {
					t.Fatal("unexpected advance")
				}
			}); n != 0 {
				t.Fatal("wait allocated")
			}
			if _, err := peer.Write(assemblyWire([]byte("owned"))); err != nil {
				t.Fatal(err)
			}
			pollLifetimeUntil(t, rt, func() bool { return step() == urex.ErrMore })
			for range 3 {
				if err := step(); err != urex.ErrMore {
					t.Fatal(err)
				}
			}
			if submitted {
				_ = rt.Poll()
			}
			if err := p.Deadline(e, time.Now().Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
			err := step()
			if submitted && err != urex.ErrWouldBlock {
				t.Fatalf("host release inferred from expiry: %v", err)
			}
			if err == urex.ErrWouldBlock {
				err = workflowDrive(t, rt, step)
			}
			if err != urex.ErrDeadline {
				t.Fatal(err)
			}
			if err = rt.Shutdown(); err != nil {
				t.Fatal(err)
			}
			if p.Stats().Used != (urex.Resources{}) {
				t.Fatal("abort debt leaked")
			}
			if err = f.Abort(e); err != urex.ErrClosed {
				t.Fatal("retired identity accepted")
			}
		})
	}
}

func TestWorkflowCapacityWakeRefreshesContext(t *testing.T) {
	for _, mode := range []string{"lowered", "direct", "interpreted"} {
		t.Run(mode, func(t *testing.T) { workflowCapacityWake(t, mode) })
	}
}
func workflowCapacityWake(t *testing.T, mode string) {
	var rt *urex.Runtime
	var e urex.Endpoint
	h := new(urex.ServeMux)
	h.OnAccept(func(_ context.Context, c urex.Conn, _ urex.Listener) { e, _ = rt.Endpoint(c) })
	var f *urex.Framed
	var p *urex.Policy[int]
	rt, f, p = nativePolicyFixture(t, urex.FramedOptions{Residents: 1, Messages: 1, Records: 1, Blocks: 2}, h, func(o *urex.PolicyOptions[int]) {
		o.Initialize = func(s *int, _ urex.Admission) error { *s = 1; return nil }
		o.Rules = []urex.PolicyRule[int]{{At: urex.ResumeFrontier, Check: func(v urex.PolicyView[int]) bool { return *v.Local == 1 }}}
	})
	peer := lifetimeClient(t, rt)
	pollLifetimeUntil(t, rt, func() bool { return e != (urex.Endpoint{}) })
	hold, err := f.Borrow(e, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = peer.Write(assemblyWire([]byte("retained"))); err != nil {
		t.Fatal(err)
	}
	step := workflowStep(t, mode, f, p, e)
	pollLifetimeUntil(t, rt, func() bool { return step() == urex.ErrMore })
	if step() != urex.ErrMore || step() != urex.ErrWouldBlock {
		t.Fatal("expected output pressure")
	}
	local, _ := p.Local(e)
	*local = 0
	if err = hold.Abort(); err != nil {
		t.Fatal(err)
	}
	if err = step(); err != urex.ErrPolicyGuard {
		t.Fatalf("stale context advanced: %v", err)
	}
	if err = rt.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if p.Stats().Used != (urex.Resources{}) {
		t.Fatal("guard discarded message ownership")
	}
}
