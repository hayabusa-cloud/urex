// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"fmt"
	"go/ast"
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
		"c.state.isReading()": "reading", "c.head >= 0": "queued", "c.records[c.head].host": "host",
		"c.outputEnd": "outputEnd", "c.outputDone": "outputDone", "c.head < 0": "emptyQueue",
		"f.decode(c)": "decoded", "!iox.IsWouldBlock(err)": "notBlocked", "err != nil": "failed", "errno != 0": "failed",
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
	bindings                                          []string
	code, stop, writer, reader, front, post, position string
	steps, separate, index, lag, advance, stride      string
}

// Refusal events are part of the visit. The scan folds both kinds of
// event into the same direction cursor. The front read has a separate flag.
func (p *pumpBody) readRefusal(save *ast.IfStmt, next string) (string, error) {
	if p.reader != "" || save.Init != nil || save.Else != nil || len(save.Body.List) != 1 {
		return "", fmt.Errorf("unrecognized refused reader update")
	}
	cond, ok := save.Cond.(*ast.BinaryExpr)
	if !ok || cond.Op != token.LAND {
		return "", fmt.Errorf("unrecognized prepared reader guard")
	}
	front, ok := save.Body.List[0].(*ast.IfStmt)
	if !ok || front.Init != nil || len(front.Body.List) != 1 || syntax(front.Body.List[0]) != "front = true" {
		return "", fmt.Errorf("unrecognized front reader update")
	}
	later, ok := front.Else.(*ast.BlockStmt)
	if !ok || len(later.List) != 1 || syntax(later.List[0]) != "next = 2 * i" {
		return "", fmt.Errorf("unrecognized later reader update")
	}
	prepared, err := callbackOperand(&cond.X, "c.state.receiving == inputPrepared", "(.read .prepared)",
		"c.state.receiving != inputPrepared", "(.neg (.read .prepared))")
	if err != nil {
		return "", err
	}
	p.front, err = callbackOperand(&front.Cond, "step == 0", "step == 0", "step != 0", "step != 0")
	if err != nil {
		return "", err
	}
	p.reader, err = callbackOperand(&cond.Y, "next < 0", "prior.isNone", "true", "true")
	return "(.branch " + prepared + " (.act .rememberRead " + next + ") " + next + ")", err
}

func (p *pumpBody) writeOutcome(call *ast.IfStmt, next string) (string, error) {
	wait, ok := call.Else.(*ast.BlockStmt)
	if p.writer != "" || !ok || len(wait.List) != 2 || syntax(wait.List[0]) != "waiting = true" {
		return "", fmt.Errorf("unrecognized waiting writer update")
	}
	save, ok := wait.List[1].(*ast.IfStmt)
	if !ok || save.Init != nil || save.Else != nil || len(save.Body.List) != 1 {
		return "", fmt.Errorf("unrecognized refused writer update")
	}
	pos, ok := save.Body.List[0].(*ast.AssignStmt)
	if !ok || pos.Tok != token.ASSIGN || len(pos.Lhs) != 1 || syntax(pos.Lhs[0]) != "next" || len(pos.Rhs) != 1 {
		return "", fmt.Errorf("unrecognized writer position")
	}
	var err error
	p.position, err = callbackOperand(&pos.Rhs[0], "2*i + 1", "2*i+1", "2 * i", "2*i")
	if err != nil {
		return "", err
	}
	if len(call.Body.List) != 3 {
		return "", fmt.Errorf("missing writer post update")
	}
	post, ok := call.Body.List[2].(*ast.AssignStmt)
	if !ok || post.Tok != token.ASSIGN || len(post.Lhs) != 1 || syntax(post.Lhs[0]) != "posted" || len(post.Rhs) != 1 {
		return "", fmt.Errorf("unrecognized writer post update")
	}
	p.post, err = callbackOperand(&post.Rhs[0], "posted || head.host", "prior || host",
		"posted || !head.host", "prior || !host")
	if err != nil {
		return "", err
	}
	p.writer, err = callbackOperand(&save.Cond, "next < 0", "prior.isNone", "true", "true")
	return "(.act .remember " + next + ")", err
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

// Work backwards with explicit continuations. A Go continue discards the
// continuation of this endpoint iteration. Local names share branch tails.
func (p *pumpBody) block(stmts []ast.Stmt, next string) (string, error) {
	for i := len(stmts) - 1; i >= 0; i-- {
		stmt := stmts[i]
		switch v := stmt.(type) {
		case *ast.IfStmt:
			// These pure loop tests select the segment before interpreting
			// any resident guards. A complete turn has rx and tx enabled.
			var phase, g string
			var err error
			switch syntax(v.Cond) {
			case "tx", "!tx", "rx", "true", "false":
				phase = syntax(v.Cond)
			default:
				g, err = pumpGuard(v.Cond)
				if err != nil {
					return "", err
				}
			}
			action, init := "", ""
			if v.Init != nil {
				init = syntax(v.Init)
			}
			success, no := v.Body.List, next
			switch init {
			case "err := f.send(c)":
				action = "send"
				no, err = p.writeOutcome(v, next)
				if err != nil {
					return "", err
				}
				// The final assignment was projected into the scan above.
				success = success[:len(success)-1]
			case "err := f.runtime.startRecv(conn, &c.state)":
				action = "recv"
				save, ok := v.Else.(*ast.IfStmt)
				if !ok {
					return "", fmt.Errorf("missing pump reader guard")
				}
				no, err = p.readRefusal(save, next)
				if err != nil {
					return "", err
				}
			case "errno := zcall.Shutdown(uintptr(int32(conn)), zcall.SHUT_WR)":
				action = "shutdown"
			case "_, pending := f.runtime.pendingConns[conn]":
			case "":
				if syntax(v.Cond) == "f.decode(c)" {
					action = "decode"
				}
			default:
				return "", fmt.Errorf("unsupported pump initializer %s", init)
			}
			yes, err := p.block(success, next)
			if err != nil {
				return "", err
			}
			if v.Else != nil && action != "send" && action != "recv" {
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
			if phase != "" {
				body = fmt.Sprintf("(if %s then %s else %s)", phase, yes, no)
			}
			// Lean checks the guard and action above. The declaration digest
			// still covers the surrounding bindings, calls and branch bodies.
			v.Cond = ast.NewIdent("pumpGuard")
			if action != "" {
				body = "(.act ." + action + " " + body + ")"
			}
			name := fmt.Sprintf("k%d", len(p.bindings))
			p.bindings = append(p.bindings, "  let "+name+" : Pump.Code := "+body+"\n")
			next = name
		default:
			switch syntax(stmt) {
			case "c := &f.conns[slot]", "e := c.endpoint", "conn := e.owner.slots[e.slot].admission.Conn":
			case "head := &c.records[c.head]":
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

// The declaration digest checks the assignment destinations, operators,
// branch conditions and wrap points. Translate values whose alternatives
// must reach the positional and restart proofs.
func pumpValue(stmt ast.Stmt, reviewed, standard, alternative, changed string) (string, error) {
	a, ok := stmt.(*ast.AssignStmt)
	if !ok || len(a.Rhs) != 1 {
		return "", fmt.Errorf("expected one pump assignment")
	}
	return callbackOperand(&a.Rhs[0], reviewed, standard, alternative, changed)
}

func pumpArm(stmt ast.Stmt, size int) (*ast.IfStmt, bool) {
	v, ok := stmt.(*ast.IfStmt)
	return v, ok && v.Init == nil && v.Else == nil && len(v.Body.List) == size
}

func (p *pumpBody) lower(fn *ast.FuncDecl) error {
	body := fn.Body.List
	if len(body) != 13 || syntax(body[0]) != "progress := false" || syntax(body[1]) != "start, next := f.pumpStart, -1" ||
		syntax(body[2]) != "n := len(f.conns)" || syntax(body[3]) != "lag := f.readLag" ||
		syntax(body[6]) != "front, posted, waiting := false, false, false" ||
		syntax(body[10]) != "f.pumpStart = max(next, 0)" || syntax(body[11]) != "f.readLag = lag" ||
		syntax(body[12]) != "return progress" {
		return fmt.Errorf("unrecognized owner pump entry or return")
	}
	offset, ok := pumpArm(body[5], 1)
	if !ok || syntax(offset.Cond) != "lag != 0" {
		return fmt.Errorf("unrecognized separated pump range")
	}
	var err error
	p.steps, err = pumpValue(body[4], "n + start%2", "n + b%2", "n", "n")
	if err != nil {
		return err
	}
	p.separate, err = pumpValue(offset.Body.List[0], "2 * n", "2*n", "n", "n")
	if err != nil {
		return err
	}
	front, ok := pumpArm(body[8], 2)
	if !ok || syntax(front.Cond) != "front" || syntax(front.Body.List[0]) != "next = start" {
		return fmt.Errorf("unrecognized pump restart")
	}
	advance, ok := pumpArm(front.Body.List[1], 4)
	if !ok || syntax(advance.Body.List[2]) != "lag++" {
		return fmt.Errorf("unrecognized pump writer advance")
	}
	p.advance, err = callbackOperand(&advance.Cond, "posted && waiting", "a.posted && a.waiting", "waiting", "a.waiting")
	if err != nil {
		return err
	}
	p.stride, err = pumpValue(advance.Body.List[0], "2", "2", "0", "0")
	if err != nil {
		return err
	}
	loop, ok := body[7].(*ast.RangeStmt)
	if !ok || loop.Key == nil || loop.Value != nil || loop.Tok != token.DEFINE || syntax(loop.Key) != "step" ||
		syntax(loop.X) != "steps" || len(loop.Body.List) < 7 {
		return fmt.Errorf("unrecognized owner pump range")
	}
	visit := loop.Body.List
	p.stop, err = stoppingBreak(visit[0])
	if err != nil {
		return err
	}
	split, ok := pumpArm(visit[3], 3)
	if !ok || syntax(split.Cond) != "lag != 0" || syntax(split.Body.List[1]) != "rx = (start+step)%2 == 0" ||
		syntax(split.Body.List[2]) != "tx = !rx" {
		return fmt.Errorf("unrecognized separated pump direction")
	}
	p.index, err = pumpValue(split.Body.List[0], "(start + step) / 2", "(b+j)/2", "start/2 + step", "b/2+j")
	if err != nil {
		return err
	}
	wrap, ok := pumpArm(visit[4], 1)
	if !ok || syntax(visit[1]) != "i := start/2 + step" || syntax(visit[2]) != "rx, tx := step != 0 || start%2 == 0, step < n" ||
		syntax(wrap.Cond) != "i >= n" || syntax(wrap.Body.List[0]) != "i -= n" {
		return fmt.Errorf("unrecognized owner pump wrap")
	}
	read, ok := pumpArm(visit[6], 2)
	if !ok || syntax(visit[5]) != "slot := i" || syntax(read.Cond) != "!tx" {
		return fmt.Errorf("unrecognized read position")
	}
	p.lag, err = pumpValue(read.Body.List[0], "lag", "h", "0", "0")
	if err != nil {
		return err
	}
	k, err := p.block(visit[7:], ".done")
	if err != nil {
		return err
	}
	if p.writer == "" || p.reader == "" || p.post == "" {
		return fmt.Errorf("missing pump refusal update")
	}
	p.code = strings.Join(p.bindings, "") + "  " + k
	return nil
}
