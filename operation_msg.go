// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"code.hybscloud.com/iofd"
	"code.hybscloud.com/uring"
)

// ReceiveMsgOp receives one message into caller-owned metadata and buffers.
// Keep Msg and every referenced allocation reachable and address-stable until
// target completion. A cancellation completion alone does not release them.
// The target result may be zero for an empty datagram; inspect Msg.Flags for
// payload or ancillary truncation before interpreting the received bytes.
type ReceiveMsgOp struct {
	FD  int32
	Msg *uring.Msghdr
}

func (o ReceiveMsgOp) submit(r *uring.Uring, c uring.SQEContext) error {
	return r.RecvMsg(c, extendedPollFD(c, iofd.FD(o.FD)), o.Msg)
}

// SendMsgOp sends one message through a caller-owned header. Keep Msg and all
// referenced storage reachable, address-stable and immutable until the target
// completion. Rejection retains nothing.
type SendMsgOp struct {
	FD  int32
	Msg *uring.Msghdr
}

func (o SendMsgOp) submit(r *uring.Uring, c uring.SQEContext) error {
	return r.SendMsgHeader(c, iofd.FD(o.FD), o.Msg)
}
