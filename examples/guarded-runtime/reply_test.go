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
			peer, err := net.DialTimeout("tcp4", addr, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			if err = peer.SetDeadline(time.Now().Add(6 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if n, err := peer.Write(tc.input); err != nil || n != len(tc.input) {
				t.Fatal(n, err)
			}
			if err = peer.(*net.TCPConn).CloseWrite(); err != nil {
				t.Fatal(err)
			}
			pending, err := server.read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if (pending != nil) != (len(tc.input) == 2) {
				t.Fatalf("unexpected pending reply for %x", tc.input)
			}
			if pending != nil {
				if tc.block {
					held, err := w.stream.Borrow(w.endpoint, 1)
					if err != nil {
						t.Fatal(err)
					}
					next, err := w.offer(policy, pending)
					if !iox.IsWouldBlock(err) || next != pending {
						t.Fatalf("refused offer = %p, %v", next, err)
					}
					if _, ok := w.receipt.Observe(); ok {
						t.Fatal("refused offer issued a receipt")
					}
					if err := held.Abort(); err != nil {
						t.Fatal(err)
					}
					pending = next
				}
				grant, ok := policy.Local(w.endpoint)
				if !ok {
					t.Fatal("endpoint no longer live")
				}
				*grant = !tc.revoke
			}
			if err := server.finish(ctx, pending); err != nil {
				t.Fatal(err)
			}
			if _, ok := w.receipt.Observe(); ok {
				t.Fatal("reply receipt still live after finish")
			}
			got, err := io.ReadAll(peer)
			if err != nil || !bytes.Equal(got, tc.want) {
				t.Fatalf("peer %x, want %x, error %v", got, tc.want, err)
			}
		})
	}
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
	data := []byte{7, 0x35, 9, 10, 11}
	for n := range len(data) + 1 {
		var initial requestHistory
		want := observeBytes(initial, data[:n])
		if pending := prepareReply(want); pending != nil {
			pending.Discard()
			t.Fatal("reply before EOF")
		}
		for cut := range n + 1 {
			got := observeBytes(observeBytes(initial, data[:cut]), data[cut:n])
			if got != want {
				t.Fatalf("length %d split %d: %+v vs %+v", n, cut, got, want)
			}
			pending := prepareReply(got.Step(inputEvent{end: true}))
			if (pending != nil) != (n == 2) {
				t.Fatalf("length %d split %d", n, cut)
			}
			if pending != nil {
				pending.Discard()
			}
		}
	}
}
