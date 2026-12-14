// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed receipt_shape.go.txt
var receiptShape string

var receiptFiles = []string{"native.go", "policy.go", "policy_state.go", "policy_budget.go", "runtime.go"}

type receiptProgram struct {
	observeFrom, returnPhase, refusal string
	reclaim                           bool
	debit                             string
	claims                            claimProgram
	recordReject                      string
}

// A fresh file set strips source positions from a parsed expression or declaration.
func syntax(node ast.Node) string {
	var b bytes.Buffer
	must(format.Node(&b, token.NewFileSet(), node))
	return b.String()
}

// Only fields accessed by the checked methods are projected from backing storage.
// Endpoint is compared as a whole value in Go, so its complete declaration is checked.
func receiptDeclarations(nodes map[string]ast.Node, file *ast.File) error {
	if file.Name.Name != "urex" {
		return fmt.Errorf("expected package urex, found %s", file.Name)
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv != nil {
				nodes[syntax(d.Recv.List[0].Type)+"."+d.Name.Name] = d
			}
		case *ast.GenDecl:
			for _, item := range d.Specs {
				switch s := item.(type) {
				case *ast.TypeSpec:
					switch s.Name.Name {
					case "Framed", "Runtime", "RuntimeOptions", "Policy", "framedConn", "connSendState", "frameRecord", "messageRecord", "policyState", "policySlot":
						if fields, ok := s.Type.(*ast.StructType); ok && !s.Assign.IsValid() {
							for _, field := range fields.Fields.List {
								for _, name := range field.Names {
									nodes[s.Name.Name+"."+name.Name] = field.Type
								}
							}
						}
					default:
						nodes["type "+s.Name.Name] = s
					}
				case *ast.ValueSpec:
					if d.Tok == token.CONST {
						for _, name := range s.Names {
							nodes["const "+name.Name] = d
						}
					}
				}
			}
		}
	}
	return nil
}

func receiptPhase(e ast.Expr) (string, error) {
	switch syntax(e) {
	case "frameDraft":
		return ".draft", nil
	case "frameSealed":
		return ".sealed", nil
	case "frameQueued":
		return ".queued", nil
	case "frameReceipt":
		return ".receipt", nil
	case "0":
		return ".vacant", nil
	}
	return "", fmt.Errorf("unsupported receipt phase %s", syntax(e))
}

// Both leaves are side-effect-free reads of the selected record on its sole owner.
func receiptGuard(e ast.Expr) (string, error) {
	switch n := e.(type) {
	case *ast.ParenExpr:
		return receiptGuard(n.X)
	case *ast.SelectorExpr:
		switch syntax(n) {
		case "x.result.Done":
			return ".done", nil
		case "x.result.Released":
			return ".released", nil
		}
	case *ast.UnaryExpr:
		if n.Op == token.NOT {
			arg, err := receiptGuard(n.X)
			return "(.neg " + arg + ")", err
		}
	case *ast.BinaryExpr:
		if n.Op == token.LAND || n.Op == token.LOR {
			a, err := receiptGuard(n.X)
			if err != nil {
				return "", err
			}
			b, err := receiptGuard(n.Y)
			op := ".both"
			if n.Op == token.LOR {
				op = ".either"
			}
			return fmt.Sprintf("(%s %s %s)", op, a, b), err
		}
	}
	return "", fmt.Errorf("unsupported receipt guard %s", syntax(e))
}

// Replace the four extracted operands in the parsed methods with their template
// slots. The caller compares all remaining syntax, including the receivers,
// returns, short-circuit lookups and placement of the optional helper call.
func extractReceiptProgram(observe, ret *ast.FuncDecl) (p receiptProgram, err error) {
	if observe.Body == nil || len(observe.Body.List) != 7 {
		return p, fmt.Errorf("unrecognized Receipt.Observe body")
	}
	check, ok := observe.Body.List[5].(*ast.IfStmt)
	if !ok {
		return p, fmt.Errorf("missing Receipt.Observe identity and phase test")
	}
	either, ok := check.Cond.(*ast.BinaryExpr)
	if !ok {
		return p, fmt.Errorf("missing Receipt.Observe disjunction")
	}
	phase, ok := either.Y.(*ast.BinaryExpr)
	if !ok {
		return p, fmt.Errorf("missing Receipt.Observe phase comparison")
	}
	if p.observeFrom, err = receiptPhase(phase.Y); err != nil {
		return p, err
	}
	phase.Y = ast.NewIdent("observeFrom")

	if ret.Body == nil || (len(ret.Body.List) != 5 && len(ret.Body.List) != 6) {
		return p, fmt.Errorf("unrecognized Receipt.Return body")
	}
	stmts := ret.Body.List
	assign, ok := stmts[1].(*ast.AssignStmt)
	if !ok || len(assign.Rhs) != 1 {
		return p, fmt.Errorf("missing Receipt.Return lookup")
	}
	call, ok := assign.Rhs[0].(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return p, fmt.Errorf("missing Receipt.Return phase argument")
	}
	if p.returnPhase, err = receiptPhase(call.Args[0]); err != nil {
		return p, err
	}
	call.Args[0] = ast.NewIdent("returnPhase")
	guard, ok := stmts[3].(*ast.IfStmt)
	if !ok {
		return p, fmt.Errorf("missing Receipt.Return refusal")
	}
	if p.refusal, err = receiptGuard(guard.Cond); err != nil {
		return p, err
	}
	guard.Cond = ast.NewIdent("refuseReturn")
	if len(stmts) == 6 {
		if syntax(stmts[4]) != "d.owner.returnRecord(c, d.slot)" {
			return p, fmt.Errorf("unrecognized Receipt.Return reclamation %s", syntax(stmts[4]))
		}
		p.reclaim = true
		ret.Body.List = slices.Delete(stmts, 4, 5)
	}
	return p, nil
}

// Extract the class balance update. The syntax check also verifies its position
// relative to recycling the slot, decrementing the resident and tryRetire.
func receiptDebit(fn *ast.FuncDecl) (string, error) {
	if fn.Body == nil {
		return "", fmt.Errorf("missing reservation return body")
	}
	for _, stmt := range fn.Body.List {
		a, ok := stmt.(*ast.AssignStmt)
		if !ok || len(a.Lhs) != 1 || len(a.Rhs) != 1 || syntax(a.Lhs[0]) != "*used" {
			continue
		}
		var op string
		switch syntax(a.Rhs[0]) {
		case "used.sub(c.amount)":
			op = ".subtract"
		case "used.add(Resources{})":
			op = ".keep"
		default:
			return "", fmt.Errorf("unsupported reservation debit %s", syntax(a.Rhs[0]))
		}
		a.Rhs[0] = ast.NewIdent("debitAmount")
		return op, nil
	}
	return "", fmt.Errorf("missing reservation balance update")
}

func receiptSource(root string, hashes map[string]string) (receiptProgram, error) {
	expected := make(map[string]ast.Node)
	template, err := parser.ParseFile(token.NewFileSet(), "receipt_shape.go.txt", receiptShape, parser.SkipObjectResolution)
	if err != nil {
		return receiptProgram{}, err
	}
	if err = receiptDeclarations(expected, template); err != nil {
		return receiptProgram{}, err
	}
	actual := make(map[string]ast.Node)
	for _, name := range receiptFiles {
		path := filepath.Join(root, name)
		src, err := os.ReadFile(path)
		if err != nil {
			return receiptProgram{}, err
		}
		if fmt.Sprintf("%x", sha256.Sum256(src)) != hashes["urex/"+name] {
			return receiptProgram{}, fmt.Errorf("%s differs from the recorded source manifest", name)
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if err != nil {
			return receiptProgram{}, err
		}
		if err = receiptDeclarations(actual, file); err != nil {
			return receiptProgram{}, err
		}
	}
	observe, ok := actual["Receipt.Observe"].(*ast.FuncDecl)
	ret, found := actual["Receipt.Return"].(*ast.FuncDecl)
	if !ok || !found {
		return receiptProgram{}, fmt.Errorf("missing Receipt.Observe or Receipt.Return")
	}
	p, err := extractReceiptProgram(observe, ret)
	if err != nil {
		return p, err
	}
	lookup, ok := actual["Draft.lookup"].(*ast.FuncDecl)
	if !ok || lookup.Body == nil || len(lookup.Body.List) != 6 {
		return p, fmt.Errorf("missing Draft.lookup record test")
	}
	guard, ok := lookup.Body.List[4].(*ast.IfStmt)
	if !ok {
		return p, fmt.Errorf("missing Draft.lookup rejection")
	}
	const mismatch = "r.generation != d.generation || r.phase != phase"
	p.recordReject, err = loanCondition(guard, mismatch, map[string]string{
		mismatch: "!_generation || !_phase", "r.phase != phase": "!_phase",
	})
	if err != nil {
		return p, err
	}
	returnTicket, ok := actual["Reservation.Return"].(*ast.FuncDecl)
	if !ok {
		return p, fmt.Errorf("missing Reservation.Return")
	}
	p.debit, err = receiptDebit(returnTicket)
	if err != nil {
		return p, err
	}
	reserve, ok := actual["*policyState.reserve"].(*ast.FuncDecl)
	if !ok || reserve.Body == nil {
		return p, fmt.Errorf("missing policyState.reserve")
	}
	fits, ok := actual["Resources.fits"].(*ast.FuncDecl)
	if !ok || fits.Body == nil {
		return p, fmt.Errorf("missing Resources.fits")
	}
	p.claims, err = claimLifetime(reserve, returnTicket, fits)
	if err != nil {
		return p, err
	}
	for key, want := range expected {
		got, found := actual[key]
		if !found || syntax(got) != syntax(want) {
			return p, fmt.Errorf("%s differs from the reviewed receipt syntax", key)
		}
	}
	return p, nil
}

func (p receiptProgram) lean() string {
	return fmt.Sprintf(`import Urex.RecordPool
import Urex.Receive
import Urex.ReceiptService
import Urex.PumpCycle
import Urex.DecoderEndpoints
import Urex.DecoderMetadata
import Urex.ChunkLoans
import Urex.Callback
import Urex.Dispatch
import Urex.SendReport
import Urex.ConnectFailure
import Urex.RouteDeletion
import Urex.ClaimLifetime
import Urex.DescriptorBinding
import Urex.SendDispatch
import Urex.IssuedSend
import Urex.SealedRecord
import Urex.WaitingSend
import Urex.CallbackAdmission
import Urex.CancelCapacity
import Urex.PolledLedger
import Urex.RetirementWitness
import Urex.HostQueue
import Urex.Preparation
import Urex.OutputIssue
import Urex.WirePrefix
import Urex.SendOperand
import Urex.OutputMemory
import Urex.DraftView
import Urex.DirectionalAdmission
import Urex.Packing

namespace Urex.Receipt.Source

def program : Program := ⟨%s, %s, %s, %t⟩

def rejectRecord (_generation _phase : Bool) : Bool := %s

theorem record_identity (generation phase : Bool) :
    rejectRecord generation phase = false ↔ generation = true ∧ phase = true := by
  cases generation <;> cases phase <;> decide

theorem certified : Certified program := by
  intro phase done released
  cases phase <;> cases done <;> cases released <;> decide

theorem entry_refines (shape : Shaped l w) (issued : Issued l h) :
    (lookupGo w h).map (observeWith program.step h) =
      .ok (observeWith contract h (matching w h)) :=
  methods_refine program certified shape issued

theorem return_refines : ReturnsSavedTicket program := selected_return_cut program certified

def reservationDebit : Ledger.Debit := %s
theorem debit_certified : reservationDebit = .subtract := by decide
theorem ledger_refines : Ledger.IssuedReturn program reservationDebit := by
  rw [debit_certified]
  exact Ledger.issued_return_debits program certified
#print axioms debit_certified
#print axioms ledger_refines
#print axioms entry_refines
#print axioms return_refines
end Urex.Receipt.Source
`, p.observeFrom, p.returnPhase, p.refusal, p.reclaim, p.recordReject, p.debit)
}

// Each section closes its scopes and exports the declarations used by later sections.
func receiptSections(p receiptProgram, f framedProgram, decoder string, codec codecInput) []string {
	return []string{
		p.lean(), p.claims.lean(), f.lean(), f.owner.lean(),
		f.receive, f.packing, f.loans, f.callback, f.connect, f.backing,
		f.messages, f.queue, f.preparation, f.commit, f.residency, f.routes,
		decoder, f.decoderEnd, codec.output, f.wire, codec.send, f.binding, f.sendReport,
	}
}

func receiptImport(count int) string {
	if count == 0 {
		return ""
	}
	return fmt.Sprintf("import ReceiptPart%d\n", count)
}

// Resolve generated modules in this run's fresh directory, ahead of the project's imports.
func runReceiptLean(proofs, out string, args ...string) ([]byte, []byte, int) {
	const invoke = `export LEAN_PATH="$1${LEAN_PATH:+:$LEAN_PATH}"; shift; exec lean "$@"`
	cmd := []string{"./run.sh", "lake", "env", "sh", "-c", invoke, "sh", out,
		"-DwarningAsError=true", "-R", out}
	return run(proofs, "sh", append(cmd, args...)...)
}

func checkReceipt(source, proofs, out string, hashes map[string]string, codec codecInput) {
	p, err := receiptSource(source, hashes)
	must(err)
	framed, err := framedSource(source, hashes)
	must(err)
	decoder, err := codecSource(codec.data)
	must(err)
	sections := receiptSections(p, framed, decoder, codec)
	must(os.WriteFile(filepath.Join(out, "ReceiptSource.lean"), []byte(strings.Join(sections, "")), 0600))
	log, err := os.OpenFile(filepath.Join(out, "receipt-lean.txt"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	must(err)
	defer log.Close()
	for i, section := range sections {
		base := filepath.Join(out, fmt.Sprintf("ReceiptPart%d", i+1))
		must(os.WriteFile(base+".lean", []byte(receiptImport(i)+section), 0600))
		stdout, stderr, code := runReceiptLean(proofs, out, "-o", base+".olean", base+".lean")
		_, err := log.Write(append(stdout, stderr...))
		must(err)
		if code != 0 {
			panic("receipt source certificate failed in " + filepath.Base(base) + "; see receipt-lean.txt")
		}
	}
	checkReceiptControls(source, proofs, out, hashes, codec, sections)
}
