// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"errors"
	"testing"

	"code.hybscloud.com/iox"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
)

func TestDecodeResultClassifiesCQEOutcomes(t *testing.T) {
	tests := []struct {
		name string
		cqe  uring.ExtCQE
		res  int32
		err  error
	}{
		{name: "positive", cqe: uring.ExtCQE{Res: 9}, res: 9},
		{name: "more", cqe: uring.ExtCQE{Res: 4, Flags: uring.IORING_CQE_F_MORE}, res: 4, err: iox.ErrMore},
		{name: "would block", cqe: uring.ExtCQE{Res: -int32(zcall.EAGAIN)}, res: -int32(zcall.EAGAIN), err: iox.ErrWouldBlock},
		{name: "failure", cqe: uring.ExtCQE{Res: -int32(zcall.EPIPE)}, res: -int32(zcall.EPIPE), err: zcall.Errno(zcall.EPIPE)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := decodeResult(&tt.cqe)
			if res != tt.res {
				t.Fatalf("decodeResult res = %d, want %d", res, tt.res)
			}
			if !errors.Is(err, tt.err) {
				t.Fatalf("decodeResult err = %v, want %v", err, tt.err)
			}
		})
	}
}

func TestCQEResultPreservesSelectedBufferIdentity(t *testing.T) {
	ext := new(uring.ExtSQE)
	uring.PackExtended(ext).WithBufGroup(17)
	cqe := uring.ExtCQE{
		Res: 23,
		Flags: uring.IORING_CQE_F_BUFFER |
			uint32(9)<<uring.IORING_CQE_BUFFER_SHIFT |
			uring.IORING_CQE_F_BUF_MORE,
		Ext: ext,
	}

	result := cqeResult(&cqe)
	if result.Res != 23 || !result.HasBuffer || result.BufID != 9 || result.BufGroup != 17 || !result.BufferMore {
		t.Fatalf("cqeResult = %#v, want full selected-buffer evidence", result)
	}
}
