// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

// sendReceipt identifies one accepted logical send. Zero denotes an
// untracked send submitted through the public Runtime.Send surface.
type sendReceipt uint64

// The FIFO lengths partition the occupied bytes. Only the first record can
// be partially written, so progress belongs to the queue.
type pendingSend struct {
	size    int
	handler *EffHandler
	receipt sendReceipt
}

// connSendState owns two circular intervals in FIFO order. Each interval's
// head and occupancy determine its next insertion point. A partial write
// keeps the entire payload interval until the record completes.
type connSendState struct {
	endpoint Endpoint
	retired  bool // Logical close can precede the last I/O completion.
	records  []pendingSend
	arena    []byte
	head     int // First live record.
	items    int
	read     int // First byte of that record, including any written prefix.
	bytes    int
	off      int // Written prefix of the first record.
}

func newConnSendState(maxItems, maxBytes int) *connSendState {
	return &connSendState{
		records: make([]pendingSend, maxItems),
		arena:   make([]byte, maxBytes),
	}
}

func (s *connSendState) canEnqueue(size int) bool {
	return size <= len(s.arena)-s.bytes && s.items < len(s.records)
}

// ringIndex advances by at most one lap. Test the distance to the end
// before adding so head + offset cannot overflow on the unwrapped path.
func ringIndex(head, offset, size int) int {
	remaining := size - head
	if offset < remaining {
		return head + offset
	}
	return offset - remaining
}

// enqueue requires canEnqueue. Admission copies into disjoint storage before
// publishing the record; no send-path allocation or payload loan to the caller.
func (s *connSendState) enqueue(data []byte, handler *EffHandler, receipt sendReceipt) {
	tail := ringIndex(s.head, s.items, len(s.records))
	write := ringIndex(s.read, s.bytes, len(s.arena))
	n := copy(s.arena[write:], data)
	copy(s.arena, data[n:])
	s.records[tail] = pendingSend{size: len(data), handler: handler, receipt: receipt}
	s.bytes += len(data)
	s.items++
}

// remaining borrows the longest contiguous prefix of the unsent bytes of
// the front record. Never lend bytes from the next send, even on reslicing.
func (s *connSendState) remaining() []byte {
	start := ringIndex(s.read, s.off, len(s.arena))
	n := min(s.records[s.head].size-s.off, len(s.arena)-start)
	return s.arena[start : start+n : start+n]
}

func (s *connSendState) advance(n int) bool {
	size := s.records[s.head].size
	s.off += min(n, size-s.off)
	return s.off == size
}

// finishCurrent releases the record and all its bytes before callbacks can
// reuse either interval. The returned identity survives that reuse.
func (s *connSendState) finishCurrent() pendingSend {
	done := s.records[s.head]
	s.records[s.head] = pendingSend{}
	s.off = 0
	s.bytes -= done.size
	s.items--
	if s.items == 0 {
		s.head, s.read = 0, 0
	} else {
		s.head = ringIndex(s.head, 1, len(s.records))
		s.read = ringIndex(s.read, done.size, len(s.arena))
	}
	return done
}

// discardQueued preserves the current request's backing while close waits for
// its target CQE. Queued records have never lent their storage to the kernel.
func (s *connSendState) discardQueued() {
	if s.items == 0 {
		return
	}
	for i := 1; i < s.items; i++ {
		s.records[ringIndex(s.head, i, len(s.records))] = pendingSend{}
	}
	s.bytes = s.records[s.head].size
	s.items = 1
}

// reset is used only when no kernel request owns this state's backing.
func (s *connSendState) reset() {
	clear(s.records)
	s.head, s.items, s.read, s.bytes, s.off = 0, 0, 0, 0, 0
}
