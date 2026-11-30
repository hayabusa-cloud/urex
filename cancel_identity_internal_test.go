// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"fmt"
	"runtime"
	"slices"
	"testing"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

func TestRuntimeCancellationPinsCompletedTargetIdentity(t *testing.T) {
	b := newInternalTestBackend(t)
	target, cancel := b.ring.ExtSQE(), b.ring.ExtSQE()
	if target == nil || cancel == nil {
		t.Fatal("context capacity")
	}
	targetToken, cancelToken := tokenFromContext(uring.PackExtended(target)), tokenFromContext(uring.PackExtended(cancel))
	storeToken(target, targetToken)
	storeToken(cancel, cancelToken)
	r := &Runtime{
		ring:          b.ring,
		routes:        newBoundedTokenRouteTable[runtimeCompletionRoute](2),
		cancelStarter: func(takt.Token) (takt.Token, error) { return cancelToken, nil },
	}
	route := runtimeCompletionRoute{kind: runtimeRouteRecv, fd: -1}
	r.routes.Store(targetToken, route)
	if _, err := r.requestCancel(targetToken, route); err != nil {
		t.Fatal(err)
	}
	holdSpareContexts(t, b)
	r.handleExtCQE(t.Context(), &uring.ExtCQE{Ext: target})
	takeRecycled(t, b)
	r.handleExtCQE(t.Context(), &uring.ExtCQE{Ext: cancel})
	takeRecycled(t, b, target, cancel)
}

func TestRuntimeCancelTokenReuse(t *testing.T) {
	for _, kind := range []string{"bounded", "sharded"} {
		t.Run(kind, func(t *testing.T) {
			b := newInternalTestBackend(t)
			r := &Runtime{ring: b.ring, backend: b, routes: newTokenRouteTable[runtimeCompletionRoute]()}
			pinTestCancelContext(t, r)
			if kind == "bounded" {
				r.routes = newBoundedTokenRouteTable[runtimeCompletionRoute](4)
			}
			// NOPs yield independent terminal CQEs. Only the owner delivery
			// order matters to the receive route's token lifetime here.
			submitTarget := func() takt.Token {
				t.Helper()
				tok, err := submitBackendOpConcrete(b, NopOp{})
				if err != nil {
					t.Fatal(err)
				}
				r.rememberRoute(tok, runtimeRouteRecv, -1)
				return tok
			}
			cancel := func(tok takt.Token) {
				t.Helper()
				route, ok := r.routes.Load(tok)
				if !ok {
					t.Fatal("missing live target")
				}
				if _, err := r.requestCancel(tok, route); err != nil {
					t.Fatal(err)
				}
			}
			first, second := submitTarget(), submitTarget()
			cancel(first)
			events := collectControlCQEs(t, b, 3)
			firstCQE, secondCQE := events[first], events[second]
			var firstCancel uring.ExtCQE
			for tok, event := range events {
				if tok != first && tok != second {
					firstCancel = event
				}
			}
			if firstCQE.Ext == nil || secondCQE.Ext == nil || firstCancel.Ext == nil {
				t.Fatal("missing target or cancel CQE")
			}
			holdSpareContexts(t, b)
			cancelToken := loadToken(firstCancel.Ext)
			r.handleExtCQE(t.Context(), &firstCancel)
			cancel(first) // Its cancel completed, but the target is still live.
			cancel(second)
			secondCancel := collectControlCQEs(t, b, 1)[cancelToken]
			if secondCancel.Ext != firstCancel.Ext {
				t.Fatal("second cancel did not reuse the first cancel's slot")
			}
			r.handleExtCQE(t.Context(), &firstCQE)
			takeRecycled(t, b, firstCQE.Ext)
			r.handleExtCQE(t.Context(), &secondCQE)
			takeRecycled(t, b)
			r.handleExtCQE(t.Context(), &secondCancel)
			takeRecycled(t, b, secondCQE.Ext)
			if secondCancel.Ext != &r.cancelSQE || loadToken(secondCancel.Ext) != 0 {
				t.Fatal("private cancellation context was not returned to its owner")
			}
		})
	}
}

// Measure owner bookkeeping for an accepted cancel and two terminal CQEs.
// Submission and pool return are outside the measured path.
func BenchmarkRuntimeTargetFirstCancellation(b *testing.B) {
	for _, kind := range []string{"bounded", "sharded"} {
		for _, other := range []int{0, 64, 1024} {
			b.Run(fmt.Sprintf("%s/other=%d", kind, other), func(b *testing.B) {
				r := &Runtime{cancelStarter: func(tok takt.Token) (takt.Token, error) { return tok + 1, nil }}
				if kind == "bounded" {
					r.routes = newBoundedTokenRouteTable[runtimeCompletionRoute](other + 2)
				} else {
					r.routes = newTokenRouteTable[runtimeCompletionRoute]()
				}
				target := runtimeCompletionRoute{kind: runtimeRouteRecv, fd: -1}
				for i := range other {
					r.routes.Store(takt.Token(i+1), target)
				}
				targetCQE := uring.ExtCQE{Ext: new(uring.ExtSQE)}
				cancelCQE := uring.ExtCQE{Ext: new(uring.ExtSQE)}
				ctx := b.Context()
				tok := takt.Token(1 << 32)
				b.ReportAllocs()
				for b.Loop() {
					tok += 2
					r.routes.Store(tok, target)
					if _, err := r.requestCancel(tok, target); err != nil {
						b.Fatal(err)
					}
					storeToken(targetCQE.Ext, tok)
					storeToken(cancelCQE.Ext, tok+1)
					r.handleExtCQE(ctx, &targetCQE)
					r.handleExtCQE(ctx, &cancelCQE)
				}
				if r.routes.Len() != other {
					b.Fatal("unsettled cancellation")
				}
			})
		}
	}
}

// Both pairings use three ring names and the runtime's cancellation name.
// Observe each allocator separately after every delivery prefix.
func TestRuntimeCancelPairingPermutations(t *testing.T) {
	b := newInternalTestBackend(t)
	r := &Runtime{ring: b.ring, backend: b, routes: newBoundedTokenRouteTable[runtimeCompletionRoute](4)}
	pinTestCancelContext(t, r)
	var initial [3]*uring.ExtSQE
	for i := range initial {
		initial[i] = b.ring.ExtSQE()
		if initial[i] == nil {
			t.Fatal("need three ordinary extended contexts")
		}
	}
	pair := [4]*uring.ExtSQE{initial[0], initial[1], &r.cancelSQE, initial[2]}
	var names [4]takt.Token
	for i, ext := range pair {
		names[i] = tokenFromContext(uring.PackExtended(ext))
	}
	holdSpareContexts(t, b)
	for _, ext := range initial {
		b.ring.PutExtSQE(ext)
	}
	available := func() uint8 {
		t.Helper()
		var seen uint8
		var borrowed [4]*uring.ExtSQE
		for ext := b.ring.ExtSQE(); ext != nil; ext = b.ring.ExtSQE() {
			i := slices.Index(names[:], tokenFromContext(uring.PackExtended(ext)))
			if i < 0 || i == 2 || borrowed[i] != nil {
				t.Fatal("pool returned an unknown or duplicate context")
			}
			borrowed[i] = ext
			seen |= 1 << i
		}
		for _, ext := range borrowed {
			if ext != nil {
				b.ring.PutExtSQE(ext)
			}
		}
		if loadToken(&r.cancelSQE) == 0 {
			seen |= 1 << 2
		}
		return seen
	}
	for _, targets := range [][2]int{{0, 1}, {1, 0}} {
		eachCancelDeliveryOrder([4]int{0, 1, 2, 3}, 0, func(order [4]int) {
			for i := range 2 {
				tok, err := submitBackendOpConcrete(b, NopOp{})
				if err != nil || tok != names[i] {
					t.Fatalf("target %d = %v, %v", i, tok, err)
				}
				r.rememberRoute(tok, runtimeRouteRecv, -1)
			}
			for j, targetIndex := range targets {
				target := names[targetIndex]
				entry, _ := r.routes.Load(target)
				if ok, err := r.requestCancel(target, entry); err != nil || !ok {
					t.Fatalf("cancel %d: %v", j, err)
				}
				entry, _ = r.routes.Load(target)
				if entry.cancelPeer != names[2+j] {
					t.Fatal("cancel did not reuse the selected physical name")
				}
			}
			events := collectControlCQEs(t, b, 4)
			if got := available(); got != 0 {
				t.Fatalf("returned before dispatch: %04b", got)
			}
			var delivered uint8
			for _, i := range order {
				event := events[names[i]]
				r.handleExtCQE(t.Context(), &event)
				delivered |= 1 << i
				want := delivered & 0b1100
				for j, target := range targets {
					if delivered&(1<<(2+j)) != 0 {
						want |= delivered & (1 << target)
					}
				}
				if got := available(); got != want {
					t.Fatalf("pairing %v, order %v, delivered %04b: returned %04b, want %04b", targets, order, delivered, got, want)
				}
			}
		})
	}
}

// These fixtures bypass NewRuntime. Keep the embedded SQE at a stable address
// while its packed name is outstanding or retained for the next permutation.
func pinTestCancelContext(t *testing.T, r *Runtime) {
	var p runtime.Pinner
	p.Pin(&r.cancelSQE)
	t.Cleanup(p.Unpin)
}

func eachCancelDeliveryOrder(order [4]int, pos int, visit func([4]int)) {
	if pos == len(order) {
		visit(order)
		return
	}
	for i := pos; i < len(order); i++ {
		next := order
		next[pos], next[i] = order[i], order[pos]
		eachCancelDeliveryOrder(next, pos+1, visit)
	}
}
