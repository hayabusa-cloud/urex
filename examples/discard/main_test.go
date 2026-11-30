//go:build linux

package main

import (
	"errors"
	"testing"

	"code.hybscloud.com/uring"
)

func TestRun(t *testing.T) {
	if err := run(); err != nil {
		if errors.Is(err, uring.ErrNotSupported) || errors.Is(err, uring.ErrPermission) {
			t.Skipf("example runtime unavailable: %v", err)
		}
		t.Fatalf("run: %v", err)
	}
}
