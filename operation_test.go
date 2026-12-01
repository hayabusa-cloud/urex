// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"code.hybscloud.com/kont"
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
	op := urex.ReadOp{FD: 3, Buf: buf, Offset: -1}
	if op.FD != 3 {
		t.Errorf("FD = %d, want 3", op.FD)
	}
	if len(op.Buf) != 64 {
		t.Errorf("Buf len = %d, want 64", len(op.Buf))
	}
	if op.Offset != -1 {
		t.Errorf("Offset = %d, want -1", op.Offset)
	}
}

func TestWriteOpFields(t *testing.T) {
	buf := []byte("hello")
	op := urex.WriteOp{FD: 5, Buf: buf, Offset: 5}
	if op.FD != 5 {
		t.Errorf("FD = %d, want 5", op.FD)
	}
	if len(op.Buf) != 5 {
		t.Errorf("Buf len = %d, want 5", len(op.Buf))
	}
	if op.Offset != 5 {
		t.Errorf("Offset = %d, want 5", op.Offset)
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

const offsetFileData = "abcdefghijklmnop"

// newOffsetFile opens a 16-byte regular file for reading and writing with its
// file position at zero.
func newOffsetFile(t *testing.T) (*os.File, int32) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(path, []byte(offsetFileData), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f, int32(f.Fd())
}

func completeFileOp(t *testing.T, b *urex.Backend, op kont.Operation) int32 {
	t.Helper()
	tok, err := b.Submit(op)
	if err != nil {
		t.Fatalf("Submit(%T): %v", op, err)
	}
	c := pollOne(t, b, tok)
	if c.Err != nil {
		t.Fatalf("%T completion: %v", op, c.Err)
	}
	return c.Value.Res
}

func fileContent(t *testing.T, f *os.File) string {
	t.Helper()
	buf := make([]byte, len(offsetFileData))
	if _, err := f.ReadAt(buf, 0); err != nil {
		t.Fatal(err)
	}
	return string(buf)
}

func TestFileOpsFollowOffset(t *testing.T) {
	t.Run("ReadStartsAtOffsetZero", func(t *testing.T) {
		b := newTestBackend(t)
		_, fd := newOffsetFile(t)
		for i := range 2 {
			buf := make([]byte, 4)
			n := completeFileOp(t, b, urex.ReadOp{FD: fd, Buf: buf})
			if got := string(buf[:n]); got != "abcd" {
				t.Fatalf("read %d = %q, want %q", i, got, "abcd")
			}
		}
	})

	t.Run("ReadFollowsFilePosition", func(t *testing.T) {
		b := newTestBackend(t)
		_, fd := newOffsetFile(t)
		// The absolute read in the third step leaves the file position alone.
		for i, step := range []struct {
			offset int64
			want   string
		}{
			{-1, "abcd"},
			{-1, "efgh"},
			{12, "mnop"},
			{-1, "ijkl"},
		} {
			buf := make([]byte, 4)
			n := completeFileOp(t, b, urex.ReadOp{FD: fd, Buf: buf, Offset: step.offset})
			if got := string(buf[:n]); got != step.want {
				t.Fatalf("read %d = %q, want %q", i, got, step.want)
			}
		}
	})

	t.Run("WriteStartsAtOffsetZero", func(t *testing.T) {
		b := newTestBackend(t)
		f, fd := newOffsetFile(t)
		completeFileOp(t, b, urex.WriteOp{FD: fd, Buf: []byte("XY")})
		completeFileOp(t, b, urex.WriteOp{FD: fd, Buf: []byte("Z")})
		if got, want := fileContent(t, f), "ZYcdefghijklmnop"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("WriteFollowsFilePosition", func(t *testing.T) {
		b := newTestBackend(t)
		f, fd := newOffsetFile(t)
		completeFileOp(t, b, urex.WriteOp{FD: fd, Buf: []byte("XY"), Offset: -1})
		completeFileOp(t, b, urex.WriteOp{FD: fd, Buf: []byte("Z"), Offset: -1})
		completeFileOp(t, b, urex.WriteOp{FD: fd, Buf: []byte("Q"), Offset: 8})
		if got, want := fileContent(t, f), "XYZdefghQjklmnop"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("VectoredStartsAtOffsetZero", func(t *testing.T) {
		b := newTestBackend(t)
		f, fd := newOffsetFile(t)
		for i := range 2 {
			head, tail := make([]byte, 2), make([]byte, 2)
			n := completeFileOp(t, b, urex.ReadVOp{FD: fd, IOVs: [][]byte{head, tail}})
			if got := string(head) + string(tail); n != 4 || got != "abcd" {
				t.Fatalf("readv %d = %d, %q, want 4, %q", i, n, got, "abcd")
			}
		}
		completeFileOp(t, b, urex.WriteVOp{FD: fd, IOVs: [][]byte{[]byte("X"), []byte("Y")}})
		completeFileOp(t, b, urex.WriteVOp{FD: fd, IOVs: [][]byte{[]byte("Z")}})
		if got, want := fileContent(t, f), "ZYcdefghijklmnop"; got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	})

	t.Run("FixedBuffer", func(t *testing.T) {
		b := newTestBackend(t)
		f, fd := newOffsetFile(t)
		registered := b.Ring().RegisteredBuffer(0)
		if len(registered) < len(offsetFileData) {
			t.Skip("no registered buffer")
		}
		copy(registered, "XY")
		completeFileOp(t, b, urex.WriteFixedOp{FD: fd, BufIndex: 0, N: 2})
		copy(registered, "Z")
		completeFileOp(t, b, urex.WriteFixedOp{FD: fd, BufIndex: 0, N: 1, Offset: -1})
		copy(registered, "Q")
		completeFileOp(t, b, urex.WriteFixedOp{FD: fd, BufIndex: 0, N: 1, Offset: 8})
		want := "ZYcdefghQjklmnop"
		if got := fileContent(t, f); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
		n := completeFileOp(t, b, urex.ReadFixedOp{FD: fd, BufIndex: 0, Offset: 12})
		if got := string(registered[:n]); got != "mnop" {
			t.Fatalf("absolute offset read = %q, want %q", got, "mnop")
		}
		n = completeFileOp(t, b, urex.ReadFixedOp{FD: fd, BufIndex: 0})
		if got := string(registered[:n]); got != want {
			t.Fatalf("absolute read = %q, want %q", got, want)
		}
		n = completeFileOp(t, b, urex.ReadFixedOp{FD: fd, BufIndex: 0, Offset: -1})
		if got, want := string(registered[:n]), "YcdefghQjklmnop"; got != want {
			t.Fatalf("file-position read = %q, want %q", got, want)
		}
	})
}

func TestFileOpsRejectOffsetBelowFilePosition(t *testing.T) {
	b := newTestBackend(t)
	_, fd := newOffsetFile(t)
	buf := make([]byte, 4)
	ops := []kont.Operation{
		urex.ReadOp{FD: fd, Buf: buf, Offset: -2},
		urex.WriteOp{FD: fd, Buf: buf, Offset: -2},
		urex.ReadFixedOp{FD: fd, BufIndex: 0, Offset: -2},
		urex.WriteFixedOp{FD: fd, BufIndex: 0, N: 1, Offset: -2},
	}
	// A rejected submission returns its request context: these rejections
	// outnumber the backend's contexts.
	for range 64 {
		for _, op := range ops {
			if tok, err := b.Submit(op); tok != 0 || !errors.Is(err, urex.ErrInvalidParam) {
				t.Fatalf("Submit(%T) = %d, %v, want 0, ErrInvalidParam", op, tok, err)
			}
		}
	}
	if n := completeFileOp(t, b, urex.ReadOp{FD: fd, Buf: buf}); string(buf[:n]) != "abcd" {
		t.Fatalf("read after rejections = %q, want %q", buf[:n], "abcd")
	}
}
