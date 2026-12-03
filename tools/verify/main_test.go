// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStateLimitControl(t *testing.T) {
	const limit = 1
	valid := checkerResult{Status: "not_checked", States: limit, Error: "state bound 1 exhausted"}
	if !valid.hitStateLimit(2, limit) {
		t.Fatal("rejected the expected state limit")
	}
	complete, wrongError, wrongCount := valid, valid, valid
	complete.Complete = true
	wrongError.Error = "step bound exhausted"
	wrongCount.States = 0
	for _, other := range []checkerResult{complete, wrongError, wrongCount} {
		if other.hitStateLimit(2, limit) {
			t.Fatalf("accepted a different checker result: %+v", other)
		}
	}
	if valid.hitStateLimit(0, limit) || valid.hitStateLimit(2, limit+1) {
		t.Fatal("accepted a different exit code or state limit")
	}
}

func TestAcceptRequiredProperties(t *testing.T) {
	for _, fixture := range cases {
		if fixture.Violation != "" {
			continue
		}
		t.Run(fixture.Name, func(t *testing.T) {
			checked := strings.Fields(fixture.Properties)
			report := checkerResult{Status: "ok", Complete: true, Checked: slices.Clone(checked)}
			slices.Reverse(report.Checked)
			before := slices.Clone(report.Checked)
			if err := fixture.accept(report, 0); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(report.Checked, before) {
				t.Fatal("acceptance reordered the reported evidence")
			}
			for i, property := range checked {
				t.Run("missing/"+property, func(t *testing.T) {
					report.Checked = slices.Delete(slices.Clone(checked), i, i+1)
					if err := fixture.accept(report, 0); err == nil {
						t.Fatal("accepted a weakened property set")
					}
				})
			}
			for name, properties := range map[string][]string{
				"empty":       nil,
				"extra":       append(slices.Clone(checked), "OtherProperty"),
				"duplicate":   append(slices.Clone(checked), checked[0]),
				"substituted": append(slices.Clone(checked[1:]), checked[1]),
			} {
				t.Run(name, func(t *testing.T) {
					report.Checked = properties
					if err := fixture.accept(report, 0); err == nil {
						t.Fatal("accepted mismatched properties")
					}
				})
			}
		})
	}
}

func TestRejectUnsuccessfulPositive(t *testing.T) {
	fixture := cases[0]
	for _, test := range []struct {
		name, status string
		complete     bool
		code         int
	}{
		{"incomplete", "ok", false, 0},
		{"not-checked", "not_checked", true, 0},
		{"violation", "violation", true, 0},
		{"failed-exit", "ok", true, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			report := checkerResult{Status: test.status, Complete: test.complete, Checked: strings.Fields(fixture.Properties)}
			if err := fixture.accept(report, test.code); err == nil {
				t.Fatal("accepted unsuccessful exploration")
			}
		})
	}
}

func TestAcceptExpectedCounterexamples(t *testing.T) {
	for _, fixture := range cases {
		if fixture.Violation == "" {
			continue
		}
		t.Run(fixture.Name, func(t *testing.T) {
			var original checkerResult
			if err := json.Unmarshal([]byte(`{"Status":"violation","Complete":true,"Counterexample":{"Stem":[{}],"Cycle":[{},{}]}}`), &original); err != nil {
				t.Fatal(err)
			}
			original.Counterexample.Property = fixture.Violation
			original.Counterexample.Kind = fixture.Kind
			if err := fixture.accept(original, 1); err != nil {
				t.Fatal(err)
			}
			if err := fixture.accept(original, 0); err == nil {
				t.Fatal("accepted a counterexample with a successful exit")
			}
			mutations := map[string]func(*checkerResult){
				"incomplete":     func(r *checkerResult) { r.Complete = false },
				"wrong-status":   func(r *checkerResult) { r.Status = "ok" },
				"missing":        func(r *checkerResult) { r.Counterexample = nil },
				"wrong-property": func(r *checkerResult) { r.Counterexample.Property = "OtherProperty" },
				"missing-kind":   func(r *checkerResult) { r.Counterexample.Kind = "" },
				"wrong-kind": func(r *checkerResult) {
					r.Counterexample.Kind = "safety"
					if fixture.Kind == "safety" {
						r.Counterexample.Kind = "liveness"
					}
				},
				"missing-stem": func(r *checkerResult) { r.Counterexample.Stem = nil },
			}
			if fixture.Kind == "liveness" {
				mutations["missing-cycle"] = func(r *checkerResult) { r.Counterexample.Cycle = nil }
				mutations["short-cycle"] = func(r *checkerResult) { r.Counterexample.Cycle = r.Counterexample.Cycle[:1] }
			}
			for name, mutate := range mutations {
				t.Run(name, func(t *testing.T) {
					report, counterexample := original, *original.Counterexample
					report.Counterexample = &counterexample
					mutate(&report)
					if err := fixture.accept(report, 1); err == nil {
						t.Fatal("accepted an invalid negative control")
					}
				})
			}
		})
	}
}

func TestInputsBindSelectedProofs(t *testing.T) {
	root := t.TempDir()
	spec := filepath.Join(root, "urex", "spec")
	proofs := filepath.Join(root, ".selected-proofs")
	tempo := filepath.Join(root, "tempo")
	for _, dir := range []string{spec, proofs, filepath.Join(proofs, ".lake"), filepath.Join(tempo, "tools/check"), filepath.Join(tempo, "proofs")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, local := range []string{filepath.Join(proofs, ".lake", "build"), filepath.Join(proofs, ".env")} {
		if err := os.WriteFile(local, []byte("local fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, source := range []string{"first proof", "revised proof"} {
		if err := os.WriteFile(filepath.Join(proofs, "Urex.lean"), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		roots, hashes := inputs(filepath.Join(root, "urex"), spec, proofs, tempo)
		if roots["urex-proofs"] != proofs {
			t.Fatalf("selected root missing: %v", roots)
		}
		if hashes["urex-proofs/Urex.lean"] != fmt.Sprintf("%x", sha256.Sum256([]byte(source))) {
			t.Fatal("selected proof source is not bound to the evidence")
		}
		if len(hashes) != 1 {
			t.Fatalf("unexpected inputs: %v", hashes)
		}
	}
}

func TestInputsKeepSourceWithExternalSpec(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "checkout")
	spec := filepath.Join(root, "alternative", "spec")
	proofs := filepath.Join(root, "proofs")
	tempo := filepath.Join(root, "tempo")
	for _, dir := range []string{source, spec, proofs, filepath.Join(tempo, "tools/check"), filepath.Join(tempo, "proofs")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	contract := []byte("INVARIANT NoEarlyRelease\n")
	if err := os.WriteFile(filepath.Join(spec, "Safety.cfg"), contract, 0600); err != nil {
		t.Fatal(err)
	}
	for _, implementation := range []string{"first implementation", "revised implementation"} {
		if err := os.WriteFile(filepath.Join(source, "runtime.go"), []byte(implementation), 0600); err != nil {
			t.Fatal(err)
		}
		roots, hashes := inputs(source, spec, proofs, tempo)
		if roots["urex"] != source || roots["spec"] != spec {
			t.Fatalf("selected roots changed: %v", roots)
		}
		if hashes["urex/runtime.go"] != fmt.Sprintf("%x", sha256.Sum256([]byte(implementation))) {
			t.Fatal("implementation source is not bound to the evidence")
		}
		if hashes["spec/Safety.cfg"] != fmt.Sprintf("%x", sha256.Sum256(contract)) {
			t.Fatal("selected specification is not bound to the evidence")
		}
		if len(hashes) != 2 {
			t.Fatalf("unexpected inputs: %v", hashes)
		}
	}
}
