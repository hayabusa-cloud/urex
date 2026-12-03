// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
)

//go:embed output_backing.lean.in
var outputBackingProof string

// Distinct block IDs designate disjoint byte arrays in the compiled slice.
// A slice of pointers or slices would require a separate backing-alias proof.
func (c *checkedPackage) outputBlockBytes(sizes types.Sizes) (int64, error) {
	obj := c.pkg.Scope().Lookup("framedConn")
	if obj == nil {
		return 0, fmt.Errorf("missing framed connection storage")
	}
	field, index, _ := types.LookupFieldOrMethod(obj.Type(), false, c.pkg, "blocks")
	v, ok := field.(*types.Var)
	if !ok || len(index) != 1 {
		return 0, fmt.Errorf("missing physical output block slice")
	}
	blocks, ok := v.Type().Underlying().(*types.Slice)
	if !ok || !types.Identical(blocks.Elem().Underlying(), types.NewArray(types.Typ[types.Byte], 8192)) {
		return 0, fmt.Errorf("output blocks must be separate 8192-byte arrays")
	}
	return sizes.Sizeof(blocks.Elem()), nil
}

// Read the value actually written at each ownership transfer. The method
// digest fixes the array indices, iteration bounds, increments and store order.
func outputBackingSource(decls map[string]ast.Node) (string, error) {
	array, ok := decls["frameRecord.blocks"].(*ast.ArrayType)
	if !ok || array.Len == nil || syntax(array.Elt) != "int" {
		return "", fmt.Errorf("expected frameRecord.blocks to be an array of block IDs")
	}
	width, err := strconv.Atoi(syntax(array.Len))
	if err != nil || width < 0 {
		return "", fmt.Errorf("unsupported frameRecord.blocks length %s", syntax(array.Len))
	}
	var operands []any
	for _, site := range []struct {
		method, field, source, term, alternative, changed string
	}{
		{"*Framed.Borrow", "r.blocks[j]", "c.free[c.freeN]", "_block", "j", "_index"},
		{"*Framed.releaseBlocks", "c.free[c.freeN]", "r.blocks[i]", "_block", "i", "_index"},
		{"*Framed.releaseBlocks", "r.result.Released", "true", "true", "false", "false"},
	} {
		fn, ok := decls[site.method].(*ast.FuncDecl)
		if !ok {
			return "", fmt.Errorf("missing output backing method %s", site.method)
		}
		store, err := receiveSite(fn, func(s *ast.AssignStmt) bool {
			return s.Tok == token.ASSIGN && len(s.Lhs) == 1 && len(s.Rhs) == 1 && syntax(s.Lhs[0]) == site.field
		})
		if err != nil {
			return "", fmt.Errorf("%s store to %s: %w", site.method, site.field, err)
		}
		operand, err := callbackOperand(&store.Rhs[0], site.source, site.term, site.alternative, site.changed)
		if err != nil {
			return "", err
		}
		operands = append(operands, operand)
	}
	return fmt.Sprintf(outputBackingProof, append(operands, width)...), nil
}
