// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
)

// Natural arithmetic is admitted at a particular program point. Header n is a
// bounded copy count. Body n is bounded by both the input suffix and the debt.
// Only header-copy n can be narrowed to uint8.
var codecAmounts = map[string]map[string]string{
	"d.length":   {"d.length": "declared", "0": "0", "d.remaining": "remaining"},
	"uint8(n)":   {"uint8(n)": "n", "0": "0"},
	"n":          {"n": "n", "0": "0", "len(src) - consumed": "(available-consumed)"},
	"consumed":   {"consumed": "consumed", "0": "0"},
	"consumed+n": {"consumed + n": "(consumed + n)", "consumed": "consumed", "n": "n", "len(src)": "available"},
	"uint64(n)":  {"uint64(n)": "n", "d.remaining": "remaining", "0": "0"},
	"int(min(d.remaining, uint64(len(src)-consumed)))": {
		"int(min(d.remaining, uint64(len(src)-consumed)))": "(min remaining (available-consumed))", "0": "0",
	},
}

var codecLeaves = map[string]string{
	"true": "true", "false": "false",
	"d.remaining == 0": "(remaining == 0)", "d.read == 0": "(read == 0)",
	"d.read != d.width": "(filled != width)", "d.limit != 0": "(configured != 0)",
	"d.length > d.limit": "(decide (declared > configured))",
	"err != nil":         "(status != .ok)", "err != framer.ErrMore": "(status != .more)",
	"len(c.messages) > 0": "assembly", "fn != nil": "observer",
	"chunk.Begin": "begins", "chunk.End": "ends", "len(chunk.Data) > 0": "data",
	"ErrMore": ".more", "ErrTooLong": ".failed", "nil": ".ok",
}

type codecReader struct{ err error }

func (r *codecReader) term(e ast.Expr, site string) string {
	e = ast.Unparen(e)
	if amounts, ok := codecAmounts[site]; ok {
		if value, ok := amounts[syntax(e)]; ok {
			return value
		}
		r.err = fmt.Errorf("unsupported decoder arithmetic at %s: %s", site, syntax(e))
		return ""
	}
	if term, found := codecLeaves[syntax(e)]; found {
		return term
	}
	switch x := e.(type) {
	case *ast.BinaryExpr:
		switch x.Op {
		case token.LAND, token.LOR:
			return "(" + r.term(x.X, site) + " " + x.Op.String() + " " + r.term(x.Y, site) + ")"
		}
	}
	r.err = fmt.Errorf("unsupported decoder operand %s", syntax(e))
	return ""
}

// Replace a translated operand before checking the rest of its declaration.
func (r *codecReader) take(e *ast.Expr, reviewed string) string {
	term := r.term(*e, reviewed)
	replacement, err := parser.ParseExpr(reviewed)
	if err != nil {
		r.err = err
	} else {
		*e = replacement
	}
	return term
}

func chunkDispatch(fn *ast.FuncDecl) (string, error) {
	loop, err := receiveSite(fn, func(s *ast.RangeStmt) bool { return syntax(s.X) == "f.options.Quantum" })
	if err != nil || len(loop.Body.List) != 11 {
		return "", fmt.Errorf("missing framed decoder loop")
	}
	hard, ok := loop.Body.List[9].(*ast.IfStmt)
	arm, found := loop.Body.List[10].(*ast.IfStmt)
	if !ok || !found {
		return "", fmt.Errorf("missing framed outcome dispatch")
	}
	cb, ok := arm.Else.(*ast.IfStmt)
	if !ok || len(cb.Body.List) != 2 {
		return "", fmt.Errorf("missing framed callback arm")
	}
	cut, err := stoppingBreak(cb.Body.List[1])
	if err != nil {
		return "", err
	}
	var r codecReader
	stop := r.take(&hard.Cond, "err != nil && err != framer.ErrMore")
	assembly := r.take(&arm.Cond, "len(c.messages) > 0")
	notify := r.take(&cb.Cond, "fn != nil && (chunk.Begin || chunk.End || len(chunk.Data) > 0)")
	return fmt.Sprintf(`
namespace Urex.Decoder.Source
def afterChunk (stopping : Bool) : Bool := %s
theorem callback_stop_correct (s : Bool) : afterChunk s = s := by cases s <;> decide

def owner (status : Status) (assembly observer begins ends data : Bool) : Action :=
  if %s then .abort else if %s then .assemble else if %s then .notify else .silent

theorem owner_dispatch (s : Status) (a o b e d : Bool) :
    owner s a o b e d = dispatch s a o b e d := by cases s <;> rfl
#print axioms owner_dispatch
end Urex.Decoder.Source
`, cut, stop, assembly, notify), r.err
}

// Digest of Decoder.Decode after restoring the extracted operands. It binds
// the header-copy bounds, early returns, body arm, flag writes and their order.
const decodeShape = "58412cb3afa039903cce16effb5bad8098a4f813f0106c0632130ba1d70c109c"

func codecSource(data []byte) (string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), "decoder.go", data, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	var decode, finish, reset *ast.FuncDecl
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || file.Name.Name != "framer" || fn.Recv == nil || syntax(fn.Recv.List[0].Type) != "*Decoder" {
			continue
		}
		switch fn.Name.Name {
		case "Decode":
			decode = fn
		case "Finish":
			finish = fn
		case "Reset":
			reset = fn
		}
	}
	if decode == nil || finish == nil || reset == nil {
		return "", fmt.Errorf("missing decoder method")
	}
	visits, err := lowerCodec(decode)
	if err != nil {
		return "", err
	}
	end, err := finishSource(finish, reset)
	return visits + end, err
}

// The control-flow digest fixes the two marker cases and their order. Extract
// their widths and the one-byte default before normalizing the assignments.
func markerWidths(fresh *ast.IfStmt) ([3]uint64, error) {
	var widths [3]uint64
	if len(fresh.Body.List) != 3 {
		return widths, fmt.Errorf("missing marker selection")
	}
	initial, ok := fresh.Body.List[1].(*ast.AssignStmt)
	sw, found := fresh.Body.List[2].(*ast.SwitchStmt)
	if !ok || len(initial.Rhs) != 3 || !found || len(sw.Body.List) != 2 {
		return widths, fmt.Errorf("unsupported marker selection")
	}
	sites := []*ast.Expr{&initial.Rhs[1]}
	for _, stmt := range sw.Body.List {
		arm, ok := stmt.(*ast.CaseClause)
		if !ok || len(arm.Body) != 1 {
			return widths, fmt.Errorf("missing marker arm")
		}
		a, ok := arm.Body[0].(*ast.AssignStmt)
		if !ok || len(a.Rhs) != 1 {
			return widths, fmt.Errorf("missing marker width")
		}
		sites = append(sites, &a.Rhs[0])
	}
	for i, original := range []string{"1", "3", "MaxHeaderSize"} {
		value := syntax(*sites[i])
		if value == "MaxHeaderSize" {
			widths[i] = 8 // validated against the compiler-selected constant
		} else {
			w, err := strconv.ParseUint(value, 0, 8)
			if err != nil {
				return widths, fmt.Errorf("unsupported marker width %s", value)
			}
			widths[i] = w
		}
		*sites[i], _ = parser.ParseExpr(original)
	}
	return widths, nil
}

func lowerCodec(fn *ast.FuncDecl) (string, error) {
	stmts := fn.Body.List
	if len(stmts) != 11 {
		return "", fmt.Errorf("unrecognized decoder body")
	}
	header, ok := stmts[2].(*ast.IfStmt)
	if !ok || len(header.Body.List) != 10 {
		return "", fmt.Errorf("unrecognized decoder header")
	}
	var r codecReader
	assignment := func(s ast.Stmt, lhs string) *ast.Expr {
		a, ok := s.(*ast.AssignStmt)
		if ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 && syntax(a.Lhs[0]) == lhs {
			return &a.Rhs[0]
		}
		r.err = fmt.Errorf("missing decoder assignment to %s", lhs)
		return nil
	}
	filled := assignment(header.Body.List[2], "d.read")
	head := assignment(header.Body.List[3], "consumed")
	owed := assignment(header.Body.List[8], "d.remaining")
	begin := assignment(header.Body.List[9], "chunk.Begin")
	length := assignment(stmts[3], "chunk.Length")
	count := assignment(stmts[4], "n")
	chunk := assignment(stmts[5], "chunk.Data")
	advance := assignment(stmts[6], "consumed")
	debit := assignment(stmts[7], "d.remaining")
	end := assignment(stmts[9], "chunk.End")
	if r.err != nil {
		return "", r.err
	}
	view, ok := (*chunk).(*ast.SliceExpr)
	if !ok || syntax(view.X) != "src" || view.Low == nil || view.High == nil {
		return "", fmt.Errorf("missing codec input slice")
	}
	lo, hi := r.take(&view.Low, "consumed"), r.take(&view.High, "consumed+n")
	capacity := "available" // urex passes src with cap(src) == len(src).
	if view.Max != nil {
		capacity = r.term(view.Max, "consumed+n")
	}
	view.Slice3 = true
	view.Max = view.High
	fresh, ok := header.Body.List[0].(*ast.IfStmt)
	if !ok {
		return "", fmt.Errorf("missing fresh header branch")
	}
	widths, err := markerWidths(fresh)
	if err != nil {
		return "", err
	}
	short, partial, err := r.headerReturn(header.Body.List[4], "d.read != d.width", "ErrMore")
	if err != nil {
		return "", err
	}
	over, rejected, err := r.headerReturn(header.Body.List[6], "d.limit != 0 && d.length > d.limit", "ErrTooLong")
	if err != nil {
		return "", err
	}
	program := fmt.Sprintf(codecDefinitions, r.take(filled, "uint8(n)"), r.take(head, "n"), partial, rejected, r.take(begin, "true"),
		r.take(count, "int(min(d.remaining, uint64(len(src)-consumed)))"), lo, hi, capacity,
		r.take(advance, "n"), r.take(debit, "uint64(n)"), r.take(end, "true"),
		r.take(&header.Cond, "d.remaining == 0"), r.take(&fresh.Cond, "d.read == 0"), short, over,
		r.take(owed, "d.length"), widths[0], widths[1], widths[2], r.take(length, "d.length"))
	if r.err != nil {
		return "", r.err
	}
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(syntax(fn)))); got != decodeShape {
		return "", fmt.Errorf("decoder differs from reviewed control flow: %s", got)
	}
	return program + codecTheorems, nil
}

func (r *codecReader) headerReturn(stmt ast.Stmt, condition, outcome string) (string, string, error) {
	arm, ok := stmt.(*ast.IfStmt)
	if !ok || len(arm.Body.List) == 0 {
		return "", "", fmt.Errorf("missing codec header branch")
	}
	ret, ok := arm.Body.List[len(arm.Body.List)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 3 || syntax(ret.Results[1]) != "Chunk{}" {
		return "", "", fmt.Errorf("expected header return with an empty chunk")
	}
	return r.take(&arm.Cond, condition), ".early " + r.take(&ret.Results[0], "consumed") + " " + r.take(&ret.Results[2], outcome), r.err
}

const codecDefinitions = `
namespace Urex.Decoder.Source
def header (available read width : Nat) (fresh : Bool) : Nat × Nat :=
  let consumed := if fresh then 1 else 0
  let prior := if fresh then 1 else read
  let n := min (width-prior) (available-consumed)
  (prior + %s, consumed + %s)
def incompleteHeader (consumed : Nat) : Step := %s
def rejected (consumed : Nat) : Step := %s
def headerBegin : Bool := %s
def decoded (available consumed remaining : Nat) : Body :=
  let n := %s
  let first := %s
  let stop := %s
  let cap := %s
  let used := consumed + %s
  let left := remaining - %s
  if left != 0 then ⟨first,stop,cap,used,left,false,.more⟩
  else ⟨first,stop,cap,used,left,%s,.ok⟩

/-- A nonterminal decoder on nonempty input. Width is the effective saved or
    marker-selected width, declared is the interpreted length of a full header. -/
def live (available read width declared configured remaining : Nat) : Step :=
  if %s then
    let (filled, consumed) := header available read width %s
    if %s then incompleteHeader consumed
    else if %s then rejected consumed
    else .piece headerBegin (decoded available consumed %[17]s)
  else .piece false (decoded available 0 remaining)

def marker (tag : UInt8) : Nat :=
  if tag = 254 then %[19]d else if tag = 255 then %[20]d else %[18]d

def saved (available read width : Nat) : Option Nat :=
  let (filled, _) := header available read width %[14]s
  if %[15]s then some filled else none

def chunkLength (declared remaining : Nat) : Nat :=
  let _ := (declared,remaining)
  %[21]s

def storedAfter (v : Visit) (stored : Nat) : Nat :=
  let ⟨available,read,width,declared,_,remaining⟩ := v
  if %[13]s then
    let (filled,_) := header available read width %[14]s
    if %[15]s then stored else declared
  else stored

def bodyDebt (declared remaining : Nat) : Nat :=
  let _ := (declared,remaining)
  %[17]s

/-- The live successor reads the remaining field after the debit. A partial
    header returns before initializing it; a rejected header sets terminal. -/
def after (v : Visit) : Option Nat :=
  let ⟨available,read,width,declared,configured,remaining⟩ := v
  if %[13]s then
    let (filled, consumed) := header available read width %[14]s
    if %[15]s then some remaining
    else if %[16]s then none
    else some (decoded available consumed %[17]s).remaining
  else some (decoded available 0 remaining).remaining

def observe (assembly observer : Bool) : Step → Action
  | .early _ status => owner status assembly observer false false false
  | .piece begins r => owner r.status assembly observer begins r.ended (r.first < r.stop)
`

const codecTheorems = `
theorem header_correct (a r w : Nat) (fresh : Bool) : header a r w fresh = headerCut a r w fresh := by rfl
theorem header_exits (used : Nat) : incompleteHeader used = .early used .more ∧
    rejected used = .early used .failed := ⟨rfl,rfl⟩
theorem body_correct (a h r : Nat) : decoded a h r = body a h r := by
  by_cases done : r-min r (a-h) = 0 <;> simp [decoded,body,done]

theorem live_correct (a read width declared configured remaining : Nat) :
    live a read width declared configured remaining = step a read width declared configured remaining := by
  simp only [live,step,header_correct,body_correct,incompleteHeader,rejected,headerBegin]

theorem header_bounded (nonempty : 0 < a) : (header a r w fresh).2 ≤ a := by
  rw [header_correct]; exact header_fits nonempty

theorem live_bounded {a read width declared configured remaining : Nat} (nonempty : 0 < a) :
    (live a read width declared configured remaining).summary.1 ≤ a := by
  have head := header_bounded (r := read) (w := width) (fresh := read == 0) nonempty
  unfold live
  dsimp only
  split
  · split
    · exact head
    · split
      · exact head
      · change (decoded a _ declared).used ≤ a
        rw [body_correct]
        exact (body_bounds (remaining := declared) head).2.1
  · change (decoded a 0 remaining).used ≤ a
    rw [body_correct]
    exact (body_bounds (remaining := remaining) (Nat.zero_le a)).2.1

theorem matched_fragment (s : Receive.State) (capacity : Int) (res h remaining : Nat) (ns : List Nat)
    (positive : 0 < res) (prefixFits : ns.sum ≤ res) (headFits : h ≤ res-ns.sum) :
    let next := ns.foldl (fun t (k : Nat) => Receive.Source.decodeStep t k) (Receive.Source.matched s res)
    let t := decoded (res-ns.sum) h remaining
    let start := s.binding.offset+(ns.sum : Int)
    let view := Receive.Source.messageView capacity (Receive.Source.stored next t.used (t.stop-t.first : Nat))
    view = (⟨⟨s.binding.block,start+t.first,start+t.stop⟩,start+t.limit⟩ : Receive.View) ∧
      view.stop ≤ s.binding.offset+res ∧ t.stop-t.first+t.remaining = remaining := by
  dsimp only
  rw [Receive.Source.message_interval,Receive.Source.matched_fields,
    Receive.advance_prefix _ Receive.Source.decode_advance,body_correct]
  have count := body_bounds (remaining := remaining) headFits
  simp [Receive.complete,Nat.ne_of_gt positive,Receive.payload,Receive.Span.view,body] at count ⊢
  omega

theorem live_fragment (s : Receive.State) (capacity : Int) (res : Nat) (ns : List Nat)
    {read width declared configured remaining : Nat} {begins : Bool} {r : Body}
    (unread : ns.sum < res)
    (emitted : live (res-ns.sum) read width declared configured remaining = .piece begins r) :
    let next := ns.foldl (fun t (k : Nat) => Receive.Source.decodeStep t k) (Receive.Source.matched s res)
    let start := s.binding.offset+(ns.sum : Int)
    let view := Receive.Source.messageView capacity (Receive.Source.stored next r.used (r.stop-r.first : Nat))
    view = (⟨⟨s.binding.block,start+r.first,start+r.stop⟩,start+r.limit⟩ : Receive.View) ∧
      view.stop ≤ s.binding.offset+res ∧ r.stop-r.first+r.remaining = (if begins then declared else remaining) := by
  rw [live_correct] at emitted
  have origin := piece_origin emitted
  subst r
  let h := if begins then (headerCut (res-ns.sum) read width (read == 0)).2 else 0
  have fits : h ≤ res-ns.sum := by
    cases begins
    · exact Nat.zero_le _
    · exact header_fits (by omega)
  simpa only [body_correct,h] using
    matched_fragment s capacity res h (if begins then declared else remaining) ns (by omega) (by omega) fits

/-- The codec indexes its input slice relatively. InputChunk retains the same
    block at those absolute byte offsets, even after earlier calls consumed a
    prefix of this receive. Successful retention stores the issued waiter. -/
theorem issued_fragment (s : Receive.State) (capacity : Int) (res : Nat) (ns : List Nat)
    {read width declared configured remaining : Nat} {begins : Bool} {r : Body}
    (unread : ns.sum < res)
    (emitted : live (res-ns.sum) read width declared configured remaining = .piece begins r)
    (p : Nat) (ep : Receipt.Endpoint) (gen : Nat → UInt64) (w : Receipt.Custody.Heap) (slot : Nat)
    (consistent : Receipt.Custody.Consistent w) (empty : w.fields (.chunkLoan slot) = none)
    (head : w.ledger.head false = Int.ofNat slot) (fresh : (w.ledger.cells slot).generation+1 ≠ 0) :
    let next := ns.foldl (fun t (k : Nat) => Receive.Source.decodeStep t k) (Receive.Source.matched s res)
    let input := Receive.Source.decoderView capacity next
    let data : Receive.View := ⟨⟨input.block,input.first+r.first,input.first+r.stop⟩,input.first+r.limit⟩
    let l := Callback.Source.issue (Callback.Source.frame p ep next.active gen data) (Receipt.Ledger.issuedTicket w.ledger slot)
    let booked := Receipt.Custody.acquire w (.chunkLoan slot) ep ChunkLoans.Source.charge false
    let start := s.binding.offset+(ns.sum : Int)
    l.chunk = ⟨p,ep,s.binding.block,gen s.binding.block,
      ⟨⟨s.binding.block,start+r.first,start+r.stop⟩,start+r.limit⟩⟩ ∧
    l.chunk.view.stop ≤ s.binding.offset+res ∧
    booked.fields (.chunkLoan l.charge.slot.toNat) = some l.binding ∧
    Receipt.Ledger.validTicket booked.ledger l.charge := by
  dsimp only
  have pos : 0 < (res : Int) := by omega
  rw [(Receive.Source.receive_prefix s capacity res pos ns).1,Receive.Source.matched_active s res pos ns]
  obtain ⟨position,bound,_⟩ := live_fragment s capacity res ns unread emitted
  rw [position] at bound
  refine ⟨rfl,bound,?_⟩
  let start := s.binding.offset+(ns.sum : Int)
  let chunk := Callback.Source.frame p ep s.binding.block gen
    ⟨⟨s.binding.block,start+r.first,start+r.stop⟩,start+r.limit⟩
  exact (Callback.Source.booked_loan w slot chunk consistent empty head fresh).2

theorem zero_payload_observations :
    let part := live 1 0 3 0 2 0
    let empty := live 1 0 1 0 2 0
    let begins := live 1 0 1 2 2 0
    let over := live 1 0 1 3 2 0
    part.summary = (1,0,.more) ∧ observe false true part = .silent ∧
    empty.summary = (1,0,.ok) ∧ observe false true empty = .notify ∧
    begins.summary = (1,0,.more) ∧ observe false true begins = .notify ∧
    over.summary = (1,0,.failed) ∧ observe false true over = .abort := by decide

/-- Even consumed length, payload length and the precise retry status together
    cannot determine whether the installed observer is called. -/
theorem counts_insufficient (choose : (Nat × Nat × Status) → Action) :
    let part := live 1 0 3 0 2 0
    let begins := live 1 0 1 2 2 0
    ¬ (choose part.summary = observe false true part ∧ choose begins.summary = observe false true begins) := by
  change ¬ (choose (1,0,.more) = .silent ∧ choose (1,0,.more) = .notify)
  rintro ⟨quiet,shown⟩
  rw [quiet] at shown
  contradiction
def emitted (v : Visit) := live v.available v.read v.width v.declared v.configured v.debt

theorem emitted_result (v : Visit) : emitted v = v.result := live_correct ..

theorem chunk_length_correct (length remaining : Nat) : chunkLength length remaining = length := by rfl

theorem stored_correct (v : Visit) (stored : Nat) : storedAfter v stored = Metadata.lengthOut v stored := by
  rcases v with ⟨a,r,w,l,k,d⟩
  simp only [storedAfter, Metadata.lengthOut, Visit.result, step, header_correct]
  by_cases start : d = 0
  · simp only [start,beq_self_eq_true,↓reduceIte]
    by_cases short : ((headerCut a r w (r == 0)).1 != w) = true
    · simp [short]
    · by_cases rejected : (k != 0 && decide (l > k)) = true <;> simp [short,rejected]
  · simp [start]

def reported (v : Visit) (stored : Nat) : Metadata.ChunkMeta :=
  let s := emitted v
  ⟨s.flags, match s with
    | .early .. => 0
    | .piece begins _ => chunkLength (storedAfter v stored)
        (if begins then bodyDebt v.declared v.debt else v.debt)⟩

theorem reported_correct (v : Visit) (stored : Nat) :
    reported v stored = Metadata.output v.result v.declared stored := by
  simp only [reported, emitted_result, chunk_length_correct, stored_correct,
    Metadata.output, Metadata.lengthOut]
  cases v.result with
  | early => rfl
  | piece begins _ => cases begins <;> rfl

def reports (stored : Nat) : List Visit → List Metadata.ChunkMeta
  | [] => []
  | v :: vs => reported v stored :: reports (storedAfter v stored) vs

theorem reports_correct (vs : List Visit) (stored : Nat) : reports stored vs = Metadata.reports stored vs := by
  induction vs generalizing stored with
  | nil => rfl
  | cons _ _ ih => simp only [reports, Metadata.reports, reported_correct, stored_correct, ih]

theorem emitted_legal (v : Visit) (ok : v.Valid) : Legal (v.debt == 0) (emitted v) := by
  rw [emitted, live_correct]
  exact v.legal ok

theorem marker_profile (tag : UInt8) : marker tag = if tag = 254 then 3 else if tag = 255 then 8 else 1 := by rfl

theorem selected_widths (w : Nat) : (∃ tag, marker tag = w) ↔ WireWidth w := by
  constructor
  · rintro ⟨tag,rfl⟩
    rw [marker_profile]
    split <;> first | exact Or.inr (Or.inl rfl) | (split <;> simp [WireWidth])
  · rintro (rfl|rfl|rfl)
    · exact ⟨0,rfl⟩
    · exact ⟨254,rfl⟩
    · exact ⟨255,rfl⟩

theorem saved_correct : saved = savedHeader := by
  funext a r w
  simp [saved, savedHeader, header_correct]

theorem boundary_flags {a : Nat} (input : 0 < a) (positive : ∀ n ∈ cuts, 0 < n) :
    let widths := fun w => ∃ tag, marker tag = w
    (HeaderAtWith widths saved live cuts a false ∧ HeaderAtWith widths saved live cuts a true) ↔
      cuts.sum+a = 1 ∨ cuts.sum+a = 3 := by
  have eq : live = step := funext fun _ => funext fun _ => funext fun _ =>
    funext fun _ => funext fun _ => funext fun _ => live_correct ..
  have widthEq : (fun w => ∃ tag, marker tag = w) = WireWidth := funext fun w => propext (selected_widths w)
  dsimp only
  rw [saved_correct, eq, widthEq]
  exact boundary_ambiguity input positive

theorem committed_debt (v : Visit) : after v = (emitted v).nextDebt := by
  rcases v with ⟨a,r,w,l,m,d⟩
  simp only [after, emitted, live_correct, step, header_correct, body_correct]
  by_cases fresh : d = 0
  · simp only [fresh, beq_self_eq_true, ↓reduceIte]
    split <;> first | rfl | (split <;> rfl)
  · simp [fresh, Step.nextDebt]

/-- A partial header retains its read index and width until the next call;
    the next fresh header obtains its effective width from its marker. -/
def nextHeader (v : Visit) : Option (Nat × Nat) :=
  if v.debt == 0 then (saved v.available v.read v.width).map (fun r => (r,v.width)) else none

def headerMatches (pending : Option (Nat × Nat)) (v : Visit) : Prop :=
  v.debt = 0 → match pending with
    | none => v.read = 0 ∧ ∃ tag, marker tag = v.width
    | some (r,w) => v.read = r ∧ v.width = w

/-- Live calls on a single configured decoder. A size rejection admits an
    empty suffix and has zero active debt for the terminal observation. -/
inductive ParserCalls (limit : Nat) : Option (Nat × Nat) → Nat → List Visit → Nat → Prop where
  | nil : ParserCalls limit pending debt [] debt
  | cons (ok : v.Valid) (config : v.configured = limit) (header : headerMatches pending v)
      (terminal : after v = none → vs = [])
      (tail : ParserCalls limit (nextHeader v) ((after v).getD 0) vs final) :
      ParserCalls limit pending v.debt (v :: vs) final

theorem ParserCalls.run (h : ParserCalls k pending d vs final) (stored : Nat) : Metadata.Run stored d vs final := by
  induction h generalizing stored with
  | nil => exact .nil
  | cons ok _ _ terminal _ ih =>
    simp only [committed_debt, emitted_result] at terminal ih
    exact .cons ok terminal (ih _)

theorem source_metadata_iff (x : ParserCalls k none 0 xs a) (y : ParserCalls l none 0 ys b)
    (same : xs.map (fun v => (emitted v).summary) = ys.map (fun v => (emitted v).summary)) :
    reports left xs = reports right ys ↔ a = b := by
  rw [reports_correct, reports_correct]
  apply Metadata.metadata_iff_debt (x.run left) (y.run right)
  simpa only [emitted, live_correct, Metadata.counts, Visit.result] using same

/-- Every admitted debt is attained by one fresh three-byte input. The
    positive cases use the two-octet length; the zero case stops inside the
    eight-byte header. The numeric interpretation of a full header is given. -/
theorem source_three_byte (within : d ≤ k) :
    ∃ v, ParserCalls k none 0 [v] d ∧ (emitted v).summary = (3,0,.more) ∧
      (reported v 0).length = d := by
  let v := Metadata.threeByteVisit k d
  obtain ⟨ok,q,length,out⟩ := Metadata.prefix_word within
  have initial : v.debt = 0 := rfl
  have tag : headerMatches none v := by
    intro _
    refine ⟨rfl,?_⟩
    by_cases zero : d = 0
    · exact ⟨255, by simp [v,Metadata.threeByteVisit,zero,marker_profile]⟩
    · exact ⟨254, by simp [v,Metadata.threeByteVisit,zero,marker_profile]⟩
  have post : (after v).getD 0 = d := by
    rw [committed_debt,emitted_result]
    exact out
  refine ⟨v,?_,?_,?_⟩
  · simpa only [initial,post] using ParserCalls.cons (limit := k) (v := v) (vs := []) ok
      rfl tag (fun _ => rfl) ParserCalls.nil
  · rw [emitted_result]
    exact q
  · rw [reported_correct]
    exact length

theorem ParserCalls.fixed (h : ParserCalls k pending debt vs final) : ∀ v ∈ vs, v.configured = k := by
  induction h with
  | nil => simp
  | cons _ config _ _ _ ih => simpa only [List.forall_mem_cons] using And.intro config ih

theorem source_debt_alphabet (positive : 0 < k) :
    (∃ vs, ParserCalls k none 0 vs d ∧ vs.map (fun v => (emitted v).summary) = [(3,0,.more)]) ↔ d ≤ k := by
  constructor
  · rintro ⟨_,h,_⟩
    exact (h.run 0).bounded positive (Nat.zero_le _) h.fixed
  · intro within
    obtain ⟨v,h,q,_⟩ := source_three_byte within
    exact ⟨[v],h,by simp [q]⟩

theorem observes_flags (s : Step) (assembly observer : Bool) :
    observe assembly observer s =
      dispatch s.summary.2.2 assembly observer s.flags.1 s.flags.2 (decide (0 < s.summary.2.1)) := by
  cases s <;> simp [observe, owner_dispatch, Step.summary, Step.flags, Nat.sub_pos_iff_lt]

/-- Consecutive eligible invocations on one decoder, including prefixes ending
    before the next invocation. The next call reads the committed payload debt. -/
inductive Calls : List Visit → Prop where
  | nil : Calls []
  | last (ok : v.Valid) : Calls [v]
  | next (ok : v.Valid) (same : after v = some w.debt) (rest : Calls (w :: ws)) :
      Calls (v :: w :: ws)

theorem calls_trace (h : Calls vs) :
    Trace ((vs.head?.map Visit.debt).getD 0 == 0) (vs.map emitted) := by
  induction h with
  | nil => exact .nil
  | last ok => exact .last (emitted_legal _ ok)
  | next ok same rest ih =>
    exact .next (emitted_legal _ ok) ((committed_debt _).symm.trans same) ih

theorem flags_of_calls (h : Calls vs) :
    reconstruct ((vs.map emitted).map Step.summary) (lastBit (vs.map emitted)) =
      (vs.map emitted).map Step.flags :=
  (calls_trace h).reconstruct

/-- Every choice of fresh endpoint flags has the same tagged count transcript
    in a fixed order of visits to distinct endpoints. -/
theorem tagged_flags (order : List ι) (bits : ι → Bool) :
    (order.map (fun i => (i,(emitted (Endpoints.first (bits i))).summary))) =
      order.map (fun i => (i,(1,0,Status.more))) ∧
    (order.map (fun i => (i,lastBit [emitted (Endpoints.first (bits i))]))) =
      order.map (fun i => (i,bits i)) := by
  simpa only [emitted, live_correct, Visit.result] using Endpoints.tagged_frontiers order bits

#print axioms tagged_flags
#print axioms chunk_length_correct
#print axioms reported_correct
#print axioms source_metadata_iff
#print axioms source_three_byte
#print axioms source_debt_alphabet
#print axioms selected_widths
#print axioms saved_correct
#print axioms boundary_flags
#print axioms committed_debt
#print axioms observes_flags
#print axioms flags_of_calls
#print axioms matched_fragment
#print axioms live_bounded
#print axioms live_correct
#print axioms live_fragment
#print axioms issued_fragment
#print axioms zero_payload_observations
#print axioms counts_insufficient
end Urex.Decoder.Source
`
