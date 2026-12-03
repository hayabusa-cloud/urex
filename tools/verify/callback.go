// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/parser"
)

//go:embed callback.lean.in
var callbackProof string

//go:embed retirement.lean.in
var retirementProof string

// Read a keyed field from the constructor itself. The declaration digest
// fixes its delivery site, arguments and the binding of each local variable.
func callbackField(fn *ast.FuncDecl, constructor, key string) (*ast.Expr, error) {
	lit, err := receiveSite(fn, func(lit *ast.CompositeLit) bool {
		return lit.Type != nil && syntax(lit.Type) == constructor && len(lit.Elts) != 0
	})
	if err != nil {
		return nil, err
	}
	for _, field := range lit.Elts {
		if kv, ok := field.(*ast.KeyValueExpr); ok && syntax(kv.Key) == key {
			return &kv.Value, nil
		}
	}
	return nil, fmt.Errorf("missing %s.%s in %s", constructor, key, fn.Name)
}

func callbackOperand(expr *ast.Expr, reviewed, standard, alternative, changed string) (string, error) {
	term := standard
	switch source := syntax(*expr); source {
	case reviewed:
	case alternative:
		term = changed
	default:
		return "", fmt.Errorf("unsupported callback operand %s (expected %s)", source, reviewed)
	}
	var err error
	*expr, err = parser.ParseExpr(reviewed)
	return term, err
}

func callbackSource(decls map[string]ast.Node) (string, error) {
	var operands []any
	for _, site := range []struct {
		method, constructor, key, reviewed, standard, alternative, changed string
	}{
		{"*Framed.decode", "InputChunk", "block", "c.active", "active", "0", "0"},
		{"*Framed.decode", "InputChunk", "generation", "block.generation", "generation active", "0", "0"},
		{"*ByteStream.deliver", "InputChunk", "block", "c.active", "active", "0", "0"},
		{"*ByteStream.deliver", "InputChunk", "generation", "b.generation", "generation active", "0", "0"},
		{"InputChunk.Retain", "InputLoan", "charge", "charge", "charge",
			"Reservation{ledger: charge.ledger, slot: charge.slot}", "{charge with generation := 0}"},
		{"*Framed.inputBuffer", "inputBinding", "offset", "b.end", "endOf", "0", "0"},
	} {
		fn, ok := decls[site.method].(*ast.FuncDecl)
		if !ok {
			return "", fmt.Errorf("missing callback declaration %s", site.method)
		}
		e, err := callbackField(fn, site.constructor, site.key)
		if err != nil {
			return "", err
		}
		v, err := callbackOperand(e, site.reviewed, site.standard, site.alternative, site.changed)
		if err != nil {
			return "", err
		}
		operands = append(operands, v)
	}
	input := decls["*Framed.inputBuffer"].(*ast.FuncDecl)
	for _, site := range []struct{ array, low, term string }{
		{"b.data", "b.end", "endOf"},
		{"c.inputs[c.receiving.block].data", "c.receiving.offset", "binding.offset"},
	} {
		slice, err := receiveSite(input, func(s *ast.SliceExpr) bool { return syntax(s.X) == site.array })
		if err != nil || slice.Low == nil || slice.High != nil || slice.Max != nil {
			return "", fmt.Errorf("missing writable suffix of %s", site.array)
		}
		low, err := callbackOperand(&slice.Low, site.low, site.term, "0", "0")
		if err != nil {
			return "", err
		}
		operands = append(operands, low)
	}
	stop, ok := decls["*Runtime.isStopping"].(*ast.FuncDecl)
	shutdown, found := decls["*Runtime.Shutdown"].(*ast.FuncDecl)
	if !ok || len(stop.Body.List) != 1 || !found {
		return "", fmt.Errorf("missing runtime retirement methods")
	}
	ret, ok := stop.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return "", fmt.Errorf("missing runtime stop predicate")
	}
	predicate, err := callbackOperand(&ret.Results[0], "r.stopRequested || r.stopped", "(requested || retired)", "r.stopped", "retired")
	if err != nil {
		return "", err
	}
	store, err := receiveSite(shutdown, func(a *ast.AssignStmt) bool {
		return len(a.Lhs) == 1 && len(a.Rhs) == 1 && syntax(a.Lhs[0]) == "r.stopRequested"
	})
	if err != nil {
		return "", err
	}
	request, err := callbackOperand(&store.Rhs[0], "true", "true", "false", "false")
	if err != nil {
		return "", err
	}
	traversal, err := retirementSource(decls)
	if err != nil {
		return "", err
	}
	dispatch, err := dispatchSource(decls)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(callbackProof, append(operands, predicate, request)...) + traversal + dispatch, nil
}

// The declaration digests fix the order of saving the successor, clearing
// the current link and notifying. Read the cursor after the call separately.
func retirementSource(decls map[string]ast.Node) (string, error) {
	stop, ok := decls["*Framed.stop"].(*ast.FuncDecl)
	notify, found := decls["*Framed.notify"].(*ast.FuncDecl)
	if !ok || !found {
		return "", fmt.Errorf("missing framed retirement methods")
	}
	loop, err := receiveSite(stop, func(f *ast.ForStmt) bool { return f.Cond != nil && syntax(f.Cond) == "i >= 0" })
	if err != nil || len(loop.Body.List) < 2 {
		return "", fmt.Errorf("missing detached receipt traversal")
	}
	body := loop.Body.List
	step, ok := body[len(body)-1].(*ast.AssignStmt)
	if !ok || len(step.Lhs) != 1 || len(step.Rhs) != 1 || syntax(step.Lhs[0]) != "i" ||
		syntax(body[len(body)-2]) != "f.notify(c, i)" {
		return "", fmt.Errorf("missing cursor update after receipt notification")
	}
	advance, err := callbackOperand(&step.Rhs[0], "next", "fun saved _ => saved", "min(next, r.next)", "fun saved current => min saved current")
	if err != nil {
		return "", err
	}
	field, err := callbackField(notify, "Receipt", "accepted")
	if err != nil {
		return "", err
	}
	issued, ok := (*field).(*ast.CompositeLit)
	if !ok || issued.Type == nil || syntax(issued.Type) != "Draft" || len(issued.Elts) != 4 {
		return "", fmt.Errorf("missing accepted draft identity in receipt issued by notify")
	}
	slot, err := callbackOperand(&issued.Elts[2], "i", "id", "0", "fun _ => 0")
	if err != nil {
		return "", err
	}
	generation, err := callbackOperand(&issued.Elts[3], "c.records[i].generation", "fun i rows => rows i",
		"c.records[0].generation", "fun _ rows => rows 0")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(retirementProof, advance, slot, generation), nil
}
