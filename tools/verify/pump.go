// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
)

// Leaves are pure reads at this exact program point. The effectful decode,
// receive, write and shutdown calls are translated before testing their results.
func pumpGuard(expr ast.Expr) (string, error) {
	return lowerGuard(expr, map[string]string{
		"e.owner == nil": "noOwner", "e.owner.lookup(e) == nil": "stale",
		"e.owner.slots[e.slot].life.live()": "live", "pending": "pending",
		"f.runtime.isStopping()": "stopping", "c.inputEnd": "inputEnd",
		"c.cursor == c.length": "drained", "len(c.inputs) > 1": "multiple", "c.loans == 0": "noLoans",
		"f.runtime.isReading(conn)": "reading", "c.head >= 0": "queued", "c.records[c.head].host": "host",
		"c.outputEnd": "outputEnd", "c.outputDone": "outputDone", "c.head < 0": "emptyQueue",
		"f.decode(c)": "decoded", "err != ErrWouldBlock": "notBlocked", "err != nil": "failed", "errno != 0": "failed",
	})
}

// Preserve the order of short-circuit reads. Each caller supplies the fields
// in scope at that source location.
func lowerGuard(expr ast.Expr, atoms map[string]string) (string, error) {
	if atom, ok := atoms[syntax(expr)]; ok {
		return "(.read ." + atom + ")", nil
	}
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return lowerGuard(e.X, atoms)
	case *ast.UnaryExpr:
		if e.Op == token.NOT {
			arg, err := lowerGuard(e.X, atoms)
			return "(.neg " + arg + ")", err
		}
	case *ast.BinaryExpr:
		if e.Op == token.LAND || e.Op == token.LOR {
			a, err := lowerGuard(e.X, atoms)
			if err != nil {
				return "", err
			}
			b, err := lowerGuard(e.Y, atoms)
			op := ".both"
			if e.Op == token.LOR {
				op = ".either"
			}
			return fmt.Sprintf("(%s %s %s)", op, a, b), err
		}
	}
	return "", fmt.Errorf("unsupported guard %s", syntax(expr))
}

type pumpBody struct {
	bindings []string
}

// A break exits the enclosing scan. Accepting a continue here would change
// which resident or decoder visit can run after the callback.
func stoppingBreak(stmt ast.Stmt) (string, error) {
	g, ok := stmt.(*ast.IfStmt)
	if !ok || g.Init != nil || g.Else != nil || len(g.Body.List) != 1 || syntax(g.Body.List[0]) != "break" {
		return "", fmt.Errorf("expected a conditional break from the owner scan")
	}
	const test = "f.runtime.isStopping()"
	return callbackOperand(&g.Cond, test, "stopping", "false", "false")
}

const outputEndGuard = "c.outputEnd && !c.outputDone && c.head < 0 && e.owner.slots[e.slot].life.live()"

// Work backwards with explicit continuations. A Go continue discards the
// continuation of this endpoint iteration. Local names share branch tails.
func (p *pumpBody) block(stmts []ast.Stmt, next string) (string, error) {
	for i := len(stmts) - 1; i >= 0; i-- {
		stmt := stmts[i]
		switch v := stmt.(type) {
		case *ast.IfStmt:
			g, err := pumpGuard(v.Cond)
			if err != nil {
				return "", err
			}
			if test := syntax(v.Cond); test == outputEndGuard || test == outputEndGuard+" && !f.runtime.isStopping()" {
				v.Cond, err = parser.ParseExpr(outputEndGuard + " && !f.runtime.isStopping()")
				if err != nil {
					return "", err
				}
			}
			yes, err := p.block(v.Body.List, next)
			if err != nil {
				return "", err
			}
			no := next
			if v.Else != nil {
				b, ok := v.Else.(*ast.BlockStmt)
				if !ok {
					return "", fmt.Errorf("unsupported pump else")
				}
				no, err = p.block(b.List, next)
				if err != nil {
					return "", err
				}
			}
			body := fmt.Sprintf("(.branch %s %s %s)", g, yes, no)
			action := ""
			if v.Init != nil {
				switch syntax(v.Init) {
				case "_, pending := f.runtime.pendingConns[conn]":
				case "err := f.runtime.startRecv(conn)":
					action = "recv"
					// g already contains the actual guard. Normalize this site
					// for the separate digest of the surrounding declaration.
					if c, ok := v.Cond.(*ast.BinaryExpr); ok && c.Op == token.NEQ && syntax(c.X) == "err" &&
						(syntax(c.Y) == "ErrWouldBlock" || syntax(c.Y) == "nil") {
						c.Y = ast.NewIdent("ErrWouldBlock")
					}
				case "err := f.send(c)":
					action = "send"
				case "errno := zcall.Shutdown(uintptr(int32(conn)), zcall.SHUT_WR)":
					action = "shutdown"
				default:
					return "", fmt.Errorf("unsupported pump initializer %s", syntax(v.Init))
				}
			} else if syntax(v.Cond) == "f.decode(c)" {
				action = "decode"
			}
			if action != "" {
				body = "(.act ." + action + " " + body + ")"
			}
			name := fmt.Sprintf("k%d", len(p.bindings))
			p.bindings = append(p.bindings, "  let "+name+" : Pump.Code := "+body+"\n")
			next = name
		default:
			switch syntax(stmt) {
			case "c := &f.conns[i]", "e := c.endpoint", "conn := e.owner.slots[e.slot].admission.Conn":
			case "continue":
				next = ".done"
			case "progress = true":
				next = "(.act .progress " + next + ")"
			case "e.owner.abort(e, err)", "e.owner.abort(e, zcall.Errno(errno))":
				next = "(.act .abort " + next + ")"
			case "c.outputDone = true":
				next = "(.act .markOutput " + next + ")"
			case "f.endNotice(c, Output)":
				next = "(.act .endNotice " + next + ")"
			default:
				return "", fmt.Errorf("unsupported pump statement %s", syntax(stmt))
			}
		}
	}
	return next, nil
}

func lowerPump(fn *ast.FuncDecl) (bodyCode, entryStop string, err error) {
	body := fn.Body.List
	if len(body) != 3 || syntax(body[0]) != "progress := false" || syntax(body[2]) != "return progress" {
		return "", "", fmt.Errorf("unrecognized owner pump entry or return")
	}
	loop, ok := body[1].(*ast.RangeStmt)
	if !ok || loop.Key == nil || loop.Value != nil || loop.Tok != token.DEFINE || syntax(loop.Key) != "i" || syntax(loop.X) != "f.conns" || len(loop.Body.List) == 0 {
		return "", "", fmt.Errorf("unrecognized owner pump range")
	}
	test, err := stoppingBreak(loop.Body.List[0])
	if err != nil {
		return "", "", err
	}
	var p pumpBody
	k, err := p.block(loop.Body.List[1:], ".done")
	if err != nil {
		return "", "", err
	}
	return strings.Join(p.bindings, "") + "  " + k, test, nil
}
