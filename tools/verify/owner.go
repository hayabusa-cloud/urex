// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
)

func localDefinition(fn *ast.FuncDecl, local string) (*ast.AssignStmt, error) {
	var reads []*ast.AssignStmt
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		a, ok := n.(*ast.AssignStmt)
		if ok && a.Tok == token.DEFINE && len(a.Lhs) > 0 && syntax(a.Lhs[0]) == local {
			reads = append(reads, a)
		}
		return true
	})
	if len(reads) != 1 || len(reads[0].Rhs) == 0 {
		return nil, fmt.Errorf("%s: expected one definition of %s", fn.Name.Name, local)
	}
	return reads[0], nil
}

// The declaration check in framedSource covers the index binding, the stores
// that clear each source field, the nested calls, and their order. Extract
// the read operand independently so a different live ticket reaches Lean.
func savedCharge(fn *ast.FuncDecl, local, original string) (string, error) {
	a, err := localDefinition(fn, local)
	if err != nil {
		return "", err
	}
	var field string
	switch src := syntax(a.Rhs[0]); src {
	case "m.charge":
		if original != src {
			return "", fmt.Errorf("%s: no bound message index", fn.Name.Name)
		}
		field = ".message i"
	case "c.inputCharge":
		field = ".input"
	case "c.controlCharge":
		field = ".control"
	case "c.records[0].charge":
		field = ".output 0"
	default:
		return "", fmt.Errorf("%s: unrecognized reservation operand %s", fn.Name.Name, src)
	}
	a.Rhs[0], err = parser.ParseExpr(original)
	return field, err
}

type ownerProgram struct {
	message, input, control string
	cancelSeen, targetSeen  bool
	kinds                   []string
	checkKind, checkPeer    bool
	pump, scanStop          string
	messageHead             string
}

// Read both checks on the surviving control, including its reference back
// to the exact target whose extension is about to be retained.
func peerGuard(fn *ast.FuncDecl) (kind, peer bool, err error) {
	var store *ast.IfStmt
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		g, ok := n.(*ast.IfStmt)
		if ok && len(g.Body.List) > 0 && syntax(g.Body.List[0]) == "control.retiredTarget = cqe.Ext" {
			store = g
		}
		return true
	})
	if store == nil {
		return false, false, fmt.Errorf("missing retired target store")
	}
	both, ok := store.Cond.(*ast.BinaryExpr)
	if !ok || both.Op != token.LAND {
		return false, false, fmt.Errorf("unrecognized retained target guard")
	}
	live, ok := both.X.(*ast.BinaryExpr)
	if !ok || live.Op != token.LAND || syntax(live.X) != "live" {
		return false, false, fmt.Errorf("unrecognized retained target lookup")
	}
	k, t := syntax(live.Y), syntax(both.Y)
	if k != "control.kind == runtimeRouteCancel" && k != "true" ||
		t != "control.cancelPeer == tok" && t != "true" {
		return false, false, fmt.Errorf("unrecognized retained target operands")
	}
	store.Cond, err = parser.ParseExpr("live && control.kind == runtimeRouteCancel && control.cancelPeer == tok")
	return k != "true", t != "true", err
}

func ownerSource(decls map[string]ast.Node) (p ownerProgram, err error) {
	for _, src := range []struct {
		method, local, original string
		operand                 *string
	}{
		{"*Framed.returnMessage", "charge", "m.charge", &p.message},
		{"*Framed.releaseInput", "charge", "c.inputCharge", &p.input},
		{"*Framed.settled", "control", "c.controlCharge", &p.control},
	} {
		fn, ok := decls[src.method].(*ast.FuncDecl)
		if !ok {
			return p, fmt.Errorf("missing %s", src.method)
		}
		*src.operand, err = savedCharge(fn, src.local, src.original)
		if err != nil {
			return p, err
		}
	}
	fn, ok := decls["*Runtime.progressConnClose"].(*ast.FuncDecl)
	if !ok {
		return p, fmt.Errorf("missing framed close scan")
	}
	var marks []*ast.AssignStmt
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		a, ok := n.(*ast.AssignStmt)
		if ok && a.Tok == token.ASSIGN && len(a.Lhs) == 1 && syntax(a.Lhs[0]) == "hasTargets" {
			marks = append(marks, a)
		}
		return true
	})
	if len(marks) != 2 {
		return p, fmt.Errorf("unrecognized framed close marks")
	}
	for i, mark := range marks {
		if len(mark.Rhs) != 1 {
			return p, fmt.Errorf("unrecognized framed close assignment")
		}
		value := syntax(mark.Rhs[0])
		if value != "true" && value != "false" {
			return p, fmt.Errorf("unrecognized framed close operand %s", value)
		}
		if i == 0 {
			p.cancelSeen = value == "true"
		} else {
			p.targetSeen = value == "true"
		}
		mark.Rhs[0] = ast.NewIdent("true")
	}
	// All syntax outside this case list must agree with the classifier.
	fn, ok = decls["isConnTargetRoute"].(*ast.FuncDecl)
	if !ok || len(fn.Body.List) != 2 {
		return p, fmt.Errorf("missing route classifier")
	}
	sw, ok := fn.Body.List[1].(*ast.SwitchStmt)
	if !ok || len(sw.Body.List) != 2 {
		return p, fmt.Errorf("unrecognized route classifier")
	}
	arm, ok := sw.Body.List[0].(*ast.CaseClause)
	if !ok {
		return p, fmt.Errorf("missing target cases")
	}
	kinds := map[string]string{"runtimeRouteRecv": ".recv", "runtimeRouteSend": ".send", "runtimeRouteConnect": ".connect", "runtimeRouteCancel": ".cancel"}
	for _, t := range arm.List {
		kind, found := kinds[syntax(t)]
		if !found {
			return p, fmt.Errorf("unrecognized target kind %s", syntax(t))
		}
		p.kinds = append(p.kinds, kind)
	}
	arm.List = []ast.Expr{ast.NewIdent("classified")}
	const skeleton = "package urex\nfunc isConnTargetRoute(route runtimeCompletionRoute, conn Conn) bool { if route.fd != int32(conn) { return false }; switch route.kind {case classified: return true; default: return false} }"
	base, err := parser.ParseFile(token.NewFileSet(), "classifier.go", skeleton, parser.SkipObjectResolution)
	if err != nil {
		return p, err
	}
	if syntax(fn) != syntax(base.Decls[0]) {
		return p, fmt.Errorf("unrecognized route classifier guards or outcomes")
	}
	fn, ok = decls["*Runtime.settleCompletion"].(*ast.FuncDecl)
	if !ok {
		return p, fmt.Errorf("missing completion settlement")
	}
	p.checkKind, p.checkPeer, err = peerGuard(fn)
	if err != nil {
		return p, err
	}
	fn, ok = decls["*Framed.pump"].(*ast.FuncDecl)
	if !ok {
		return p, fmt.Errorf("missing framed owner pump")
	}
	p.pump, p.scanStop, err = lowerPump(fn)
	if err != nil {
		return p, err
	}
	fn, ok = decls["*Framed.reserveMessage"].(*ast.FuncDecl)
	if !ok {
		return p, fmt.Errorf("missing message reservation")
	}
	slot, err := localDefinition(fn, "i")
	if err != nil {
		return p, err
	}
	switch syntax(slot.Rhs[0]) {
	case "c.messageFree":
		p.messageHead = ".message"
	case "c.record":
		p.messageHead = ".output"
	default:
		return p, fmt.Errorf("unrecognized free message index %s", syntax(slot.Rhs[0]))
	}
	slot.Rhs[0], err = parser.ParseExpr("c.messageFree")
	return p, err
}

func (p ownerProgram) lean() string {
	binder := "_"
	if p.message == ".message i" {
		binder = "i"
	}
	return fmt.Sprintf(`
namespace Urex.Receipt.Source

def reads : Custody.Reads := ⟨fun %s => %s, %s, %s⟩
theorem message_keeps_live_output : Custody.keepsSelected reads = true := by decide
theorem reads_correct : reads = Custody.proper := by rfl

theorem nested_return {w : Custody.Heap} {i loans : Nat} {ended : Bool}
    (ok : Custody.Consistent w) (m : w.fields (.savedMessage i) = none)
    (input : w.fields .savedInput = none) : Custody.Consistent (Custody.returnMessage reads i ended loans w) := by
  rw [reads_correct]
  exact Custody.message_consistent ok m input

def scan : Close.Scan := ⟨%t, %t, [%s]⟩
theorem cancel_still_blocks : Close.cancelOnly scan = false := by decide
theorem scan_correct : scan = Close.checked := by rfl
theorem may_close (closing : Bool) (fd : Int) (rows : List Close.Route) :
    Close.permits scan closing fd rows = true ↔ closing = true ∧ ∀ r ∈ rows, Close.holds fd r = false := by
  rw [scan_correct]
  exact Close.close_iff closing fd rows

theorem schedule_from_init (o cap ctl : Nat) (ops : List Custody.Turn) :
    Custody.Stable (ops.foldl (Custody.advance reads scan) (Custody.initial o cap ctl)) := by
  rw [reads_correct,scan_correct]
  exact Custody.initialized_schedule o cap ctl ops

theorem selected_survives {w : Custody.Heap} (ok : Custody.Stable w) (stored : w.fields (.output i) = some b)
    (ops : List Custody.Turn) (keep : ∀ t ∈ ops, t.returns i = false) :
    let next := ops.foldl (Custody.advance reads scan) w
    next.fields (.output i) = some b ∧ Custody.Owns next.ledger b ∧ next.ledger.claims b.endpoint.slot ≠ 0 := by
  rw [reads_correct,scan_correct]
  exact Custody.held_across_schedule ok stored ops keep

def peerTest : Close.PeerTest := ⟨%t,%t⟩
theorem recycled_token_preserved : Close.keepsForeign peerTest = true := by decide
theorem peer_test_correct : peerTest = Close.exactPeer := by rfl
theorem reused_cancel (table : Close.Table) (fd : Int) (t c ext : Nat) (other : Close.Entry)
    (lookup : table c = some other) (unrelated : other.route.kind ≠ .cancel ∨ other.peer ≠ t) :
    let doneNow := Close.releaseExt peerTest table ⟨⟨fd,.send⟩,c,none⟩ t ext
    doneNow.table = table ∧ doneNow.recycle = [ext] := by
  rw [peer_test_correct]
  exact Close.reused_control table fd t c ext other lookup unrelated

def scanStops (stopping : Bool) : Bool := %s
theorem scan_stop_correct (s : Bool) : scanStops s = s := by cases s <;> decide

def pumpCode : Pump.Code :=
%s
theorem pressure_serves_output : Pump.pressureTrace pumpCode = [.decode,.recv,.send] := by decide
theorem pump_body_correct : pumpCode = Pump.checked := by rfl
theorem receipt_stop : Pump.receiptStopTrace pumpCode = [.decode,.send,.progress] := by decide
theorem pump_paths (sem : Pump.Semantics σ) (s : σ) :
    Pump.run sem s pumpCode = Pump.run sem s Pump.checked := by rw [pump_body_correct]
theorem pump_send_window (rounds : List Pump.Admission.Round) (budget : Nat) :
    Pump.Admission.canMiss pumpCode rounds budget ↔
      Pump.Admission.capacitySum rounds ≤ budget ∧ ∀ r ∈ rounds, r.capacity ≤ r.ahead :=
  Pump.Admission.window_miss_iff pumpCode pump_body_correct rounds budget
theorem stopped_write_retires : Execution.stoppedReplay program false && Execution.stoppedReplay program true := by decide
theorem live_receipt_reuse : Execution.liveReuseReplay program = true := by decide
theorem admitted_prefix {o cap ctl inputs spans sibling i borrowed n h closed ep w}
    (entered : Execution.enter o cap ctl inputs spans sibling i borrowed n h closed ep = some w)
    (fd : Int) (commands : List Execution.Command) :
    let reached := commands.foldl (Execution.tick program i fd) w
    Custody.Stable reached.heap ∧ ∃ events, Framed.Routed 8192 h n closed events reached.sending.flight reached.sending.route ∧
      (Framed.replay h n closed events).1 = reached.sending.flight :=
  Execution.every_prefix program i fd w (Execution.entry_stable entered) commands

def messageHead : RecordPool.Kind := %s
theorem takes_message_head : RecordPool.selectsMessageHead messageHead = true := by decide
theorem message_head_correct : messageHead = .message := by rfl
theorem rearm_pool (m out : RecordPool.Slots) (w : Custody.Heap) (e : Endpoint) (n : Nat)
    (ok : Custody.Stable w) (pool : RecordPool.Valid m w .message) :
    let (newSlots,u) := RecordPool.takeFrom (messageHead.head ⟨m.head,out.head⟩) m w .message e (Framed.messageAmount n)
    RecordPool.Valid newSlots u .message ∧ Custody.Stable u := by
  rw [message_head_correct]
  exact RecordPool.take_valid m w .message e (Framed.messageAmount n) ok pool
#print axioms message_keeps_live_output
#print axioms nested_return
#print axioms may_close
#print axioms reused_cancel
#print axioms schedule_from_init
#print axioms selected_survives
#print axioms pump_paths
#print axioms pump_send_window
#print axioms stopped_write_retires
#print axioms live_receipt_reuse
#print axioms admitted_prefix
#print axioms rearm_pool
end Urex.Receipt.Source
`, binder, p.message, p.input, p.control, p.cancelSeen, p.targetSeen, strings.Join(p.kinds, ", "), p.checkKind, p.checkPeer, p.scanStop, p.pump, p.messageHead)
}
