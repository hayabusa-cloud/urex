// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex

import (
	stderrors "errors"
	"testing"
)

func TestConnStrFormatsZeroPositiveAndNegative(t *testing.T) {
	tests := []struct {
		name string
		conn Conn
		want string
	}{
		{name: "zero", conn: 0, want: "0"},
		{name: "positive", conn: 12345, want: "12345"},
		{name: "negative", conn: -42, want: "-42"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := connStr(tt.conn); got != tt.want {
				t.Fatalf("connStr(%d) = %q, want %q", tt.conn, got, tt.want)
			}
		})
	}
}

func TestGuardViolationExactFormatting(t *testing.T) {
	err := &GuardViolation{Conn: -42, Failed: "alive"}
	const want = "urex: guard violation on conn -42: alive"
	if got := err.Error(); got != want {
		t.Fatalf("GuardViolation.Error() = %q, want %q", got, want)
	}
}

func TestProtocolErrorExactFormatting(t *testing.T) {
	wrapped := stderrors.New("broken protocol")
	err := &ProtocolError{Conn: -7, Err: wrapped}
	const want = "urex: protocol error on conn -7: broken protocol"

	if got := err.Error(); got != want {
		t.Fatalf("ProtocolError.Error() = %q, want %q", got, want)
	}
	if !stderrors.Is(err, wrapped) {
		t.Fatalf("ProtocolError should unwrap %v", wrapped)
	}
}

func TestProtocolErrorNilExactFormatting(t *testing.T) {
	err := &ProtocolError{Conn: 0}
	const want = "urex: protocol error on conn 0"

	if got := err.Error(); got != want {
		t.Fatalf("ProtocolError.Error() = %q, want %q", got, want)
	}
	if err.Unwrap() != nil {
		t.Fatalf("ProtocolError.Unwrap() = %v, want nil", err.Unwrap())
	}
}
