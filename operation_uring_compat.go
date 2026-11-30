// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"code.hybscloud.com/iofd"
	"code.hybscloud.com/uring"
)

type extSQEPollFD struct {
	_  [12]byte
	fd iofd.FD
}

//go:nosplit
func (p *extSQEPollFD) Fd() int {
	return int(p.fd)
}

//go:nosplit
func extendedPollFD(ctx uring.SQEContext, fd iofd.FD) *extSQEPollFD {
	pollFD := uring.CastUserData[extSQEPollFD](ctx.ExtSQE())
	pollFD.fd = fd
	return pollFD
}
