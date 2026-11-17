// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"context"
	"errors"
	"testing"
	"time"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/zcall"
)

func TestRuntimeRemoveTimerDefersErrorCallbackShutdown(t *testing.T) {
	for _, phase := range []string{"before-start", "after-start"} {
		t.Run(phase, func(t *testing.T) {
			var rt *Runtime
			active, delivered, stopped := false, 0, 0
			h := new(ServeMux)
			h.OnError(func(_ context.Context, err error) {
				if !errors.Is(err, zcall.EIO) {
					t.Errorf("unexpected runtime error: %v", err)
					return
				}
				active = true
				defer func() { active = false }()
				if err := rt.Shutdown(); !errors.Is(err, ErrWouldBlock) {
					t.Errorf("Shutdown during timer error = %v, want ErrWouldBlock", err)
				}
				want := ErrNotStarted
				if phase == "after-start" {
					want = ErrWouldBlock
				}
				if err := rt.Poll(); !errors.Is(err, want) {
					t.Errorf("Poll during timer error = %v, want %v", err, want)
				}
			})
			h.OnError(func(context.Context, error) {
				delivered++
				if stopped != 0 {
					t.Error("shutdown overtook timer error delivery")
				}
			})
			h.OnStop(func(context.Context) {
				stopped++
				if active || delivered != 1 {
					t.Error("shutdown interrupted timer error delivery")
				}
			})
			rt = newInternalTestRuntime(t, h)
			if phase == "after-start" {
				if err := rt.Start(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			id, err := rt.RegisterTimer(time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			rt.cancelStarter = func(takt.Token) (takt.Token, error) {
				rt.cancelStarter = nil
				return 0, zcall.EIO
			}
			rt.RemoveTimer(id)
			if !rt.stopComplete || stopped != 1 || delivered != 1 {
				t.Fatalf("terminal state: complete=%t stopped=%d delivered=%d", rt.stopComplete, stopped, delivered)
			}
		})
	}
}

func TestRuntimeListenRetainsOwnershipOnDeferredShutdownError(t *testing.T) {
	for _, entry := range []string{"Listen", "ListenFD"} {
		t.Run(entry, func(t *testing.T) {
			var rt *Runtime
			var listener Listener
			var reported []error
			h := new(ServeMux)
			h.OnListen(func(_ context.Context, l Listener) {
				listener = l
				if err := rt.Shutdown(); !errors.Is(err, ErrWouldBlock) {
					t.Errorf("Shutdown during notification = %v, want ErrWouldBlock", err)
				}
			})
			h.OnError(func(_ context.Context, err error) { reported = append(reported, err) })
			rt = newInternalTestRuntime(t, h)
			// Keep the real accept target live by rejecting cancellation submission.
			rt.cancelStarter = func(takt.Token) (takt.Token, error) { return 0, zcall.EIO }
			t.Cleanup(func() { rt.cancelStarter = nil })
			if entry == "Listen" {
				if err := rt.Listen("tcp4", "127.0.0.1:0"); err != nil {
					t.Fatalf("accepted Listen returned a shutdown error: %v", err)
				}
			} else {
				ln, fd := testTCPListenerFD(t)
				source := iofd.FD(fd)
				owned, err := source.Dup()
				if err != nil {
					ln.Close()
					t.Fatal(err)
				}
				if err := ln.Close(); err != nil {
					owned.Close()
					t.Fatal(err)
				}
				if err := rt.ListenFD(int32(owned)); err != nil {
					owned.Close()
					t.Fatalf("accepted ListenFD returned a shutdown error: %v", err)
				}
			}
			if _, ok := rt.listeners[listener]; !ok {
				t.Fatal("incomplete shutdown lost listener ownership")
			}
			if rt.stopComplete || !rt.stopped || rt.dispatchActive {
				t.Fatalf("incomplete shutdown state: complete=%t stopped=%t dispatch=%t", rt.stopComplete, rt.stopped, rt.dispatchActive)
			}
			sawDrainError := false
			for _, err := range reported {
				sawDrainError = sawDrainError || errors.Is(err, ErrDrainTimeout)
			}
			if !sawDrainError {
				t.Fatalf("shutdown error was not reported: %v", reported)
			}
			if _, errno := zcall.Syscall4(iofd.SYS_FCNTL, uintptr(listener.Fd()), iofd.F_GETFL, 0, 0); errno != 0 {
				t.Fatalf("listener closed with a live target: %v", zcall.Errno(errno))
			}
			rt.cancelStarter = nil
			if err := rt.Shutdown(); err != nil {
				t.Fatalf("shutdown retry: %v", err)
			}
			if !rt.stopComplete || len(rt.listeners) != 0 {
				t.Fatal("shutdown retry did not retire the listener")
			}
			if _, errno := zcall.Syscall4(iofd.SYS_FCNTL, uintptr(listener.Fd()), iofd.F_GETFL, 0, 0); errno != uintptr(zcall.EBADF) {
				t.Fatalf("retired listener errno = %v, want EBADF", zcall.Errno(errno))
			}
		})
	}
}
