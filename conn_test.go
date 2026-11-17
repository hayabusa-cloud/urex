// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"testing"

	"code.hybscloud.com/urex"
)

func TestConnFd(t *testing.T) {
	c := urex.Conn(42)
	if c.Fd() != 42 {
		t.Errorf("Conn.Fd() = %d, want 42", c.Fd())
	}
}

func TestListenerFd(t *testing.T) {
	l := urex.Listener(7)
	if l.Fd() != 7 {
		t.Errorf("Listener.Fd() = %d, want 7", l.Fd())
	}
}

func TestConnZeroValue(t *testing.T) {
	var c urex.Conn
	if c.Fd() != 0 {
		t.Errorf("zero Conn.Fd() = %d, want 0", c.Fd())
	}
}
