// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package urex_test

import (
	"testing"
	"time"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func TestBackendDuration(t *testing.T) {
	for _, name := range []string{"idle", "with NOP"} {
		t.Run(name, func(t *testing.T) {
			b := newTestBackend(t)
			const duration = 100 * time.Millisecond
			start := time.Now()
			timer, err := b.Submit(urex.TimeoutOp{Duration: duration})
			if err != nil {
				t.Fatal(err)
			}
			want := map[takt.Token]int32{timer: -int32(zcall.ETIME)}
			if name == "with NOP" {
				nop, err := b.Submit(urex.NopOp{})
				if err != nil {
					t.Fatal(err)
				}
				want[nop] = 0
			}
			var out [2]urex.Completion
			var wait iox.Backoff
			for len(want) > 0 && time.Since(start) < 5*time.Second {
				n, err := b.Poll(out[:])
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range out[:n] {
					res, ok := want[c.Token]
					if !ok || c.Value.Res != res {
						t.Fatalf("unexpected completion %+v, pending %v", c, want)
					}
					if c.Token == timer && time.Since(start) < duration {
						t.Fatal("early clock expiry")
					}
					delete(want, c.Token)
				}
				if n == 0 {
					wait.Wait()
				}
			}
			if len(want) > 0 {
				t.Fatalf("missing completions %v", want)
			}
		})
	}
}

// An exclusive owner queues both entries before waiting. The count is the
// exact number of terminal results still owed, including on an enqueue error.
type deadlineQueue interface {
	SQAvailable() int
	Read(uring.SQEContext, []byte, ...uring.OpOptionFunc) error
	LinkTimeout(uring.SQEContext, time.Duration, ...uring.OpOptionFunc) error
}

func queueDeadline(r deadlineQueue, read, timer uring.SQEContext, buf []byte, duration time.Duration) (int, error) {
	if r.SQAvailable() < 2 {
		return 0, iox.ErrWouldBlock
	}
	if err := r.Read(read, buf); err != nil {
		return 0, err
	}
	if err := r.LinkTimeout(timer, duration); err != nil {
		return 1, err
	}
	return 2, nil
}

// Exercise the recipe's accepted-prefix branches while a real ring owns any
// read that was actually admitted.
type refusedDeadline struct {
	*uring.Uring
	space int
}

func (q refusedDeadline) SQAvailable() int { return q.space }
func (refusedDeadline) LinkTimeout(uring.SQEContext, time.Duration, ...uring.OpOptionFunc) error {
	return iox.ErrWouldBlock
}

func TestDeadlinePair(t *testing.T) {
	for _, name := range []string{"unlinked", "deadline first", "read first"} {
		t.Run(name, func(t *testing.T) {
			b := newTestBackend(t)
			pair, err := sock.UnixSocketPair()
			if err != nil {
				t.Fatal(err)
			}
			defer pair[0].Close()
			defer pair[1].Close()
			if err := pair[0].FD().SetNonblock(false); err != nil {
				t.Fatal(err)
			}
			fd := int32(pair[0].FD().Raw())
			var buf [1]byte
			write := func() {
				t.Helper()
				if n, err := pair[1].Write([]byte{7}); n != 1 || err != nil {
					t.Fatalf("write = %d, %v", n, err)
				}
			}
			if name == "unlinked" {
				read, err := b.Submit(urex.ReadOp{FD: fd, Buf: buf[:]})
				if err != nil {
					t.Fatal(err)
				}
				timer, err := b.Submit(urex.LinkTimeoutOp{Duration: time.Millisecond})
				if err != nil {
					t.Fatal(err)
				}
				if c := pollOne(t, b, timer); c.Value.Res != -int32(zcall.EINVAL) {
					t.Fatalf("unlinked deadline %+v", c)
				}
				write()
				if c := pollOne(t, b, read); c.Value.Res != 1 || buf[0] != 7 {
					t.Fatalf("unlinked read %+v, byte %d", c, buf[0])
				}
				return
			}
			duration := time.Millisecond
			if name == "read first" {
				write()
				duration = time.Minute
			}
			r := b.Ring()
			read := uring.PackDirect(uring.IORING_OP_READ, uring.IOSQE_IO_LINK, 1, fd)
			timer := uring.PackDirect(uring.IORING_OP_LINK_TIMEOUT, 0, 1, 0)
			if accepted, err := queueDeadline(r, read, timer, buf[:], duration); err != nil || accepted != 2 {
				t.Fatal(accepted, err)
			}
			want := map[uring.SQEContext]int32{read: -int32(zcall.ECANCELED), timer: -int32(zcall.ETIME)}
			if name == "read first" {
				want[read], want[timer] = 1, -int32(zcall.ECANCELED)
			}
			limit := time.Now().Add(5 * time.Second)
			var out [2]uring.CQEView
			var wait iox.Backoff
			for len(want) > 0 && time.Now().Before(limit) {
				n, err := r.Wait(out[:])
				if err != nil && !iox.IsWouldBlock(err) {
					t.Fatal(err)
				}
				for _, c := range out[:n] {
					res, ok := want[c.Context()]
					if !ok || res != c.Res {
						t.Fatalf("unexpected CQE op %d result %d, pending %v", c.Op(), c.Res, want)
					}
					delete(want, c.Context())
				}
				if n == 0 {
					wait.Wait()
				}
			}
			if len(want) > 0 || name == "read first" && buf[0] != 7 {
				t.Fatalf("missing %v, byte %d", want, buf[0])
			}
		})
	}
}

func TestDeadlinePairAcceptedPrefix(t *testing.T) {
	pair, err := sock.UnixSocketPair()
	if err != nil {
		t.Fatal(err)
	}
	defer pair[0].Close()
	defer pair[1].Close()
	r := newTestBackend(t).Ring()
	read := uring.PackDirect(uring.IORING_OP_READ, uring.IOSQE_IO_LINK, 1, int32(pair[0].FD().Raw()))
	timer := uring.PackDirect(uring.IORING_OP_LINK_TIMEOUT, 0, 1, 0)
	var b [1]byte
	before := r.SQAvailable()
	if n, err := queueDeadline(refusedDeadline{r, 1}, read, timer, b[:], time.Minute); n != 0 || !iox.IsWouldBlock(err) || r.SQAvailable() != before {
		t.Fatal("preflight admitted an entry", n, err)
	}
	if n, err := pair[1].Write([]byte{23}); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if n, err := queueDeadline(refusedDeadline{r, 2}, read, timer, b[:], time.Minute); n != 1 || !iox.IsWouldBlock(err) {
		t.Fatal(n, err)
	}
	var out [1]uring.CQEView
	var wait iox.Backoff
	until := time.Now().Add(3 * time.Second)
	for time.Now().Before(until) {
		n, err := r.Wait(out[:])
		if err != nil && !iox.IsWouldBlock(err) {
			t.Fatal(err)
		}
		if n == 1 {
			if out[0].Context() != read || out[0].Res != 1 || b[0] != 23 {
				t.Fatal("wrong accepted prefix", out[0], b)
			}
			return
		}
		wait.Wait()
	}
	t.Fatal("accepted read did not settle")
}

func TestBackendDurationCountedControl(t *testing.T) {
	r := newTestBackend(t).Ring()
	timer := uring.PackDirect(uring.IORING_OP_TIMEOUT, 0, 1, 0)
	nop := uring.PackDirect(uring.IORING_OP_NOP, 0, 2, 0)
	if err := r.Timeout(timer, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := r.Nop(nop); err != nil {
		t.Fatal(err)
	}
	want := map[uring.SQEContext]bool{timer: true, nop: true}
	var out [2]uring.CQEView
	var wait iox.Backoff
	until := time.Now().Add(5 * time.Second)
	for len(want) > 0 && time.Now().Before(until) {
		n, err := r.Wait(out[:])
		if err != nil && !iox.IsWouldBlock(err) {
			t.Fatal(err)
		}
		for _, q := range out[:n] {
			if !want[q.Context()] || q.Res != 0 {
				t.Fatalf("unexpected counted control %+v", q)
			}
			delete(want, q.Context())
		}
		if n == 0 {
			wait.Wait()
		}
	}
	if len(want) != 0 {
		t.Fatal("missing counted timer or NOP", want)
	}
}
