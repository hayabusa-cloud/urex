// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	framerPath = "code.hybscloud.com/framer"
	ioxPath    = "code.hybscloud.com/iox"
	urexPath   = "code.hybscloud.com/urex"
	uringPath  = "code.hybscloud.com/uring"
)

type codecInput struct {
	path, version        string
	ringDir, ringVersion string
	data                 []byte
	output               string
	send                 string
}

type compiledPackage struct {
	ImportPath, Dir, Export  string
	CompiledGoFiles, Imports []string
	Standard                 bool
	Module                   struct{ Version, GoVersion string }
}

// Keep the compiler's file set, the source bytes and the type information for
// those same AST nodes together. Imported objects come from this build's exports.
type checkedPackage struct {
	pkg   *types.Package
	info  types.Info
	files map[string]*ast.File
	data  map[string][]byte
}

func (p compiledPackage) check(fset *token.FileSet, conf *types.Config, label string, hashes map[string]string) (*checkedPackage, error) {
	c := &checkedPackage{files: make(map[string]*ast.File), data: make(map[string][]byte)}
	var files []*ast.File
	for _, name := range p.CompiledGoFiles {
		path := name
		if !filepath.IsAbs(path) {
			path = filepath.Join(p.Dir, name)
		}
		name, err := filepath.Rel(p.Dir, path)
		if err != nil || !filepath.IsLocal(name) {
			return nil, fmt.Errorf("unmapped compiled source %s in %s", path, p.ImportPath)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		file, err := parser.ParseFile(fset, path, b, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		key := filepath.ToSlash(filepath.Join(label, name))
		digest := fmt.Sprintf("%x", sha256.Sum256(b))
		if prior, ok := hashes[key]; ok && prior != digest {
			return nil, fmt.Errorf("changed compiled input %s", key)
		}
		hashes[key] = digest
		files = append(files, file)
		c.files[name], c.data[name] = file, b
	}
	c.info = types.Info{
		Defs: make(map[*ast.Ident]types.Object), Uses: make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	if p.ImportPath == urexPath {
		c.info.Instances = make(map[*ast.Ident]types.Instance)
	}
	conf.GoVersion = "go" + p.Module.GoVersion
	pkg, err := conf.Check(p.ImportPath, fset, files, &c.info)
	c.pkg = pkg
	return c, err
}

func selectedCodec(root string, roots, hashes map[string]string) (codecInput, error) {
	return compiledCodec(root, roots, hashes, "")
}

func compiledCodec(root string, roots, hashes map[string]string, modfile string) (codecInput, error) {
	args := []string{"list", "-deps", "-mod=readonly", "-export", "-compiled", "-json=ImportPath,Dir,Export,CompiledGoFiles,Imports,Standard,Module"}
	if modfile != "" {
		args = append(args, "-modfile", modfile)
	}
	out, diag, status := run(root, "go", append(args, ".")...)
	if status != 0 {
		return codecInput{}, fmt.Errorf("resolve framed call: %s", diag)
	}
	graph := make(map[string]compiledPackage)
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p compiledPackage
		if err := dec.Decode(&p); err != nil {
			return codecInput{}, err
		}
		graph[p.ImportPath] = p
	}
	if !graph["errors"].Standard {
		return codecInput{}, fmt.Errorf("missing standard errors package")
	}
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(graph[path].Export)
	})
	arch, diag, status := run(root, "go", "env", "GOARCH")
	if status != 0 {
		return codecInput{}, fmt.Errorf("resolve target architecture: %s", diag)
	}
	conf := types.Config{Importer: imp, Sizes: types.SizesFor("gc", strings.TrimSpace(string(arch)))}
	pkgs := make(map[string]*checkedPackage)
	for path, p := range graph {
		label := filepath.Base(path)
		switch path {
		case urexPath, framerPath, ioxPath:
		case uringPath:
			label = "imports/" + path
		default:
			// An ordinary Go assignment or address of an exported sentinel
			// must occur in its defining package or one of its direct importers.
			if !slices.Contains(p.Imports, framerPath) && !slices.Contains(p.Imports, ioxPath) {
				continue
			}
			label = "imports/" + path
		}
		c, err := p.check(fset, &conf, label, hashes)
		if err != nil {
			return codecInput{}, fmt.Errorf("type check %s: %w", path, err)
		}
		if err := c.sentinelWrites(); err != nil {
			return codecInput{}, err
		}
		roots[label] = p.Dir
		pkgs[path] = c
	}
	if pkgs[urexPath] == nil || pkgs[framerPath] == nil || pkgs[ioxPath] == nil {
		return codecInput{}, fmt.Errorf("missing compiled urex, framer or iox package")
	}
	owner, codec, outcomes := pkgs[urexPath], pkgs[framerPath], pkgs[ioxPath]
	for _, files := range [][]string{receiptFiles, framedFiles} {
		for _, name := range files {
			if owner.files[name] == nil {
				return codecInput{}, fmt.Errorf("proof source %s is absent from the compiled urex package", name)
			}
		}
	}
	if err := owner.chunkFields(); err != nil {
		return codecInput{}, err
	}
	if err := owner.ownerBindings(); err != nil {
		return codecInput{}, err
	}
	// Message.lookup compares phases for equality. Zero is the cleared record.
	// Every live phase needs its own representation in the compiled package.
	phases := map[uint64]bool{0: true}
	for _, name := range []string{"messageAssembling", "messageQueued", "messageTaken"} {
		c, ok := owner.pkg.Scope().Lookup(name).(*types.Const)
		if !ok || !types.Identical(c.Type(), types.Typ[types.Uint8]) {
			return codecInput{}, fmt.Errorf("unsupported message phase %s", name)
		}
		phase, exact := constant.Uint64Val(c.Val())
		if !exact || phases[phase] {
			return codecInput{}, fmt.Errorf("message phases must be distinct from zero and each other: %s", name)
		}
		phases[phase] = true
	}
	blockBytes, err := owner.outputBlockBytes(conf.Sizes)
	if err != nil {
		return codecInput{}, err
	}
	method, err := codec.declaration("decoder.go", "(*"+framerPath+".Decoder).Decode")
	if err != nil {
		return codecInput{}, err
	}
	decode, err := owner.declaration("native_runtime.go", "(*"+urexPath+".Framed).decode")
	if err != nil {
		return codecInput{}, err
	}
	field := owner.decoderReceiver(decode, codec.info.Defs[method.Name].(*types.Func))
	if field == nil {
		return codecInput{}, fmt.Errorf("framed owner must select the direct framer.Decoder.Decode method")
	}
	receive, err := owner.declaration("native_runtime.go", "(*"+urexPath+".Framed).receive")
	if err != nil {
		return codecInput{}, err
	}
	finish, err := codec.declaration("decoder.go", "(*"+framerPath+".Decoder).Finish")
	if err != nil {
		return codecInput{}, err
	}
	if owner.decoderReceiver(receive, codec.info.Defs[finish.Name].(*types.Func)) != field {
		return codecInput{}, fmt.Errorf("framed receive must select framer.Decoder.Finish on the decoded resident field")
	}
	if err := codec.primitives(finish); err != nil {
		return codecInput{}, err
	}
	var guards int
	ast.Inspect(decode.Body, func(n ast.Node) bool {
		s, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if syntax(s) == "framer.ErrMore" && named(owner.info.Uses[s.Sel], framerPath, "ErrMore") {
			guards++
		}
		return true
	})
	if guards != 1 {
		return codecInput{}, fmt.Errorf("framed owner must select the direct framer.Decoder.Decode method and compare framer.ErrMore")
	}
	if err := codec.primitives(method); err != nil {
		return codecInput{}, err
	}
	if err := owner.primitives(decode); err != nil {
		return codecInput{}, err
	}
	for _, site := range []struct{ file, name string }{
		{"native.go", urexPath + ".NewFramed"}, {"native.go", "(" + urexPath + ".Draft).Bytes"},
		{"assembly.go", urexPath + ".inputEnvelope"},
		{"assembly.go", "(*" + urexPath + ".Framed).assemble"}, {"runtime.go", "(*" + urexPath + ".Runtime).onRecv"},
	} {
		fn, err := owner.declaration(site.file, site.name)
		if err != nil {
			return codecInput{}, err
		}
		if err := owner.primitives(fn); err != nil {
			return codecInput{}, err
		}
	}
	block := owner.pkg.Scope().Lookup("inputBlock")
	dataField, _, _ := types.LookupFieldOrMethod(block.Type(), false, owner.pkg, "data")
	if f, ok := dataField.(*types.Var); !ok || !types.Identical(f.Type().Underlying(), types.NewArray(types.Typ[types.Byte], 8192)) {
		return codecInput{}, fmt.Errorf("unsupported physical input block")
	}
	// Refusing a record must return a non-nil error: callers transfer ownership
	// on nil. The text of a fresh errors.New value does not affect its identity.
	if !owner.initializedBy("ErrClosed", "errors", "New", true) {
		return codecInput{}, fmt.Errorf("unsupported urex.ErrClosed initializer: expected a fresh errors.New value")
	}
	// Framer's retry sentinel holds the iox value from initialization.
	if !codec.initializedBy("ErrMore", ioxPath, "ErrMore", false) ||
		!codec.initializedBy("ErrTooLong", "errors", "New", true) ||
		!outcomes.initializedBy("ErrMore", "errors", "New", true) {
		return codecInput{}, fmt.Errorf("unsupported decoder error identities: require distinct fresh failure and iox retry")
	}
	terminals := map[uint64]bool{0: true}
	for _, name := range []string{"decoderEnded", "decoderTooLong", "decoderTruncated"} {
		t, ok := codec.pkg.Scope().Lookup(name).(*types.Const)
		if !ok {
			return codecInput{}, fmt.Errorf("missing terminal decoder state %s", name)
		}
		value, exact := constant.Uint64Val(t.Val())
		if !exact || terminals[value] {
			return codecInput{}, fmt.Errorf("decoder terminal states must be distinct from zero and each other: %s", name)
		}
		terminals[value] = true
	}
	width, ok := codec.pkg.Scope().Lookup("MaxHeaderSize").(*types.Const)
	if !ok || !constant.Compare(width.Val(), token.EQL, constant.MakeInt64(8)) {
		return codecInput{}, fmt.Errorf("unsupported decoder header width")
	}
	if err := codec.layout(); err != nil {
		return codecInput{}, err
	}
	header, err := outputHeader(owner, codec, conf.Sizes, blockBytes)
	if err != nil {
		return codecInput{}, err
	}
	send, err := publishedSend(owner, pkgs[uringPath], conf.Sizes)
	if err != nil {
		return codecInput{}, err
	}
	p := graph[framerPath]
	ring := graph[uringPath]
	return codecInput{path: filepath.Join(p.Dir, "decoder.go"), version: p.Module.Version,
		ringDir: ring.Dir, ringVersion: ring.Module.Version, data: codec.data["decoder.go"], output: header, send: send}, nil
}

func named(obj types.Object, path, name string) bool {
	return obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == path && obj.Pkg().Scope().Lookup(name) == obj && obj.Name() == name
}

// Resolve both selections in c.decoder.Method. Type identity alone would
// also accept a second decoder of the same type stored on the resident.
func (c *checkedPackage) decoderReceiver(owner *ast.FuncDecl, method *types.Func) types.Object {
	call, err := receiveCall(owner, "c.decoder."+method.Name(), method.Signature().Params().Len())
	if err != nil {
		return nil
	}
	s := call.Fun.(*ast.SelectorExpr)
	sel, field := c.info.Selections[s], c.info.Selections[s.X.(*ast.SelectorExpr)]
	if sel == nil || sel.Kind() != types.MethodVal || len(sel.Index()) != 1 ||
		field == nil || field.Kind() != types.FieldVal || len(field.Index()) != 1 {
		return nil
	}
	recv, direct := types.Unalias(sel.Recv()).(*types.Named)
	fun, ok := sel.Obj().(*types.Func)
	if !direct || !named(recv.Obj(), framerPath, "Decoder") || !ok || fun.FullName() != method.FullName() {
		return nil
	}
	return field.Obj()
}

// The owner passes the decoder's Chunk in a keyed InputChunk literal. Check
// what an observer actually selects through that embedded field.
func (c *checkedPackage) chunkFields() error {
	input := c.pkg.Scope().Lookup("InputChunk")
	if input == nil {
		return fmt.Errorf("missing InputChunk")
	}
	field, index, _ := types.LookupFieldOrMethod(input.Type(), false, c.pkg, "Chunk")
	embedded, ok := field.(*types.Var)
	if !ok || !embedded.Embedded() || len(index) != 1 {
		return fmt.Errorf("InputChunk must embed framer.Chunk")
	}
	chunk, ok := types.Unalias(embedded.Type()).(*types.Named)
	if !ok || !named(chunk.Obj(), framerPath, "Chunk") {
		return fmt.Errorf("InputChunk must embed framer.Chunk")
	}
	for name, want := range map[string]types.Type{
		"Begin": types.Typ[types.Bool], "End": types.Typ[types.Bool],
		"Length": types.Typ[types.Uint64], "Data": types.NewSlice(types.Typ[types.Byte]),
	} {
		f, path, _ := types.LookupFieldOrMethod(input.Type(), false, c.pkg, name)
		if _, ok := f.(*types.Var); !ok || len(path) != 2 || path[0] != index[0] || !types.Identical(f.Type(), want) {
			return fmt.Errorf("InputChunk.%s must select the embedded framer.Chunk field", name)
		}
	}
	return nil
}

func (c *checkedPackage) declaration(file, name string) (*ast.FuncDecl, error) {
	if f := c.files[file]; f != nil {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				if c.info.Defs[fn.Name].(*types.Func).FullName() == name {
					return fn, nil
				}
			}
		}
	}
	return nil, fmt.Errorf("missing compiled declaration %s in %s", name, file)
}

func (c *checkedPackage) primitives(fn *ast.FuncDecl) error {
	var err error
	ast.Inspect(fn, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		switch id.Name {
		case "copy", "min", "max", "len", "uint", "uint64", "uint8", "int", "nil", "true", "false":
			if c.info.Uses[id] != types.Universe.Lookup(id.Name) {
				err = fmt.Errorf("shadowed decoder primitive %s in %s", id.Name, fn.Name.Name)
			}
		case "BufferSizeMedium":
			constantSize, ok := c.info.Uses[id].(*types.Const)
			if !ok || !named(constantSize, "code.hybscloud.com/iobuf", id.Name) ||
				!constant.Compare(constantSize.Val(), token.EQL, constant.MakeInt64(8192)) {
				err = fmt.Errorf("unsupported input block size in %s", fn.Name.Name)
			}
		case "ErrMore", "ErrTooLong":
			if !named(c.info.Uses[id], framerPath, id.Name) {
				err = fmt.Errorf("unexpected binding of %s in %s", id.Name, fn.Name.Name)
			}
		case "ErrUnexpectedEOF":
			if !named(c.info.Uses[id], "io", id.Name) {
				err = fmt.Errorf("unexpected EOF sentinel in %s", fn.Name.Name)
			}
		}
		return err == nil
	})
	return err
}

func (c *checkedPackage) initializedBy(name, path, source string, fresh bool) bool {
	target := c.pkg.Scope().Lookup(name)
	for _, f := range c.files {
		for _, decl := range f.Decls {
			group, ok := decl.(*ast.GenDecl)
			if !ok || group.Tok != token.VAR {
				continue
			}
			for _, spec := range group.Specs {
				v := spec.(*ast.ValueSpec)
				if len(v.Names) != 1 || len(v.Values) != 1 || c.info.Defs[v.Names[0]] != target {
					continue
				}
				x := ast.Unparen(v.Values[0])
				if fresh {
					call, ok := x.(*ast.CallExpr)
					if !ok || len(call.Args) != 1 {
						return false
					}
					x = ast.Unparen(call.Fun)
				}
				s, ok := x.(*ast.SelectorExpr)
				return ok && named(c.info.Uses[s.Sel], path, source)
			}
		}
	}
	return false
}

// Check direct writes, including init functions, before relying on sentinel
// initializers. An address escaping to another package is already a refusal.
func (c *checkedPackage) sentinelWrites() error {
	sentinel := func(e ast.Expr) types.Object {
		var id *ast.Ident
		switch x := ast.Unparen(e).(type) {
		case *ast.Ident:
			id = x
		case *ast.SelectorExpr:
			id = x.Sel
		default:
			return nil
		}
		obj := c.info.Uses[id]
		if named(obj, urexPath, "ErrClosed") || named(obj, framerPath, "ErrTooLong") ||
			named(obj, framerPath, "ErrMore") || named(obj, ioxPath, "ErrMore") || named(obj, "io", "ErrUnexpectedEOF") {
			return obj
		}
		return nil
	}
	for _, f := range c.files {
		for n := range ast.Preorder(f) {
			var targets []ast.Expr
			switch s := n.(type) {
			case *ast.AssignStmt:
				targets = s.Lhs
			case *ast.RangeStmt:
				targets = []ast.Expr{s.Key, s.Value}
			case *ast.UnaryExpr:
				if s.Op == token.AND {
					targets = []ast.Expr{s.X}
				}
			}
			for _, target := range targets {
				if obj := sentinel(target); obj != nil {
					return fmt.Errorf("%s.%s reassigned or addressed in %s", obj.Pkg().Name(), obj.Name(), c.pkg.Path())
				}
			}
		}
	}
	return nil
}

func (c *checkedPackage) layout() error {
	decoder := c.pkg.Scope().Lookup("Decoder").Type()
	for name, want := range map[string]string{
		"header": "[8]byte", "width": "uint8", "read": "uint8", "remaining": "uint64",
		"length": "uint64", "limit": "uint64", "little": "bool", "terminal": "uint8",
	} {
		field, index, _ := types.LookupFieldOrMethod(decoder, false, c.pkg, name)
		if _, ok := field.(*types.Var); !ok || len(index) != 1 || field.Type().String() != want {
			return fmt.Errorf("unsupported Decoder.%s storage, expected %s", name, want)
		}
	}
	return nil
}
