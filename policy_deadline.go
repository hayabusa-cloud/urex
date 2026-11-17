// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "time"

type policyDeadline struct {
	due      time.Time
	endpoint Endpoint
	index    int
}

// Called during the cold Runtime binding, before any endpoint is published.
func (p *policyState) assemblyDeadlines() {
	p.deadlineKinds = 3
	p.deadlines = make([]policyDeadline, 3*len(p.slots))
	for i := range p.deadlines {
		p.deadlines[i].index = -1
	}
	p.heap = make([]int, 0, len(p.deadlines))
}

func (p *policyState) arm(e Endpoint, kind int, due time.Time) {
	i := e.slot*p.deadlineKinds + kind
	if due.IsZero() {
		p.disarm(i)
		return
	}
	d := &p.deadlines[i]
	d.due, d.endpoint = due, e
	if d.index < 0 {
		d.index = len(p.heap)
		p.heap = p.heap[:len(p.heap)+1]
		p.heap[d.index] = i
	}
	p.down(p.up(d.index))
}

func (p *policyState) disarm(i int) {
	d := &p.deadlines[i]
	if d.index < 0 {
		return
	}
	index, last := d.index, len(p.heap)-1
	p.swapDeadline(index, last)
	p.heap = p.heap[:last]
	*d = policyDeadline{index: -1}
	if index < last {
		p.down(p.up(index))
	}
}

func (p *policyState) swapDeadline(a, b int) {
	p.heap[a], p.heap[b] = p.heap[b], p.heap[a]
	p.deadlines[p.heap[a]].index = a
	p.deadlines[p.heap[b]].index = b
}
func (p *policyState) earlier(a, b int) bool {
	i, j := p.heap[a], p.heap[b]
	x, y := p.deadlines[i].due, p.deadlines[j].due
	if !x.Equal(y) {
		return x.Before(y)
	}
	if i%p.deadlineKinds != j%p.deadlineKinds {
		return i%p.deadlineKinds < j%p.deadlineKinds
	}
	return i < j
}
func (p *policyState) up(i int) int {
	for i > 0 {
		parent := (i - 1) / 2
		if !p.earlier(i, parent) {
			break
		}
		p.swapDeadline(i, parent)
		i = parent
	}
	return i
}
func (p *policyState) down(i int) {
	for {
		child := i*2 + 1
		if child >= len(p.heap) {
			return
		}
		if child+1 < len(p.heap) && p.earlier(child+1, child) {
			child++
		}
		if !p.earlier(child, i) {
			return
		}
		p.swapDeadline(i, child)
		i = child
	}
}

func (p *policyState) expired(e Endpoint, now time.Time) bool {
	for kind := range p.deadlineKinds {
		d := &p.deadlines[e.slot*p.deadlineKinds+kind]
		if d.index >= 0 && !d.due.After(now) {
			return true
		}
	}
	return false
}

func (p *policyState) nextDeadline() time.Time {
	if len(p.heap) == 0 {
		return time.Time{}
	}
	return p.deadlines[p.heap[0]].due
}

func (p *policyState) expire(now time.Time) bool {
	progress := false
	for range p.maxExpired {
		if len(p.heap) == 0 {
			break
		}
		i := p.heap[0]
		d := p.deadlines[i]
		if d.due.After(now) {
			break
		}
		p.disarm(i)
		p.abort(d.endpoint, ErrDeadline)
		progress = true
	}
	return progress
}
