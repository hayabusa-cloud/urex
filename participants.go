// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"code.hybscloud.com/spin"
)

const numShards = 256

// Participants is a sharded concurrent collection of [Participant] entries
// keyed by [Conn]. Each shard is protected by a [spin.Lock] for minimal
// contention in the event-loop hot path.
//
// Lookup is O(1) per shard (hash map). The zero value is ready to use;
// [NewParticipants] eagerly initializes every shard.
type Participants[T any] struct {
	shards [numShards]shard[T]
}

type shard[T any] struct {
	mu    spin.Lock
	conns map[Conn]*Participant[T]
}

// NewParticipants returns an initialized [Participants] collection.
func NewParticipants[T any]() *Participants[T] {
	p := new(Participants[T])
	for i := range p.shards {
		p.shards[i].conns = make(map[Conn]*Participant[T])
	}
	return p
}

// shardFor returns the shard index for a connection.
//
//go:nosplit
func shardFor(c Conn) uint8 { return uint8(c) }

// Add inserts a participant for conn with the given userdata.
// If conn already exists, the existing participant is returned unchanged.
func (ps *Participants[T]) Add(conn Conn, userdata T) *Participant[T] {
	s := &ps.shards[shardFor(conn)]
	s.mu.Lock()
	if s.conns == nil {
		s.conns = make(map[Conn]*Participant[T])
	}
	if existing, ok := s.conns[conn]; ok {
		s.mu.Unlock()
		return existing
	}
	p := &Participant[T]{conn: conn, userdata: userdata}
	s.conns[conn] = p
	s.mu.Unlock()
	return p
}

// Get retrieves the participant for conn.
func (ps *Participants[T]) Get(conn Conn) (*Participant[T], bool) {
	s := &ps.shards[shardFor(conn)]
	s.mu.Lock()
	p, ok := s.conns[conn]
	s.mu.Unlock()
	return p, ok
}

// Remove deletes and returns the participant for conn.
func (ps *Participants[T]) Remove(conn Conn) (*Participant[T], bool) {
	s := &ps.shards[shardFor(conn)]
	s.mu.Lock()
	p, ok := s.conns[conn]
	if ok {
		delete(s.conns, conn)
	}
	s.mu.Unlock()
	return p, ok
}

// ForEach invokes fn for every participant. If fn returns false, iteration
// stops early. Each call runs with the current shard locked. If fn panics,
// ForEach releases the lock and propagates the panic. The callback must not
// call other Participants methods on the same collection.
func (ps *Participants[T]) ForEach(fn func(*Participant[T]) bool) {
	for i := range ps.shards {
		if !ps.shards[i].forEach(fn) {
			return
		}
	}
}

func (s *shard[T]) forEach(fn func(*Participant[T]) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.conns {
		if !fn(p) {
			return false
		}
	}
	return true
}

// Len returns the total number of participants across all shards.
func (ps *Participants[T]) Len() int {
	n := 0
	for i := range ps.shards {
		s := &ps.shards[i]
		s.mu.Lock()
		n += len(s.conns)
		s.mu.Unlock()
	}
	return n
}
