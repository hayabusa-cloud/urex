// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
)

//go:embed residency.lean.in
var residencyProof string

var residentPhases = map[string]string{
	"r": "old", "policyVacant": ".vacant", "policyReserved": ".reserved",
	"policyLive": ".live", "policyStopped": ".stopped", "policySettled": ".settled",
}

// The lifecycle predicates read only their receiver and named phase constants.
func lifePredicate(e ast.Expr) (string, error) {
	if paren, ok := e.(*ast.ParenExpr); ok {
		return lifePredicate(paren.X)
	}
	b, ok := e.(*ast.BinaryExpr)
	if !ok {
		return "", fmt.Errorf("unsupported resident predicate %s", syntax(e))
	}
	switch b.Op {
	case token.EQL, token.NEQ:
		left, right := residentPhases[syntax(b.X)], residentPhases[syntax(b.Y)]
		if left == "old" && right != "" {
			return fmt.Sprintf("(%s %s %s)", left, b.Op, right), nil
		}
	case token.LOR, token.LAND:
		left, err := lifePredicate(b.X)
		if err != nil {
			return "", err
		}
		right, err := lifePredicate(b.Y)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%s %s %s)", left, b.Op, right), nil
	}
	return "", fmt.Errorf("unsupported resident predicate %s", syntax(e))
}

// Each Go event case has one guarded return; falling through preserves the receiver.
func lifeTransitions(fn *ast.FuncDecl) (string, error) {
	if fn.Body == nil || len(fn.Body.List) != 2 || syntax(fn.Body.List[1]) != "return r" {
		return "", fmt.Errorf("missing lifecycle fallback")
	}
	sw, ok := fn.Body.List[0].(*ast.SwitchStmt)
	if !ok || sw.Init != nil || sw.Tag == nil || syntax(sw.Tag) != "e" {
		return "", fmt.Errorf("missing lifecycle event switch")
	}
	events := map[string]string{"policyReserve": ".reserve", "policyPublish": ".publish", "policyStop": ".stop", "policySettle": ".settle"}
	var rows []string
	for _, branch := range sw.Body.List {
		c, ok := branch.(*ast.CaseClause)
		if !ok || len(c.List) != 1 || len(c.Body) != 1 {
			return "", fmt.Errorf("unsupported lifecycle case")
		}
		name := syntax(c.List[0])
		event, ok := events[name]
		if !ok {
			return "", fmt.Errorf("unexpected lifecycle event %s", name)
		}
		delete(events, name)
		g, ok := c.Body[0].(*ast.IfStmt)
		if !ok || g.Init != nil || g.Else != nil || len(g.Body.List) != 1 {
			return "", fmt.Errorf("expected one guard for %s", name)
		}
		r, ok := g.Body.List[0].(*ast.ReturnStmt)
		if !ok || len(r.Results) != 1 || residentPhases[syntax(r.Results[0])] == "" {
			return "", fmt.Errorf("unexpected lifecycle result in %s", name)
		}
		test, err := lifePredicate(g.Cond)
		if err != nil {
			return "", err
		}
		rows = append(rows, fmt.Sprintf("  | %s => if %s then %s else old", event, test, residentPhases[syntax(r.Results[0])]))
	}
	if len(events) != 0 {
		return "", fmt.Errorf("incomplete lifecycle event switch")
	}
	return strings.Join(rows, "\n"), nil
}

func admissionDirection(admit *ast.FuncDecl, first string) (string, error) {
	branch, err := receiveSite(admit, func(g *ast.IfStmt) bool {
		return len(g.Body.List) == 1 && syntax(g.Body.List[0]) == first
	})
	if err != nil {
		return "", err
	}
	return callbackOperand(&branch.Cond, "a.Outbound", "d", "!a.Outbound", "!d")
}

// Extract the two lifecycle calls after rejection. Normalize their order only
// for the declaration digest, after recording which call executes first.
func rollbackEvents(fn *ast.FuncDecl) (string, error) {
	if fn == nil || fn.Body == nil || len(fn.Body.List) != 3 || syntax(fn.Body.List[0]) != "p.reject(e)" {
		return "", fmt.Errorf("unsupported resident rollback")
	}
	body := fn.Body.List
	first, last := syntax(body[1]), syntax(body[2])
	switch {
	case first == "p.stop(e)" && last == "p.settle(e)":
		return "[.stop, .settle]", nil
	case first == "p.settle(e)" && last == "p.stop(e)":
		body[1], body[2] = body[2], body[1]
		return "[.settle, .stop]", nil
	default:
		return "", fmt.Errorf("unsupported rollback calls %s and %s", first, last)
	}
}

func residencySource(decls map[string]ast.Node) (string, error) {
	step, ok := decls["policyLife.Step"].(*ast.FuncDecl)
	settled, found := decls["policyLife.settled"].(*ast.FuncDecl)
	admit, have := decls["*Policy[S].admit"].(*ast.FuncDecl)
	if !ok || !found || !have || settled.Body == nil || len(settled.Body.List) != 1 {
		return "", fmt.Errorf("missing resident lifecycle declarations")
	}
	for _, fn := range []*ast.FuncDecl{step, settled} {
		names := fn.Recv.List[0].Names
		if len(names) != 1 || names[0].Name != "r" {
			return "", fmt.Errorf("unexpected lifecycle receiver in %s", fn.Name)
		}
	}
	if syntax(step.Type) != "func(e policyEvent) policyLife" || syntax(settled.Type) != "func() bool" {
		return "", fmt.Errorf("unexpected resident lifecycle signature")
	}
	rows, err := lifeTransitions(step)
	if err != nil {
		return "", err
	}
	r, ok := settled.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(r.Results) != 1 {
		return "", fmt.Errorf("missing resident settlement predicate")
	}
	predicate, err := lifePredicate(r.Results[0])
	if err != nil {
		return "", err
	}
	bump, err := receiveSite(admit, func(s *ast.IncDecStmt) bool { return syntax(s.X) == "s.generation" })
	if err != nil {
		return "", err
	}
	advance := "g+1"
	if bump.Tok == token.DEC {
		advance = "g-1"
	}
	bump.Tok = token.INC
	wrap, err := receiveSite(admit, func(g *ast.IfStmt) bool { return syntax(g.Cond) == "s.generation == 0" })
	if err != nil {
		return "", err
	}
	stmts := wrap.Body.List
	keepsWrapped := len(stmts) > 0 && syntax(stmts[0]) == "p.state.free = i"
	if keepsWrapped {
		stmts = stmts[1:]
		wrap.Body.List = stmts
	}
	if len(stmts) == 0 || len(stmts) > 2 || syntax(stmts[len(stmts)-1]) != "return Endpoint{}, ErrWouldBlock" {
		return "", fmt.Errorf("unsupported exhausted resident return")
	}
	const report = "p.state.reject(Endpoint{})"
	reported := len(stmts) == 2
	if reported {
		if syntax(stmts[0]) != report {
			return "", fmt.Errorf("unsupported exhausted resident observation %s", syntax(stmts[0]))
		}
	} else {
		call, err := parser.ParseExpr(report)
		if err != nil {
			return "", err
		}
		wrap.Body.List = []ast.Stmt{&ast.ExprStmt{X: call}, stmts[0]}
	}
	read, err := admissionDirection(admit, "count, limit = p.state.outbound, p.options.Outbound")
	if err != nil {
		return "", err
	}
	debit, err := admissionDirection(admit, "p.state.outbound++")
	if err != nil {
		return "", err
	}
	rollback, _ := decls["*policyState.rollback"].(*ast.FuncDecl)
	events, err := rollbackEvents(rollback)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(residencyProof, rows, predicate, advance, reported, keepsWrapped, read, debit, events), nil
}
