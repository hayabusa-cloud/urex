// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
)

//go:embed claim_lifetime.lean.in
var claimLifetimeProof string

type claimProgram struct {
	decrement, relinkOverflow, ignoreGeneration bool
	allowOverdraw                               bool
}

// Select the operands of the resource and generation checks. The surrounding
// syntax fixes the class, all seven coordinates, and the exits before booking.
func claimLifetime(reserve, give, fits *ast.FuncDecl) (claimProgram, error) {
	var program claimProgram
	for node := range ast.Preorder(fits.Body) {
		comparison, ok := node.(*ast.BinaryExpr)
		if ok && comparison.Op == token.GTR && syntax(comparison.Y) == "b[i]" && syntax(comparison.X) == "n - 1" {
			program.allowOverdraw = true
			comparison.X = ast.NewIdent("n")
		}
	}
	var advanced, exhausted, guarded bool
	for _, stmt := range reserve.Body.List {
		switch s := stmt.(type) {
		case *ast.IncDecStmt:
			if syntax(s.X) == "c.generation" {
				advanced = true
				program.decrement = s.Tok == token.DEC
				s.Tok = token.INC
			}
		case *ast.IfStmt:
			if syntax(s.Cond) == "c.generation == 0" {
				exhausted = true
				if len(s.Body.List) == 2 && syntax(s.Body.List[0]) == "*free = i" {
					program.relinkOverflow = true
					s.Body.List = s.Body.List[1:]
				}
			}
		}
	}
	const guard = "!c.live || c.generation != r.generation"
	for _, stmt := range give.Body.List {
		branch, ok := stmt.(*ast.IfStmt)
		if !ok {
			continue
		}
		switch syntax(branch.Cond) {
		case guard:
			guarded = true
		case "!c.live":
			guarded = true
			program.ignoreGeneration = true
			branch.Cond, _ = parser.ParseExpr(guard)
		}
	}
	if !advanced || !exhausted || !guarded {
		return program, fmt.Errorf("unrecognized reservation generation, overflow or return guard")
	}
	return program, nil
}

func (p claimProgram) lean() string {
	advance := "g + 1"
	if p.decrement {
		advance = "g - 1"
	}
	accepts := "live && _matches"
	if p.ignoreGeneration {
		accepts = "live"
	}
	amount := "n"
	if p.allowOverdraw {
		amount = "n - 1"
	}
	return fmt.Sprintf(claimLifetimeProof, advance, p.relinkOverflow, accepts, amount)
}
