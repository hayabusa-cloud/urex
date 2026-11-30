// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"code.hybscloud.com/urex"
)

func TestMessageBoundaryCompactedSuffixOwnership(t *testing.T) {
	var messages []string
	next := &dataCollector{fn: func(data []byte) {
		if cap(data) != len(data) {
			t.Fatalf("message capacity=%d, length=%d", cap(data), len(data))
		}
		messages = append(messages, string(data))
		data[0] = '!'
	}}
	h := urex.MessageBoundaryMiddleware(urex.LineBoundary(), urex.WithMessageBoundaryBufferLimit(12))(next)
	ctx := context.Background()
	input := []byte("one\npa")
	h.HandleData(ctx, 1, input)
	if string(input) != "one\npa" {
		t.Fatal("callback changed caller input")
	}
	clear(input)
	h.HandleData(ctx, 1, []byte("rt\nlast"))
	h.HandleData(ctx, 1, []byte("\n"))
	h.HandleData(ctx, 1, []byte("next\n"))
	if !slices.Equal(messages, []string{"one\n", "part\n", "last\n", "next\n"}) {
		t.Fatalf("messages=%q", messages)
	}
}

type boundaryWorkload struct {
	name  string
	input [][]byte
	bytes int64
}

func boundaryWorkloads() []boundaryWorkload {
	line := append(bytes.Repeat([]byte{'x'}, 31), '\n')
	fragmented := append(bytes.Repeat([]byte{'x'}, 1023), '\n')
	var fragments [][]byte
	for off := 0; off < len(fragmented); off += 64 {
		fragments = append(fragments, fragmented[off:off+64])
	}
	return []boundaryWorkload{
		{"single", [][]byte{line}, int64(len(line))},
		{"batch", [][]byte{bytes.Repeat(line, 32)}, int64(32 * len(line))},
		{"fragmented", fragments, int64(len(fragmented))},
		{"suffix", [][]byte{[]byte("a\nb"), []byte("c\nd"), []byte("e\n")}, 8},
	}
}

func TestMessageBoundaryPreparedInputDoesNotAllocate(t *testing.T) {
	for _, workload := range boundaryWorkloads() {
		t.Run(workload.name, func(t *testing.T) {
			h := urex.MessageBoundaryMiddleware(urex.LineBoundary())(urex.NoopHandler{})
			ctx := context.Background()
			for _, data := range workload.input {
				h.HandleData(ctx, 1, data)
			}
			if n := testing.AllocsPerRun(100, func() {
				for _, data := range workload.input {
					h.HandleData(ctx, 1, data)
				}
			}); n != 0 {
				t.Fatalf("prepared input allocations=%g, want 0", n)
			}
		})
	}
}

func BenchmarkMessageBoundaryPreparedInput(b *testing.B) {
	for _, workload := range boundaryWorkloads() {
		b.Run(workload.name, func(b *testing.B) {
			h := urex.MessageBoundaryMiddleware(urex.LineBoundary())(urex.NoopHandler{})
			ctx := context.Background()
			for _, data := range workload.input {
				h.HandleData(ctx, 1, data)
			}
			b.SetBytes(workload.bytes)
			b.ReportAllocs()
			for b.Loop() {
				for _, data := range workload.input {
					h.HandleData(ctx, 1, data)
				}
			}
		})
	}
}
