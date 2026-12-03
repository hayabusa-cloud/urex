// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strconv"
)

//go:embed chunk_loans.lean.in
var chunkLoanProof string

// Bind the actual counter widths and method targets. A promoted method
// or a narrowed physical counter could compile with the same method bodies.
func (c *checkedPackage) ownerBindings() error {
	for _, site := range []struct {
		owner, field string
		kind         types.BasicKind
	}{
		{"inputBlock", "loans", types.Int}, {"framedConn", "loans", types.Int},
		{"inputBlock", "generation", types.Uint64}, {"InputChunk", "generation", types.Uint64},
		{"framedConn", "active", types.Int}, {"Runtime", "stopRequested", types.Bool}, {"Runtime", "stopped", types.Bool},
		{"InputChunk", "block", types.Int}, {"policyClaim", "live", types.Bool},
		{"policyClaim", "generation", types.Uint64}, {"Reservation", "generation", types.Uint64},
		{"framedConn", "freeN", types.Int}, {"frameRecord", "count", types.Int}, {"frameRecord", "size", types.Int},
		{"framedConn", "head", types.Int}, {"framedConn", "tail", types.Int}, {"frameRecord", "next", types.Int},
		{"frameRecord", "host", types.Bool}, {"frameRecord", "phase", types.Uint8},
		{"messageRecord", "phase", types.Uint8}, {"messageRecord", "generation", types.Uint64},
		{"messageRecord", "count", types.Int}, {"framedConn", "outstanding", types.Int},
		{"inputSpan", "block", types.Int}, {"inputSpan", "start", types.Int}, {"inputSpan", "end", types.Int},
	} {
		obj := c.pkg.Scope().Lookup(site.owner)
		if obj == nil {
			return fmt.Errorf("missing owner type %s", site.owner)
		}
		field, path, _ := types.LookupFieldOrMethod(obj.Type(), false, c.pkg, site.field)
		if _, ok := field.(*types.Var); !ok || len(path) != 1 || !types.Identical(field.Type(), types.Typ[site.kind]) {
			return fmt.Errorf("unsupported owner field %s.%s", site.owner, site.field)
		}
	}
	block := c.pkg.Scope().Lookup("inputBlock")
	bytes, path, _ := types.LookupFieldOrMethod(block.Type(), false, c.pkg, "data")
	data, ok := bytes.(*types.Var)
	if !ok || len(path) != 1 || !types.Identical(data.Type().Underlying(), types.NewArray(types.Typ[types.Byte], 8192)) {
		return fmt.Errorf("input blocks must contain separate 8192-byte arrays")
	}
	conn := c.pkg.Scope().Lookup("framedConn")
	field, path, _ := types.LookupFieldOrMethod(conn.Type(), false, c.pkg, "inputs")
	inputs, ok := field.(*types.Var)
	if !ok || len(path) != 1 || !types.Identical(inputs.Type().Underlying(), types.NewSlice(block.Type())) {
		return fmt.Errorf("input arena must be a slice of input blocks")
	}
	for _, method := range []struct {
		file, name string
		calls      map[string]string
	}{
		{"native.go", "(" + urexPath + ".InputChunk).Retain", map[string]string{
			"c.endpoint.owner.reserve": "(*" + urexPath + ".policyState).reserve"}},
		{"native.go", "(" + urexPath + ".InputLoan).Return", map[string]string{
			"l.chunk.owner.releaseInput": "(*" + urexPath + ".Framed).releaseInput",
			"l.charge.Return":            "(" + urexPath + ".Reservation).Return"}},
		{"native_input.go", "(*" + urexPath + ".Framed).inputBuffer", map[string]string{
			"f.reserveMessage": "(*" + urexPath + ".Framed).reserveMessage"}},
		{"native_runtime.go", "(*" + urexPath + ".Framed).decode", map[string]string{
			"f.runtime.isStopping": "(*" + urexPath + ".Runtime).isStopping"}},
		{"byte_stream.go", "(" + urexPath + ".StreamChunk).Retain", map[string]string{
			"c.chunk.Retain": "(" + urexPath + ".InputChunk).Retain"}},
		{"native.go", "(" + urexPath + ".Draft).Bytes", map[string]string{
			"d.lookup": "(" + urexPath + ".Draft).lookup"}},
		{"native.go", "(" + urexPath + ".Draft).Commit", map[string]string{
			"d.lookup": "(" + urexPath + ".Draft).lookup"}},
		{"native.go", "(*" + urexPath + ".Framed).Borrow", map[string]string{
			"e.owner.reserve": "(*" + urexPath + ".policyState).reserve"}},
		{"native.go", "(*" + urexPath + ".Framed).TrySend", map[string]string{
			"d.lookup": "(" + urexPath + ".Draft).lookup"}},
		{"native.go", "(*" + urexPath + ".Framed).releaseBlocks", map[string]string{
			"c.endpoint.owner.observe": "(*" + urexPath + ".policyState).observe"}},
		{"native.go", "(*" + urexPath + ".Framed).returnRecord", map[string]string{
			"f.releaseBlocks": "(*" + urexPath + ".Framed).releaseBlocks"}},
		{"native_runtime.go", "(*" + urexPath + ".Framed).complete", map[string]string{
			"f.releaseBlocks": "(*" + urexPath + ".Framed).releaseBlocks"}},
		{"native_runtime.go", "(*" + urexPath + ".Framed).stop", map[string]string{
			"f.releaseBlocks": "(*" + urexPath + ".Framed).releaseBlocks"}},
		{"inbox.go", "(" + urexPath + ".Message).lookup", map[string]string{
			"m.owner.lookup": "(*" + urexPath + ".Framed).lookup"}},
		{"inbox.go", "(" + urexPath + ".Message).Return", map[string]string{
			"m.lookup": "(" + urexPath + ".Message).lookup", "m.owner.returnMessage": "(*" + urexPath + ".Framed).returnMessage"}},
		{"assembly.go", "(*" + urexPath + ".Framed).returnMessage", map[string]string{
			"f.releaseInput": "(*" + urexPath + ".Framed).releaseInput", "charge.Return": "(" + urexPath + ".Reservation).Return"}},
	} {
		fn, err := c.declaration(method.file, method.name)
		if err != nil {
			return err
		}
		if err := c.primitives(fn); err != nil {
			return err
		}
		for name, want := range method.calls {
			s, err := receiveSite(fn, func(s *ast.SelectorExpr) bool { return syntax(s) == name })
			if err != nil {
				return err
			}
			sel := c.info.Selections[s]
			if sel == nil || sel.Kind() != types.MethodVal || len(sel.Index()) != 1 {
				return fmt.Errorf("owner call %s must select %s directly", name, want)
			}
			if f, ok := sel.Obj().(*types.Func); !ok || f.FullName() != want {
				return fmt.Errorf("owner call %s must select %s", name, want)
			}
		}
	}
	return nil
}

// Extract each signed counter operation and restore the reviewed spelling for
// the declaration digest. The digest also fixes the receiver, index and order.
func loanCounter(fn *ast.FuncDecl, field string, reviewed token.Token) (string, error) {
	step, err := receiveSite(fn, func(s *ast.IncDecStmt) bool { return syntax(s.X) == field })
	if err != nil {
		return "", err
	}
	op := step.Tok
	step.Tok = reviewed
	switch op {
	case token.INC:
		return "(· + 1)", nil
	case token.DEC:
		return "(· - 1)", nil
	default:
		return "", fmt.Errorf("unsupported counter update to %s", field)
	}
}

// The operands at these sites are defined after the preceding lookup guards.
// Preserve the exact Go condition and reject unrecognized expressions.
func loanCondition(g *ast.IfStmt, reviewed string, forms map[string]string) (string, error) {
	source := syntax(g.Cond)
	term, ok := forms[source]
	if source == "true" || source == "false" {
		term, ok = source, true
	}
	if !ok {
		return "", fmt.Errorf("unsupported chunk loan condition %s", source)
	}
	var err error
	g.Cond, err = parser.ParseExpr(reviewed)
	return term, err
}

func chunkLoanSource(decls map[string]ast.Node) (string, error) {
	retain, pinOK := decls["InputChunk.Retain"].(*ast.FuncDecl)
	giveBack, returnOK := decls["InputLoan.Return"].(*ast.FuncDecl)
	buffer, bufferOK := decls["*Framed.inputBuffer"].(*ast.FuncDecl)
	release, releaseOK := decls["*Framed.releaseInput"].(*ast.FuncDecl)
	if !pinOK || !returnOK || !bufferOK || !releaseOK || len(giveBack.Body.List) != 11 || len(release.Body.List) != 1 {
		return "", fmt.Errorf("missing reviewed chunk loan method")
	}
	var operands []any
	for _, s := range []struct {
		fn    *ast.FuncDecl
		field string
		op    token.Token
	}{
		{retain, "state.loans", token.INC}, {retain, "state.inputs[c.block].loans", token.INC},
		{giveBack, "c.loans", token.DEC}, {giveBack, "block.loans", token.DEC},
	} {
		term, err := loanCounter(s.fn, s.field, s.op)
		if err != nil {
			return "", err
		}
		operands = append(operands, term)
	}
	call, err := receiveCall(retain, "c.endpoint.owner.reserve", 3)
	if err != nil {
		return "", err
	}
	lit, ok := call.Args[1].(*ast.CompositeLit)
	if !ok || syntax(lit.Type) != "Resources" || len(lit.Elts) != 1 {
		return "", fmt.Errorf("missing chunk waiter reservation")
	}
	amount, ok := lit.Elts[0].(*ast.KeyValueExpr)
	if !ok || syntax(amount.Key) != "Waiters" {
		return "", fmt.Errorf("expected chunk waiter axis")
	}
	waiters, err := strconv.ParseUint(syntax(amount.Value), 10, 63)
	if err != nil {
		return "", fmt.Errorf("unsupported chunk waiter amount: %w", err)
	}
	amount.Value = &ast.BasicLit{Kind: token.INT, Value: "1"}
	operands = append(operands, waiters)

	active, err := receiveSite(buffer, func(g *ast.IfStmt) bool {
		return len(g.Body.List) > 0 && syntax(g.Body.List[0]) == "found := false"
	})
	if err != nil {
		return "", err
	}
	next, err := receiveSite(buffer, func(g *ast.IfStmt) bool {
		return len(g.Body.List) > 0 && syntax(g.Body.List[0]) == "c.active, b, found = i, &c.inputs[i], true"
	})
	if err != nil {
		return "", err
	}
	claim, okClaim := giveBack.Body.List[3].(*ast.IfStmt)
	block, okBlock := giveBack.Body.List[6].(*ast.IfStmt)
	backing, okBacking := release.Body.List[0].(*ast.IfStmt)
	if !okClaim || !okBlock || !okBacking {
		return "", fmt.Errorf("missing chunk return identity guards")
	}
	const (
		invalidClaim = "!x.live || x.generation != l.charge.generation"
		wrongBlock   = "block.generation != l.chunk.generation"
		skipActive   = "b.loans != 0 || b.generation == ^uint64(0)"
		useNext      = "c.inputs[i].loans == 0 && c.inputs[i].generation != ^uint64(0)"
		dropBacking  = "c.settled && c.loans == 0 && c.inputCharge.ledger != nil"
	)
	for _, s := range []struct {
		guard *ast.IfStmt
		goSrc string
		forms map[string]string
	}{
		{claim, invalidClaim, map[string]string{invalidClaim: "(!live || !ticketMatches)", "!x.live": "(!live)"}},
		{block, wrongBlock, map[string]string{wrongBlock: "(!blockMatches)"}},
		{active, skipActive, map[string]string{skipActive: "(!free || !generationOK)", "b.loans != 0": "(!free)"}},
		{next, useNext, map[string]string{useNext: "(free && generationOK)", "c.inputs[i].loans == 0": "free"}},
		{backing, dropBacking, map[string]string{dropBacking: "(settled && clear && present)"}},
	} {
		term, err := loanCondition(s.guard, s.goSrc, s.forms)
		if err != nil {
			return "", err
		}
		operands = append(operands, term)
	}
	return fmt.Sprintf(chunkLoanProof, operands...), nil
}
