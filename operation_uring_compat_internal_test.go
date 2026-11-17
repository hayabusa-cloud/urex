// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	"errors"
	"testing"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/uring"
)

func TestSocketPollFDCompatibilityUsesRequestOwnedWitness(t *testing.T) {
	const fd = int32(17)
	ext := new(uring.ExtSQE)
	for i := range 12 {
		ext.UserData[i] = byte(i + 1)
	}
	var prefix [12]byte
	copy(prefix[:], ext.UserData[:12])
	ctx := uring.PackExtended(ext)
	pollFD := extendedPollFD(ctx, iofd.FD(fd))
	if got := pollFD.Fd(); got != int(fd) {
		t.Fatalf("PollFd fd = %d, want %d", got, fd)
	}
	for i, want := range prefix {
		if got := ext.UserData[i]; got != want {
			t.Fatalf("ExtSQE metadata byte %d = %d, want %d", i, got, want)
		}
	}
	if got := uring.CastUserData[extSQEPollFD](ext).fd; got != iofd.FD(fd) {
		t.Fatalf("ExtSQE PollFd witness = %d, want %d", got, fd)
	}
}

func TestSocketOperationCompatibilityRejectsInvalidMultishotBuffer(t *testing.T) {
	err := submitReceiveMultishot(nil, 0, 17, []byte{1})
	if !errors.Is(err, uring.ErrInvalidParam) {
		t.Fatalf("multishot receive with buffer err = %v, want %v", err, uring.ErrInvalidParam)
	}
}

func TestSocketPollFDWitnessDoesNotAllocate(t *testing.T) {
	ext := new(uring.ExtSQE)
	ctx := uring.PackExtended(ext)

	allocs := testing.AllocsPerRun(1000, func() {
		if got := extendedPollFD(ctx, 17).Fd(); got != 17 {
			panic("unexpected fd")
		}
	})
	if allocs != 0 {
		t.Fatalf("PollFd witness construction allocates %v times, want 0", allocs)
	}
}
