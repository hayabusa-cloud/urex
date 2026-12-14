// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"slices"
)

//go:embed send_report.lean.in
var sendReportProof string

// Lift an optional action immediately before a specific statement. The
// declaration digest still checks all other statements and their order.
func actionBefore(body *ast.BlockStmt, next ast.Stmt, action string) (bool, error) {
	i := slices.Index(body.List, next)
	if i < 0 {
		return false, fmt.Errorf("missing statement after %s", action)
	}
	if i > 0 && syntax(body.List[i-1]) == action {
		body.List = slices.Delete(body.List, i-1, i)
		return true, nil
	}
	return false, nil
}

func actionBeforeReturn(branch *ast.IfStmt, action string) (bool, error) {
	last, ok := lastReturn(branch.Body)
	if !ok {
		return false, fmt.Errorf("missing return after %s", action)
	}
	return actionBefore(branch.Body, last, action)
}

func lastReturn(body *ast.BlockStmt) (*ast.ReturnStmt, bool) {
	if body == nil || len(body.List) == 0 {
		return nil, false
	}
	ret, ok := body.List[len(body.List)-1].(*ast.ReturnStmt)
	return ret, ok
}

// Read the result from the actual return at this exit. The declaration digest
// binds its cause and receipt, the callback occurrence, and the calling path.
func reportReturn(body *ast.BlockStmt, width int, reviewed, term, alternative, changed string) (string, error) {
	ret, ok := lastReturn(body)
	if !ok || len(ret.Results) != width {
		return "", fmt.Errorf("missing send report result")
	}
	return callbackOperand(&ret.Results[width-1], reviewed, term, alternative, changed)
}

func sendReportSource(decls map[string]ast.Node) (string, error) {
	fail, f := decls["*policyState.fail"].(*ast.FuncDecl)
	send, s := decls["*Runtime.send"].(*ast.FuncDecl)
	effect, e := decls["*EffHandler.dispatchSendData"].(*ast.FuncDecl)
	helper, h := decls["sendFromHandler"].(*ast.FuncDecl)
	check, c := decls["*Policy[S].check"].(*ast.FuncDecl)
	submit, u := decls["*Runtime.submitSend"].(*ast.FuncDecl)
	if !f || !s || !e || !h || !c || !u {
		return "", fmt.Errorf("missing send reporting method")
	}
	guard, err := receiveSite(check, func(g *ast.IfStmt) bool {
		return syntax(g.Cond) == "rule.At&at != 0 && !rule.Check(v)"
	})
	if err != nil {
		return "", err
	}
	guardReports, err := actionBeforeReturn(guard, "p.state.abort(e, ErrPolicyGuard)")
	if err != nil {
		return "", err
	}
	eligibility, err := receiveSite(submit, func(g *ast.IfStmt) bool {
		return g.Init != nil && syntax(g.Init) == "err := r.policyEligibility(conn)"
	})
	if err != nil {
		return "", err
	}
	submitReports, err := actionBeforeReturn(eligibility, "r.stopExpiredEndpoint(conn, err)")
	if err != nil {
		return "", err
	}
	silent, err := receiveSite(fail, func(g *ast.IfStmt) bool {
		return syntax(g.Cond) == "s == nil || s.life.stopped()"
	})
	if err != nil {
		return "", err
	}
	quiet, err := reportReturn(silent.Body, 1, "false", "false", "true", "true")
	if err != nil {
		return "", err
	}
	notified, err := reportReturn(fail.Body, 1, "true", "true", "false", "false")
	if err != nil {
		return "", err
	}
	var relay []string
	for _, init := range []string{"err := r.opts.Policy.check(state.endpoint, SendFrontier, time.Now())", "err := r.submitSend(conn, state)"} {
		branch, err := receiveSite(send, func(g *ast.IfStmt) bool {
			return g.Init != nil && syntax(g.Init) == init && syntax(g.Cond) == "err != nil"
		})
		if err != nil {
			return "", err
		}
		value, err := reportReturn(branch.Body, 3, "reported", "id", "reported && false", "fun _ => false")
		if err != nil {
			return "", err
		}
		relay = append(relay, value)
	}
	discard, err := receiveSite(effect, func(g *ast.IfStmt) bool {
		return g.Else != nil && len(g.Body.List) == 1 && syntax(g.Body.List[0]) == "h.discard(cc)"
	})
	if err != nil {
		return "", err
	}
	effectGuard, err := callbackOperand(&discard.Cond, "reported", "id", "reported && false", "fun _ => false")
	if err != nil {
		return "", err
	}
	skip, err := receiveSite(helper, func(g *ast.IfStmt) bool { return len(g.Body.List) == 1 && syntax(g.Body.List[0]) == "return" })
	if err != nil {
		return "", err
	}
	// Under terminal failure with the root handler bound, only the delivered
	// flag distinguishes notification from a silent return.
	helperGuard, err := callbackOperand(&skip.Cond,
		"err == nil || reported || errors.Is(err, ErrWouldBlock) || rt.handler == nil", "id",
		"err == nil || reported && false || errors.Is(err, ErrWouldBlock) || rt.handler == nil", "fun _ => false")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(sendReportProof, quiet, notified, relay[0], relay[1], effectGuard, helperGuard,
		guardReports, submitReports), nil
}
