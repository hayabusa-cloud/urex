// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.
//go:build linux

package main

import (
	"time"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

// execution is never copied. Its native owner, queued replies and captures
// survive a change of service worker. This is serialized ownership transfer,
// not a replacement of the native provider or an implicit concurrent scheduler.
type execution struct {
	loop        *takt.Loop[*adapter, int32]
	native      *owner
	deadline    time.Time
	serviceDebt uint64
}
type worker struct{ current *execution }

func handoff(from, to *worker, native *owner) error {
	if from == to || from.current == nil || to.current != nil || from.current.native != native {
		return uring.ErrInvalidParam
	}
	to.current = from.current
	from.current = nil
	return nil
}
