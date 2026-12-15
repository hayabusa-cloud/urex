// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/urex"
)

// The server commits to one response only after peer EOF makes the two-byte
// request unambiguous. The owner rechecks the endpoint's grant at dispatch.
func TestGuardedPeerReply(t *testing.T) {
	for _, tc := range []struct {
		name   string
		input  []byte
		revoke bool
		block  bool
		want   []byte
	}{
		{"granted", []byte{7, 0x35}, false, false, []byte{7, 0xca}},
		{"revoked", []byte{7, 0x35}, true, false, nil},
		{"blocked_then_granted", []byte{7, 0x35}, false, true, []byte{7, 0xca}},
		{"blocked_then_revoked", []byte{7, 0x35}, true, true, nil},
		{"trailing", []byte{7, 0x35, 0}, false, false, nil},
		{"truncated", []byte{7}, false, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			server, addr := startPeerServer(t, ctx)
			w, policy := &server.writer, server.policy
			peer := sendRequest(t, addr, tc.input)
			pending, err := server.read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if (pending != nil) != (len(tc.input) == 2) {
				t.Fatalf("unexpected pending reply for %x", tc.input)
			}
			if tc.block {
				held, err := w.stream.Borrow(w.endpoint, 1)
				if err != nil {
					t.Fatal(err)
				}
				receipt, next, err := w.offer(policy, pending)
				if !iox.IsWouldBlock(err) || receipt != nil || next != pending {
					t.Fatalf("refused offer = %p, %p, %v", receipt, next, err)
				}
				if err := held.Abort(); err != nil {
					t.Fatal(err)
				}
			}
			if tc.revoke {
				grant, ok := policy.Local(w.endpoint)
				if !ok {
					t.Fatal("endpoint no longer live")
				}
				*grant = false
			}
			receipt, err := server.admit(ctx, pending)
			if err != nil || (receipt != nil) != (tc.want != nil) {
				t.Fatalf("admission returned %p, %v for %x", receipt, err, tc.input)
			}
			if pending != nil {
				if _, _, live := pending.TryResume(nil); live {
					t.Fatal("admission left the suspension pending")
				}
			}
			if receipt != nil {
				// Revoke permission before the first poll can submit the write.
				result, ok := receipt.Observe()
				if !ok || result.Done || result.Released || result.Written != 0 {
					t.Fatalf("new receipt = %+v, live = %v", result, ok)
				}
				grant, ok := policy.Local(w.endpoint)
				if !ok {
					t.Fatal("endpoint lost at admission")
				}
				*grant = false
			}
			if err := server.finish(ctx, receipt); err != nil {
				t.Fatal(err)
			}
			if receipt != nil {
				if _, ok := receipt.Observe(); ok {
					t.Fatal("reply receipt still live after finish")
				}
			}
			got, err := io.ReadAll(peer)
			if err != nil || !bytes.Equal(got, tc.want) {
				t.Fatalf("peer %x, want %x, error %v", got, tc.want, err)
			}
		})
	}
}

func TestGuardedPeerInterrupted(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before bool
		abort  bool
		want   error
		wire   []byte
	}{
		{"cancel_before_admission", true, false, context.Canceled, nil},
		{"cancel_after_admission", false, false, context.Canceled, []byte{7, 0xca}},
		{"abort_before_admission", true, true, urex.ErrClosed, nil},
		{"abort_after_admission", false, true, urex.ErrClosed, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			s, addr := startPeerServer(t, ctx)
			peer := sendRequest(t, addr, []byte{7, 0x35})
			pending, err := s.read(ctx)
			if err != nil || pending == nil {
				t.Fatalf("read = %p, %v", pending, err)
			}
			interrupt := func() {
				if !tc.abort {
					cancel()
				} else if err := s.writer.stream.Abort(s.writer.endpoint); err != nil {
					t.Fatal(err)
				}
			}
			if tc.before {
				interrupt()
			}
			receipt, err := s.admit(ctx, pending)
			if _, _, live := pending.TryResume(nil); live {
				t.Fatal("interruption left the suspension pending")
			}
			if tc.before {
				if receipt != nil || !errors.Is(err, tc.want) {
					t.Fatalf("admission = %p, %v", receipt, err)
				}
			} else {
				if receipt == nil || err != nil {
					t.Fatalf("admission = %p, %v", receipt, err)
				}
				interrupt()
				if err := s.finish(ctx, receipt); !errors.Is(err, tc.want) {
					t.Fatalf("finish = %v, want %v", err, tc.want)
				}
				if _, live := receipt.Observe(); live {
					t.Fatal("interruption left the receipt live")
				}
			}
			if err := s.rt.Shutdown(); err != nil {
				t.Fatal(err)
			}
			// Cancellation leaves accepted work with the provider. An abort
			// before the first poll stops the queued write before submission.
			if got, err := io.ReadAll(peer); err != nil || !bytes.Equal(got, tc.wire) {
				t.Fatalf("peer %x, want %x, error %v", got, tc.wire, err)
			}
		})
	}
}

func sendRequest(t *testing.T, addr string, input []byte) net.Conn {
	t.Helper()
	peer, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	if err = peer.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := peer.Write(input); err != nil || n != len(input) {
		t.Fatal(n, err)
	}
	if err = peer.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	return peer
}

func startPeerServer(t *testing.T, ctx context.Context) (*peerServer, string) {
	t.Helper()
	server, err := newPeerServer(guardedHandler())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.rt.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if err := server.rt.Start(ctx); err != nil {
		t.Fatal(err)
	}
	listener, err := sock.ListenTCP4(&sock.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := server.rt.ListenFD(int32(listener.FD().Raw())); err != nil {
		listener.Close()
		t.Fatal(err)
	}
	return server, addr
}

func TestGuardedPeerReset(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	server, addr := startPeerServer(t, ctx)
	wait, stop := context.WithTimeout(ctx, 15*time.Millisecond)
	_, err := server.read(wait)
	stop()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("before admission", err)
	}
	peer, err := net.DialTimeout("tcp4", addr, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if _, err := peer.Write([]byte{7, 0x35}); err != nil {
		t.Fatal(err)
	}
	if err := server.drive(ctx, func() error {
		if server.input.Observe().Left.length == 2 {
			return nil
		}
		return iox.ErrWouldBlock
	}); err != nil {
		t.Fatal(err)
	}
	if err := peer.(*net.TCPConn).SetLinger(0); err != nil {
		t.Fatal(err)
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	pending, err := server.read(ctx)
	if pending != nil || !errors.Is(err, urex.ErrClosed) || ctx.Err() != nil {
		t.Fatalf("reset produced %v, %v with context %v", pending, err, ctx.Err())
	}
}

// Every split has the same residual, including overflow. A complete prefix
// still needs peer EOF before the reply can be constructed.
func TestPeerReplyInputPartitions(t *testing.T) {
	var reply wireReply
	data := []byte{7, 0x35, 9, 10, 11}
	for n := range len(data) + 1 {
		var initial requestHistory
		want := observeBytes(initial, data[:n])
		if pending := reply.prepareReply(want); pending != nil {
			pending.Discard()
			t.Fatal("reply before EOF")
		}
		for cut := range n + 1 {
			got := observeBytes(observeBytes(initial, data[:cut]), data[cut:n])
			if got != want {
				t.Fatalf("length %d split %d: %+v vs %+v", n, cut, got, want)
			}
			pending := reply.prepareReply(got.Step(inputEvent{end: true}))
			if (pending != nil) != (n == 2) {
				t.Fatalf("length %d split %d", n, cut)
			}
			if pending != nil {
				pending.Discard()
			}
		}
	}
}
