// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

//go:build linux

package framed

import (
	"math"

	"code.hybscloud.com/urex/interest"
)

// Split returns the next fragment of e and whether it completes the event.
// maxMessage includes the header. Start at offset zero and advance by the
// fragment's data length only after admission. An empty value or control event
// has one final header. Data borrows exactly the offered bytes from e.
//
// A message limit below HeaderSize or above MaxMessageSize returns interest.ErrInvalid.
// A value too large for the wire or a nonempty value with room only for its
// header returns interest.ErrLimit. Invalid event fields or offsets return
// interest.ErrSequence.
func Split(e interest.Event, offset uint32, maxMessage int) (Fragment, bool, error) {
	end, err := nextOffset(len(e.Data), offset, maxMessage)
	if err != nil {
		return Fragment{}, false, err
	}
	f := Fragment{
		Kind: e.Kind, Position: e.Position, Key: e.Key, Observation: e.Observation,
		Total: uint32(len(e.Data)), Offset: offset, Data: e.Data[offset:end:end],
	}
	if !f.validEventFields() {
		return Fragment{}, false, interest.ErrSequence
	}
	return f, end == f.Total, nil
}

func nextOffset(length int, offset uint32, maxMessage int) (uint32, error) {
	if maxMessage < HeaderSize || maxMessage > MaxMessageSize {
		return 0, interest.ErrInvalid
	}
	if uint64(length) > math.MaxUint32 {
		return 0, interest.ErrLimit
	}
	total := uint32(length)
	if offset != 0 && offset >= total {
		return 0, interest.ErrSequence
	}
	n := min(total-offset, uint32(maxMessage-HeaderSize))
	if n == 0 && total != 0 {
		return 0, interest.ErrLimit
	}
	return offset + n, nil
}
