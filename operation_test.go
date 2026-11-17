// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"testing"
	"unsafe"

	"code.hybscloud.com/takt"
	"code.hybscloud.com/urex"
)

func TestNopOpZeroSize(t *testing.T) {
	var op urex.NopOp
	if unsafe.Sizeof(op) != 0 {
		t.Errorf("NopOp size = %d, want 0", unsafe.Sizeof(op))
	}
}

func TestAcceptOpFields(t *testing.T) {
	op := urex.AcceptOp{ListenerFD: 42}
	if op.ListenerFD != 42 {
		t.Errorf("ListenerFD = %d, want 42", op.ListenerFD)
	}
}

func TestAcceptMultiShotOpFields(t *testing.T) {
	op := urex.AcceptMultiShotOp{ListenerFD: 7}
	if op.ListenerFD != 7 {
		t.Errorf("ListenerFD = %d, want 7", op.ListenerFD)
	}
}

func TestReadOpFields(t *testing.T) {
	buf := make([]byte, 64)
	op := urex.ReadOp{FD: 3, Buf: buf}
	if op.FD != 3 {
		t.Errorf("FD = %d, want 3", op.FD)
	}
	if len(op.Buf) != 64 {
		t.Errorf("Buf len = %d, want 64", len(op.Buf))
	}
}

func TestWriteOpFields(t *testing.T) {
	buf := []byte("hello")
	op := urex.WriteOp{FD: 5, Buf: buf}
	if op.FD != 5 {
		t.Errorf("FD = %d, want 5", op.FD)
	}
	if len(op.Buf) != 5 {
		t.Errorf("Buf len = %d, want 5", len(op.Buf))
	}
}

func TestReceiveOpFields(t *testing.T) {
	op := urex.ReceiveOp{FD: 10, Buf: nil}
	if op.FD != 10 {
		t.Errorf("FD = %d, want 10", op.FD)
	}
	if op.Buf != nil {
		t.Error("Buf should be nil for buffer selection")
	}
}

func TestReceiveMultiShotOpFields(t *testing.T) {
	op := urex.ReceiveMultiShotOp{FD: 11}
	if op.FD != 11 {
		t.Errorf("FD = %d, want 11", op.FD)
	}
}

func TestSendOpFields(t *testing.T) {
	buf := []byte("data")
	op := urex.SendOp{FD: 8, Buf: buf}
	if op.FD != 8 {
		t.Errorf("FD = %d, want 8", op.FD)
	}
	if len(op.Buf) != 4 {
		t.Errorf("Buf len = %d, want 4", len(op.Buf))
	}
}

func TestCloseOpFields(t *testing.T) {
	op := urex.CloseOp{FD: 99}
	if op.FD != 99 {
		t.Errorf("FD = %d, want 99", op.FD)
	}
}

func TestShutdownOpFields(t *testing.T) {
	op := urex.ShutdownOp{FD: 12, How: 2}
	if op.FD != 12 {
		t.Errorf("FD = %d, want 12", op.FD)
	}
	if op.How != 2 {
		t.Errorf("How = %d, want 2", op.How)
	}
}

func TestCancelOpFields(t *testing.T) {
	op := urex.CancelOp{Target: takt.Token(0xDEAD)}
	if op.Target != takt.Token(0xDEAD) {
		t.Errorf("Target = %d, want 0xDEAD", op.Target)
	}
}

func TestConnectOpFields(t *testing.T) {
	op := urex.ConnectOp{FD: 4}
	if op.FD != 4 {
		t.Errorf("FD = %d, want 4", op.FD)
	}
}
