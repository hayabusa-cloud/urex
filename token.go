// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

// Refactored from code.hybscloud.com/sox.

package urex

import (
	"encoding/binary"
	"unsafe"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/uring"
)

type completionOwner uint8

const (
	completionOneShot completionOwner = iota
	completionStream
	completionStreamControl
)

// UserData[0:8] holds the token and byte 8 the poll owner. Byte 9 marks an
// admitted control whose retained SQE names a target. PutExtSQE clears it.
const trackedControlOffset = 9

// tokenFromContext projects an SQE context into the public backend token.
// Backend tokens are the exact kernel user_data values used for submission, so
// token-indexed controls can pass that value directly to the kernel.
//
//go:nosplit
func tokenFromContext(ctx uring.SQEContext) takt.Token {
	return takt.Token(ctx.Raw())
}

// storeToken writes a takt.Token into the first 8 bytes of ExtSQE.UserData.
//
//go:nosplit
func storeToken(ext *uring.ExtSQE, tok takt.Token) {
	binary.LittleEndian.PutUint64(ext.UserData[:8], uint64(tok))
}

// loadToken reads a takt.Token from the first 8 bytes of ExtSQE.UserData.
//
//go:nosplit
func loadToken(ext *uring.ExtSQE) takt.Token {
	return takt.Token(binary.LittleEndian.Uint64(ext.UserData[:8]))
}

// storeCompletionOwner records which public poll surface owns the CQE. The
// zero value is one-shot ownership so older and synthetic contexts retain the
// Backend interpretation.
//
//go:nosplit
func storeCompletionOwner(ext *uring.ExtSQE, owner completionOwner) {
	ext.UserData[8] = byte(owner)
}

//go:nosplit
func loadCompletionOwner(ext *uring.ExtSQE) completionOwner {
	owner := completionOwner(ext.UserData[8])
	if owner > completionStreamControl {
		return completionOneShot
	}
	return owner
}

// Compile-time assertion: Token fits in UserData.
var _ [8 - unsafe.Sizeof(takt.Token(0))]struct{}
