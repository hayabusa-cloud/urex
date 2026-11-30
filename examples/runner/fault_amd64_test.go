// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.
//go:build linux && amd64

package main

import (
	"testing"

	"code.hybscloud.com/zcall"
)

// Preserve the ring's file description through a duplicate, then invalidate
// only the enter descriptor. This exercises a real EBADF without destroying
// the ring, mappings or pending request. Restore it before native cleanup.
func TestNativeServiceFaultRetainsTargetAndControl(t *testing.T) {
	fds := sockets(t)
	o := testOwner(t, 1)
	if _, err := o.submit(operation{kind: 1, fd: fds[0], buffer: make([]byte, 1)}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.service(); err != nil {
		t.Fatal(err)
	}
	o.stop()
	if err := o.cancelOne(); err != nil {
		t.Fatal(err)
	}
	fd := uintptr(o.ring.RingFD())
	// Linux x86-64 UAPI: fcntl=72, dup3=292; F_DUPFD=0.
	duplicate, errno := zcall.Syscall4(72, fd, 0, 64, 0)
	if errno != 0 {
		t.Fatal(errno)
	}
	defer zcall.Close(duplicate)
	restored := false
	restore := func() {
		if restored {
			return
		}
		if _, errno := zcall.Syscall4(292, duplicate, fd, 0, 0); errno != 0 {
			t.Fatal(errno)
		}
		restored = true
	}
	defer restore()
	if errno = zcall.Close(fd); errno != 0 {
		t.Fatal(errno)
	}
	if _, err := o.service(); err == nil {
		t.Fatal("missing real enter failure")
	}
	if o.fault == nil || !o.records[0].used || o.records[0].buffer == nil || !o.records[0].control || o.settled() {
		t.Fatal("service failure discharged custody")
	}
	if _, err := o.submit(operation{}); err != o.fault {
		t.Fatal("fault did not stop ordinary admission", err)
	}
	restore()
}
