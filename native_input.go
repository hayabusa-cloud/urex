// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import "code.hybscloud.com/iobuf"

type inputBlock struct {
	data       iobuf.MediumBuffer
	generation uint64
	end, loans int
}

// inputBinding belongs to the one outstanding receive. Its block and offset
// remain fixed even when stop revokes further input delivery.
type inputBinding struct {
	block  int
	offset int
	host   bool
}

func (f *Framed) inputBuffer(c *framedConn) ([]byte, error) {
	if c.inputEnd || c.cursor != c.length || c.receiving.host || len(c.inputs) == 1 && c.loans != 0 {
		return nil, ErrWouldBlock
	}
	if err := f.reserveMessage(c); err != nil {
		return nil, err
	}
	b := &c.inputs[c.active]
	if b.end == len(b.data) || len(c.inputs) == 1 {
		if b.loans != 0 {
			found := false
			for offset := 1; offset < len(c.inputs); offset++ {
				i := (c.active + offset) % len(c.inputs)
				if c.inputs[i].loans == 0 && c.inputs[i].generation != ^uint64(0) {
					c.active, b, found = i, &c.inputs[i], true
					break
				}
			}
			if !found {
				return nil, ErrWouldBlock
			}
		}
		if b.generation == ^uint64(0) {
			return nil, ErrWouldBlock
		}
		b.generation++
		b.end = 0
	}
	if b.generation == 0 {
		b.generation = 1
	}
	c.cursor, c.length = b.end, b.end
	c.receiving = inputBinding{block: c.active, offset: b.end}
	return b.data[b.end:], nil
}

func (f *Framed) inputComplete(c *framedConn, count int) {
	binding := c.receiving
	c.receiving.host = false
	if count <= 0 {
		return
	}
	b := &c.inputs[binding.block]
	b.end = binding.offset + count
	c.active = binding.block
	c.cursor, c.length = binding.offset, b.end
}
