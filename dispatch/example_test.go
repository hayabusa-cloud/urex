// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

//go:build linux

package dispatch_test

import (
	"fmt"

	"code.hybscloud.com/cove"
	"code.hybscloud.com/cove/expr"
	"code.hybscloud.com/urex/dispatch"
)

// A player asks to move by a signed distance. The game supplies the
// current position and permission on each turn.
func Example() {
	type Player struct {
		X       int
		CanMove bool
	}
	routes := dispatch.New[Player, int, int](dispatch.Limits{})
	routes.Require(expr.Atom(func(p Player) bool { return p.CanMove }))
	move := dispatch.Code(0x1001)
	routes.Action(func(v cove.View[Player, int]) int {
		return v.Ctx.X + v.Value
	}, move)
	table, err := routes.Build()
	if err != nil {
		panic(err)
	}

	player := Player{X: 10, CanMove: true}
	if x, status := table.Apply(move, cove.Observe(player, 3)); status == dispatch.Hit {
		player.X = x
	}
	fmt.Println(player.X)

	player.CanMove = false
	_, status := table.Apply(move, cove.Observe(player, 2))
	fmt.Println(status == dispatch.Denied)
	// Output:
	// 13
	// true
}

// A player can move once in each direction. Check the requested distance
// before spending a move. The right path and code share one allowance.
func ExampleRoutes_Action() {
	type Player struct{ MaxStep int }
	type View = cove.View[Player, int]
	type Handler = dispatch.Handler[Player, int, int]

	routes := dispatch.New[Player, int, int](dispatch.Limits{PathBytes: 24, Depth: 2})
	routes.RequireView(expr.Atom(func(v View) bool {
		return 0 < v.Value && v.Value <= v.Ctx.MaxStep
	}))
	routes.Use(func(next Handler) Handler {
		remaining := 1
		return func(v View) int {
			if remaining == 0 {
				return 0
			}
			remaining--
			return next(v)
		}
	})

	left := dispatch.Path("/move/left")
	right := dispatch.Path("/move/right")
	code := dispatch.Code(0x1002)
	routes.Action(func(v View) int { return -v.Value }, left)
	routes.Action(func(v View) int { return v.Value }, right, code)
	table, err := routes.Build()
	if err != nil {
		panic(err)
	}

	player := Player{MaxStep: 2}
	_, status := table.Apply(code, cove.Observe(player, 3))
	fmt.Println("denied", status == dispatch.Denied)

	player.MaxStep = 3
	for _, name := range []dispatch.Name{left, right, code} {
		dx, status := table.Apply(name, cove.Observe(player, 3))
		if status == dispatch.Hit {
			fmt.Println("step", dx)
		}
	}
	// Output:
	// denied true
	// step -3
	// step 3
	// step 0
}
