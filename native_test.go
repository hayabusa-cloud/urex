// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"testing"

	"code.hybscloud.com/urex"
)

func nativeFixture(t testing.TB, o urex.FramedOptions, h urex.Handler) (*urex.Runtime, *urex.Framed, *urex.Policy[int]) {
	return nativePolicyFixture(t, o, h, nil)
}

func nativePolicyFixture(t testing.TB, o urex.FramedOptions, h urex.Handler, configure func(*urex.PolicyOptions[int])) (*urex.Runtime, *urex.Framed, *urex.Policy[int]) {
	t.Helper()
	if o.Residents == 0 {
		o.Residents = 4
	}
	if o.Blocks == 0 {
		o.Blocks = 4
	}
	if o.Records == 0 {
		o.Records = 4
	}
	f, err := urex.NewFramed(o)
	if err != nil {
		t.Fatal(err)
	}
	n, q := o.Residents, o.Records
	inputs := max(1, o.InputBlocks)
	if o.Messages > 0 {
		inputs = max(inputs, 3*o.Messages)
	}
	po := urex.PolicyOptions[int]{Residents: n, Inbound: n, Outbound: n,
		Reservations: n * (q + o.Messages + 12), ControlReservations: n,
		Budget:         urex.Resources{Bytes: n * (8192*(inputs+o.Blocks) + 8*q), Blocks: n * (inputs + o.Blocks), Records: n * (q + o.Messages), Spans: n * (q*3 + 3*o.Messages), Requests: 4 * n, Receipts: n * q, Waiters: n * (8 + o.Messages)},
		ControlReserve: urex.Resources{Requests: 2 * n}}
	if configure != nil {
		configure(&po)
	}
	rt, p := startFramedTestRuntime(t, h, f, po)
	return rt, f, p
}
