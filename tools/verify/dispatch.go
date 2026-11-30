// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
)

//go:embed dispatch.lean.in
var dispatchProof string

// The reviewed bodies fix the callback site, both receivers, the order of
// the depth updates and the call to finishDispatch. Keep the entry and exit
// predicates separate: looking at dispatchActive on return loses the caller.
func dispatchBracket(fn *ast.FuncDecl, rt string) (string, error) {
	saved, err := localDefinition(fn, "ownsDispatch")
	if err != nil {
		return "", err
	}
	stmts := fn.Body.List
	// A notifying policy failure returns its publication result after leaving
	// the bracket. sendReportSource checks both returned values separately.
	if len(stmts) > 0 {
		if _, ok := stmts[len(stmts)-1].(*ast.ReturnStmt); ok {
			stmts = stmts[:len(stmts)-1]
		}
	}
	at := slices.Index(stmts, ast.Stmt(saved))
	if at < 0 || at+2 >= len(stmts)-2 || len(saved.Rhs) != 1 {
		return "", fmt.Errorf("missing callback entry in %s", fn.Name)
	}
	entry, err := callbackOperand(&saved.Rhs[0], "!"+rt+".dispatchActive && !"+rt+".shutdownActive",
		"fun g => !g.active && !g.shutdown", "!"+rt+".dispatchActive", "fun g => !g.active")
	if err != nil {
		return "", err
	}
	exit, ok := stmts[len(stmts)-1].(*ast.IfStmt)
	if !ok {
		return "", fmt.Errorf("missing callback exit in %s", fn.Name)
	}
	finish, err := callbackOperand(&exit.Cond, "ownsDispatch", "fun saved _ => saved",
		rt+".dispatchActive", "fun _ g => g.active")
	if err != nil {
		return "", err
	}
	push, err := dispatchDepth(stmts[at+2], "p.depth", token.INC)
	if err != nil {
		return "", err
	}
	pop, err := dispatchDepth(stmts[len(stmts)-2], "p.depth", token.DEC)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("⟨%s, %s, %d, %d⟩", entry, finish, push, pop), nil
}

func dispatchDepth(stmt ast.Stmt, field string, reviewed token.Token) (int, error) {
	op, ok := stmt.(*ast.IncDecStmt)
	if !ok || syntax(op.X) != field {
		return 0, fmt.Errorf("missing callback update of %s", field)
	}
	delta := 1
	if op.Tok == token.DEC {
		delta = -1
	}
	op.Tok = reviewed
	return delta, nil
}

func dispatchSource(decls map[string]ast.Node) (string, error) {
	end, e := decls["*Framed.endNotice"].(*ast.FuncDecl)
	fail, f := decls["*policyState.fail"].(*ast.FuncDecl)
	retire, r := decls["*policyState.tryRetire"].(*ast.FuncDecl)
	notify, n := decls["*Framed.notify"].(*ast.FuncDecl)
	if !e || !f || !r || !n {
		return "", fmt.Errorf("missing dispatch or resident retirement method")
	}
	notice, err := dispatchBracket(end, "rt")
	if err != nil {
		return "", err
	}
	callback, err := receiveSite(notify, func(branch *ast.IfStmt) bool { return syntax(branch.Cond) == "fn != nil" })
	if err != nil || len(callback.Body.List) != 3 {
		return "", fmt.Errorf("missing receipt callback and its depth updates")
	}
	push, err := dispatchDepth(callback.Body.List[0], "c.endpoint.owner.depth", token.INC)
	if err != nil {
		return "", err
	}
	pop, err := dispatchDepth(callback.Body.List[2], "c.endpoint.owner.depth", token.DEC)
	if err != nil {
		return "", err
	}
	failure, err := dispatchBracket(fail, "r")
	if err != nil {
		return "", err
	}
	stopped, err := stopBeforeFailedReceipt(fail)
	if err != nil {
		return "", err
	}
	input, ok := decls["*framedConn.failInput"].(*ast.FuncDecl)
	if !ok || len(input.Body.List) != 1 {
		return "", fmt.Errorf("missing terminal inbox update")
	}
	inputCondition, ok := input.Body.List[0].(*ast.IfStmt)
	if !ok {
		return "", fmt.Errorf("missing terminal inbox condition")
	}
	inputGuard, err := callbackOperand(&inputCondition.Cond,
		"c.inputErr == nil && (!c.inputEnd || c.inboxLength > 0)", "old.isNone && (!ended || queued != 0)",
		"c.inputErr == nil", "old.isNone")
	if err != nil {
		return "", err
	}
	busy, err := receiveSite(retire, func(branch *ast.IfStmt) bool {
		return len(branch.Body.List) > 0 && syntax(branch.Body.List[0]) == "s.queued = true"
	})
	if err != nil {
		return "", err
	}
	guard, err := callbackOperand(&busy.Cond,
		"p.depth != 0 || p.runtime != nil && (p.runtime.dispatchActive || p.runtime.shutdownActive)",
		"s.depth != 0 || (bound && (s.gates.active || s.gates.shutdown))",
		"p.depth != 0 || p.runtime != nil && p.runtime.dispatchActive",
		"s.depth != 0 || (bound && s.gates.active)")
	if err != nil {
		return "", err
	}
	endDispatch, ok := decls["*Runtime.endDispatch"].(*ast.FuncDecl)
	if !ok || len(endDispatch.Body.List) != 4 {
		return "", fmt.Errorf("missing runtime dispatch exit")
	}
	store, ok := endDispatch.Body.List[0].(*ast.AssignStmt)
	if !ok || len(store.Rhs) != 1 || len(store.Lhs) != 1 || syntax(store.Lhs[0]) != "r.dispatchActive" {
		return "", fmt.Errorf("missing dispatch flag before policy retirement")
	}
	clear, err := callbackOperand(&store.Rhs[0], "false", "false", "true", "true")
	if err != nil {
		return "", err
	}
	dispatch, err := finishWait(decls, "*Runtime.finishDispatch", "true", "false")
	if err != nil {
		return "", err
	}
	poll, err := finishWait(decls, "*Runtime.finishPoll", "false", "true")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(dispatchProof, notice, failure, push, pop, guard, clear, dispatch, poll, stopped, inputGuard), nil
}

// Extract the order seen by a failed head's observer. The normalized digest
// binds the input-cause store, the receipt receiver, and the subsequent report.
func stopBeforeFailedReceipt(fn *ast.FuncDecl) (bool, error) {
	body := fn.Body.List
	stop := slices.IndexFunc(body, func(s ast.Stmt) bool { return syntax(s) == "p.stop(e)" })
	notify := slices.IndexFunc(body, func(s ast.Stmt) bool {
		g, ok := s.(*ast.IfStmt)
		return ok && syntax(g.Cond) == "failedSend != nil" && len(g.Body.List) == 1 &&
			syntax(g.Body.List[0]) == "r.opts.Framed.complete(failedSend, reason)"
	})
	after := max(stop, notify) + 1
	if min(stop, notify) < 0 || max(stop, notify) != min(stop, notify)+1 || after >= len(body) ||
		syntax(body[after]) != "r.handler.HandleError(r.runtimeContext(), reason)" {
		return false, fmt.Errorf("missing adjacent endpoint stop and failed head publication before HandleError")
	}
	if notify < stop {
		body[notify], body[stop] = body[stop], body[notify]
	}
	return stop < notify, nil
}

func finishWait(decls map[string]ast.Node, method, reviewed, alternate string) (string, error) {
	fn, ok := decls[method].(*ast.FuncDecl)
	if !ok {
		return "", fmt.Errorf("missing %s", method)
	}
	call, err := receiveCall(fn, "r.endDispatch", 2)
	if err != nil {
		return "", err
	}
	return callbackOperand(&call.Args[1], reviewed, reviewed, alternate, alternate)
}
