// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/token"
)

//go:embed route_table.lean.in
var routeTableProof string

// The three loops read a fixed array. Extract their decisions before checking
// the normalized declarations, including the slot copies and final hole clear.
func routeTableSource(decls map[string]ast.Node) (string, error) {
	const receiver = "*tokenRouteTable[V]."
	each, eachOK := decls[receiver+"ForEach"].(*ast.FuncDecl)
	find, findOK := decls[receiver+"fixedFind"].(*ast.FuncDecl)
	remove, removeOK := decls[receiver+"Delete"].(*ast.FuncDecl)
	if !eachOK || !findOK || !removeOK {
		return "", fmt.Errorf("missing bounded route table methods")
	}

	visit, err := receiveSite(each, func(b *ast.BinaryExpr) bool {
		return b.Op == token.LAND && (syntax(b.Y) == "!fn(x.token, x.value)" || syntax(b.Y) == "fn(x.token, x.value)")
	})
	if err != nil {
		return "", err
	}
	include, err := callbackOperand(&visit.X, "x.live", "fun _ => true", "i != 0 && x.live", "fun i => i != 0")
	if err != nil {
		return "", err
	}
	halt, err := callbackOperand(&visit.Y, "!fn(x.token, x.value)", "Bool.not", "fn(x.token, x.value)", "id")
	if err != nil {
		return "", err
	}
	lookup, err := receiveSite(find, func(b *ast.BinaryExpr) bool {
		return b.Op == token.LAND && syntax(b.X) == "table.fixed[i].live"
	})
	if err != nil {
		return "", err
	}
	skip, err := callbackOperand(&lookup.Y, "table.fixed[i].token != tok", "fun a b => a != b",
		"table.fixed[i].token == tok", "fun a b => a == b")
	if err != nil {
		return "", err
	}
	shift, err := receiveSite(remove, func(b *ast.BinaryExpr) bool {
		return b.Op == token.GEQ || b.Op == token.GTR
	})
	if err != nil {
		return "", err
	}
	order := "≥"
	if shift.Op == token.GTR {
		order = ">"
	}
	shift.Op = token.GEQ
	hole, err := receiveSite(remove, func(a *ast.AssignStmt) bool {
		return a.Tok == token.ASSIGN && len(a.Lhs) == 1 && len(a.Rhs) == 1 && syntax(a.Lhs[0]) == "i"
	})
	if err != nil {
		return "", err
	}
	next, err := callbackOperand(&hole.Rhs[0], "j", "current", "i", "_hole")
	if err != nil {
		return "", err
	}
	count, err := receiveSite(remove, func(s *ast.IncDecStmt) bool {
		return syntax(s.X) == "table.count"
	})
	if err != nil {
		return "", err
	}
	debit := "fun n => n - 1"
	if count.Tok == token.INC {
		debit = "fun n => n + 1"
	}
	count.Tok = token.DEC
	admission, err := routeAdmissionSource(decls)
	if err != nil {
		return "", err
	}
	reclaim, err := reclaimSource(decls)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(routeTableProof, include, halt, skip, order, next, debit) + admission + reclaim, nil
}
