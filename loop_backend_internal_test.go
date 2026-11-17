// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"testing"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

func TestLoopBackendRetainedValuesAreIndependent(t *testing.T) {
	for _, selected := range []bool{false, true} {
		b := &Backend{cqes: make([]uring.ExtCQE, 1), oneShotPending: newExtCQEQueue(1)}
		adapter := NewLoopBackend(b)
		if n, err := adapter.Poll(nil); n != 0 || err != nil {
			t.Fatalf("empty Poll = %d,%v", n, err)
		}
		ext := new(uring.ExtSQE)
		storeToken(ext, 31)
		uring.PackExtended(ext).WithBufGroup(7)
		cqe := uring.ExtCQE{Ext: ext, Res: 4096, Flags: uring.IORING_CQE_F_MORE}
		if selected {
			cqe.Flags |= uring.IORING_CQE_F_BUFFER | (3 << uring.IORING_CQE_BUFFER_SHIFT)
		}
		b.oneShotPending.push(cqe)
		var out [1]takt.Completion
		if n, err := adapter.Poll(out[:]); n != 1 || err != nil {
			t.Fatalf("Poll = %d,%v", n, err)
		}
		first := out[0]
		cqe.Res = 8192
		b.oneShotPending.push(cqe)
		if n, err := adapter.Poll(out[:]); n != 1 || err != nil {
			t.Fatalf("Poll = %d,%v", n, err)
		}
		if selected {
			want := CQEResult{Res: 4096, HasBuffer: true, BufID: 3, BufGroup: 7}
			if first.Value != want || out[0].Value.(CQEResult).Res != 8192 {
				t.Fatal("selected-buffer boxes alias across polls")
			}
		} else if first.Value != int32(4096) || out[0].Value != int32(8192) {
			t.Fatal("scalar boxes alias across polls")
		}
		allocs := testing.AllocsPerRun(1000, func() {
			b.oneShotPending.push(cqe)
			_, _ = adapter.Poll(out[:])
		})
		if allocs != 1 {
			t.Fatalf("interpreter materialization allocations = %g, want 1", allocs)
		}
	}
}

func BenchmarkBackendCompletion(b *testing.B) {
	ext := new(uring.ExtSQE)
	storeToken(ext, 37)
	cqe := uring.ExtCQE{Ext: ext, Res: 8192, Flags: uring.IORING_CQE_F_MORE}
	backend := &Backend{}
	b.ReportAllocs()
	for b.Loop() {
		backendCompletionSink = backend.completionFromCQE(&cqe)
	}
}
