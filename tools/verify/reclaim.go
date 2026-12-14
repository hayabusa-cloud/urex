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

//go:embed reclaim.lean.in
var reclaimProof string

// The checks short-circuit from left to right. A field read before the nil
// check can fault, even when the Boolean formula agrees on non-nil CQEs.
func recycleGuards(expr ast.Expr) ([]string, error) {
	if e, ok := expr.(*ast.ParenExpr); ok {
		return recycleGuards(e.X)
	}
	if e, ok := expr.(*ast.BinaryExpr); ok && e.Op == token.LOR {
		left, err := recycleGuards(e.X)
		if err != nil {
			return nil, err
		}
		right, err := recycleGuards(e.Y)
		return append(left, right...), err
	}
	name, ok := map[string]string{
		"cqe == nil": ".absent", "cqe.Ext == nil": ".noExtension", "cqe.HasMore()": ".more",
		"r.ring == nil": ".noRing", "cqe.Res >= 0": ".success", "cqe.Res < 0": ".failure",
	}[syntax(expr)]
	if !ok {
		return nil, fmt.Errorf("unsupported completion return guard %s", syntax(expr))
	}
	return []string{name}, nil
}

func reclaimSource(decls map[string]ast.Node) (string, error) {
	recycle, ok := decls["*Runtime.recycleCompletionExt"].(*ast.FuncDecl)
	if !ok || recycle.Body == nil || len(recycle.Body.List) != 3 || syntax(recycle.Body.List[2]) != "r.ring.PutExtSQE(cqe.Ext)" {
		return "", fmt.Errorf("missing terminal context return to its ring")
	}
	guard, ok := recycle.Body.List[0].(*ast.IfStmt)
	if !ok || guard.Init != nil || guard.Else != nil || len(guard.Body.List) != 1 || syntax(guard.Body.List[0]) != "return" {
		return "", fmt.Errorf("unsupported completion return path")
	}
	guards, err := recycleGuards(guard.Cond)
	if err != nil {
		return "", err
	}
	guard.Cond, err = parser.ParseExpr("cqe == nil || cqe.Ext == nil || cqe.HasMore() || r.ring == nil")
	if err != nil {
		return "", err
	}
	settle, ok := decls["*Runtime.settleCompletion"].(*ast.FuncDecl)
	if !ok {
		return "", fmt.Errorf("missing completion settlement")
	}
	call, err := receiveCall(settle, "r.settleCancel", 2)
	if err != nil {
		return "", err
	}
	forwarded, err := callbackOperand(&call.Args[1], "route.retiredTarget", "true", "nil", "false")
	if err != nil {
		return "", err
	}
	finish, ok := decls["*Runtime.settleCancel"].(*ast.FuncDecl)
	if !ok {
		return "", fmt.Errorf("missing cancellation settlement")
	}
	field, err := callbackField(finish, "uring.ExtCQE", "Ext")
	if err != nil {
		return "", err
	}
	saved, err := callbackOperand(field, "retiredTarget", "true", "nil", "false")
	if err != nil {
		return "", err
	}
	matches, err := allocatorCondition(finish, "r.cancelSQE = uring.ExtSQE{}", "cqe.Ext == &r.cancelSQE", "cqe.Ext != &r.cancelSQE")
	if err != nil {
		return "", err
	}
	writer, err := allocatorCondition(recycle, "*cqe.Ext = uring.ExtSQE{}", "cqe.Ext == &r.writeSQE", "cqe.Ext != &r.writeSQE")
	if err != nil {
		return "", err
	}
	send, ok := decls["*Runtime.submitSend"].(*ast.FuncDecl)
	if !ok {
		return "", fmt.Errorf("missing raw send submission")
	}
	queued, err := allocatorCondition(send, "tok, err = submitReserved(r, &r.writeSQE, op)",
		"state.waiting[rawSend]", "!state.waiting[rawSend]")
	if err != nil {
		return "", err
	}
	submit, ok := decls["submitReserved"].(*ast.FuncDecl)
	if !ok {
		return "", fmt.Errorf("missing private context submission")
	}
	poolWhenBusy, err := allocatorCondition(submit, "return submitBackendOpConcrete(r.backend, op)", "loadToken(ext) != 0", "loadToken(ext) == 0")
	if err != nil {
		return "", err
	}
	early, err := callbackSettlement(decls)
	if err != nil {
		return "", err
	}
	direct, err := polledControlSource(decls)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(reclaimProof, strings.Join(guards, ","), forwarded, saved, early, poolWhenBusy, matches, writer, queued) + direct, nil
}

// Normalize the actual Go guards only after translating their alternatives.
// The reviewed declaration digests fix the surrounding actions and every exit.
func polledControlSource(decls map[string]ast.Node) (string, error) {
	var operands []any
	for _, site := range []struct{ method, action, reviewed, alternative string }{
		{"submitPolledControl", "return submitBackendOpOwned(b, op, owner)", "loadToken(ext) != 0", "loadToken(ext) == 0"},
		{"*Backend.returnPolledContext", "*ext = uring.ExtSQE{}", "ext == b.controlSQE", "ext != b.controlSQE"},
		{"*StreamBackend.Drain", "b.drainErr = 0", "b.routes.Len() == 0", "b.routes.Len() >= 0"},
		{"*StreamBackend.Drain", "return nil", "len(b.backend.controlTargets) == 0", "len(b.backend.controlTargets) >= 0"},
		{"*StreamBackend.submitCancel", "return 0, takt.ErrUnknownSubscription", "!ok || id.IsZero() || route.generation != id.Generation()", "!ok || id.IsZero() || route.generation == id.Generation()"},
		{"*StreamBackend.Drain", "err = b.Cancel(takt.NewRouteID(tok, route.generation))", "!route.cancelled && b.backend.controlTargets[tok].pending == 0", "b.backend.controlTargets[tok].pending == 0"},
		{"*LoopBackend.Submit", "return 0, iox.ErrWouldBlock", "b.missing != noMissingReply", "b.missing == missingReplyReady"},
		{"*LoopBackend.Submit", "return 0, err", "!ok || cancel.stream == nil || cancel.stream != b.backend.stream || cancel.id.IsZero()", "!ok || cancel.stream == nil || cancel.id.IsZero()"},
		{"*Backend.releaseControlTarget", "b.controlTargets[target] = hold", "hold.pending != 0", "hold.pending > 1"},
		{"*Backend.retirePolledContext", "target := takt.Token(uring.ViewExtSQE(ext).Addr())", "ext.UserData[trackedControlOffset] != 0", "ext.UserData[trackedControlOffset] != 0 && b.controlTargets[loadToken(ext)].pending == 0"},
	} {
		fn, ok := decls[site.method].(*ast.FuncDecl)
		if !ok {
			return "", fmt.Errorf("missing direct control method %s", site.method)
		}
		// Another Drain branch also clears drainErr while returning an error.
		branch, err := receiveSite(fn, func(g *ast.IfStmt) bool {
			return g.Init == nil && len(g.Body.List) > 0 && syntax(g.Body.List[0]) == site.action
		})
		if err != nil {
			return "", err
		}
		term, err := callbackOperand(&branch.Cond, site.reviewed, "true", site.alternative, "false")
		if err != nil {
			return "", err
		}
		operands = append(operands, term)
	}
	submit, ok := decls["*Backend.Submit"].(*ast.FuncDecl)
	if !ok {
		return "", fmt.Errorf("missing backend resource selector")
	}
	control, err := receiveSite(submit, func(c *ast.CaseClause) bool {
		return len(c.List) == 1 && syntax(c.List[0]) == "backendOp[controlContext]"
	})
	if err != nil || len(control.Body) != 1 {
		return "", fmt.Errorf("missing token-control resource class")
	}
	ret, ok := control.Body[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return "", fmt.Errorf("unsupported token-control return")
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if !ok {
		return "", fmt.Errorf("missing token-control allocator")
	}
	class, err := callbackOperand(&call.Fun, "submitPolledControl", ".cancel", "submitBackendOpOwned", ".ordinary")
	if err != nil {
		return "", err
	}
	observe, ok := decls["*StreamBackend.observeCancel"].(*ast.FuncDecl)
	if !ok || observe.Body == nil || len(observe.Body.List) == 0 {
		return "", fmt.Errorf("missing stream cancellation observation")
	}
	guard, ok := observe.Body.List[0].(*ast.IfStmt)
	if !ok {
		return "", fmt.Errorf("missing named cancellation guard")
	}
	named, err := callbackOperand(&guard.Cond, "res < 0 && !anonymous", "true", "res < 0 && anonymous", "false")
	if err != nil {
		return "", err
	}
	mark, err := receiveSite(observe, func(a *ast.AssignStmt) bool {
		return len(a.Lhs) == 1 && len(a.Rhs) == 1 && syntax(a.Lhs[0]) == "route.cancelled"
	})
	if err != nil {
		return "", err
	}
	remember, err := callbackOperand(&mark.Rhs[0], "true", "true", "false", "false")
	if err != nil {
		return "", err
	}
	operands = append(operands, class, named, remember)
	return fmt.Sprintf(polledControlProof, operands...), nil
}

//go:embed polled_control.lean.in
var polledControlProof string

// Extract the guard at the selected allocator action. The enclosing
// declaration digest fixes the remaining control flow and the operands.
func allocatorCondition(fn *ast.FuncDecl, action, reviewed, inverted string) (string, error) {
	branch, err := receiveSite(fn, func(g *ast.IfStmt) bool {
		return len(g.Body.List) > 0 && syntax(g.Body.List[0]) == action
	})
	if err != nil {
		return "", err
	}
	return callbackOperand(&branch.Cond, reviewed, "true", inverted, "false")
}

// A deferred call has the same operands but runs after normal callbacks.
// The declaration digest covers the three subsequent dispatch blocks.
func callbackSettlement(decls map[string]ast.Node) (bool, error) {
	fn, ok := decls["*Runtime.handleExtCQE"].(*ast.FuncDecl)
	if !ok || fn.Body == nil || len(fn.Body.List) < 5 {
		return false, fmt.Errorf("missing terminal callback dispatch")
	}
	tail := fn.Body.List[len(fn.Body.List)-5:]
	branch, ok := tail[1].(*ast.IfStmt)
	if syntax(tail[0]) != "view := &uring.CQEView{Res: cqe.Res, Flags: cqe.Flags}" ||
		!ok || branch.Init != nil || branch.Else != nil || syntax(branch.Cond) != "route.kind != runtimeRouteAccept || !view.HasMore()" ||
		len(branch.Body.List) != 2 || syntax(branch.Body.List[0]) != "r.routes.Delete(tok)" {
		return false, fmt.Errorf("missing completion snapshot and terminal route deletion")
	}
	const call = "r.settleCompletion(tok, route, cqe)"
	switch s := branch.Body.List[1].(type) {
	case *ast.ExprStmt:
		if syntax(s.X) == call {
			return true, nil
		}
	case *ast.DeferStmt:
		if syntax(s.Call) == call {
			branch.Body.List[1] = &ast.ExprStmt{X: s.Call}
			return false, nil
		}
	}
	return false, fmt.Errorf("unsupported terminal settlement call")
}
