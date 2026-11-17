// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

// sendReceipt identifies one accepted logical send. Zero denotes an
// untracked send submitted through the public Runtime.Send surface.
type sendReceipt uint64

type sendCompletionIdentity struct {
	handler *EffHandler
	receipt sendReceipt
}

type pendingSend struct {
	buf     []byte
	tail    []byte // Second segment when the payload wraps around the arena.
	off     int
	handler *EffHandler
	receipt sendReceipt
}

func (p *pendingSend) remaining() []byte {
	if p.off < len(p.buf) {
		return p.buf[p.off:]
	}
	return p.tail[p.off-len(p.buf):]
}

func (p *pendingSend) advance(n int) bool {
	p.off = min(p.off+n, p.total())
	return p.off == p.total()
}

func (p *pendingSend) total() int { return len(p.buf) + len(p.tail) }

// connSendState owns bounded storage for the connection's lifetime. The live
// payloads form one circular interval, in the same FIFO order as records.
// A partially written payload keeps its entire interval until completion.
type connSendState struct {
	endpoint Endpoint
	current  *pendingSend
	records  []pendingSend
	arena    []byte
	head     int
	tail     int
	write    int
	bytes    int
	items    int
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

// enqueue requires canEnqueue. Admission copies into disjoint storage before
// publishing the record; no send-path allocation or payload loan to the caller.
func (s *connSendState) enqueue(data []byte, handler *EffHandler, receipt sendReceipt) {
	n := min(len(data), len(s.arena)-s.write)
	first := s.arena[s.write : s.write+n : s.write+n]
	second := s.arena[: len(data)-n : len(data)-n]
	copy(first, data[:n])
	copy(second, data[n:])
	s.records[s.tail] = pendingSend{buf: first, tail: second, handler: handler, receipt: receipt}
	if s.items == 0 {
		s.current = &s.records[s.head]
	}
	s.tail = (s.tail + 1) % len(s.records)
	s.write = (s.write + len(data)) % len(s.arena)
	s.bytes += len(data)
	s.items++
}

// finishCurrent returns the oldest record and payload interval before any
// callback may admit another send. Callers copy completion identity first.
func (s *connSendState) finishCurrent() {
	s.bytes -= s.current.total()
	s.records[s.head] = pendingSend{}
	s.head = (s.head + 1) % len(s.records)
	s.items--
	if s.items == 0 {
		s.current = nil
		s.head, s.tail, s.write = 0, 0, 0
		return
	}
	s.current = &s.records[s.head]
}

// discardQueued preserves the current request's backing while close waits for
// its target CQE. Queued records have never lent their storage to the kernel.
func (s *connSendState) discardQueued() {
	if s.current == nil {
		return
	}
	for i := 1; i < s.items; i++ {
		s.records[(s.head+i)%len(s.records)] = pendingSend{}
	}
	removed := s.bytes - s.current.total()
	s.write = (s.write - removed + len(s.arena)) % len(s.arena)
	s.bytes = s.current.total()
	s.items = 1
	s.tail = (s.head + 1) % len(s.records)
}

// reset is used only when no kernel request owns this state's backing.
func (s *connSendState) reset() {
	clear(s.records)
	s.current = nil
	s.head, s.tail, s.write, s.bytes, s.items = 0, 0, 0, 0, 0
}
