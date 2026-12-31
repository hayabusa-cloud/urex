// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Digests cover the reviewed declarations after normalization of extracted
// operands. The source certificate checks those operands and the owner pump.
//
//go:embed framed_shape.json
var framedShape []byte

type framedProgram struct {
	block       int
	recheck     bool
	charge      [7][2]int
	outputGuard string
	receive     string
	packing     string
	loans       string
	callback    string
	connect     string
	backing     string
	messages    string
	queue       string
	preparation string
	residency   string
	routes      string
	commit      string
	wire        string
	binding     string
	sendReport  string
	decoderEnd  string
	owner       ownerProgram
}

// Borrow and TrySend both test this predicate after their respective lookups.
// The caller digests cover the arguments and the position of each early return.
func outputRefusal(fn *ast.FuncDecl) (string, error) {
	if len(fn.Body.List) != 1 {
		return "", fmt.Errorf("expected a single return in Framed.outputClosed")
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return "", fmt.Errorf("missing closure predicate in Framed.outputClosed")
	}
	code, err := lowerGuard(ret.Results[0], map[string]string{
		"c == nil": "stale", "c.outputEnd": "outputEnd", "f.runtime.isStopping()": "stopping",
		"e.owner.slots[e.slot].life.live()": "live",
	})
	if err != nil {
		return "", err
	}
	ret.Results[0] = ast.NewIdent("outputGuard")
	return code, nil
}

// Read the ordinary record charge as seven affine functions of the number
// of borrowed blocks. The provider's header allowance is eight bytes.
func framedCharge(fn *ast.FuncDecl) ([7][2]int, error) {
	var result [7][2]int
	fields := map[string]int{"Bytes": 0, "Blocks": 1, "Records": 2, "Spans": 3, "Requests": 4, "Receipts": 5, "Waiters": 6}
	forms := map[string][2]int{"0": {0, 0}, "1": {0, 1}, "n": {1, 0}, "headerSpans": {0, 1}, "n + headerSpans": {1, 1}, "n*8192 + headerBytes": {8192, 8}}
	for _, stmt := range fn.Body.List {
		a, ok := stmt.(*ast.AssignStmt)
		if !ok || len(a.Lhs) != 2 || syntax(a.Lhs[0]) != "charge" || len(a.Rhs) != 1 {
			continue
		}
		call, ok := a.Rhs[0].(*ast.CallExpr)
		if !ok || syntax(call.Fun) != "e.owner.reserve" || len(call.Args) != 3 || syntax(call.Args[2]) != "false" {
			return result, fmt.Errorf("unsupported framed reservation call")
		}
		v, ok := call.Args[1].(*ast.CompositeLit)
		if !ok || syntax(v.Type) != "Resources" {
			return result, fmt.Errorf("expected a Resources literal in Borrow")
		}
		var seen [7]bool
		for _, el := range v.Elts {
			item, ok := el.(*ast.KeyValueExpr)
			if !ok {
				return result, fmt.Errorf("unkeyed framed resources")
			}
			idx, ok := fields[syntax(item.Key)]
			if !ok || seen[idx] {
				return result, fmt.Errorf("invalid framed resource field %s", syntax(item.Key))
			}
			term, ok := forms[syntax(item.Value)]
			if !ok {
				return result, fmt.Errorf("unsupported framed charge %s", syntax(item.Value))
			}
			result[idx] = term
			seen[idx] = true
		}
		call.Args[1] = ast.NewIdent("ordinaryAmount")
		return result, nil
	}
	return result, fmt.Errorf("missing framed reservation")
}

var framedFiles = []string{"policy.go", "policy_state.go", "policy_deadline.go", "observe.go", "native.go", "native_input.go", "native_runtime.go", "byte_stream.go", "runtime.go", "sendq.go", "datagram_runtime.go", "token.go", "assembly.go", "inbox.go", "route_table.go", "operation.go", "backend.go", "stream_backend.go", "loop_backend.go", "handlers.go", "effhandler.go"}

func framedSource(root string, hashes map[string]string) (framedProgram, error) {
	var p framedProgram
	decls := make(map[string]ast.Node)
	for _, name := range framedFiles {
		src, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return p, err
		}
		if fmt.Sprintf("%x", sha256.Sum256(src)) != hashes["urex/"+name] {
			return p, fmt.Errorf("unrecorded framed input %s", name)
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			return p, err
		}
		if err = receiptDeclarations(decls, f); err != nil {
			return p, err
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
				decls[fn.Name.Name] = fn
			}
		}
	}
	send, ok := decls["*Framed.send"].(*ast.FuncDecl)
	if !ok {
		return p, fmt.Errorf("missing framed send")
	}
	// All four uses of the physical block size must agree (division, end,
	// multiplication and slice start). The reviewed shape fixes their positions.
	var values []*ast.BasicLit
	ast.Inspect(send.Body, func(n ast.Node) bool {
		if x, ok := n.(*ast.BasicLit); ok && x.Kind == token.INT && x.Value != "0" {
			values = append(values, x)
		}
		return true
	})
	if len(values) != 4 {
		return p, fmt.Errorf("unrecognized framed block operands")
	}
	n, err := strconv.Atoi(values[0].Value)
	if err != nil || n <= 0 {
		return p, fmt.Errorf("invalid framed block size")
	}
	for _, v := range values {
		if v.Value != strconv.Itoa(n) {
			return p, fmt.Errorf("inconsistent framed block size")
		}
		v.Value = "1"
	}
	p.block = n
	borrow, ok := decls["*Framed.Borrow"].(*ast.FuncDecl)
	if !ok {
		return p, fmt.Errorf("missing Framed.Borrow")
	}
	draft, ok := decls["Draft.Bytes"].(*ast.FuncDecl)
	if !ok {
		return p, fmt.Errorf("missing Draft.Bytes")
	}
	p.wire, err = wirePrefixSource(borrow, draft, send)
	if err != nil {
		return p, err
	}
	finish, ok := decls["*policyState.finish"].(*ast.FuncDecl)
	if !ok {
		return p, fmt.Errorf("missing deferred finalizer")
	}
	guards := 0
	ast.Inspect(finish.Body, func(n ast.Node) bool {
		if x, ok := n.(*ast.IfStmt); ok {
			switch syntax(x.Cond) {
			case "p.slots[i].claims == 0", "true":
				guards++
				p.recheck = syntax(x.Cond) != "true"
				x.Cond = ast.NewIdent("recheckClaims")
			}
		}
		return true
	})
	if guards != 1 {
		return p, fmt.Errorf("unrecognized deferred finalizer claim test")
	}
	closed, ok := decls["*Framed.outputClosed"].(*ast.FuncDecl)
	if !ok {
		return p, fmt.Errorf("missing Framed.outputClosed")
	}
	p.outputGuard, err = outputRefusal(closed)
	if err != nil {
		return p, err
	}
	p.charge, err = framedCharge(borrow)
	if err != nil {
		return p, err
	}
	p.owner, err = ownerSource(decls)
	if err != nil {
		return p, err
	}
	p.receive, err = receiveSource(decls)
	if err != nil {
		return p, err
	}
	p.packing, err = packingSource(decls)
	if err != nil {
		return p, err
	}
	p.loans, err = chunkLoanSource(decls)
	if err != nil {
		return p, err
	}
	p.callback, err = callbackSource(decls)
	if err != nil {
		return p, err
	}
	p.sendReport, err = sendReportSource(decls)
	if err != nil {
		return p, err
	}
	p.decoderEnd, err = residentEndSource(decls)
	if err != nil {
		return p, err
	}
	p.connect, err = connectFailureSource(decls)
	if err != nil {
		return p, err
	}
	p.backing, err = outputBackingSource(decls)
	if err != nil {
		return p, err
	}
	p.messages, err = messageSource(decls)
	if err != nil {
		return p, err
	}
	p.queue, err = sendQueueSource(decls)
	if err != nil {
		return p, err
	}
	p.preparation, err = preparationSource(decls)
	if err != nil {
		return p, err
	}
	p.commit, err = commitOperands(decls)
	if err != nil {
		return p, err
	}
	p.residency, err = residencySource(decls)
	if err != nil {
		return p, err
	}
	p.routes, err = routeTableSource(decls)
	if err != nil {
		return p, err
	}
	p.binding, err = descriptorBindingSource(decls)
	if err != nil {
		return p, err
	}
	var reviewed map[string]string
	if err = json.Unmarshal(framedShape, &reviewed); err != nil {
		return p, err
	}
	var mismatches []error
	for _, name := range slices.Sorted(maps.Keys(reviewed)) {
		decl := decls[name]
		if decl == nil {
			mismatches = append(mismatches, fmt.Errorf("missing framed declaration %s", name))
			continue
		}
		got := fmt.Sprintf("%x", sha256.Sum256([]byte(syntax(decl))))
		if got != reviewed[name] {
			mismatches = append(mismatches, fmt.Errorf("%s differs from the reviewed framed declaration (normalized SHA-256 %s)", name, got))
		}
	}
	return p, errors.Join(mismatches...)
}

func (p framedProgram) lean() string {
	var charge []string
	for _, v := range p.charge {
		charge = append(charge, fmt.Sprintf("(%d,%d)", v[0], v[1]))
	}
	return fmt.Sprintf(`
namespace Urex.Receipt.Source

def blockSize : Nat := %d
def deferredClaimCheck : Bool := %t
def bookedColumns : List (Nat × Nat) := [%s]
theorem booking_certified : bookedColumns = Framed.ordinaryColumns := by decide

def outputGuard : Pump.Guard := %s
theorem output_guard_refines (v : Option Execution.BorrowView) :
    outputGuard.evalM (Execution.BorrowView.read v) = some (Execution.BorrowView.closed v) := by
  cases v with
  | none => decide
  | some v => rcases v with ⟨ended,stopping,live⟩; cases ended <;> cases stopping <;> cases live <;> decide

theorem borrow_refusal_stutters (i : Nat) (fd : Int) (s : Execution.World h n code) (e : Endpoint)
    (j size : Nat) (fresh present : Bool) (resident : s.life = .live → present = true)
    (refused : outputGuard.evalM (Execution.BorrowView.read (s.borrowView e present)) = some true) :
    Execution.tick program i fd s (.borrow j e size fresh) = s := by
  rw [output_guard_refines,Execution.borrow_view s e present resident] at refused
  exact Execution.refused_borrow program i fd s e (by simpa using refused) j size fresh

theorem issued_amount (blocks : Nat) : Framed.evalColumns bookedColumns blocks = Ledger.framedAmount blocks 8 := by
  rw [booking_certified]
  exact Framed.ordinary_amount blocks

theorem block_certified : blockSize = 8192 := by decide
theorem recheck_certified : deferredClaimCheck = true := by decide

theorem posted_extent (remaining : off < header + size) :
    off < Framed.sliceEnd blockSize header size off ∧ Framed.sliceEnd blockSize header size off ≤ header + size :=
  Framed.slice_bounds _ _ _ _ (by decide) remaining

theorem finalizer_rechecks (claims : Int) (depth : Nat) :
    Framed.finishQueued deferredClaimCheck depth claims = true ↔ depth = 0 ∧ claims = 0 := by
  rw [recheck_certified]
  exact (Framed.finalizer_cut true true true claims).2 depth
theorem routed_refines : Framed.RoutedReturns program := Framed.routed_returns program certified
#print axioms issued_amount
#print axioms routed_refines
#print axioms posted_extent
#print axioms finalizer_rechecks
#print axioms output_guard_refines
#print axioms borrow_refusal_stutters
end Urex.Receipt.Source
`, p.block, p.recheck, strings.Join(charge, ", "), p.outputGuard)
}
