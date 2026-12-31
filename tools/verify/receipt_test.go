// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestControlProgram(t *testing.T) {
	imports := "import Init\n"
	proof := "\nnamespace Control\ntheorem held : True := by\n  exact\n\n    True.intro\n"
	target := proof + "def unused : Nat := 0\nend Control\n"
	lastProof := "\nnamespace Later\ntheorem last : True := by trivial\n"
	later := lastProof + "end Later\n"
	sections := []string{imports, target, later}
	changed := "import Init\ndef added := 1\n"
	withHelper := "\nnamespace Control\ntheorem held : True := helper\nwhere\n  helper : True := True.intro\nend Control\n"
	for _, tc := range []struct {
		name, verdict string
		sections      []string
		want          string
		first, last   int
	}{
		{"multiline target", "held", sections, "import ReceiptPart1\n" + proof, 4, 7},
		{"single-line target", "last", sections, "import ReceiptPart2\n" + later, 4, 4},
		{"earlier change", "last", []string{changed, target, later}, changed + target + later, 13, 13},
		{"changed target", "held", []string{imports, strings.ReplaceAll(target, "True", "False"), later},
			"import ReceiptPart1\n" + strings.ReplaceAll(proof, "True", "False"), 4, 7},
		{"where continuation", "held", []string{imports, withHelper, later}, "import ReceiptPart1\n" + withHelper, 4, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			program, first, last := controlProgram(sections, tc.sections, tc.verdict)
			if program != tc.want || first != tc.first || last != tc.last {
				t.Fatalf("got %q at %d–%d, want %q at %d–%d", program, first, last, tc.want, tc.first, tc.last)
			}
		})
	}
}

func TestControlRejection(t *testing.T) {
	const path = "Draft.lean"
	const proof = "Draft.lean:11:7: error: Tactic `decide` proved that the proposition\n  extent 8193 1 = 1\nis false"
	for _, tc := range []struct {
		name, log string
		exit      int
		want      bool
	}{
		{"target", proof, 1, true},
		{"other theorem", strings.Replace(proof, ":11:", ":12:", 1), 1, false},
		{"other file", strings.Replace(proof, path, "Other.lean", 1), 1, false},
		{"recursion limit", "Draft.lean:10:7: error: maximum recursion depth has been reached", 1, false},
		{"resource limit and proof elsewhere", "Draft.lean:10:7: error: maximum recursion depth has been reached\nDraft.lean:9:3: error: unsolved goals", 1, false},
		{"quoted error in info", "Draft.lean:11:7: info: example: error: unsolved goals\nDraft.lean:12:7: error: unsolved goals", 1, false},
		{"warning as error", "Draft.lean:11:7: error: This simp argument is unused:", 1, false},
		{"successful exit", proof, 0, false},
		{"interrupted", proof, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := rejectsControl(path, 10, 11, tc.exit, tc.log); got != tc.want {
				t.Fatalf("rejectsControl = %t, want %t", got, tc.want)
			}
		})
	}
}

func copyProofSources(t *testing.T, files []string, target string, edit func(string) string) (string, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	hashes := make(map[string]string)
	for _, name := range files {
		b, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatal(err)
		}
		if name == target {
			b = []byte(edit(string(b)))
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
		hashes["urex/"+name] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	return dir, hashes
}

func TestFramedSourceReportsBothEndpointChecks(t *testing.T) {
	dir, hashes := copyProofSources(t, framedFiles, "policy.go", func(src string) string {
		const refusal = " {\n\t\treturn nil, false"
		src = strings.Replace(src, "!p.state.live(e)"+refusal, "p.state.lookup(e) == nil"+refusal, 1)
		return strings.Replace(src, "e.owner.live(e)", "e.owner.lookup(e) != nil", 1)
	})
	_, err := framedSource(dir, hashes)
	if err == nil {
		t.Fatal("accepted lookup without liveness checks")
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "*Policy[S].Local differs") || !strings.HasPrefix(lines[1], "*Runtime.Endpoint differs") {
		t.Fatalf("expected both changed declarations in name order, got %v", err)
	}
}

func TestReceiptSource(t *testing.T) {
	const guard = "if !x.result.Done || !x.result.Released {\n\t\treturn ErrWouldBlock\n\t}"
	const reclaim = guard + "\n\td.owner.returnRecord(c, d.slot)"
	const recordCheck = "!_generation || !_phase"
	valid := receiptProgram{".queued", ".receipt", "(.either (.neg .done) (.neg .released))", true, ".subtract", claimProgram{}, recordCheck}
	tests := []struct {
		name, file, before, after string
		want                      receiptProgram // A zero value expects rejection by the recognizer.
	}{
		{name: "current", want: valid},
		{name: "dropped debit", file: "policy_budget.go", before: "*used = used.sub(c.amount)", after: "*used = used.add(Resources{})",
			want: receiptProgram{valid.observeFrom, valid.returnPhase, valid.refusal, true, ".keep", claimProgram{}, recordCheck}},
		{name: "wrong class", file: "policy_budget.go", before: "free, used = &p.controlFree, &p.controlUsed", after: "free, used = &p.ordinaryFree, &p.used"},
		{name: "ordinary booking through control entry", file: "policy.go", before: "return p.state.reserve(e, amount, true)", after: "return p.state.reserve(e, amount, false)"},
		{name: "wrong coordinate", file: "policy_budget.go", before: "r.Spans - s.Spans", after: "r.Spans - s.Requests"},
		{name: "wrong resident debit", file: "policy_budget.go", before: "p.slots[e.slot].claims--", after: "p.slots[0].claims--"},
		{name: "early guard", file: "native.go", before: "!x.result.Done || !x.result.Released", after: "!x.result.Done",
			want: receiptProgram{".queued", ".receipt", "(.neg .done)", true, ".subtract", claimProgram{}, recordCheck}},
		{name: "missing return", file: "native.go", before: reclaim, after: guard,
			want: receiptProgram{".queued", ".receipt", valid.refusal, false, ".subtract", claimProgram{}, recordCheck}},
		{name: "early observation", file: "native.go", before: "x.phase < frameQueued", after: "x.phase < frameSealed",
			want: receiptProgram{".sealed", ".receipt", valid.refusal, true, ".subtract", claimProgram{}, recordCheck}},
		{name: "return phase", file: "native.go", before: "c, x := d.lookup(frameReceipt)", after: "c, x := d.lookup(frameQueued)",
			want: receiptProgram{".queued", ".queued", valid.refusal, true, ".subtract", claimProgram{}, recordCheck}},
		{name: "wrong slot", file: "native.go", before: reclaim, after: guard + "\n\td.owner.returnRecord(c, 0)"},
		{name: "stale generation", file: "policy_state.go", before: "s.generation != e.generation || !s.life.reserved()", after: "!s.life.reserved()"},
		{name: "returned ticket", file: "native.go", before: "_ = charge.Return()\n}", after: "_ = r.charge.Return()\n}"},
		{name: "different payload", file: "native.go", before: "return x.result, true", after: "return SendResult{}, true"},
		{name: "phase order", file: "native.go", before: "frameSealed\n\tframeQueued", after: "frameQueued\n\tframeSealed"},
		{name: "effectful guard", file: "native.go", before: "!x.result.Done || !x.result.Released", after: "canReturn(x)"},
		{name: "endpoint representation", file: "policy.go", before: "type Endpoint struct {", after: "type Endpoint struct {\n\tother int"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir, hashes := copyProofSources(t, receiptFiles, tc.file, func(src string) string {
				if strings.Count(src, tc.before) != 1 {
					t.Fatalf("expected one mutation site in %s", tc.file)
				}
				return strings.Replace(src, tc.before, tc.after, 1)
			})
			p, err := receiptSource(dir, hashes)
			if tc.want == (receiptProgram{}) {
				if err == nil {
					t.Fatal("recognized changed receipt syntax")
				}
				return
			}
			if err != nil || p != tc.want {
				t.Fatalf("got %+v, %v; want %+v", p, err, tc.want)
			}
			if tc.name == "current" {
				delete(hashes, "urex/native.go")
				if _, err := receiptSource(dir, hashes); err == nil {
					t.Fatal("accepted source missing from the input manifest")
				}
			}
		})
	}
}
