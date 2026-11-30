// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/token"
	"strings"
)

//go:embed connect_failure.lean.in
var connectFailureProof string

// Keep both branch guards and the position at which an application observes
// the admission. An unbound handler can still receive the original error.
func failureActions(body []ast.Stmt) (string, error) {
	var actions []string
	for _, stmt := range body {
		if block, ok := stmt.(*ast.IfStmt); ok {
			var guard string
			inner := block.Body.List
			switch {
			case block.Init == nil && syntax(block.Cond) == "state != nil && state.endpoint.owner != nil" &&
				len(inner) > 0 && syntax(inner[0]) == "e := state.endpoint":
				guard, inner = "_bound", inner[1:]
			case block.Init != nil && syntax(block.Init) == "f := r.opts.Framed" && syntax(block.Cond) == "f != nil":
				guard = "_framed"
			default:
				return "", fmt.Errorf("unsupported terminal I/O guard %s", syntax(block.Cond))
			}
			if block.Else != nil {
				return "", fmt.Errorf("unexpected else in terminal I/O guard %s", guard)
			}
			nested, err := failureActions(inner)
			if err != nil {
				return "", err
			}
			actions = append(actions, "(if "+guard+" then "+nested+" else [])")
			continue
		}
		switch syntax(stmt) {
		case "r.handler.HandleError(ctx, err)":
			actions = append(actions, "[.report]")
		case "e.owner.stop(e)":
			actions = append(actions, "[.revoke]")
		case "f.conns[e.slot].failInput(err)":
			actions = append(actions, "[.publish _why]")
		case "f.conns[e.slot].failInput(ErrClosed)":
			actions = append(actions, "[.publish _closed]")
		default:
			return "", fmt.Errorf("unsupported terminal I/O action %s", syntax(stmt))
		}
	}
	if len(actions) == 0 {
		return "[]", nil
	}
	return strings.Join(actions, " ++ "), nil
}

// The surrounding declaration digests fix the earlier retry and expiry exits.
// Read the identity and cause forwarded on each remaining terminal path.
func terminalArguments(decls map[string]ast.Node) (string, error) {
	var arguments []string
	for _, site := range []struct{ method, state string }{
		{"failConnect", "state"}, {"onRecv", "state"}, {"failSend", "state"}, {"handleRecvArmError", "r.sends[conn]"},
	} {
		fn, ok := decls["*Runtime."+site.method].(*ast.FuncDecl)
		if !ok {
			return "", fmt.Errorf("missing terminal caller %s", site.method)
		}
		call, err := receiveCall(fn, "r.finishConnIO", 4)
		if err != nil {
			return "", err
		}
		if syntax(call.Args[0]) != "ctx" || syntax(call.Args[1]) != "conn" {
			return "", fmt.Errorf("unexpected terminal owner in %s", site.method)
		}
		state, err := callbackOperand(&call.Args[2], site.state, "_bound", "nil", "false")
		if err != nil {
			return "", err
		}
		cause, err := callbackOperand(&call.Args[3], "err", "_why", "ErrClosed", "_closed")
		if err != nil {
			return "", err
		}
		arguments = append(arguments, "("+state+", "+cause+")")
	}
	return "[" + strings.Join(arguments, ", ") + "]", nil
}

func outboundCapacity(decls map[string]ast.Node) (string, string, error) {
	stop, stops := decls["*policyState.stop"].(*ast.FuncDecl)
	admit, admits := decls["*Policy[S].admit"].(*ast.FuncDecl)
	if !stops || !admits {
		return "", "", fmt.Errorf("missing policy stop or admission")
	}
	update, err := receiveSite(stop, func(s *ast.IncDecStmt) bool { return syntax(s.X) == "p.outbound" })
	if err != nil {
		return "", "", err
	}
	refund := "_used - 1"
	if update.Tok == token.INC {
		refund = "_used + 1"
	}
	update.Tok = token.DEC
	gate, err := receiveSite(admit, func(s *ast.IfStmt) bool {
		b, ok := s.Cond.(*ast.BinaryExpr)
		return ok && syntax(b.X) == "count >= limit" && syntax(b.Y) == "p.state.free < 0"
	})
	if err != nil {
		return "", "", err
	}
	denies, err := callbackOperand(&gate.Cond,
		"count >= limit || p.state.free < 0", "decide (_limit ≤ _used) || !_free",
		"count >= limit && p.state.free < 0", "decide (_limit ≤ _used) && !_free")
	return refund, denies, err
}

func connectFailureSource(decls map[string]ast.Node) (string, error) {
	complete, routed := decls["*Runtime.onConnect"].(*ast.FuncDecl)
	fn, ok := decls["*Runtime.finishConnIO"].(*ast.FuncDecl)
	send, sends := decls["*Framed.TrySend"].(*ast.FuncDecl)
	take, takes := decls["Inbox.Take"].(*ast.FuncDecl)
	if !routed || !ok || !sends || !takes || len(fn.Body.List) != 3 {
		return "", fmt.Errorf("missing failed-connect dispatch or public observation")
	}
	call, err := receiveCall(complete, "r.failConnect", 3)
	if err != nil {
		return "", err
	}
	hostCause, err := callbackOperand(&call.Args[2], "err", "_host", "ErrClosed", "_closed")
	if err != nil {
		return "", err
	}
	arguments, err := terminalArguments(decls)
	if err != nil {
		return "", err
	}
	refund, denies, err := outboundCapacity(decls)
	if err != nil {
		return "", err
	}
	tail := fn.Body.List
	fail, first := tail[0].(*ast.IfStmt)
	identity, second := tail[1].(*ast.IfStmt)
	closeCall, third := tail[2].(*ast.IfStmt)
	if !first || !second || !third || syntax(fail.Cond) != "err != nil" {
		return "", fmt.Errorf("missing failed-connect report and guarded close")
	}
	actions, err := failureActions(fail.Body.List)
	if err != nil {
		return "", err
	}
	fail.Body.List = nil
	skip, err := callbackOperand(&identity.Cond, "r.sends[conn] != state", "!_same", "false", "false")
	if err != nil {
		return "", err
	}
	report := "none"
	if len(closeCall.Body.List) != 0 {
		switch {
		case len(closeCall.Body.List) == 1 && syntax(closeCall.Body.List[0]) == "r.handler.HandleError(ctx, closeErr)":
			report = "some _secondary"
		case len(closeCall.Body.List) == 1 && syntax(closeCall.Body.List[0]) == "r.handler.HandleError(ctx, err)":
			report = "some _primary"
		default:
			return "", fmt.Errorf("unsupported failed-connect close report")
		}
	}
	closeCall.Body.List = nil

	// Specialize the source guards to the original sealed record and empty
	// inbox on an otherwise healthy runtime. Digests keep their early returns
	// ahead of queue transfer or delivery.
	guard, err := receiveSite(send, func(s *ast.IfStmt) bool {
		return len(s.Body.List) == 1 && syntax(s.Body.List[0]) == "return Receipt{}, ErrClosed"
	})
	if err != nil {
		return "", err
	}
	const otherStops = "r == nil || c.outputEnd || f.runtime.isStopping()"
	disabled, err := callbackOperand(&guard.Cond, otherStops+" || !e.owner.slots[e.slot].life.live()", "_revoked", otherStops, "false")
	if err != nil {
		return "", err
	}
	stored, err := receiveSite(take, func(s *ast.IfStmt) bool { return syntax(s.Cond) == "c.inputErr != nil" })
	if err != nil || len(stored.Body.List) != 1 {
		return "", fmt.Errorf("missing first stored inbox error")
	}
	ret, ok := stored.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 2 {
		return "", fmt.Errorf("unsupported stored inbox error result")
	}
	cause, err := callbackOperand(&ret.Results[1], "c.inputErr", "_cause", "ErrClosed", "_closed")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(connectFailureProof, hostCause, arguments, actions, disabled, cause, refund, denies, skip, report), nil
}
