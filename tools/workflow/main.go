// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

// Command urex-workflow checks and specializes a finite owned-message workflow.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"go/token"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
)

type node struct {
	Op   string `json:"op"`
	Next *int   `json:"next,omitempty"`
	Else *int   `json:"else,omitempty"`
	EOF  *int   `json:"eof,omitempty"`
	Max  *int   `json:"max,omitempty"`
}
type program struct {
	Package string `json:"package"`
	Name    string `json:"name"`
	Local   string `json:"local"`
	Nodes   []node `json:"nodes"`
}

// The zero value marks a node the worklist has yet to reach.
type ownership uint8

const (
	unreached ownership = iota
	ownsNothing
	ownsMessage
	ownsRecord
	ownsReceipt
)

// Every incoming edge must agree on what the frame owns at this node.
func (p program) check() ([]ownership, error) {
	bad := func(index int, reason string) ([]ownership, error) {
		return nil, fmt.Errorf("node %d: %s", index, reason)
	}
	if !token.IsIdentifier(p.Package) || p.Package == "_" || !token.IsIdentifier(p.Name) || !token.IsExported(p.Name) ||
		(p.Local != "int" && p.Local != "uint64" && p.Local != "bool") || len(p.Nodes) == 0 || len(p.Nodes) > 256 {
		return bad(-1, "require a valid package, exported name, scalar local type and 1..256 nodes")
	}
	states := make([]ownership, len(p.Nodes))
	states[0] = ownsNothing
	queue := []int{0}
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		n, state := p.Nodes[i], states[i]
		type edge struct {
			target *int
			state  ownership
		}
		var edges []edge
		fields := ""
		switch n.Op {
		case "receive":
			if state != ownsNothing {
				return bad(i, "receive requires no outstanding ownership")
			}
			fields = "ne"
			edges = []edge{{n.Next, ownsMessage}, {n.EOF, ownsNothing}}
		case "length":
			if state != ownsMessage || n.Max == nil || *n.Max < 0 || *n.Max > 16384 {
				return bad(i, "length requires a Message and max in 0..16384")
			}
			fields = "nxm"
			edges = []edge{{n.Next, ownsMessage}, {n.Else, ownsMessage}}
		case "build":
			if state != ownsMessage {
				return bad(i, "build requires a Message")
			}
			fields = "n"
			edges = []edge{{n.Next, ownsRecord}}
		case "send":
			if state != ownsRecord {
				return bad(i, "send requires an unaccepted Record")
			}
			fields = "n"
			edges = []edge{{n.Next, ownsReceipt}}
		case "receipt":
			if state != ownsReceipt {
				return bad(i, "receipt requires an accepted Receipt")
			}
			fields = "n"
			edges = []edge{{n.Next, ownsNothing}}
		case "end":
			if state != ownsNothing {
				return bad(i, "end requires returned ownership; use abort for mandatory cleanup")
			}
		case "abort":
		default:
			return bad(i, "unsupported operation: "+n.Op)
		}
		for field, value := range map[string]*int{"n": n.Next, "x": n.Else, "e": n.EOF, "m": n.Max} {
			if (value != nil) != strings.Contains(fields, field) {
				return bad(i, "missing or unexpected operation fields")
			}
		}
		for _, e := range edges {
			if e.target == nil || *e.target < 0 || *e.target >= len(states) {
				return bad(i, "successor is outside this graph")
			}
			j := *e.target
			if states[j] == unreached {
				states[j] = e.state
				queue = append(queue, j)
			} else if states[j] != e.state {
				return bad(j, "incoming edges disagree about ownership")
			}
		}
	}
	for i, state := range states {
		if state == unreached {
			return bad(i, "unreachable node")
		}
	}
	return states, nil
}

func emit(p program) ([]byte, error) {
	states, err := p.check()
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	f := func(s string, args ...any) { fmt.Fprintf(&b, s, args...) }
	f("// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.\n// Use of this source code is governed by a MIT-style\n// license that can be found in the LICENSE file.\n\n// Code generated from a checked workflow graph; DO NOT EDIT.\n//go:build linux\n\npackage %s\n", p.Package)
	receive := false
	for _, n := range p.Nodes {
		receive = receive || n.Op == "receive"
	}
	if receive {
		f("import \"io\"\n")
	}
	f("import \"code.hybscloud.com/urex\"\n")
	f("// %s is an owner-only frame. Start from zero; do not copy or reset it\n// before Step returns a terminal result. Poll the Runtime and visit each live\n// frame once per bounded driver round. No other consumer may take its Inbox.\ntype %s struct { pc uint16; stopping bool; err error;", p.Name, p.Name)
	if slices.Contains(states, ownsMessage) {
		f("message urex.Message;")
	}
	if slices.Contains(states, ownsRecord) {
		f("record urex.Record;")
	}
	if slices.Contains(states, ownsReceipt) {
		f("receipt urex.Receipt;")
	}
	f("}\n")
	f("// Step returns ErrMore after one live advance, ErrWouldBlock while pending,\n// nil on normal termination, or an error after mandatory owned cleanup.\n// Keep the same provider, policy and endpoint for the frame's entire lifetime.\nfunc (w *%s) Step(f *urex.Framed, p *urex.Policy[%s], e urex.Endpoint) error {\n", p.Name, p.Local)
	f("if w.pc == 256 { return w.err }; if w.stopping { return w.retire() }; if err := p.Check(e, urex.ResumeFrontier); err != nil { return w.stop(f,e,err) }; switch w.pc {\n")
	for i, n := range p.Nodes {
		f("case %d:\n", i)
		switch n.Op {
		case "receive":
			f("q,err := f.Inbox(e); if err != nil { return w.stop(f,e,err) }; m,err := q.Take(); if err == urex.ErrWouldBlock { return err }; if err == io.EOF { w.pc = %d; return urex.ErrMore }; if err != nil { return w.stop(f,e,err) }; w.message = m; w.pc = %d;\n", *n.EOF, *n.Next)
		case "length":
			f("if w.message.Len() <= %d { w.pc = %d } else { w.pc = %d };\n", *n.Max, *n.Next, *n.Else)
		case "build":
			f("d,err := f.Borrow(e,w.message.Len()); if err == urex.ErrWouldBlock { return err }; if err != nil { return w.stop(f,e,err) }; segment,offset := 0,0; for i:=0;i<w.message.Segments();i++ { src:=w.message.Bytes(i); for len(src)>0 { dst:=d.Bytes(segment); n:=copy(dst[offset:],src); src=src[n:];offset+=n; if offset==len(dst) { segment++;offset=0 } } }; w.record,_=d.Commit(w.message.Len()); _=w.message.Return();w.message=urex.Message{};w.pc=%d;\n", *n.Next)
		case "send":
			f("r,err := f.TrySend(e,w.record); if err == urex.ErrWouldBlock { return err }; if err != nil { return w.stop(f,e,err) }; w.receipt=r;w.record=urex.Record{};w.pc=%d;\n", *n.Next)
		case "receipt":
			f("s,_:=w.receipt.Observe();if !s.Done || !s.Released { return urex.ErrWouldBlock };_=w.receipt.Return();w.receipt=urex.Receipt{};w.pc=%d;if s.Err!=nil { return w.stop(f,e,s.Err) };\n", *n.Next)
		case "end":
			f("if err:=f.End(e,urex.Output);err!=nil{return w.stop(f,e,err)};if err:=f.End(e,urex.Input);err!=nil{return w.stop(f,e,err)};w.pc=256;return nil;\n")
		case "abort":
			f("return w.stop(f,e,urex.ErrClosed);\n")
		}
	}
	f("};return urex.ErrMore\n}\n")
	f("func (w *%s) stop(f *urex.Framed,e urex.Endpoint,err error) error { w.err=err;w.stopping=true;_=f.Abort(e);return w.retire() }\n", p.Name)
	f("func (w *%s) retire() error { switch w.pc {\n", p.Name)
	for _, clause := range []struct {
		kind ownership
		body string
	}{
		{ownsMessage, "_=w.message.Return();w.message=urex.Message{}"},
		{ownsRecord, "_=w.record.Return();w.record=urex.Record{}"},
		{ownsReceipt, "if err:=w.receipt.Return();err==urex.ErrWouldBlock{return err};w.receipt=urex.Receipt{}"},
	} {
		var labels []string
		for pc, kind := range states {
			if kind == clause.kind {
				labels = append(labels, strconv.Itoa(pc))
			}
		}
		if len(labels) > 0 {
			f("case %s: %s\n", strings.Join(labels, ", "), clause.body)
		}
	}
	f("};w.pc=256;return w.err\n}\n")
	return format.Source(b.Bytes())
}

func main() {
	in := flag.String("in", "", "finite workflow JSON")
	out := flag.String("out", "", "Go output file")
	check := flag.String("check", "", "recognize an existing Go file instead of emitting")
	flag.Parse()
	if *in == "" || (*out == "") == (*check == "") || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: urex-workflow -in FILE.json {-out FILE.go | -check FILE.go}")
		os.Exit(2)
	}
	b, err := os.ReadFile(*in)
	if err != nil {
		fail(err)
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var p program
	if err = d.Decode(&p); err != nil {
		fail(err)
	}
	if err = d.Decode(new(any)); err != io.EOF {
		fail(fmt.Errorf("expected exactly one workflow"))
	}
	graphHash := sha256.Sum256(b)
	if *check != "" {
		b, err = os.ReadFile(*check)
	} else {
		b, err = emit(p)
	}
	if err != nil {
		fail(err)
	}
	if err = recognize(p, b); err != nil {
		fail(err)
	}
	if *check != "" {
		fmt.Printf("recognized workflow-v1: graph=%x go=%x nodes=%d\n", graphHash, sha256.Sum256(b), len(p.Nodes))
		return
	}
	if err = os.WriteFile(*out, b, 0644); err != nil {
		fail(err)
	}
}
func fail(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
