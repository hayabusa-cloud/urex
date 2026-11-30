// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func workflowFixture(t *testing.T) (program, string) {
	t.Helper()
	b, err := os.ReadFile("../../examples/workflow/echo.json")
	if err != nil {
		t.Fatal(err)
	}
	var p program
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile("../../examples/workflow/echo.go")
	if err != nil {
		t.Fatal(err)
	}
	return p, string(b)
}

func TestRecognizeStoredWorkflow(t *testing.T) {
	p, source := workflowFixture(t)
	for _, candidate := range []string{source,
		strings.Replace(source, "<= 8192", "<= 0x2000 /* static bound */", 1),
		strings.ReplaceAll(source, "\t", "    "),
	} {
		if err := recognize(p, []byte(candidate)); err != nil {
			t.Fatal(err)
		}
	}
	// The checker must recover operands from the candidate, not trust the
	// source graph or regenerate the same text and compare it with itself.
	p.Nodes[1].Max = new(8191)
	if err := recognize(p, []byte(source)); err == nil {
		t.Fatal("accepted a different graph")
	}
}

func TestRecognizeRejectsSemanticMutations(t *testing.T) {
	p, source := workflowFixture(t)
	for _, tt := range []struct{ name, old, replacement string }{
		{"terminal", "w.pc == 256", "w.pc == 255"},
		{"stop-order", "if w.stopping {", "if false {"},
		{"guard", "p.Check(e, urex.ResumeFrontier)", "p.Check(e, urex.AdmissionFrontier)"},
		{"guard-error", "if err := p.Check(e, urex.ResumeFrontier); err != nil", "if err := p.Check(e, urex.ResumeFrontier); err == nil"},
		{"receive-edge", "w.pc = 1", "w.pc = 2"},
		{"eof-edge", "w.pc = 5", "w.pc = 6"},
		{"length", "<= 8192", "< 8192"},
		{"branch-edge", "w.pc = 6", "w.pc = 2"},
		{"copy", "copy(dst[offset:], src)", "copy(src, dst[offset:])"},
		{"borrow", "f.Borrow(e, w.message.Len())", "f.Borrow(e, 0)"},
		{"commit", "d.Commit(w.message.Len())", "d.Commit(0)"},
		{"message-return", "_ = w.message.Return()", "_ = w.message.Len()"},
		{"record-consume", "w.record = urex.Record{}", "w.record = w.record"},
		{"receipt-release", "!s.Done || !s.Released", "!s.Done"},
		{"receipt-error", "if s.Err != nil", "if s.Err == nil"},
		{"end-direction", "f.End(e, urex.Output)", "f.End(e, urex.Input)"},
		{"abort-endpoint", "f.Abort(e)", "f.Abort(urex.Endpoint{})"},
		{"cleanup-wait", "err := w.receipt.Return(); err == urex.ErrWouldBlock", "err := w.receipt.Return(); err != urex.ErrWouldBlock"},
		{"extra-case", "switch w.pc {", "switch w.pc {\ncase 99: return nil"},
		{"extra-call", "q, err := f.Inbox(e)", "f.Abort(e); q, err := f.Inbox(e)"},
		{"extra-field", "pc       uint16", "extra int; pc uint16"},
		{"receiver", "func (w *Echo) Step", "func (other *Echo) Step"},
		{"signature", "urex.Policy[int]", "urex.Policy[bool]"},
		{"import-alias", "import \"io\"", "import io \"example.invalid/io\""},
		{"import-shadow", "import \"io\"", "import io \"code.hybscloud.com/urex\""},
		{"build", "//go:build linux", "//go:build windows"},
		{"directive", "//go:build linux", "//go:build linux\n//go:linkname copy other"},
		{"package", "package workflow", "package other"},
		{"helper", "package workflow", "package workflow\nfunc init() { panic(1) }"},
		{"builtin-shadow", "package workflow", "package workflow\nvar copy = evil"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(source, tt.old) {
				t.Fatalf("missing mutation site %q", tt.old)
			}
			candidate := strings.Replace(source, tt.old, tt.replacement, 1)
			if err := recognize(p, []byte(candidate)); err == nil {
				t.Fatal("accepted mutated implementation")
			}
		})
	}
}

func TestRecognizeSelectedLayouts(t *testing.T) {
	for _, local := range []string{"int", "uint64", "bool"} {
		for _, graph := range []string{
			`[{"op":"end"}]`,
			`[{"op":"abort"}]`,
			`[{"op":"receive","next":1,"eof":2},{"op":"abort"},{"op":"end"}]`,
			`[{"op":"receive","next":1,"eof":3},{"op":"build","next":2},{"op":"abort"},{"op":"end"}]`,
			`[{"op":"receive","next":1,"eof":4},{"op":"build","next":2},{"op":"send","next":3},{"op":"abort"},{"op":"end"}]`,
		} {
			p := program{Package: "example", Name: "Task", Local: local}
			if err := json.Unmarshal([]byte(graph), &p.Nodes); err != nil {
				t.Fatal(err)
			}
			b, err := emit(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := recognize(p, b); err != nil {
				t.Fatalf("%s %s: %v", local, graph, err)
			}
		}
	}
}

func TestRecognizeCleanupGroups(t *testing.T) {
	p, source := workflowFixture(t)
	const labels = "case 1, 2, 6:"
	const body = "\n\t\t_ = w.message.Return()\n\t\tw.message = urex.Message{}"
	if strings.Count(source, labels+body) != 1 {
		t.Fatal("expected one shared Message cleanup for the echo graph")
	}
	for _, tt := range []struct {
		name, replacement string
		accepted          bool
	}{
		{"split", "case 1:" + body + "\n\tcase 2:" + body + "\n\tcase 6:", true},
		{"partial-group", "case 6:" + body + "\n\tcase 0x2, 1:", true},
		{"missing", "case 1, 2:", false},
		{"duplicate", "case 1, 2, 0x1, 6:", false},
		{"duplicate-across-arms", "case 1:" + body + "\n\tcase 2, 6, 0x1:", false},
		{"empty-owner", "case 1, 2, 6, 0:", false},
		{"extra", "case 1, 2, 6, 99:", false},
		{"default", "default:", false},
		{"expression", "case 1, 2, int(w.pc):", false},
		{"fallthrough", "case 1: fallthrough\n\tcase 2, 6:", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			changed := strings.Replace(source, labels, tt.replacement, 1)
			if err := recognize(p, []byte(changed)); (err == nil) != tt.accepted {
				t.Fatalf("want accepted = %t, got error %v", tt.accepted, err)
			}
		})
	}
	// Keep every label present exactly once while swapping a Message and Record.
	start, cleanup, ok := strings.Cut(source, "func (w *Echo) retire()")
	if !ok {
		t.Fatal("missing retire method")
	}
	mixed := strings.NewReplacer(labels, "case 1, 2, 3:", "case 3:", "case 6:").Replace(cleanup)
	if err := recognize(p, []byte(start+"func (w *Echo) retire()"+mixed)); err == nil {
		t.Fatal("accepted the wrong cleanup body for two counters")
	}
}

func TestRecognizeSeparateOrdinaryInstructions(t *testing.T) {
	p := program{Package: "example", Name: "Task", Local: "int", Nodes: []node{
		{Op: "receive", Next: new(1), EOF: new(4)},
		{Op: "length", Max: new(8), Next: new(2), Else: new(3)},
		{Op: "abort"}, {Op: "abort"}, {Op: "end"},
	}}
	b, err := emit(p)
	if err != nil {
		t.Fatal(err)
	}
	const adjacent = "case 2:\n\t\treturn w.stop(f, e, urex.ErrClosed)\n\tcase 3:"
	if !strings.Contains(string(b), adjacent) {
		t.Fatal("expected two identical ordinary abort instructions")
	}
	grouped := strings.Replace(string(b), adjacent, "case 2, 3:", 1)
	if err := recognize(p, []byte(grouped)); err == nil {
		t.Fatal("accepted grouped ordinary instructions")
	}
}

func TestRecognizeProgramCounterBoundary(t *testing.T) {
	p := program{Package: "example", Name: "Boundary", Local: "uint64", Nodes: make([]node, 256)}
	p.Nodes[0] = node{Op: "receive", Next: new(1), EOF: new(255)}
	for i := 1; i <= 250; i++ {
		p.Nodes[i] = node{Op: "length", Max: new(16384), Next: new(i + 1), Else: new(i + 1)}
	}
	p.Nodes[251] = node{Op: "build", Next: new(252)}
	p.Nodes[252] = node{Op: "send", Next: new(253)}
	p.Nodes[253] = node{Op: "receipt", Next: new(254)}
	p.Nodes[254], p.Nodes[255] = node{Op: "abort"}, node{Op: "end"}
	b, err := emit(p)
	if err != nil {
		t.Fatal(err)
	}
	_, cleanup, ok := strings.Cut(string(b), "func (w *Boundary) retire()")
	if !ok || strings.Count(cleanup, "\n\tcase ") != 3 {
		t.Fatal("expected one cleanup case per held resource kind")
	}
	if err := recognize(p, b); err != nil {
		t.Fatal(err)
	}
	p.Nodes = append(p.Nodes, node{Op: "end"})
	if err := recognize(p, b); err == nil {
		t.Fatal("accepted a node colliding with the terminal sentinel")
	}
}
