// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"context"
	"testing"

	"code.hybscloud.com/urex"
	"code.hybscloud.com/uring"
)

func startFramedTestRuntime(t testing.TB, h urex.Handler, f *urex.Framed, po urex.PolicyOptions[int]) (*urex.Runtime, *urex.Policy[int]) {
	t.Helper()
	p, err := urex.NewPolicy(po)
	if err != nil {
		t.Fatal(err)
	}
	opts := urex.DefaultRuntimeOptions()
	opts.Policy, opts.Framed = p, f
	opts.Options = []func(*uring.Options){func(o *uring.Options) { o.Entries = uring.EntriesPico; o.LockedBufferMem = 1 << 18 }}
	rt, err := urex.NewRuntime(h, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rt.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return rt, p
}

func nativeRecord(t *testing.T, f *urex.Framed, e urex.Endpoint, data []byte) urex.Record {
	t.Helper()
	d, err := f.Borrow(e, len(data))
	if err != nil {
		t.Fatal(err)
	}
	n := copy(d.Bytes(0), data)
	copy(d.Bytes(1), data[n:])
	r, err := d.Commit(len(data))
	if err != nil {
		t.Fatal(err)
	}
	return r
}
