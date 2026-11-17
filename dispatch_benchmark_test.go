// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package urex_test

import (
	"testing"

	"code.hybscloud.com/urex"
)

func BenchmarkHandlerTreeSearch(b *testing.B) {
	tree := new(urex.HandlerTree)
	tree.UseGuard(0, 0, urex.IsAliveExpr())
	tree.Register(0x0042, urex.NoopHandler{})
	tree.Register(0x8001, urex.NoopHandler{})
	tree.Build()
	for _, workload := range []struct {
		name string
		code urex.EventCode
	}{
		{"hit", 0x0042},
		{"leaf-miss", 0x0043},
		{"branch-miss", 0x4000},
	} {
		b.Run(workload.name, func(b *testing.B) {
			b.Run("plain", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					tree.Search(workload.code)
				}
			})
			b.Run("guarded", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					tree.SearchGuarded(workload.code)
				}
			})
		})
	}
}
