// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "code.hybscloud.com/uring"

// extCQEQueue is a fixed-capacity queue used to demultiplex completions when
// Backend and StreamBackend share one completion ring. Its storage is
// allocated when mixed polling is enabled; Push and Pop do not allocate.
type extCQEQueue struct {
	items []uring.ExtCQE
	head  int
	size  int
}

func newExtCQEQueue(capacity int) extCQEQueue {
	if capacity < 1 {
		capacity = 1
	}
	return extCQEQueue{items: make([]uring.ExtCQE, capacity)}
}

//go:nosplit
func (q *extCQEQueue) free() int {
	return len(q.items) - q.size
}

//go:nosplit
func (q *extCQEQueue) push(cqe uring.ExtCQE) bool {
	if q.size == len(q.items) {
		return false
	}
	index := q.head + q.size
	if index >= len(q.items) {
		index -= len(q.items)
	}
	q.items[index] = cqe
	q.size++
	return true
}

//go:nosplit
func (q *extCQEQueue) pop() (uring.ExtCQE, bool) {
	if q.size == 0 {
		return uring.ExtCQE{}, false
	}
	cqe := q.items[q.head]
	q.items[q.head] = uring.ExtCQE{}
	q.head++
	if q.head == len(q.items) {
		q.head = 0
	}
	q.size--
	return cqe, true
}
