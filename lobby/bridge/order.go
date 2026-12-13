// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package bridge

import "math/bits"

// The FIFO holds one label per charge. Exchange indices come first,
// then retirements in local slot order. Distinct positions must share
// no bytes: one loop can read a ticket while the other writes its neighbor.
type ticketOrder struct {
	data     []byte
	capacity uint64
	width    int
}

// A positive depth and slot count are each bounded by MaxUint32.
// The highest label therefore needs between one and five bytes.
func ticketBytes(capacity int) int {
	return (bits.Len(uint(capacity-1)) + 7) / 8
}

func newTicketOrder(capacity int) ticketOrder {
	w := ticketBytes(capacity)
	return ticketOrder{data: make([]byte, w*capacity), capacity: uint64(capacity), width: w}
}

func (q *ticketOrder) at(n uint64) []byte {
	i := int(n%q.capacity) * q.width
	return q.data[i : i+q.width]
}

func (q *ticketOrder) put(n, label uint64) {
	b := q.at(n)
	for i := range b {
		b[i] = byte(label)
		label >>= 8
	}
}

func (q *ticketOrder) get(n uint64) uint64 {
	b := q.at(n)
	var label uint64
	for i := len(b) - 1; i >= 0; i-- {
		label = label<<8 | uint64(b[i])
	}
	return label
}

// The same resource stays pinned from publication to observation.
// Retirement can overlap an ordinary operation and never reads its exchange.
func (o *Origin) resolve(label uint64) (uint32, *exchange) {
	depth := uint64(len(o.exchanges))
	if label < depth {
		e := &o.exchanges[label]
		return e.slot, e
	}
	return uint32(label - depth), nil
}
