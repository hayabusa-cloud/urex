// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

// Package framed reads and writes spatial interest fragments in BinaryStream messages.
package framed

import (
	"encoding/binary"
	"io"

	"code.hybscloud.com/urex/interest"
)

// HeaderSize is the size of the interest header in bytes.
const HeaderSize = 41

// MaxMessageSize bounds the header and fragment data in one BinaryStream message.
const MaxMessageSize = 16 * 1024

// Fragment carries Enter or Update bytes at Offset in a value of Total bytes.
// [Decode] returns the fragment in a complete message. [Decoder.Consume] can
// return successive spans of that fragment. Leave, Checkpoint and Reset carry no data.
type Fragment struct {
	Kind interest.Kind
	interest.Position
	Key, Observation uint64
	Total, Offset    uint32
	Data             []byte
}

func (f Fragment) validSize(dataLen int) bool {
	if f.Offset > f.Total || dataLen > MaxMessageSize-HeaderSize {
		return false
	}
	n := uint32(dataLen)
	return n <= f.Total-f.Offset && (n != 0 || f.Total == 0) && f.validEventFields()
}

func (f Fragment) validEventFields() bool {
	if f.Generation == 0 {
		return false
	}
	named := f.Key != 0 && f.Observation != 0
	anonymous := f.Key == 0 && f.Observation == 0
	switch f.Kind {
	case interest.Enter, interest.Update:
		return named && f.Revision != 0
	case interest.Leave:
		return named && f.Revision != 0 && f.Total == 0
	case interest.Checkpoint:
		return anonymous && f.Revision != 0 && f.Total == 0
	case interest.Reset:
		return anonymous && f.Revision == 0 && f.Total == 0
	}
	return false
}

func (f Fragment) putHeader(p *[HeaderSize]byte) {
	p[0] = byte(f.Kind)
	b := binary.BigEndian
	b.PutUint64(p[1:9], f.Generation)
	b.PutUint64(p[9:17], f.Revision)
	b.PutUint64(p[17:25], f.Key)
	b.PutUint64(p[25:33], f.Observation)
	b.PutUint32(p[33:37], f.Total)
	b.PutUint32(p[37:41], f.Offset)
}

// Encode writes the message into first followed by second and returns its size.
// The two destinations and Data must be disjoint. Pass nil for an unused second
// span. A malformed fragment returns interest.ErrSequence. Insufficient space
// returns io.ErrShortBuffer. Both errors leave the destinations untouched.
func (f Fragment) Encode(first, second []byte) (int, error) {
	if !f.validSize(len(f.Data)) {
		return 0, interest.ErrSequence
	}
	size := HeaderSize + len(f.Data)
	if len(first) < size && len(second) < size-len(first) {
		return 0, io.ErrShortBuffer
	}
	if len(first) >= HeaderSize {
		f.putHeader((*[HeaderSize]byte)(first))
		n := copy(first[HeaderSize:], f.Data)
		copy(second, f.Data[n:])
	} else {
		var header [HeaderSize]byte
		f.putHeader(&header)
		n := copy(first, header[:])
		k := copy(second, header[n:])
		copy(second[k:], f.Data)
	}
	return size, nil
}

// Decode reads one complete BinaryStream message payload and returns
// interest.ErrSequence for an invalid fragment. Data borrows the input
// with capacity equal to its length. Reassembly and event ordering span messages.
func Decode(message []byte) (Fragment, error) {
	if len(message) < HeaderSize || len(message) > MaxMessageSize {
		return Fragment{}, interest.ErrSequence
	}
	f := readHeader((*[HeaderSize]byte)(message))
	if !f.validSize(len(message) - HeaderSize) {
		return Fragment{}, interest.ErrSequence
	}
	f.Data = message[HeaderSize:len(message):len(message)]
	return f, nil
}

func readHeader(p *[HeaderSize]byte) Fragment {
	b := binary.BigEndian
	return Fragment{
		Kind: interest.Kind(p[0]),
		Position: interest.Position{
			Generation: b.Uint64(p[1:9]),
			Revision:   b.Uint64(p[9:17]),
		},
		Key:         b.Uint64(p[17:25]),
		Observation: b.Uint64(p[25:33]),
		Total:       b.Uint32(p[33:37]),
		Offset:      b.Uint32(p[37:41]),
	}
}
