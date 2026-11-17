// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex"
)

func TestFramerMiddlewareBatchEverySplit(t *testing.T) {
	messages := [][]byte{nil, []byte("first"), bytes.Repeat([]byte("x"), 254), []byte("last")}
	wire := framedBytes(t, messages...)
	want := []string{"", "first", string(messages[2]), "last"}
	ctx := context.Background()
	for split := range len(wire) + 1 {
		rec := &framerRecorder{}
		h := urex.Apply(rec, urex.FramerMiddleware(framer.WithReadProtocol(framer.BinaryStream)))
		h.HandleData(ctx, 1, wire[:split])
		h.HandleData(ctx, 1, wire[split:])
		if !slices.Equal(rec.messages, want) {
			t.Fatalf("split %d: got %q, want %q", split, rec.messages, want)
		}
		// Reuse the same connection after draining the complete batch.
		rec.messages = rec.messages[:0]
		h.HandleData(ctx, 1, wire)
		if !slices.Equal(rec.messages, want) || rec.disconnects != 0 {
			t.Fatalf("split %d, reused batch: messages %q, disconnects %d", split, rec.messages, rec.disconnects)
		}
	}
}

// Each frame uses framer's one-byte length prefix and a 32-byte payload.
// Construction and the first buffer growth are outside the measured callback.
func framingBatch(frames int) (urex.Handler, []byte) {
	wire := bytes.Repeat(append([]byte{32}, strings.Repeat("x", 32)...), frames)
	h := urex.Apply(urex.NoopHandler{}, urex.FramerMiddleware(framer.WithReadProtocol(framer.BinaryStream)))
	h.HandleData(context.Background(), 1, wire)
	return h, wire
}

func TestFramerMiddlewarePreparedBatchDoesNotAllocate(t *testing.T) {
	for _, frames := range []int{1, 64, 1024} {
		t.Run(strconv.Itoa(frames), func(t *testing.T) {
			h, wire := framingBatch(frames)
			ctx := context.Background()
			if allocs := testing.AllocsPerRun(100, func() {
				h.HandleData(ctx, 1, wire)
			}); allocs != 0 {
				t.Fatalf("prepared batch allocations = %g, want 0", allocs)
			}
		})
	}
}

func BenchmarkFramerMiddlewareBatch(b *testing.B) {
	for _, frames := range []int{1, 64, 1024} {
		b.Run(strconv.Itoa(frames), func(b *testing.B) {
			h, wire := framingBatch(frames)
			ctx := context.Background()
			b.SetBytes(int64(len(wire)))
			b.ReportAllocs()
			for b.Loop() {
				h.HandleData(ctx, 1, wire)
			}
		})
	}
}

// Run with -benchtime=10000x: each sample includes one complete, synchronous
// callback. This measures service time without network arrival or queueing.
func BenchmarkFramerMiddlewareBatchLatency(b *testing.B) {
	for _, frames := range []int{1, 64, 1024} {
		b.Run(strconv.Itoa(frames), func(b *testing.B) {
			h, wire := framingBatch(frames)
			ctx := context.Background()
			samples := make([]int64, b.N)
			b.ResetTimer()
			for i := range b.N {
				start := time.Now()
				h.HandleData(ctx, 1, wire)
				samples[i] = time.Since(start).Nanoseconds()
			}
			b.StopTimer()
			slices.Sort(samples)
			b.ReportMetric(float64(samples[(len(samples)*999+999)/1000-1]), "p99.9-ns")
		})
	}
}
