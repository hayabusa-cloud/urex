// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"code.hybscloud.com/iofd"
	"code.hybscloud.com/kont"
	"code.hybscloud.com/sock"
	"code.hybscloud.com/takt"
	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
	"code.hybscloud.com/zcall"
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
	runtime.KeepAlive(op)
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
	var held []*uring.ExtSQE
	for ext := b.Ring().ExtSQE(); ext != nil; ext = b.Ring().ExtSQE() {
		held = append(held, ext)
	}
	if len(held) == 0 {
		t.Fatal("fresh ring has no request contexts")
	}
	defer func() {
		for _, ext := range held {
			b.Ring().PutExtSQE(ext)
		}
	}()
	for _, op := range ops {
		if tok, err := b.Submit(op); tok != 0 || !errors.Is(err, urex.ErrWouldBlock) {
			t.Errorf("Submit(%T) with full pool = %d, %v, want 0, ErrWouldBlock", op, tok, err)
		}
	}
	// Every refusal must return the only available context to the next caller.
	last := len(held) - 1
	b.Ring().PutExtSQE(held[last])
	held = held[:last]
	for _, op := range ops {
		if tok, err := b.Submit(op); tok != 0 || !errors.Is(err, urex.ErrInvalidParam) {
			t.Fatalf("Submit(%T) = %d, %v, want 0, ErrInvalidParam", op, tok, err)
		}
	}
	if n := completeFileOp(t, b, urex.ReadOp{FD: fd, Buf: buf}); string(buf[:n]) != "abcd" {
		t.Fatalf("read after rejections = %q, want %q", buf[:n], "abcd")
	}
}

func TestFilePositionAcrossOpenDescriptions(t *testing.T) {
	b := newTestBackend(t)
	f, fd := newOffsetFile(t)
	original := iofd.FD(fd)
	alias, err := original.Dup()
	if err != nil {
		t.Fatal(err)
	}
	defer alias.Close()

	dir, err := os.Open(filepath.Dir(f.Name()))
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	separate := iofd.FD(completeFileOp(t, b, urex.OpenAtOp{
		FD:        int32(dir.Fd()),
		Pathname:  filepath.Base(f.Name()),
		OpenFlags: uint32(os.O_RDONLY),
	}))
	defer separate.Close()
	if _, err := f.Seek(-2, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	var buf [4]byte
	read := func(fd int32, want string) {
		t.Helper()
		n := completeFileOp(t, b, urex.ReadOp{FD: fd, Buf: buf[:], Offset: -1})
		if n != int32(len(want)) || string(buf[:n]) != want {
			t.Fatalf("read fd %d = %d, %q, want %q", fd, n, buf, want)
		}
	}
	read(alias.Raw(), "op")
	read(fd, "")
	read(separate.Raw(), "abcd")

	tok, err := b.Submit(urex.WriteOp{FD: separate.Raw(), Buf: buf[:], Offset: -1})
	if err != nil || tok == 0 {
		t.Fatalf("submit write to read-only file = %d, %v", tok, err)
	}
	c := pollOne(t, b, tok)
	if !errors.Is(c.Err, zcall.Errno(zcall.EBADF)) || c.Value.Res != -int32(zcall.EBADF) {
		t.Fatalf("write completion = %+v, want EBADF", c)
	}
	read(separate.Raw(), "efgh")
	read(alias.Raw(), "")
}

func TestFileWritesOnAppendFile(t *testing.T) {
	b := newTestBackend(t)
	f, _ := newOffsetFile(t)
	app, err := os.OpenFile(f.Name(), os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	fd := int32(app.Fd())
	buffer := b.Ring().RegisteredBuffer(0)
	if len(buffer) < 1 {
		t.Fatal("missing registered write buffer")
	}
	buffer[0] = 'Z'
	completeFileOp(t, b, urex.WriteOp{FD: fd, Buf: []byte("X"), Offset: 1})
	completeFileOp(t, b, urex.WriteVOp{FD: fd, IOVs: [][]byte{[]byte("Y")}})
	completeFileOp(t, b, urex.WriteFixedOp{FD: fd, BufIndex: 0, N: 1, Offset: 2})
	if pos, err := app.Seek(0, io.SeekCurrent); err != nil || pos != 0 {
		t.Fatalf("cursor after positional append = %d, %v, want 0", pos, err)
	}
	completeFileOp(t, b, urex.WriteOp{FD: fd, Buf: []byte("W"), Offset: -1})
	data, err := os.ReadFile(f.Name())
	if err != nil || string(data) != offsetFileData+"XYZW" {
		t.Fatalf("append contents = %q, %v", data, err)
	}
	if pos, err := app.Seek(0, io.SeekCurrent); err != nil || pos != int64(len(data)) {
		t.Fatalf("cursor after current-position append = %d, %v, want %d", pos, err, len(data))
	}
}

func TestSyncOp(t *testing.T) {
	f, err := iofd.NewMemFD("sync")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	b := newTestBackend(t)
	if n := completeFileOp(t, b, urex.WriteOp{FD: f.Raw(), Buf: []byte("x")}); n != 1 {
		t.Fatalf("write = %d, want 1", n)
	}
	if res := completeFileOp(t, b, urex.SyncOp{FD: f.Raw()}); res != 0 {
		t.Fatalf("fsync = %d, want 0", res)
	}

	// A pipe distinguishes fsync from an unconditional successful completion.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	tok, err := b.Submit(urex.SyncOp{FD: int32(w.Fd())})
	if err != nil || tok == 0 {
		t.Fatalf("submit pipe fsync = %d, %v", tok, err)
	}
	c := pollOne(t, b, tok)
	if !errors.Is(c.Err, zcall.Errno(zcall.EINVAL)) || c.Value.Res != -int32(zcall.EINVAL) {
		t.Fatalf("pipe fsync = %+v, want EINVAL", c)
	}
}

func TestFileSpliceAndTee(t *testing.T) {
	b := newTestBackend(t)
	f, fd := newOffsetFile(t)
	if _, err := f.Seek(-3, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	pipe := func() (*os.File, *os.File) {
		t.Helper()
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = r.Close()
			_ = w.Close()
		})
		return r, w
	}
	src, srcWriter := pipe()
	dst, dstWriter := pipe()
	splice := urex.SpliceOp{FDIn: fd, FDOut: int32(srcWriter.Fd()), N: 8}
	if n := completeFileOp(t, b, splice); n != 3 {
		t.Fatalf("splice at end of file = %d, want 3", n)
	}
	if n := completeFileOp(t, b, splice); n != 0 {
		t.Fatalf("splice at EOF = %d, want 0", n)
	}
	if err := srcWriter.Close(); err != nil {
		t.Fatal(err)
	}
	tee := urex.TeeOp{FDIn: int32(src.Fd()), FDOut: int32(dstWriter.Fd()), Length: 2}
	if n := completeFileOp(t, b, tee); n != 2 {
		t.Fatalf("tee = %d, want 2", n)
	}
	if err := dstWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(dst); err != nil || string(data) != "no" {
		t.Fatalf("tee destination = %q, %v, want no", data, err)
	}
	if data, err := io.ReadAll(src); err != nil || string(data) != "nop" {
		t.Fatalf("tee source = %q, %v, want nop", data, err)
	}
}

func TestBackendReceiveMsgRights(t *testing.T) {
	pair, err := sock.UnixConnPair("unixgram")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pair[0].Close()
		pair[1].Close()
	})
	tx, rx := pair[0].FD(), pair[1].FD()
	rights := sock.UnixRights(tx.Fd(), tx.Fd())
	send := uring.Msghdr{Control: &rights[0], Controllen: uint64(len(rights))}
	control := make([]byte, sock.CmsgSpace(4))
	payload := byte(0xa5)
	iov := uring.IoVec{Base: &payload, Len: 1}
	recv := uring.Msghdr{Iov: &iov, Iovlen: 1, Control: &control[0]}
	var pin runtime.Pinner
	t.Cleanup(pin.Unpin)
	for _, p := range []any{&send, &rights[0], &recv, &iov, &payload, &control[0]} {
		pin.Pin(p)
	}
	b := newTestBackend(t)

	// Both completions report zero payload bytes. The padding in CmsgSpace
	// can hold a second descriptor when the full buffer is offered.
	for _, tc := range []struct {
		offered, wantFDs int
		wantTruncated    bool
	}{
		{sock.CmsgLen(4), 1, true},
		{len(control), 2, false},
	} {
		if n := completeFileOp(t, b, urex.SendMsgOp{FD: tx.Raw(), Msg: &send}); n != 0 {
			t.Fatalf("empty datagram send = %d, want 0", n)
		}
		recv.Controllen = uint64(tc.offered)
		n := completeFileOp(t, b, urex.ReceiveMsgOp{FD: rx.Raw(), Msg: &recv})
		installed := sock.ParseUnixRights(control[:recv.Controllen])
		for _, fd := range installed {
			if errno := zcall.Close(uintptr(fd)); errno != 0 {
				t.Errorf("close received fd %d: %v", fd, zcall.Errno(errno))
			}
		}
		if n != 0 || payload != 0xa5 {
			t.Fatalf("empty datagram receive = %d, payload = %#x", n, payload)
		}
		truncated := recv.Flags&sock.MSG_CTRUNC != 0
		if len(installed) != tc.wantFDs || truncated != tc.wantTruncated {
			t.Fatalf("offered %d control bytes: got %d fds, MSG_CTRUNC=%t, want %d, %t",
				tc.offered, len(installed), truncated, tc.wantFDs, tc.wantTruncated)
		}
	}
}
