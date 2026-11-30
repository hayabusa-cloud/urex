// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
)

//go:embed route_admission.lean.in
var routeAdmissionProof string

// Lower the nonnegative capacity expression at the actual bounded-table
// allocation. The enclosing constructor fixes the binding and return path.
func routeBudget(expr ast.Expr) (string, error) {
	switch syntax(expr) {
	case "len(opts.Framed.conns)":
		return "_residents", nil
	case "len(rt.datagrams)":
		return "_packets", nil
	}
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.INT {
			n, err := strconv.ParseUint(e.Value, 0, 63)
			if err == nil {
				return strconv.FormatUint(n, 10), nil
			}
		}
	case *ast.ParenExpr:
		return routeBudget(e.X)
	case *ast.BinaryExpr:
		if e.Op == token.ADD || e.Op == token.MUL {
			left, err := routeBudget(e.X)
			if err != nil {
				return "", err
			}
			right, err := routeBudget(e.Y)
			if err != nil {
				return "", err
			}
			return "(" + left + " " + e.Op.String() + " " + right + ")", nil
		}
	}
	return "", fmt.Errorf("unsupported route capacity %s", syntax(expr))
}

func routeAdmissionSource(decls map[string]ast.Node) (string, error) {
	makeRuntime, hasConstructor := decls["NewRuntime"].(*ast.FuncDecl)
	store, hasStore := decls["*tokenRouteTable[V].Store"].(*ast.FuncDecl)
	if !hasConstructor || !hasStore {
		return "", fmt.Errorf("missing route allocation or store")
	}
	allocation, err := receiveCall(makeRuntime, "newBoundedTokenRouteTable[runtimeCompletionRoute]", 1)
	if err != nil {
		return "", err
	}
	budget, err := routeBudget(allocation.Args[0])
	if err != nil {
		return "", err
	}
	allocation.Args[0], err = parser.ParseExpr("4*len(opts.Framed.conns) + 2")
	if err != nil {
		return "", err
	}

	count, err := receiveSite(store, func(s *ast.IfStmt) bool {
		return len(s.Body.List) == 1 && syntax(s.Body.List[0]) == "table.count++"
	})
	if err != nil {
		return "", err
	}
	increment, err := callbackOperand(&count.Cond, "!table.fixed[i].live", "Bool.not", "table.fixed[i].live", "id")
	if err != nil {
		return "", err
	}
	record, err := receiveSite(store, func(c *ast.CompositeLit) bool { return syntax(c.Type) == "fixedTokenRoute[V]" && len(c.Elts) == 3 })
	if err != nil {
		return "", err
	}
	live, err := callbackOperand(&record.Elts[2], "true", "true", "false", "false")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(routeAdmissionProof, budget, increment, live), nil
}
