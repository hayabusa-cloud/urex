// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

// Command urex-verify checks the execution models, receipt source and finite contracts.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type checkCase struct {
	Name, Module, Properties, Violation, Kind string
}

const lifetimeInvariants = "TypeOK NoEarlyRelease RejectedHasNoDebt CancelNeedsTarget RetiredSettled ExactIncarnation"

// Required properties are independent of the configurations they protect.
var cases = []checkCase{
	{"Safety", "Lifetime", lifetimeInvariants, "", ""},
	{"Progress", "Lifetime", lifetimeInvariants + " RetireFirst RetireSecond", "", ""},
	{"SilentPeer", "Lifetime", lifetimeInvariants + " RetireFirst RetireSecond", "", ""},
	{"EarlyRelease", "Lifetime", "", "NoEarlyRelease", "safety"},
	{"NoControlReserve", "Lifetime", "", "RetireFirst", "liveness"},
	{"NoHostService", "Lifetime", "", "RetireFirst", "liveness"},
	{"NoLoanReturn", "Lifetime", "", "RetireFirst", "liveness"},
	{"ReachAccepted", "Lifetime", "", "NoAccepted", "safety"},
	{"ReachLoan", "Lifetime", "", "NoLoan", "safety"},
	{"ReachStop", "Lifetime", "", "NoStop", "safety"},
	{"ReachRetired", "Lifetime", "", "NoRetired", "safety"},
	{"Assembly", "Assembly", "OutstandingCharged CompletionReserved BackingEnvelope QueueBound", "", ""},
	{"NoEndReservation", "Assembly", "", "CompletionReserved", "safety"},
	{"ReturnOnTake", "Assembly", "", "OutstandingCharged", "safety"},
	{"InputEnd", "InputEnd", "ExplicitEndDiscards ConsumerOwned Conservation RetiredSettled EndedCloses ReturnAllowsRetire", "", ""},
	{"NoDiscardAfterEOF", "InputEnd", "", "ExplicitEndDiscards", "safety"},
	{"DropHeldOnEnd", "InputEnd", "", "ConsumerOwned", "safety"},
	{"Composition", "Composition", "Exclusive OrderedGuard", "", ""},
	{"StaleGuard", "Composition", "", "Exclusive", "safety"},
	{"ReorderedGuard", "Composition", "", "OrderedGuard", "safety"},
	{"Observation", "Observation", "Bounded CleanupIndependent", "", ""},
	{"BlockingExport", "Observation", "", "CleanupIndependent", "liveness"},
}

type checkerResult struct {
	Status              string
	Error               string
	Complete            bool
	States, Transitions int
	Checked             []string
	Counterexample      *struct {
		Property, Kind string
		Stem, Cycle    []json.RawMessage
	}
}

func (r checkerResult) hitStateLimit(code, limit int) bool {
	return code == 2 && r.Status == "not_checked" && !r.Complete &&
		r.States == limit && r.Error == fmt.Sprintf("state bound %d exhausted", limit)
}

type evidence struct {
	Name, Status, Property, Kind, Certificate string
	Checked                                   []string
	States, Transitions                       int
}

func (f checkCase) accept(r checkerResult, code int) error {
	if !r.Complete {
		return fmt.Errorf("%s: incomplete exploration", f.Name)
	}
	if f.Violation != "" {
		ce := r.Counterexample
		if code != 1 || r.Status != "violation" || ce == nil || ce.Property != f.Violation || ce.Kind != f.Kind || len(ce.Stem) == 0 {
			return fmt.Errorf("%s: expected %s counterexample to %s", f.Name, f.Kind, f.Violation)
		}
		if f.Kind == "liveness" && len(ce.Cycle) < 2 {
			return fmt.Errorf("%s: missing recurring cycle", f.Name)
		}
		return nil
	}
	if code != 0 || r.Status != "ok" {
		return fmt.Errorf("%s: check failed", f.Name)
	}
	want, got := strings.Fields(f.Properties), slices.Clone(r.Checked)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		return fmt.Errorf("%s: checked properties %v; require %v", f.Name, r.Checked, want)
	}
	return nil
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func writeJSON(path string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	must(err)
	must(os.WriteFile(path, append(b, '\n'), 0600))
}

func run(dir, name string, args ...string) ([]byte, []byte, int) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local", "GOFLAGS=")
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	err := c.Run()
	if ctx.Err() != nil {
		panic(fmt.Errorf("%s: %w", name, ctx.Err()))
	}
	code := 0
	if err != nil {
		var e *exec.ExitError
		if !errors.As(err, &e) {
			panic(err)
		}
		code = e.ExitCode()
	}
	return stdout.Bytes(), stderr.Bytes(), code
}

func inventory(root, label string, hashes map[string]string) {
	must(filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != root && strings.HasPrefix(e.Name(), ".") {
			if e.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if e.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		hashes[filepath.ToSlash(filepath.Join(label, rel))] = fmt.Sprintf("%x", sha256.Sum256(b))
		return nil
	}))
}

func inputs(source, spec, proofs, tempo string) (roots, hashes map[string]string) {
	roots = map[string]string{
		"spec": spec, "urex": source, "urex-proofs": proofs,
		"tempo-check":  filepath.Join(tempo, "tools/check"),
		"tempo-proofs": filepath.Join(tempo, "proofs"),
	}
	hashes = make(map[string]string)
	for label, root := range roots {
		inventory(root, label, hashes)
	}
	return roots, hashes
}

func main() {
	tempo := flag.String("tempo", "", "explicit tempo source checkout (checker and proof library)")
	source := flag.String("source", "../..", "urex source checkout for receipt verification and the evidence manifest")
	spec := flag.String("spec", "../../spec", "urex contract directory")
	proofs := flag.String("proofs", "../../proofs", "urex parameterized proof directory")
	out := flag.String("out", "", "fresh evidence directory; must not exist")
	flag.Parse()
	if *tempo == "" || *out == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: urex-verify -tempo PATH -out FRESH-DIRECTORY [-source PATH] [-spec PATH] [-proofs PATH]")
		os.Exit(2)
	}
	for _, p := range []*string{tempo, source, spec, proofs, out} {
		var err error
		*p, err = filepath.Abs(*p)
		must(err)
	}
	must(os.Mkdir(*out, 0700))
	roots, hashes := inputs(*source, *spec, *proofs, *tempo)
	codec, err := selectedCodec(*source, roots, hashes)
	must(err)
	writeJSON(filepath.Join(*out, "inputs.json"), hashes)
	writeJSON(filepath.Join(*out, "profile.json"), map[string]any{
		"sourceRoots": roots,
		"toolGo":      runtime.Version(), "maxStates": 20000, "maxTransitions": 200000,
		"maxValues": 10000, "maxSteps": 100000000, "commandTimeoutSeconds": 120,
	})
	b, stderr, code := run(*proofs, "sh", "./run.sh")
	must(os.WriteFile(filepath.Join(*out, "urex-proofs.txt"), append(b, stderr...), 0600))
	if code != 0 {
		panic("urex proof build failed; see urex-proofs.txt")
	}
	b, stderr, code = run(*proofs, "sh", "./run.sh", "lake", "env", "lean", "-DwarningAsError=true", "Audit.lean")
	must(os.WriteFile(filepath.Join(*out, "urex-axioms.txt"), append(b, stderr...), 0600))
	if code != 0 {
		panic("urex axiom audit failed; see urex-axioms.txt")
	}
	checkReceipt(*source, *proofs, *out, hashes, codec)
	checker := filepath.Join(*out, "tempo-check")
	b, stderr, code = run(filepath.Join(*tempo, "tools/check"), "go", "build", "-buildvcs=false", "-o", checker, ".")
	must(os.WriteFile(filepath.Join(*out, "build.txt"), append(b, stderr...), 0600))
	if code != 0 {
		panic("checker build failed; see build.txt")
	}
	b, stderr, code = run(filepath.Join(*tempo, "proofs"), "./run.sh")
	must(os.WriteFile(filepath.Join(*out, "library.txt"), append(b, stderr...), 0600))
	if code != 0 {
		panic("proof library failed; see library.txt")
	}
	var results []evidence
	for _, fixture := range cases {
		args := []string{"-max-states", "20000", "-max-transitions", "200000", "-max-values", "10000", "-max-steps", "100000000",
			"-config", filepath.Join(*spec, fixture.Name+".cfg")}
		proof := ""
		if fixture.Violation == "" {
			proof = filepath.Join(*out, fixture.Name+".lean")
			args = append(args, "-proof", proof)
		}
		args = append(args, filepath.Join(*spec, fixture.Module+".tla"))
		b, stderr, code = run(*out, checker, args...)
		must(os.WriteFile(filepath.Join(*out, fixture.Name+".json"), b, 0600))
		must(os.WriteFile(filepath.Join(*out, fixture.Name+".stderr"), stderr, 0600))
		var result checkerResult
		must(json.Unmarshal(b, &result))
		must(fixture.accept(result, code))
		if fixture.Violation == "" {
			b, stderr, code = run(filepath.Join(*tempo, "proofs"), "./run.sh", "lake", "env", "lean", "-DwarningAsError=true", proof)
			must(os.WriteFile(filepath.Join(*out, fixture.Name+"-lean.txt"), append(b, stderr...), 0600))
			if code != 0 {
				panic(fixture.Name + ": certificate failed")
			}
		}
		certificate := ""
		if proof != "" {
			certificate = filepath.Base(proof)
		}
		results = append(results, evidence{
			Name: fixture.Name, Status: result.Status, Property: fixture.Violation,
			Kind: fixture.Kind, Certificate: certificate, Checked: result.Checked,
			States: result.States, Transitions: result.Transitions,
		})
		writeJSON(filepath.Join(*out, "results.json"), results)
		fmt.Println(fixture.Name + ": accepted")
	}
	// An incomplete run must never be interpreted as successful verification.
	const limit = 1
	b, _, code = run(*out, checker, "-max-states", strconv.Itoa(limit), "-config", filepath.Join(*spec, "Safety.cfg"), filepath.Join(*spec, "Lifetime.tla"))
	must(os.WriteFile(filepath.Join(*out, "limit.json"), b, 0600))
	var limited checkerResult
	must(json.Unmarshal(b, &limited))
	if !limited.hitStateLimit(code, limit) {
		panic(fmt.Errorf("limit control: expected bound %d exhausted; exit %d, status %q, complete %t, states %d",
			limit, code, limited.Status, limited.Complete, limited.States))
	}
	fmt.Println("limit control: accepted")
}
