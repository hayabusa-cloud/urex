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

//go:embed send_queue.lean.in
var sendQueueProof string

// Read each queue operand in the environment at its store. In particular
// the tail assignment can see the head just written on the empty path.
func queueOperand(expr *ast.Expr, reviewed string, names map[string]string) (string, error) {
	source := syntax(*expr)
	value, ok := names[source]
	if !ok {
		n, err := strconv.ParseInt(source, 0, 64)
		if err != nil {
			return "", fmt.Errorf("unsupported send queue operand %s", source)
		}
		value = strconv.FormatInt(n, 10)
	}
	var err error
	*expr, err = parser.ParseExpr(reviewed)
	return value, err
}

func sendQueueSource(decls map[string]ast.Node) (string, error) {
	prepare, preparing := decls["*Framed.prepare"].(*ast.FuncDecl)
	push, ok := decls["*Framed.TrySend"].(*ast.FuncDecl)
	pop, found := decls["*Framed.complete"].(*ast.FuncDecl)
	stop, stopping := decls["*Framed.stop"].(*ast.FuncDecl)
	if !preparing || !ok || !found || !stopping {
		return "", fmt.Errorf("missing framed send queue methods")
	}
	initial, err := receiveSite(prepare, func(a *ast.AssignStmt) bool {
		return a.Tok == token.ASSIGN && len(a.Lhs) == 3 && len(a.Rhs) == 3 &&
			syntax(a.Lhs[0]) == "c.record" && syntax(a.Lhs[1]) == "c.head" && syntax(a.Lhs[2]) == "c.tail"
	})
	if err != nil {
		return "", err
	}
	var terms []any
	for i := 1; i < len(initial.Rhs); i++ {
		term, err := queueOperand(&initial.Rhs[i], "-1", nil)
		if err != nil {
			return "", err
		}
		terms = append(terms, term)
	}
	accept := map[string]string{"d.slot": "_slot", "c.head": "_head", "c.tail": "_tail"}
	successor := map[string]string{"r.next": "_next", "c.head": "_head", "c.tail": "_tail"}
	for _, site := range []struct {
		fn       *ast.FuncDecl
		field    string
		reviewed string
		names    map[string]string
	}{
		{push, "c.head", "d.slot", accept},
		{push, "c.records[c.tail].next", "d.slot", accept},
		{push, "c.tail", "d.slot", accept},
		{pop, "c.head", "r.next", successor},
	} {
		store, err := receiveSite(site.fn, func(a *ast.AssignStmt) bool {
			return a.Tok == token.ASSIGN && len(a.Lhs) == 1 && len(a.Rhs) == 1 && syntax(a.Lhs[0]) == site.field
		})
		if err != nil {
			return "", err
		}
		term, err := queueOperand(&store.Rhs[0], site.reviewed, site.names)
		if err != nil {
			return "", err
		}
		terms = append(terms, term)
	}
	// The row pointer is formed before the pop. Its callback argument is
	// evaluated after the head and possibly the tail have changed.
	savedHead, err := localDefinition(pop, "i")
	if err != nil {
		return "", err
	}
	ends := map[string]string{"c.head": "_head", "c.tail": "_tail"}
	savedSlot, err := queueOperand(&savedHead.Rhs[0], "c.head", ends)
	if err != nil {
		return "", err
	}
	ends["i"] = "_saved"
	record, err := localDefinition(pop, "r")
	if err != nil {
		return "", err
	}
	index, err := addressedIndex(record.Rhs[0], "c.records")
	if err != nil {
		return "", err
	}
	selected, err := queueOperand(index, "i", ends)
	if err != nil {
		return "", err
	}
	notify, err := receiveCall(pop, "f.notify", 2)
	if err != nil {
		return "", err
	}
	recipient, err := queueOperand(&notify.Args[1], "i", ends)
	if err != nil {
		return "", err
	}
	terms = append(terms, savedSlot, selected, recipient)
	branch, err := receiveSite(stop, func(g *ast.IfStmt) bool {
		if len(g.Body.List) == 0 {
			return false
		}
		first, ok := g.Body.List[0].(*ast.AssignStmt)
		return ok && first.Tok == token.DEFINE && len(first.Lhs) == 1 && syntax(first.Lhs[0]) == "first"
	})
	if err != nil {
		return "", err
	}
	host, err := loanCondition(branch, "r.host", map[string]string{"r.host": "_host", "!r.host": "!_host"})
	if err != nil {
		return "", err
	}
	first, err := localDefinition(stop, "first")
	if err != nil {
		return "", err
	}
	notice, err := queueOperand(&first.Rhs[0], "!r.result.Done", map[string]string{
		"!r.result.Done": "!_done", "r.result.Done": "_done", "true": "true", "false": "false",
	})
	if err != nil {
		return "", err
	}
	if len(branch.Body.List) < 4 {
		return "", fmt.Errorf("Framed.stop: missing held-head successor")
	}
	saved, ok := branch.Body.List[3].(*ast.AssignStmt)
	if !ok || saved.Tok != token.ASSIGN || len(saved.Lhs) != 1 || len(saved.Rhs) != 1 || syntax(saved.Lhs[0]) != "i" {
		return "", fmt.Errorf("Framed.stop: expected successor store after result publication")
	}
	link, err := queueOperand(&saved.Rhs[0], "r.next", map[string]string{"r.next": "_next"})
	if err != nil {
		return "", err
	}
	lookup, err := receiveCall(push, "d.lookup", 1)
	if err != nil {
		return "", err
	}
	phase, err := receiptPhase(lookup.Args[0])
	if err != nil {
		return "", err
	}
	lookup.Args[0] = ast.NewIdent("frameSealed")
	return fmt.Sprintf(sendQueueProof, append(terms, host, notice, link, phase)...), nil
}
