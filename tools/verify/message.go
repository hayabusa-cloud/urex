// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/token"
)

//go:embed message.lean.in
var messageProof string

// The enclosing method digests fix the coalescing branch, range order,
// cleared record, free-list store and both reservation returns.
func messageSource(decls map[string]ast.Node) (string, error) {
	assemble, hasAssembly := decls["*Framed.assemble"].(*ast.FuncDecl)
	release, hasReturn := decls["*Framed.returnMessage"].(*ast.FuncDecl)
	lookup, hasLookup := decls["Message.lookup"].(*ast.FuncDecl)
	if !hasAssembly || !hasReturn || !hasLookup || len(lookup.Body.List) < 2 {
		return "", fmt.Errorf("missing whole-message ownership methods")
	}
	var operands []any
	for _, step := range []struct {
		fn    *ast.FuncDecl
		field string
		op    token.Token
	}{
		{assemble, "c.loans", token.INC}, {assemble, "b.loans", token.INC},
		{release, "c.loans", token.DEC}, {release, "b.loans", token.DEC},
	} {
		term, err := loanCounter(step.fn, step.field, step.op)
		if err != nil {
			return "", err
		}
		operands = append(operands, term)
	}
	block, err := localDefinition(release, "b")
	if err != nil {
		return "", err
	}
	index, err := callbackOperand(&block.Rhs[0], "&c.inputs[span.block]", "_block",
		"&c.inputs[min(span.block, 0)]", "0")
	if err != nil {
		return "", err
	}
	loop, err := receiveSite(release, func(r *ast.RangeStmt) bool { return r.Value != nil && syntax(r.Value) == "span" })
	if err != nil {
		return "", err
	}
	entries, err := callbackOperand(&loop.X, "m.spans[:m.count]", "blocks",
		"m.spans[:min(1, m.count)]", "blocks.take 1")
	if err != nil {
		return "", err
	}
	guard, ok := lookup.Body.List[len(lookup.Body.List)-2].(*ast.IfStmt)
	if !ok {
		return "", fmt.Errorf("missing final Message.lookup rejection")
	}
	const matching = "r.phase != messageTaken || r.generation != m.generation"
	reject, err := loanCondition(guard, matching, map[string]string{
		matching: "!_taken || !_generation", "r.phase != messageTaken": "!_taken",
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(messageProof, append(operands, index, entries, reject)...), nil
}
