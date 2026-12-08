// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed

import (
	"io"

	"code.hybscloud.com/framer"
	"code.hybscloud.com/urex/interest"
)

// Decoder reads the ordered BinaryStream chunks of one interest stream.
// Its zero value is ready for use. Serialize calls and use a fresh decoder
// for each stream. The decoder retains header state and borrows no payload
// across calls.
type Decoder struct {
	header   [HeaderSize]byte
	fragment Fragment // Data stays nil. Offset tracks the next value byte.
	size     int
	read     int
	err      error
}

// Consume accepts one emitted chunk, including an empty Begin or End.
// A true result carries either a nonempty span at its absolute value offset
// or a header-only event at End. Data borrows exactly its bytes from c.Data.
// Earlier spans of a replacement can arrive before its message ends.
// Consume checks the header against Length as soon as the header is complete.
// A malformed header or chunk sequence returns a persistent interest.ErrSequence.
func (d *Decoder) Consume(c framer.Chunk) (Fragment, bool, error) {
	return d.consume(c, false)
}

// A receiver can admit a replacement at its complete header, before the body.
func (d *Decoder) consume(c framer.Chunk, admitHeader bool) (Fragment, bool, error) {
	if d.err != nil {
		return Fragment{}, false, d.err
	}
	if c.Begin {
		if d.size != 0 || c.Length < HeaderSize || c.Length > MaxMessageSize {
			return d.invalid()
		}
		d.size = int(c.Length)
	}
	size := d.size
	left := size - d.read
	if size == 0 || c.Length != uint64(size) || len(c.Data) > left || c.End && len(c.Data) != left {
		return d.invalid()
	}

	data := c.Data
	announced := false
	if d.read < HeaderSize {
		n := copy(d.header[d.read:], data)
		d.read += n
		if d.read < HeaderSize {
			return Fragment{}, false, nil
		}
		d.fragment = readHeader(&d.header)
		if !d.fragment.validSize(size - HeaderSize) {
			return d.invalid()
		}
		announced = admitHeader && size > HeaderSize
		data = data[n:]
	}
	d.read += len(data)
	if c.End {
		d.size, d.read = 0, 0
	}
	if len(data) == 0 && !announced && !(c.End && size == HeaderSize) {
		return Fragment{}, false, nil
	}
	f := d.fragment
	f.Data = data[:len(data):len(data)]
	d.fragment.Offset += uint32(len(data))
	return f, true, nil
}

func (d *Decoder) invalid() (Fragment, bool, error) {
	d.err = interest.ErrSequence
	return Fragment{}, false, d.err
}

// Finish ends the stream. It returns nil between messages and io.ErrUnexpectedEOF
// for a missing End. Repeated calls preserve the result. After a clean Finish,
// Consume returns io.EOF.
func (d *Decoder) Finish() error {
	if d.err == nil {
		if d.size != 0 {
			d.err = io.ErrUnexpectedEOF
		} else {
			d.err = io.EOF
		}
	}
	if d.err == io.EOF {
		return nil
	}
	return d.err
}
