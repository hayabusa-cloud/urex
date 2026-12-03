// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/token"
)

//go:embed wire_prefix.lean.in
var wirePrefixProof string

// Both slices index a physical block array through the record. Recover the
// indices separately so agreement between two incorrect selectors is visible.
func wirePrefixSource(borrow, draft, send *ast.FuncDecl) (string, error) {
	var operands []any
	for _, site := range []struct {
		method *ast.FuncDecl
		index  string
	}{{draft, "segment"}, {send, "block"}} {
		access, err := receiveSite(site.method, func(x *ast.IndexExpr) bool { return syntax(x.X) == "c.blocks" })
		if err != nil {
			return "", err
		}
		physical := "r.blocks[" + site.index + "]"
		selector, err := queueOperand(&access.Index, physical, map[string]string{physical: "_ids _i", site.index: "_i"})
		if err != nil {
			return "", err
		}
		operands = append(operands, selector)
	}
	payload, err := receiveSite(send, func(x *ast.SliceExpr) bool {
		index, ok := x.X.(*ast.IndexExpr)
		return ok && syntax(index.X) == "c.blocks"
	})
	if err != nil {
		return "", err
	}
	low, ok := payload.Low.(*ast.BinaryExpr)
	if !ok || low.Op != token.REM {
		return "", fmt.Errorf("expected an in-block start for the submitted payload")
	}
	start, err := queueOperand(&low.X, "off", map[string]string{"off": "_pos"})
	if err != nil {
		return "", err
	}
	shape, err := borrowedDimensions(borrow)
	if err != nil {
		return "", err
	}
	view, err := draftViewOperands(draft)
	if err != nil {
		return "", err
	}
	operands = append(operands, start)
	operands = append(operands, shape...)
	return fmt.Sprintf(wirePrefixProof, append(operands, view...)...), nil
}

// Draft.Bytes reads the block count and logical size stored by Framed.Borrow.
func borrowedDimensions(borrow *ast.FuncDecl) ([]any, error) {
	needed, err := localDefinition(borrow, "n")
	if err != nil {
		return nil, err
	}
	const rounded = "(size + 8191) / 8192"
	blocks, err := queueOperand(&needed.Rhs[0], rounded, map[string]string{
		rounded: "(_size+8191)/8192", "size / 8192": "_size/8192",
	})
	if err != nil {
		return nil, err
	}
	setup, err := receiveSite(borrow, func(a *ast.AssignStmt) bool {
		return len(a.Lhs) == 6 && len(a.Rhs) == 6 && syntax(a.Lhs[1]) == "r.count" && syntax(a.Lhs[2]) == "r.size"
	})
	if err != nil {
		return nil, err
	}
	values := map[string]string{"n": "_blocks", "size": "_size"}
	count, err := queueOperand(&setup.Rhs[1], "n", values)
	if err != nil {
		return nil, err
	}
	size, err := queueOperand(&setup.Rhs[2], "size", values)
	if err != nil {
		return nil, err
	}
	return []any{blocks, count, size}, nil
}

// A two-index slice inherits capacity from its physical byte array. A full
// slice supplies a separate maximum even when its length is unchanged.
func draftViewOperands(fn *ast.FuncDecl) ([]any, error) {
	lookup, err := receiveCall(fn, "d.lookup", 1)
	if err != nil {
		return nil, err
	}
	phase, err := receiptPhase(lookup.Args[0])
	if err != nil {
		return nil, err
	}
	lookup.Args[0] = ast.NewIdent("frameDraft")
	guard, err := receiveSite(fn, func(g *ast.IfStmt) bool { return true })
	if err != nil {
		return nil, err
	}
	const rejects = "r == nil || segment < 0 || segment >= r.count"
	check, err := loanCondition(guard, rejects, map[string]string{
		rejects:                          "!_found || decide (_segment < 0) || decide (_segment ≥ (_count : Int))",
		"r == nil || segment >= r.count": "!_found || decide (_segment ≥ (_count : Int))",
	})
	if err != nil {
		return nil, err
	}
	limit, err := receiveCall(fn, "min", 2)
	if err != nil {
		return nil, err
	}
	sub, ok := limit.Args[1].(*ast.BinaryExpr)
	if !ok || sub.Op != token.SUB || syntax(sub.X) != "r.size" {
		return nil, fmt.Errorf("expected remaining borrowed size in Draft.Bytes")
	}
	mul, ok := sub.Y.(*ast.BinaryExpr)
	if !ok || mul.Op != token.MUL || syntax(mul.X) != "segment" {
		return nil, fmt.Errorf("expected segment offset in Draft.Bytes")
	}
	width, err := queueOperand(&limit.Args[0], "8192", nil)
	if err != nil {
		return nil, err
	}
	stride, err := queueOperand(&mul.Y, "8192", nil)
	if err != nil {
		return nil, err
	}
	view, err := receiveSite(fn, func(x *ast.SliceExpr) bool { return x.High != nil && x.Low == nil })
	if err != nil {
		return nil, err
	}
	names := map[string]string{"n": "_n"}
	length, err := queueOperand(&view.High, "n", names)
	if err != nil {
		return nil, err
	}
	capacity := "OutputIssue.Source.blockBytes"
	if view.Slice3 {
		capacity, err = queueOperand(&view.Max, "n", names)
		if err != nil {
			return nil, err
		}
	} else {
		view.Slice3, view.Max = true, ast.NewIdent("n")
	}
	return []any{phase, check, width, stride, length, capacity}, nil
}
