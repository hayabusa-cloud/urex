// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/token"
)

//go:embed preparation.lean.in
var preparationProof string

// The declaration digest fixes the success and refusal branches, the other
// resource axes and the cold array writes. Extract both class choices, request
// counts, the local tickets used for rollback and publication, and the resident
// where the two successful bookings are stored. Read each child counter at
// the start of the new admission.
func preparationSource(decls map[string]ast.Node) (string, error) {
	fn, ok := decls["*Framed.prepare"].(*ast.FuncDecl)
	if !ok {
		return "", fmt.Errorf("missing Framed.prepare")
	}
	var terms []any
	for _, local := range []string{"input", "control"} {
		bind, err := localDefinition(fn, local)
		if err != nil {
			return "", err
		}
		call, ok := bind.Rhs[0].(*ast.CallExpr)
		if !ok || syntax(call.Fun) != "e.owner.reserve" || len(call.Args) != 3 {
			return "", fmt.Errorf("unexpected %s reservation in Framed.prepare", local)
		}
		class, err := queueOperand(&call.Args[2], fmt.Sprint(local == "control"), map[string]string{"false": "false", "true": "true"})
		if err != nil {
			return "", err
		}
		amount, ok := call.Args[1].(*ast.CompositeLit)
		if !ok || syntax(amount.Type) != "Resources" {
			return "", fmt.Errorf("missing %s resources in Framed.prepare", local)
		}
		requests := ""
		for _, el := range amount.Elts {
			item, ok := el.(*ast.KeyValueExpr)
			if ok && syntax(item.Key) == "Requests" {
				requests, err = queueOperand(&item.Value, "2", nil)
				if err != nil {
					return "", err
				}
			}
		}
		if requests == "" {
			return "", fmt.Errorf("missing %s request count in Framed.prepare", local)
		}
		terms = append(terms, class, requests)
	}
	returned, err := receiveSite(fn, func(s *ast.SelectorExpr) bool { return s.Sel.Name == "Return" })
	if err != nil {
		return "", err
	}
	names := map[string]string{"input": ".input", "control": ".control"}
	refund, err := queueOperand(&returned.X, "input", names)
	if err != nil {
		return "", err
	}
	terms = append(terms, refund)
	store, err := receiveSite(fn, func(s *ast.AssignStmt) bool {
		return s.Tok == token.ASSIGN && len(s.Lhs) == 2 && len(s.Rhs) == 2 &&
			syntax(s.Lhs[0]) == "c.inputCharge" && syntax(s.Lhs[1]) == "c.controlCharge"
	})
	if err != nil {
		return "", err
	}
	for i, local := range []string{"input", "control"} {
		field, err := queueOperand(&store.Rhs[i], local, names)
		if err != nil {
			return "", err
		}
		terms = append(terms, field)
	}
	resident, err := localDefinition(fn, "c")
	if err != nil {
		return "", err
	}
	index, err := addressedIndex(resident.Rhs[0], "f.conns")
	if err != nil {
		return "", err
	}
	slot, err := queueOperand(index, "e.slot", map[string]string{"e.slot": "_slot"})
	if err != nil {
		return "", err
	}
	terms = append(terms, slot)
	for _, table := range []string{"records", "messages", "inputs"} {
		counter := "c." + table + "[i].generation"
		start, err := receiveSite(fn, func(s *ast.AssignStmt) bool {
			return s.Tok == token.ASSIGN && len(s.Lhs) == 1 && len(s.Rhs) == 1 && syntax(s.Lhs[0]) == counter
		})
		if err != nil {
			return "", fmt.Errorf("initial %s generation: %w", table, err)
		}
		value, err := queueOperand(&start.Rhs[0], "0", map[string]string{counter: "_old"})
		if err != nil {
			return "", err
		}
		terms = append(terms, value)
	}
	return fmt.Sprintf(preparationProof, terms...), nil
}
