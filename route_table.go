// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import "code.hybscloud.com/takt"

type tokenRouteTable[V any] struct {
	shards [numShards]tokenRouteShard[V]
	fixed  []fixedTokenRoute[V]
	count  int
}

type fixedTokenRoute[V any] struct {
	token takt.Token
	value V
	live  bool
}

// The native profile bounds live targets and their cancellations before
// activation. Linear probing stays below half capacity; deletion backshifts
// the cluster and cannot accumulate tombstones or allocate during reuse.
func newBoundedTokenRouteTable[V any](targets int) *tokenRouteTable[V] {
	n := 8
	for n < 2*targets {
		n *= 2
	}
	return &tokenRouteTable[V]{fixed: make([]fixedTokenRoute[V], n)}
}

func (table *tokenRouteTable[V]) fixedIndex(tok takt.Token) int {
	x := uint64(tok)
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return int(x & uint64(len(table.fixed)-1))
}

func (table *tokenRouteTable[V]) fixedFind(tok takt.Token) int {
	i := table.fixedIndex(tok)
	for table.fixed[i].live && table.fixed[i].token != tok {
		i = (i + 1) & (len(table.fixed) - 1)
	}
	return i
}

type tokenRouteShard[V any] struct {
	items map[takt.Token]V
}

func newTokenRouteTable[V any]() *tokenRouteTable[V] {
	table := new(tokenRouteTable[V])
	for i := range table.shards {
		table.shards[i].items = make(map[takt.Token]V)
	}
	return table
}

// tokenRouteShardFor hashes an io_uring user_data token into a shard. Extended
// tokens carry tagged pointers, so shifted bits are mixed with low bits.
//
//go:nosplit
func tokenRouteShardFor(tok takt.Token) uint8 {
	x := uint64(tok)
	return uint8(x ^ (x >> 7) ^ (x >> 15) ^ (x >> 23))
}

func (table *tokenRouteTable[V]) Store(tok takt.Token, value V) {
	if table.fixed != nil {
		i := table.fixedFind(tok)
		if !table.fixed[i].live {
			table.count++
		}
		table.fixed[i] = fixedTokenRoute[V]{tok, value, true}
		return
	}
	shard := &table.shards[tokenRouteShardFor(tok)]
	if shard.items == nil {
		shard.items = make(map[takt.Token]V)
	}
	shard.items[tok] = value
}

func (table *tokenRouteTable[V]) Load(tok takt.Token) (V, bool) {
	var zero V
	if table == nil {
		return zero, false
	}
	if table.fixed != nil {
		x := &table.fixed[table.fixedFind(tok)]
		return x.value, x.live
	}
	shard := &table.shards[tokenRouteShardFor(tok)]
	if shard.items == nil {
		return zero, false
	}
	value, ok := shard.items[tok]
	return value, ok
}

func (table *tokenRouteTable[V]) Delete(tok takt.Token) {
	if table == nil {
		return
	}
	if table.fixed != nil {
		i := table.fixedFind(tok)
		if !table.fixed[i].live {
			return
		}
		mask := len(table.fixed) - 1
		for j := (i + 1) & mask; table.fixed[j].live; j = (j + 1) & mask {
			home := table.fixedIndex(table.fixed[j].token)
			if (j-home)&mask >= (j-i)&mask {
				table.fixed[i] = table.fixed[j]
				i = j
			}
		}
		table.fixed[i] = fixedTokenRoute[V]{}
		table.count--
		return
	}
	shard := &table.shards[tokenRouteShardFor(tok)]
	delete(shard.items, tok)
}

func (table *tokenRouteTable[V]) Len() int {
	if table == nil {
		return 0
	}
	if table.fixed != nil {
		return table.count
	}
	n := 0
	for i := range table.shards {
		n += len(table.shards[i].items)
	}
	return n
}

func (table *tokenRouteTable[V]) Clear() {
	if table == nil {
		return
	}
	if table.fixed != nil {
		clear(table.fixed)
		table.count = 0
		return
	}
	for i := range table.shards {
		clear(table.shards[i].items)
	}
}

func (table *tokenRouteTable[V]) ForEach(fn func(takt.Token, V) bool) {
	if table == nil {
		return
	}
	if table.fixed != nil {
		for i := range table.fixed {
			x := table.fixed[i]
			if x.live && !fn(x.token, x.value) {
				return
			}
		}
		return
	}
	for i := range table.shards {
		for tok, value := range table.shards[i].items {
			if !fn(tok, value) {
				return
			}
		}
	}
}
