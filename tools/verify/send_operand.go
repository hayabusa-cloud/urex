// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

//go:embed send_operand.lean.in
var sendOperandProof string

//go:embed send_operand.shape
var sendOperandShape string

//go:embed completion_window.lean.in
var completionWindowProof string

//go:embed context_slot.lean.in
var contextSlotProof string

type abiField struct {
	name   string
	offset int64
	kind   types.BasicKind
}

// The Go entry can keep its size even when same-width fields trade offsets.
func entryABI(p *checkedPackage, sizes types.Sizes, name, label string, size int64, layout []abiField) error {
	obj := p.pkg.Scope().Lookup(name)
	if obj == nil {
		return fmt.Errorf("missing Linux %s", label)
	}
	s, ok := obj.Type().Underlying().(*types.Struct)
	if !ok || sizes.Sizeof(s) != size {
		return fmt.Errorf("unsupported Linux %s size", label)
	}
	fields := make([]*types.Var, s.NumFields())
	for i := range fields {
		fields[i] = s.Field(i)
	}
	offsets := sizes.Offsetsof(fields)
	for _, field := range layout {
		f, index, _ := types.LookupFieldOrMethod(s, false, p.pkg, field.name)
		if f == nil || len(index) != 1 || offsets[index[0]] != field.offset || !types.Identical(f.Type(), types.Typ[field.kind]) {
			return fmt.Errorf("unsupported Linux %s layout at %s", label, field.name)
		}
	}
	return nil
}

// Extended returns the address of the inline first field. extendedIndex
// subtracts the backing array base and divides by the entire slot size.
func contextSlotStride(ring *checkedPackage, sizes types.Sizes) (int64, error) {
	slot := ring.pkg.Scope().Lookup("pooledExtSQE")
	ext := ring.pkg.Scope().Lookup("ExtSQE")
	if slot == nil || ext == nil {
		return 0, fmt.Errorf("missing extended context slot type")
	}
	s, ok := slot.Type().Underlying().(*types.Struct)
	if !ok || s.NumFields() == 0 || s.Field(0).Name() != "ext" || !types.Identical(s.Field(0).Type(), ext.Type()) {
		return 0, fmt.Errorf("extended context must be the first inline slot field")
	}
	stride := sizes.Sizeof(slot.Type())
	if sizes.Sizeof(types.Typ[types.Uintptr]) != 8 || stride <= 0 {
		return 0, fmt.Errorf("unsupported extended context slot layout")
	}
	return stride, nil
}

// The shape includes resolved methods, imports, field types, scalar widths
// and constant values. Identical spelling can select a different Go object.
func sendShape(p *checkedPackage, fn *ast.FuncDecl) string {
	h := sha256.New()
	fmt.Fprintln(h, syntax(fn))
	ast.Inspect(fn, func(node ast.Node) bool {
		if selector, ok := node.(*ast.SelectorExpr); ok {
			if sel := p.info.Selections[selector]; sel != nil {
				path := sel.Index()
				if sel.Kind() != types.FieldVal {
					// Method ordinal depends on unrelated declarations.
					path = path[:len(path)-1]
				}
				fmt.Fprintln(h, sel.Recv(), path)
			}
		}
		id, ok := node.(*ast.Ident)
		if !ok {
			return true
		}
		obj := p.info.Uses[id]
		switch v := obj.(type) {
		case *types.Func:
			fmt.Fprintln(h, v.FullName())
		case *types.Builtin:
			fmt.Fprintln(h, v.String())
		case *types.PkgName:
			fmt.Fprintln(h, v.Imported().Path())
		case *types.Const:
			fmt.Fprintln(h, v.String(), v.Val().ExactString())
		case *types.TypeName:
			fmt.Fprintln(h, v.Type().String())
			if b, ok := v.Type().Underlying().(*types.Basic); ok {
				fmt.Fprintln(h, b.Kind())
			}
		case *types.Var:
			if v.IsField() || v.Pkg() != nil && v.Parent() == v.Pkg().Scope() {
				fmt.Fprintln(h, v.String())
			}
		}
		return true
	})
	return fmt.Sprintf("%x", h.Sum(nil))
}

// Read a store before hashing its enclosing code. The recognized alternatives
// lower to different machine words and are decided by the emitted theorem.
func sendStore(p *checkedPackage, fn *ast.FuncDecl, field string, choices map[string]string) (string, error) {
	store, err := receiveSite(fn, func(s *ast.AssignStmt) bool {
		return s.Tok == token.ASSIGN && len(s.Lhs) == 1 && len(s.Rhs) == 1 && syntax(s.Lhs[0]) == field
	})
	if err != nil {
		return "", err
	}
	expr := store.Rhs[0]
	term, ok := choices[syntax(expr)]
	if !ok {
		return "", fmt.Errorf("unsupported SEND operand for %s: %s", field, syntax(expr))
	}
	// These expressions use only parameters, literal words, a conversion
	// and the three SQEContext accessors whose definitions are checked below.
	ast.Inspect(expr, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			sel := p.info.Selections[x]
			var method *types.Func
			if sel != nil {
				method, _ = sel.Obj().(*types.Func)
			}
			if method == nil || method.FullName() != "("+uringPath+".SQEContext)."+x.Sel.Name {
				err = fmt.Errorf("unexpected SEND accessor %s", x.Sel.Name)
			}
		case *ast.Ident:
			if x.Name == "uint32" && p.info.Uses[x] != types.Universe.Lookup(x.Name) {
				err = fmt.Errorf("shadowed SEND conversion %s", x.Name)
			}
		}
		return err == nil
	})
	store.Rhs[0] = ast.NewIdent("operand")
	return term, err
}

func publishedSend(owner, ring *checkedPackage, sizes types.Sizes) (string, error) {
	if ring == nil {
		return "", fmt.Errorf("missing compiled uring package")
	}
	if err := entryABI(ring, sizes, "ioUringSqe", "SQE", 64, []abiField{
		{"opcode", 0, types.Uint8}, {"flags", 1, types.Uint8}, {"ioprio", 2, types.Uint16}, {"fd", 4, types.Int32},
		{"off", 8, types.Uint64}, {"addr", 16, types.Uint64}, {"len", 24, types.Uint32}, {"uflags", 28, types.Uint32}, {"userData", 32, types.Uint64},
	}); err != nil {
		return "", err
	}
	if err := entryABI(ring, sizes, "ioUringCqe", "CQE", 16, []abiField{
		{"userData", 0, types.Uint64}, {"res", 8, types.Int32}, {"flags", 12, types.Uint32},
	}); err != nil {
		return "", err
	}
	stride, err := contextSlotStride(ring, sizes)
	if err != nil {
		return "", err
	}
	send, err := owner.declaration("native_runtime.go", "(*"+urexPath+".Framed).send")
	if err != nil {
		return "", err
	}
	call, err := receiveCall(send, "submitReserved", 3)
	if err != nil || syntax(call.Args[0]) != "f.runtime" || syntax(call.Args[1]) != "&f.runtime.writeSQE" ||
		syntax(call.Args[2]) != "SendOp{FD: int32(conn), Buf: data}" {
		return "", fmt.Errorf("unsupported framed SendOp submission")
	}
	callee, ok := call.Fun.(*ast.Ident)
	if !ok || !named(owner.info.Uses[callee], urexPath, "submitReserved") {
		return "", fmt.Errorf("unexpected framed SEND helper")
	}
	args := owner.info.Instances[callee].TypeArgs
	if args.Len() != 2 {
		return "", fmt.Errorf("expected inferred context and operation for framed SEND")
	}
	ctx, ctxOK := types.Unalias(args.At(0)).(*types.Named)
	op, opOK := types.Unalias(args.At(1)).(*types.Named)
	if !ctxOK || !named(ctx.Obj(), uringPath, "SQEContext") || !opOK || !named(op.Obj(), urexPath, "SendOp") {
		return "", fmt.Errorf("unexpected framed SEND specialization [%s, %s]", args.At(0), args.At(1))
	}
	ast.Inspect(call.Args[2], func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			if id.Name == "SendOp" && !named(owner.info.Uses[id], urexPath, "SendOp") ||
				id.Name == "int32" && owner.info.Uses[id] != types.Universe.Lookup("int32") {
				err = fmt.Errorf("unexpected framed submission binding %s", id.Name)
			}
		}
		return err == nil
	})
	if err != nil {
		return "", err
	}
	// The reviewed body fixes both branches and the token store order.
	// Resolve the private publication and its pooled fallback in this build.
	reserved, err := owner.declaration("runtime.go", urexPath+".submitReserved")
	if err != nil {
		return "", err
	}
	ast.Inspect(reserved.Body, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		var pkg string
		switch id.Name {
		case "loadToken", "tokenFromContext", "storeToken", "submitBackendOpConcrete":
			pkg = urexPath
		case "PackExtended", "ExtSQE":
			pkg = uringPath
		default:
			return true
		}
		if !named(owner.info.Uses[id], pkg, id.Name) {
			err = fmt.Errorf("unexpected reserved submission binding %s", id.Name)
		}
		return err == nil
	})
	if err != nil {
		return "", err
	}
	opcode, ok := ring.pkg.Scope().Lookup("IORING_OP_SEND").(*types.Const)
	if !ok {
		return "", fmt.Errorf("missing SEND opcode")
	}
	stores := []struct {
		field   string
		choices map[string]string
	}{
		{"e.opcode", map[string]string{"sqeCtx.Op()": opcode.Val().ExactString(), "0": "0"}},
		{"e.fd", map[string]string{"sqeCtx.FD()": "_fd", "0": "0"}},
		{"e.addr", map[string]string{"addr": "_addr", "addr + 1": "_addr + 1", "off": "0", "0": "0"}},
		{"e.len", map[string]string{"uint32(n)": "_n", "uint32(n - 1)": "_n - 1", "0": "0"}},
		{"slot.sqe.userData", map[string]string{"sqeCtx.Raw()": "_token", "0": "0"}},
	}
	terms := make([]any, len(stores))
	for line := range strings.Lines(sendOperandShape) {
		entry := strings.Fields(line)
		if len(entry) != 3 {
			return "", fmt.Errorf("invalid SEND source shape: %s", line)
		}
		pkg, file, _ := strings.Cut(entry[0], "/")
		p := ring
		if pkg == "urex" {
			p = owner
		}
		recv, name, method := strings.Cut(entry[1], ".")
		full := p.pkg.Path() + "." + entry[1]
		if method {
			star := ""
			if strings.HasPrefix(recv, "*") {
				star, recv = "*", recv[1:]
			}
			full = "(" + star + p.pkg.Path() + "." + recv + ")." + name
		}
		fn, err := p.declaration(file, full)
		if err != nil {
			return "", err
		}
		// No options are passed on this path. Later options branches are
		// unreachable. Preserve the condition and all effects before return.
		if entry[1] == "*Uring.socketPayloadOptions" && len(fn.Body.List) > 0 {
			body, decl := *fn.Body, *fn
			body.List = body.List[:1]
			decl.Body, fn = &body, &decl
		}
		for i, s := range stores {
			fill := i < len(stores)-1
			if fill && entry[1] == "submitSlot.fill6" || !fill && entry[1] == "*ioUring.publishSubmitSlot" {
				terms[i], err = sendStore(p, fn, s.field, s.choices)
				if err != nil {
					return "", err
				}
			}
		}
		if digest := sendShape(p, fn); digest != entry[2] {
			return "", fmt.Errorf("unrecognized SEND source %s in %s (resolved SHA-256 %s)", entry[1], file, digest)
		}
	}
	// PackExtended and the completion reader use these words in opposite
	// directions. Emit the values selected by this build on both paths.
	var masks []any
	for _, name := range []string{"CtxModeExtended", "ctxModeMask", "ctxPtrMask"} {
		value, ok := ring.pkg.Scope().Lookup(name).(*types.Const)
		if !ok {
			return "", fmt.Errorf("missing extended-context constant %s", name)
		}
		masks = append(masks, value.Val().ExactString())
	}
	return fmt.Sprintf(sendOperandProof, terms...) + fmt.Sprintf(completionWindowProof, masks...) +
		fmt.Sprintf(contextSlotProof, stride), nil
}
