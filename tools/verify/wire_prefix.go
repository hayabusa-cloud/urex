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
func wirePrefixSource(decls map[string]ast.Node) (string, error) {
	selectors := make([]string, 0, 2)
	for _, site := range []struct{ method, index string }{{"Draft.Bytes", "segment"}, {"*Framed.send", "block"}} {
		fn, ok := decls[site.method].(*ast.FuncDecl)
		if !ok {
			return "", fmt.Errorf("missing wire method %s", site.method)
		}
		access, err := receiveSite(fn, func(x *ast.IndexExpr) bool { return syntax(x.X) == "c.blocks" })
		if err != nil {
			return "", err
		}
		physical := "r.blocks[" + site.index + "]"
		selector, err := queueOperand(&access.Index, physical, map[string]string{physical: "_ids _i", site.index: "_i"})
		if err != nil {
			return "", err
		}
		selectors = append(selectors, selector)
	}
	send := decls["*Framed.send"].(*ast.FuncDecl)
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
	return fmt.Sprintf(wirePrefixProof, selectors[0], selectors[1], start), nil
}
