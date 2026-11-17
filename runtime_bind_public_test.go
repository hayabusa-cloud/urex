// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"errors"
	"testing"

	"code.hybscloud.com/urex"
)

type publicRuntimeBinder struct {
	urex.NoopHandler
	rt *urex.Runtime
}

func TestPublicRuntimeChildrenProviderRejectsNilChild(t *testing.T) {
	root := &publicRuntimeContainer{child: nil}
	rt, err := urex.NewRuntime(root, urex.DefaultRuntimeOptions())
	if rt != nil {
		rt.Stop()
		t.Fatal("NewRuntime returned a runtime for a nil child")
	}
	if !errors.Is(err, urex.ErrInvalidHandlerGraph) {
		t.Fatalf("NewRuntime err = %v, want %v", err, urex.ErrInvalidHandlerGraph)
	}
}

func (h *publicRuntimeBinder) BindRuntime(rt *urex.Runtime) { h.rt = rt }
func (h *publicRuntimeBinder) BoundRuntime() *urex.Runtime  { return h.rt }

type publicRuntimeContainer struct {
	urex.NoopHandler
	child any
}

func (h *publicRuntimeContainer) RuntimeChildren() []any { return []any{h.child} }

func TestPublicRuntimeBindingContractsReachNestedHandler(t *testing.T) {
	leaf := new(publicRuntimeBinder)
	root := &publicRuntimeContainer{child: leaf}
	rt, err := urex.NewRuntime(root, urex.DefaultRuntimeOptions())
	if err != nil {
		t.Skipf("NewRuntime unavailable: %v", err)
	}
	defer rt.Stop()

	if leaf.rt != rt {
		t.Fatalf("bound runtime = %p, want %p", leaf.rt, rt)
	}
}
