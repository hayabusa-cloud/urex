// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"
)

//go:embed output_header.lean.in
var outputHeaderProof string

// Each source read occurs after Draft.lookup and the signed length check.
// The body digest fixes the surrounding writes and the phase transition.
func commitOperands(decls map[string]ast.Node) (string, error) {
	fn, ok := decls["Draft.Commit"].(*ast.FuncDecl)
	if !ok {
		return "", fmt.Errorf("missing Draft.Commit")
	}
	store, err := receiveSite(fn, func(s *ast.AssignStmt) bool {
		return s.Tok == token.ASSIGN && len(s.Lhs) == 1 && len(s.Rhs) == 1 && syntax(s.Lhs[0]) == "r.length"
	})
	if err != nil {
		return "", err
	}
	encode, err := receiveSite(fn, func(c *ast.CallExpr) bool { return syntax(c.Fun) == "framer.EncodeHeader" })
	if err != nil || len(encode.Args) != 3 {
		return "", fmt.Errorf("unexpected header call in Draft.Commit")
	}
	cast, ok := encode.Args[1].(*ast.CallExpr)
	if !ok || syntax(cast.Fun) != "uint64" || len(cast.Args) != 1 {
		return "", fmt.Errorf("expected unsigned header length in Draft.Commit")
	}
	names := map[string]string{"length": "_committed", "r.size": "_borrowed"}
	length, err := queueOperand(&store.Rhs[0], "length", names)
	if err != nil {
		return "", err
	}
	header, err := queueOperand(&cast.Args[0], "length", names)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`
namespace Urex.OutputIssue.Source
def payloadSize (_borrowed _committed : Nat) : Nat := %s
def framedSize (_borrowed _committed : Nat) : Nat := %s
theorem committed_payload (s k : Nat) : payloadSize s k = k := by rfl
theorem framed_length (s k : Nat) : framedSize s k = k := by rfl
end Urex.OutputIssue.Source
`, length, header), nil
}

// The encoder writes the complete compact header without reading old bytes.
// The reviewed declarations fix its branches, nil byte order, array stores
// and conversions. Read the thresholds and actual destination from this build.
func outputHeader(owner, codec *checkedPackage, sizes types.Sizes, blockBytes int64) (string, error) {
	record := owner.pkg.Scope().Lookup("frameRecord")
	conn := owner.pkg.Scope().Lookup("framedConn")
	if record == nil || conn == nil {
		return "", fmt.Errorf("missing framed record storage")
	}
	rows, path, _ := types.LookupFieldOrMethod(conn.Type(), false, owner.pkg, "records")
	if rows == nil || len(path) != 1 {
		return "", fmt.Errorf("missing direct framedConn.records")
	}
	array, ok := rows.Type().Underlying().(*types.Slice)
	if !ok || !types.Identical(array.Elem(), record.Type()) {
		return "", fmt.Errorf("framedConn.records must store frameRecord values")
	}
	field, index, _ := types.LookupFieldOrMethod(record.Type(), false, owner.pkg, "header")
	structure, ok := record.Type().Underlying().(*types.Struct)
	if !ok || field == nil || len(index) != 1 {
		return "", fmt.Errorf("missing direct frameRecord.header")
	}
	header, ok := field.Type().Underlying().(*types.Array)
	if !ok || !types.Identical(header.Elem(), types.Typ[types.Byte]) {
		return "", fmt.Errorf("frameRecord.header must own its byte array")
	}
	fields := make([]*types.Var, structure.NumFields())
	for i := range fields {
		fields[i] = structure.Field(i)
	}
	offsets := sizes.Offsetsof(fields)
	var metadata []string
	for i, f := range fields {
		if i != index[0] {
			metadata = append(metadata, fmt.Sprintf("(%d,%d)", offsets[i], sizes.Sizeof(f.Type())))
		}
	}
	commit, err := owner.declaration("native.go", "("+urexPath+".Draft).Commit")
	if err != nil {
		return "", err
	}
	call, err := receiveCall(commit, "framer.EncodeHeader", 3)
	if err != nil || !named(owner.info.Uses[call.Fun.(*ast.SelectorExpr).Sel], framerPath, "EncodeHeader") {
		return "", fmt.Errorf("Draft.Commit must call framer.EncodeHeader directly")
	}
	dst, ok := call.Args[0].(*ast.SliceExpr)
	if !ok || syntax(dst) != "r.header[:]" {
		return "", fmt.Errorf("Draft.Commit must encode into the full inline header")
	}
	selection := owner.info.Selections[dst.X.(*ast.SelectorExpr)]
	if selection == nil || selection.Obj() != field {
		return "", fmt.Errorf("Draft.Commit must select frameRecord.header")
	}
	for _, shape := range []struct{ name, digest string }{
		{"EncodeHeader", "b9bfc5239c05277559f47e064737c6e85071d33c9582b50273f93df8019f88cf"},
		{"codecByteOrder", "62f0d7c82c42ed4b53fc05c17dc66c9260df25a923956cc1dce19efdfa3420b2"},
	} {
		fn, err := codec.declaration("header.go", framerPath+"."+shape.name)
		if err != nil {
			return "", err
		}
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(syntax(fn)))); got != shape.digest {
			return "", fmt.Errorf("unrecognized framer.%s implementation", shape.name)
		}
		if err := codec.primitives(fn); err != nil {
			return "", err
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			obj := codec.info.Uses[id]
			switch id.Name {
			case "codecByteOrder", "framePayloadMaxLen8Bits", "framePayloadMaxLen16", "framePayloadMaxLen56", "MaxHeaderSize":
				if !named(obj, framerPath, id.Name) {
					err = fmt.Errorf("unexpected encoder binding %s", id.Name)
				}
			case "binary":
				pkg, ok := obj.(*types.PkgName)
				if !ok || pkg.Imported().Path() != "encoding/binary" {
					err = fmt.Errorf("encoder byte order must use encoding/binary")
				}
			case "byte", "uint16":
				if obj != types.Universe.Lookup(id.Name) {
					err = fmt.Errorf("shadowed encoder conversion %s", id.Name)
				}
			}
			return err == nil
		})
		if err != nil {
			return "", err
		}
	}
	var limits []any
	for _, name := range []string{"framePayloadMaxLen8Bits", "framePayloadMaxLen16", "framePayloadMaxLen56"} {
		value, ok := codec.pkg.Scope().Lookup(name).(*types.Const)
		if !ok {
			return "", fmt.Errorf("missing encoder length limit %s", name)
		}
		n, exact := constant.Uint64Val(value.Val())
		if !exact {
			return "", fmt.Errorf("unsupported encoder length limit %s", name)
		}
		limits = append(limits, n)
	}
	return fmt.Sprintf(outputHeaderProof, append(limits, header.Len(), sizes.Sizeof(record.Type()),
		offsets[index[0]], strings.Join(metadata, ","), blockBytes)...), nil
}
