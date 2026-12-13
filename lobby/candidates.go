// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package lobby

import "math"

// A pool keeps its candidates in an AVL tree threaded in preference order.
// Only a change to one room needs the tree. Fill follows first and next.
// Links are one-based so rotations never move a room or any of its seats.

// Initially every room can be created. Build in slot order in linear time.
func (p *pool) initial(lo, hi int) uint32 {
	if lo == hi {
		return 0
	}
	i := (lo + hi) / 2
	r := &p.rooms[i]
	r.child[0] = p.initial(lo, i)
	r.child[1] = p.initial(i+1, hi)
	if i+1 < len(p.rooms) {
		r.next = uint32(i + 2)
	}
	p.measure(r)
	return uint32(i + 1)
}

func (p *pool) before(id, count, other uint32) bool {
	n := p.rooms[other-1].count
	return count > n || count == n && id < other
}

// Update occupancy last so removal can still search by the old key.
func (p *pool) update(slot, count uint32) {
	r := &p.rooms[slot]
	id := slot + 1
	available := count+r.exhausted < p.capacity &&
		(count == 0 && r.generation < math.MaxUint64 || count > 0 && r.open)
	if r.height != 0 {
		// A gain can only pass predecessors. A loss can only pass
		// successors, so the first one bounds the entire suffix.
		if available && (count <= r.count || id == p.first) &&
			(count >= r.count || r.next == 0 || p.before(id, count, r.next)) {
			r.count = count
			return
		}
		p.root = p.toggle(p.root, id, &p.first)
		r.height = 0
	}
	r.count = count
	if available {
		p.root = p.toggle(p.root, id, &p.first)
	}
}

// Toggle one key while its occupancy is stable. The predecessor link
// points to the first room in this subtree, or its successor when empty.
func (p *pool) toggle(root, id uint32, prev *uint32) uint32 {
	if root == 0 {
		r := &p.rooms[id-1]
		r.child, r.height = [2]uint32{}, 1
		r.next, *prev = *prev, id
		return id
	}
	r := &p.rooms[root-1]
	if root == id {
		if r.child[0] == 0 {
			*prev = r.next
			return r.child[1]
		}
		// Promote the immediate predecessor. It now skips the old root.
		left, last := p.cutLast(r.child[0])
		t := &p.rooms[last-1]
		t.child, t.next = [2]uint32{left, r.child[1]}, r.next
		return p.balance(last)
	}
	if p.before(id, p.rooms[id-1].count, root) {
		r.child[0] = p.toggle(r.child[0], id, prev)
	} else {
		r.child[1] = p.toggle(r.child[1], id, &r.next)
	}
	return p.balance(root)
}

// Detach the last node from the tree, retaining its place in the list.
func (p *pool) cutLast(root uint32) (tree, last uint32) {
	r := &p.rooms[root-1]
	if r.child[1] == 0 {
		return r.child[0], root
	}
	r.child[1], last = p.cutLast(r.child[1])
	return p.balance(root), last
}

func (p *pool) height(link uint32) uint8 {
	if link == 0 {
		return 0
	}
	return p.rooms[link-1].height
}

func (p *pool) measure(r *room) {
	r.height = 1 + max(p.height(r.child[0]), p.height(r.child[1]))
}

// Promote the child on side. Neither rotation changes the successor list.
func (p *pool) rotate(root uint32, side int) uint32 {
	r := &p.rooms[root-1]
	top := r.child[side]
	t := &p.rooms[top-1]
	r.child[side], t.child[1-side] = t.child[1-side], root
	p.measure(r)
	p.measure(t)
	return top
}

func (p *pool) balance(root uint32) uint32 {
	r := &p.rooms[root-1]
	left, right := p.height(r.child[0]), p.height(r.child[1])
	side := 0
	if right > left+1 {
		side = 1
	} else if left <= right+1 {
		r.height = 1 + max(left, right)
		return root
	}
	t := &p.rooms[r.child[side]-1]
	if p.height(t.child[side]) < p.height(t.child[1-side]) {
		r.child[side] = p.rotate(r.child[side], 1-side)
	}
	return p.rotate(root, side)
}
