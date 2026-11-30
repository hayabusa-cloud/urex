// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/scanner"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// These recognition rules specify the admitted Go instructions independently
// of emit. Operands are recovered from the candidate program, not regenerated
// from its graph. This checks a restricted syntax, not arbitrary Go equivalence.
var instructionSyntax = map[string]string{
	"receive": `{
q,err := f.Inbox(e)
if err != nil { return w.stop(f,e,err) }
m,err := q.Take()
if err == urex.ErrWouldBlock { return err }
if err == io.EOF { w.pc = operandEOF; return urex.ErrMore }
if err != nil { return w.stop(f,e,err) }
w.message = m
w.pc = operandNext
}`,
	"length": `{
if w.message.Len() <= operandMax { w.pc = operandNext } else { w.pc = operandElse }
}`,
	"build": `{
d,err := f.Borrow(e,w.message.Len())
if err == urex.ErrWouldBlock { return err }
if err != nil { return w.stop(f,e,err) }
segment,offset := 0,0
for i:=0;i<w.message.Segments();i++ {
src:=w.message.Bytes(i)
for len(src)>0 {
dst:=d.Bytes(segment)
n:=copy(dst[offset:],src)
src=src[n:]
offset+=n
if offset==len(dst) { segment++; offset=0 }
}
}
w.record,_=d.Commit(w.message.Len())
_=w.message.Return()
w.message=urex.Message{}
w.pc=operandNext
}`,
	"send": `{
r,err := f.TrySend(e,w.record)
if err == urex.ErrWouldBlock { return err }
if err != nil { return w.stop(f,e,err) }
w.receipt=r
w.record=urex.Record{}
w.pc=operandNext
}`,
	"receipt": `{
s,_:=w.receipt.Observe()
if !s.Done || !s.Released { return urex.ErrWouldBlock }
_=w.receipt.Return()
w.receipt=urex.Receipt{}
w.pc=operandNext
if s.Err!=nil { return w.stop(f,e,s.Err) }
}`,
	"end": `{
if err:=f.End(e,urex.Output);err!=nil{return w.stop(f,e,err)}
if err:=f.End(e,urex.Input);err!=nil{return w.stop(f,e,err)}
w.pc=256
return nil
}`,
	"abort": `{ return w.stop(f,e,urex.ErrClosed) }`,
}

var cleanupSyntax = [...]string{
	ownsMessage: `{ _=w.message.Return(); w.message=urex.Message{} }`,
	ownsRecord:  `{ _=w.record.Return(); w.record=urex.Record{} }`,
	ownsReceipt: `{ if err:=w.receipt.Return();err==urex.ErrWouldBlock{return err}; w.receipt=urex.Receipt{} }`,
}

// recognize requires the complete compilation unit: extra declarations, import
// aliases and compiler directives could change the meaning of a matched body.
func recognize(p program, source []byte) error {
	states, err := p.check()
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "workflow.go", source, parser.ParseComments)
	if err != nil {
		return err
	}
	bad := func(part string) error { return fmt.Errorf("unrecognized workflow %s", part) }
	if file.Name.Name != p.Package {
		return bad("package")
	}
	build := 0
	for _, group := range file.Comments {
		for _, c := range group.List {
			if strings.HasPrefix(c.Text, "//go:") {
				if c.Text != "//go:build linux" || c.Pos() > file.Package {
					return bad("compiler directive")
				}
				build++
			}
		}
	}
	if build != 1 {
		return bad("build constraint")
	}
	imports := map[string]bool{"code.hybscloud.com/urex": true}
	fields := "pc uint16; stopping bool; err error;"
	if slices.Contains(states, ownsMessage) {
		fields += "message urex.Message;"
	}
	if slices.Contains(states, ownsRecord) {
		fields += "record urex.Record;"
	}
	if slices.Contains(states, ownsReceipt) {
		fields += "receipt urex.Receipt;"
	}
	for _, n := range p.Nodes {
		if n.Op == "receive" {
			imports["io"] = true
		}
	}
	functions := make(map[string]*ast.FuncDecl)
	types := 0
	for _, declaration := range file.Decls {
		switch d := declaration.(type) {
		case *ast.GenDecl:
			d.Doc = nil
			if d.Tok == token.IMPORT {
				for _, spec := range d.Specs {
					s := spec.(*ast.ImportSpec)
					path, err := strconv.Unquote(s.Path.Value)
					if err != nil || s.Name != nil || !imports[path] {
						return bad("import")
					}
					delete(imports, path)
				}
			} else if d.Tok == token.TYPE && syntax(d, "type "+p.Name+" struct {"+fields+"}", nil) {
				types++
			} else {
				return bad("declaration")
			}
		case *ast.FuncDecl:
			if d.Recv == nil || len(d.Recv.List) != 1 || d.Body == nil ||
				len(d.Recv.List[0].Names) != 1 || d.Recv.List[0].Names[0].Name != "w" ||
				!syntax(d.Recv.List[0].Type, "*"+p.Name, nil) || functions[d.Name.Name] != nil {
				return bad("method binding")
			}
			functions[d.Name.Name] = d
		default:
			return bad("declaration")
		}
	}
	if len(imports) != 0 || types != 1 || len(functions) != 3 {
		return bad("declarations")
	}
	step, stop, retire := functions["Step"], functions["stop"], functions["retire"]
	if step == nil || stop == nil || retire == nil ||
		!syntax(step.Type, "func(f *urex.Framed,p *urex.Policy["+p.Local+"],e urex.Endpoint) error", nil) ||
		!syntax(stop.Type, "func(f *urex.Framed,e urex.Endpoint,err error) error", nil) ||
		!syntax(retire.Type, "func() error", nil) {
		return bad("method signature")
	}
	if !syntax(stop.Body, `{ w.err=err; w.stopping=true; _=f.Abort(e); return w.retire() }`, nil) {
		return bad("stop")
	}
	stmts := step.Body.List
	if len(stmts) != 5 || !syntax(stmts[0], `if w.pc==256 {return w.err}`, nil) ||
		!syntax(stmts[1], `if w.stopping {return w.retire()}`, nil) ||
		!syntax(stmts[2], `if err:=p.Check(e,urex.ResumeFrontier);err!=nil{return w.stop(f,e,err)}`, nil) ||
		!syntax(stmts[4], `return urex.ErrMore`, nil) {
		return bad("guard or service quantum")
	}
	cases, ok := workflowCases(stmts[3], 1)
	if !ok || len(cases) != len(p.Nodes) {
		return bad("dispatch")
	}
	for i, n := range p.Nodes {
		body, ok := cases[i]
		operands := make(map[string]int)
		if !ok || !syntax(&ast.BlockStmt{List: body}, instructionSyntax[n.Op], operands) {
			return bad(fmt.Sprintf("instruction %d", i))
		}
		for key, value := range map[string]*int{"operandNext": n.Next, "operandEOF": n.EOF, "operandMax": n.Max, "operandElse": n.Else} {
			got, present := operands[key]
			if (value != nil) != present || value != nil && *value != got {
				return bad(fmt.Sprintf("operand %s at %d", key, i))
			}
		}
	}
	stmts = retire.Body.List
	if len(stmts) != 3 || !syntax(stmts[1], `w.pc=256`, nil) || !syntax(stmts[2], `return w.err`, nil) {
		return bad("retirement")
	}
	cases, ok = workflowCases(stmts[0], len(states))
	if !ok {
		return bad("cleanup dispatch")
	}
	for i, state := range states {
		body, present := cases[i]
		needsReturn := state != ownsNothing
		if present != needsReturn || (present && !syntax(&ast.BlockStmt{List: body}, cleanupSyntax[state], nil)) {
			return bad(fmt.Sprintf("cleanup at %d", i))
		}
		delete(cases, i)
	}
	if len(cases) != 0 {
		return bad("extra cleanup")
	}
	return nil
}

func workflowCases(statement ast.Stmt, maxLabels int) (map[int][]ast.Stmt, bool) {
	s, ok := statement.(*ast.SwitchStmt)
	if !ok || s.Init != nil || !syntax(s.Tag, "w.pc", nil) {
		return nil, false
	}
	result := make(map[int][]ast.Stmt)
	for _, statement := range s.Body.List {
		c, ok := statement.(*ast.CaseClause)
		if !ok || len(c.List) == 0 || len(c.List) > maxLabels {
			return nil, false
		}
		for _, label := range c.List {
			operand := make(map[string]int)
			if !syntax(label, "operandIndex", operand) {
				return nil, false
			}
			i := operand["operandIndex"]
			if _, duplicate := result[i]; duplicate {
				return nil, false
			}
			result[i] = c.Body
		}
	}
	return result, true
}

// syntax compares Go tokens after parsing/formatting the candidate AST. Only
// explicit operand holes match integer literals; no calls or names are erased.
func syntax(n ast.Node, rule string, operands map[string]int) bool {
	if n == nil {
		return false
	}
	// Parse the rule in the same syntactic category before printing it. This
	// preserves statement boundaries while normalizing optional semicolons.
	var pattern ast.Node
	var err error
	switch n.(type) {
	case ast.Expr:
		pattern, err = parser.ParseExpr(rule)
	case ast.Stmt:
		var file *ast.File
		file, err = parser.ParseFile(token.NewFileSet(), "", "package p; func f() {"+rule+"}", 0)
		if err == nil {
			body := file.Decls[0].(*ast.FuncDecl).Body.List
			if len(body) != 1 {
				return false
			}
			pattern = body[0]
		}
	case ast.Decl:
		var file *ast.File
		file, err = parser.ParseFile(token.NewFileSet(), "", "package p; "+rule, 0)
		if err == nil && len(file.Decls) == 1 {
			pattern = file.Decls[0]
		}
	}
	if err != nil || pattern == nil {
		return false
	}
	var b, want bytes.Buffer
	if format.Node(&b, token.NewFileSet(), n) != nil {
		return false
	}
	if format.Node(&want, token.NewFileSet(), pattern) != nil {
		return false
	}
	var actual, expected scanner.Scanner
	fs := token.NewFileSet()
	actual.Init(fs.AddFile("actual", -1, b.Len()), b.Bytes(), nil, 0)
	expected.Init(fs.AddFile("rule", -1, want.Len()), want.Bytes(), nil, 0)
	for {
		_, a, av := actual.Scan()
		_, e, ev := expected.Scan()
		if e == token.IDENT && strings.HasPrefix(ev, "operand") && operands != nil {
			v, err := strconv.ParseInt(av, 0, 32)
			if a != token.INT || err != nil || v < 0 {
				return false
			}
			if previous, exists := operands[ev]; exists && previous != int(v) {
				return false
			}
			operands[ev] = int(v)
		} else if a != e || av != ev && a != token.SEMICOLON {
			return false
		}
		if e == token.EOF {
			return actual.ErrorCount == 0 && expected.ErrorCount == 0
		}
	}
}
