// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"code.hybscloud.com/iox"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

// CQEResult preserves the kernel completion result and provided-buffer
// identity carried by one io_uring CQE. Res is the raw CQE result: a
// non-negative operation result or a negative errno. HasBuffer qualifies
// BufID, BufGroup, and BufferMore.
//
// Backend emits CQEResult by value for every one-shot completion.
// StreamBackend emits it for every nonnegative result and every selected
// buffer. On a receive error with a selected buffer, Res holds the negative
// result and the buffer fields identify the slot.
type CQEResult struct {
	Res        int32
	HasBuffer  bool
	BufID      uint16
	BufGroup   uint16
	BufferMore bool
}

// Completion is one token-correlated result returned by [Backend.Poll]. Value
// preserves raw result and buffer-selection evidence even when Err is non-nil.
// Err classifies control using iox: nil, ErrWouldBlock, ErrMore, or failure.
// Interpret Value separately; its Res may be zero when Err is ErrMore.
// The value has no dependency on the lifetime of a polling slab or ExtSQE.
type Completion struct {
	Token takt.Token
	Value CQEResult
	Err   error
}

// cqeResult captures all public CQE result evidence needed above uring.
//
//go:nosplit
func cqeResult(cqe *uring.ExtCQE) CQEResult {
	result := CQEResult{Res: cqe.Res, HasBuffer: cqe.HasBuffer()}
	if result.HasBuffer {
		result.BufID = cqe.BufID()
		result.BufGroup = uring.ViewExtSQE(cqe.Ext).BufGroup()
		result.BufferMore = cqe.HasBufferMore()
	}
	return result
}

// decodeResult translates an ExtCQE into (res, err) following iox classification.
//
//   - res ≥ 0, no MORE → (res, nil)
//   - res ≥ 0, MORE    → (res, iox.ErrMore)
//   - res < 0, EAGAIN  → (res, iox.ErrWouldBlock)
//   - res < 0, other   → (res, zcall.Errno)
//
//go:nosplit
func decodeResult(cqe *uring.ExtCQE) (int32, error) {
	if cqe.Res >= 0 {
		if cqe.HasMore() {
			return cqe.Res, iox.ErrMore
		}
		return cqe.Res, nil
	}
	errno := zcall.Errno(-cqe.Res)
	if errno == zcall.EAGAIN {
		return cqe.Res, iox.ErrWouldBlock
	}
	return cqe.Res, errno
}
