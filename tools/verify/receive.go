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

// The active block and its initialized end determine the host binding.
// Go locals keep their values across subsequent field assignments.
type receiveReader struct{ err error }

func (r *receiveReader) reject(n ast.Node) string {
	if r.err == nil {
		r.err = fmt.Errorf("unsupported receive source: %s", syntax(n))
	}
	return ""
}

var receiveTerms = map[string]string{
	"c.active": "s.active", "c.cursor": "s.cursor", "c.length": "s.length", "b.end": "(s.ends block)",
	"inputPrepared": ".prepared", "inputIdle": ".idle", "inputInFlight": ".inFlight",
	"s.block": "span.block", "s.start": "span.first", "s.end": "span.stop",
	"start": "start", "end": "stop", "n": "n", "count": "count", "consumed": "consumed", "0": "0",
	"len(chunk.Data)": "size", "len(b.data)": "_capacity", "int(cqe.Res)": "res",
	"count <= 0": "(count ≤ 0)", "max(0, int(cqe.Res))": "(max 0 res)",
	"start + count": "(start + count)", "consumed - len(chunk.Data)": "(consumed - size)",
	"start + len(chunk.Data)": "(start + size)", "&c.inputs[c.active]": "s.active",
}

// Signed byte offsets and natural slot indices occupy different Lean types.
// Admit the operations on bounded receive spans, preserving their Go sites.
func (r *receiveReader) term(e ast.Expr) string {
	if value, ok := receiveTerms[syntax(ast.Unparen(e))]; ok {
		return value
	}
	return r.reject(e)
}

func (r *receiveReader) update(a *ast.AssignStmt) string {
	if len(a.Lhs) == 2 && len(a.Rhs) == 2 && a.Tok == token.ASSIGN &&
		syntax(a.Lhs[0]) == "c.cursor" && syntax(a.Lhs[1]) == "c.length" {
		return "s := {s with cursor := " + r.term(a.Rhs[0]) + ", length := " + r.term(a.Rhs[1]) + "}"
	}
	if len(a.Lhs) != 1 || len(a.Rhs) != 1 {
		return r.reject(a)
	}
	name, value := syntax(a.Lhs[0]), r.term(a.Rhs[0])
	if a.Tok == token.DEFINE {
		switch name {
		case "start":
			return "let start := " + value
		case "b":
			return "let block := " + value
		}
	}
	if a.Tok == token.ASSIGN {
		switch name {
		case "c.state.receiving":
			return "s := {s with phase := " + value + "}"
		case "b.end":
			return "s := s.setEnd block " + value
		case "c.active":
			return "s := {s with active := " + value + "}"
		}
	}
	return r.reject(a)
}

func (r *receiveReader) statements(stmts []ast.Stmt, indent string) string {
	var b strings.Builder
	for _, statement := range stmts {
		switch s := statement.(type) {
		case *ast.AssignStmt:
			fmt.Fprintln(&b, indent+r.update(s))
		case *ast.IfStmt:
			if s.Init != nil || s.Else != nil {
				return r.reject(s)
			}
			fmt.Fprintln(&b, indent+"if "+r.term(s.Cond)+" then")
			b.WriteString(r.statements(s.Body.List, indent+"  "))
		case *ast.ReturnStmt:
			if len(s.Results) != 0 {
				return r.reject(s)
			}
			fmt.Fprintln(&b, indent+"return s")
		default:
			return r.reject(s)
		}
	}
	return b.String()
}

// An operand is taken only from a unique site in a reviewed declaration.
func receiveSite[T ast.Node](fn *ast.FuncDecl, match func(T) bool) (T, error) {
	var result T
	count := 0
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if site, ok := n.(T); ok && match(site) {
			result = site
			count++
		}
		return true
	})
	if count != 1 {
		return result, fmt.Errorf("%s: found %d matching receive sites", fn.Name.Name, count)
	}
	return result, nil
}

func receiveCall(fn *ast.FuncDecl, name string, args int) (*ast.CallExpr, error) {
	return receiveSite(fn, func(c *ast.CallExpr) bool { return syntax(c.Fun) == name && len(c.Args) == args })
}

func receiveAdd(fn *ast.FuncDecl, name string) (*ast.AssignStmt, error) {
	return receiveSite(fn, func(a *ast.AssignStmt) bool {
		return a.Tok == token.ADD_ASSIGN && len(a.Lhs) == 1 && len(a.Rhs) == 1 && syntax(a.Lhs[0]) == name
	})
}

// The first guard excludes an outstanding target. Only the idle path
// selects storage. Both successful paths return the same suffix expression.
func receiveOffer(input, reading, submit *ast.FuncDecl) (string, error) {
	ret, err := receiveSite(reading, func(*ast.ReturnStmt) bool { return true })
	if err != nil || len(ret.Results) != 1 {
		return "", fmt.Errorf("missing receive ownership test")
	}
	held, err := callbackOperand(&ret.Results[0],
		"s != nil && s.receiving == inputInFlight", "present && phase == .inFlight",
		"s != nil && s.receiving != inputIdle", "present && phase != .idle")
	if err != nil {
		return "", err
	}
	prepare, err := receiveSite(input, func(g *ast.IfStmt) bool {
		return len(g.Body.List) > 0 && syntax(g.Body.List[len(g.Body.List)-1]) == "c.state.receiving = inputPrepared"
	})
	if err != nil {
		return "", err
	}
	fresh, err := callbackOperand(&prepare.Cond, "c.state.receiving == inputIdle", "s.phase == .idle",
		"c.state.receiving != inputInFlight", "s.phase != .inFlight")
	if err != nil {
		return "", err
	}
	view, err := receiveSite(input, func(s *ast.SliceExpr) bool { return syntax(s.X) == "b.data" })
	if err != nil || view.Low == nil || view.High != nil || view.Max != nil {
		return "", fmt.Errorf("missing writable suffix")
	}
	low, err := callbackOperand(&view.Low, "b.end", "s.ends s.active", "0", "0")
	if err != nil {
		return "", err
	}
	post, err := receiveSite(submit, func(a *ast.AssignStmt) bool {
		return a.Tok == token.ASSIGN && len(a.Lhs) == 1 && len(a.Rhs) == 1 && syntax(a.Lhs[0]) == "state.receiving"
	})
	if err != nil {
		return "", err
	}
	phase, err := callbackOperand(&post.Rhs[0], "inputInFlight", ".inFlight", "inputPrepared", ".prepared")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`
def reading (present : Bool) (phase : Phase) : Bool := %s
def writable (s : State) : Binding := ⟨s.active, %s⟩
def offer (s : State) (fresh : Option Binding) :=
  if reading true s.phase then none else if %s then fresh else some (writable s)
def posted (s : State) := {s with phase := %s}

theorem writable_suffix (s : State) : writable s = s.binding := by rfl
theorem offer_exact (s : State) (fresh : Option Binding) : offer s fresh = s.offer fresh := by
  rcases s with ⟨phase, _⟩
  cases phase <;> rfl
theorem target_held (s : State) :
    reading true (posted s).phase = true ∧ (posted s).loan = some (writable s) := by
  exact ⟨rfl, rfl⟩
`, held, low, fresh, phase), nil
}

func receiveSource(decls map[string]ast.Node) (string, error) {
	var r receiveReader
	get := func(name string) *ast.FuncDecl {
		fn, ok := decls[name].(*ast.FuncDecl)
		if !ok {
			r.err = fmt.Errorf("missing %s", name)
		}
		return fn
	}
	complete, bytes := get("*Framed.inputComplete"), get("*inputBlock.bytes")
	decode, raw, message := get("*Framed.decode"), get("*ByteStream.deliver"), get("Message.Bytes")
	assemble, recv := get("*Framed.assemble"), get("*Runtime.onRecv")
	input, reading, submit := get("*Framed.inputBuffer"), get("*connSendState.isReading"), get("*Runtime.submitRecv")
	if r.err != nil {
		return "", r.err
	}
	offer, err := receiveOffer(input, reading, submit)
	if err != nil {
		return "", err
	}
	body := r.statements(complete.Body.List, "  ")
	if len(bytes.Body.List) != 1 {
		return "", fmt.Errorf("expected one receive slice return")
	}
	ret, ok := bytes.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return "", fmt.Errorf("missing receive slice return")
	}
	view, ok := ret.Results[0].(*ast.SliceExpr)
	if !ok || syntax(view.X) != "b.data" || view.Low == nil || view.High == nil {
		return "", fmt.Errorf("unsupported backing slice")
	}
	limit := "_capacity"
	if view.Max != nil {
		limit = r.term(view.Max)
	}
	call, err := receiveCall(recv, "f.inputComplete", 2)
	if err != nil {
		return "", err
	}
	result := r.term(call.Args[1])
	// Both live consumers select a block through their local pointer. The
	// held message indexes its saved span directly.
	var consumers []string
	for _, site := range []struct {
		fn            *ast.FuncDecl
		local, callee string
	}{
		{decode, "block", "block.bytes"}, {raw, "b", "b.bytes"}, {message, "", "c.inputs[s.block].bytes"},
	} {
		read, err := receiveCall(site.fn, site.callee, 2)
		if err != nil {
			return "", err
		}
		block := "span.block"
		if site.local != "" {
			b, err := localDefinition(site.fn, site.local)
			if err != nil {
				return "", err
			}
			block = r.term(b.Rhs[0])
		}
		consumers = append(consumers, "byteView capacity "+block+" "+r.term(read.Args[0])+" "+r.term(read.Args[1]))
	}
	cursor, err := receiveAdd(decode, "c.cursor")
	if err != nil {
		return "", err
	}
	step := r.term(cursor.Rhs[0])
	cursor.Rhs[0] = ast.NewIdent("n")
	base, err := localDefinition(decode, "start")
	if err != nil {
		return "", err
	}
	start, err := receiveAdd(assemble, "start")
	if err != nil {
		return "", err
	}
	skip := r.term(start.Rhs[0])
	start.Rhs[0], err = parser.ParseExpr("consumed - len(chunk.Data)")
	if err != nil {
		return "", err
	}
	end, err := localDefinition(assemble, "end")
	if err != nil {
		return "", err
	}
	var span []string
	for _, field := range []string{"block", "start", "end"} {
		value, err := callbackField(assemble, "inputSpan", field)
		if err != nil {
			return "", err
		}
		span = append(span, r.term(*value))
	}
	merge, err := receiveSite(assemble, func(s *ast.IfStmt) bool {
		return syntax(s.Cond) == "m.count > 0 && m.spans[m.count-1].block == c.active && m.spans[m.count-1].end == start"
	})
	if err != nil {
		return "", err
	}
	if len(merge.Body.List) != 1 {
		return "", fmt.Errorf("unexpected coalescing arm")
	}
	update, ok := merge.Body.List[0].(*ast.AssignStmt)
	if !ok || update.Tok != token.ASSIGN || len(update.Lhs) != 1 || len(update.Rhs) != 1 || syntax(update.Lhs[0]) != "m.spans[m.count-1].end" {
		return "", fmt.Errorf("unsupported coalesced span update")
	}
	mergedEnd, ok := map[string]string{"start": "piece.first", "end": "piece.stop"}[syntax(update.Rhs[0])]
	if !ok {
		return "", fmt.Errorf("unsupported coalesced span endpoint")
	}
	update.Rhs[0] = ast.NewIdent("end")
	defs := fmt.Sprintf(`
namespace Urex.Receive.Source
%s
def received (initial : State) (count : Int) : State := Id.run do
  let mut s := initial
%s  return s
def matched (s : State) (res : Int) := received s %s
def byteView (_capacity : Int) (block : Nat) (start stop : Int) : View := ⟨⟨block,%s,%s⟩,%s⟩
def decoderView (capacity : Int) (s : State) := %s
def streamView (capacity : Int) (s : State) := %s
def messageView (capacity : Int) (span : Span) := %s
def decodeStep (s : State) (n : Int) := {s with cursor := s.cursor + %s}
def stored (s : State) (consumed size : Int) : Span :=
  let start := %s
  let start := start + %s
  let stop := %s
  ⟨%s,%s,%s⟩
def merged (prior piece : Span) : Span :=
  {prior with stop := %s}
`, offer, body, result, r.term(view.Low), r.term(view.High), limit, consumers[0], consumers[1], consumers[2],
		step, r.term(base.Rhs[0]), skip, r.term(end.Rhs[0]), span[0], span[1], span[2],
		mergedEnd)
	if r.err != nil {
		return "", r.err
	}
	dispatch, err := chunkDispatch(decode)
	return defs + receiveTheorems + dispatch, err
}

const receiveTheorems = `
theorem receive_fields (s : State) (count : Int) : received s count = complete s count := by
  by_cases nonpos : count ≤ 0 <;> simp [received,complete,State.binding,State.setEnd,nonpos] <;> rfl

theorem matched_fields (s : State) (res : Int) : matched s res = complete s res := by
  rw [matched,receive_fields]
  by_cases nonpos : res ≤ 0
  · simp [Int.max_eq_left nonpos,complete,nonpos]
  · rw [Int.max_eq_right (by omega : 0 ≤ res)]

theorem completed_suffix {initial s : State} (pending : Pending initial s)
    (held : s.phase = .inFlight) (res : Int) (positive : 0 < res) :
    s.loan = some (writable initial) ∧
    (matched s res).unread =
      ⟨initial.binding.block, initial.binding.offset, initial.binding.offset + res⟩ := by
  rw [matched_fields, writable_suffix]
  exact pending.completed held res positive

theorem receive_capacity (capacity : Int) (block : Nat) (start stop : Int) :
    byteView capacity block start stop = (⟨block,start,stop⟩ : Span).view := by rfl

theorem decode_advance (s : State) (n : Int) : decodeStep s n = advance s n := by rfl

theorem stored_payload (s : State) (n size : Int) : stored s n size = payload s n size := by
  simp only [stored,payload,Span.mk.injEq]
  exact ⟨trivial,by omega,by omega⟩

theorem receive_prefix (s : State) (capacity res : Int) (positive : 0 < res) (ns : List Nat) :
    let next := ns.foldl (fun t (k : Nat) => decodeStep t k) (matched s res)
    let expected : View := ⟨⟨s.binding.block,s.binding.offset+(ns.sum : Int),s.binding.offset+res⟩,s.binding.offset+res⟩
    decoderView capacity next = expected ∧ streamView capacity next = expected := by
  dsimp only
  rw [matched_fields]
  have window := after_prefix decodeStep decode_advance s res positive ns
  simpa [decoderView,streamView,receive_capacity,State.unread] using And.intro window window

theorem matched_active (s : State) (res : Int) (positive : 0 < res) (ns : List Nat) :
    (ns.foldl (fun t (n : Nat) => decodeStep t n) (matched s res)).active = s.binding.block := by
  rw [matched_fields,advance_prefix decodeStep decode_advance]
  simp [complete,Int.not_le.mpr positive,State.setEnd]

theorem message_interval (capacity : Int) (s : State) (n size : Int) :
    messageView capacity (stored s n size) = (payload s n size).view := by
  rw [stored_payload]; rfl

theorem merged_end (a b : Span) : merged a b = {a with stop := b.stop} := by rfl

theorem partition_view (capacity : Int) (saved : Span) (ns : List Nat) :
    messageView capacity (ns.foldl (fun r (n : Nat) => merged r ⟨r.block,r.stop,r.stop+(n : Int)⟩) saved) =
      (⟨saved.block,saved.first,saved.stop+(ns.sum : Int)⟩ : Span).view := by
  rw [coalesce_prefix merged (fun a b _ _ => merged_end a b)]
  rfl

theorem matched_payload (s : State) (capacity res n size : Int) (ns : List Nat)
    (positive : 0 < res) (offsetValid : 0 ≤ s.binding.offset)
    (hostFits : s.binding.offset+res ≤ capacity) (stepFits : (ns.sum : Int)+n ≤ res)
    (payloadSize : 0 ≤ size ∧ size ≤ n) :
    let next := ns.foldl (fun t (k : Nat) => decodeStep t k) (matched s res)
    let view := messageView capacity (stored next n size)
    view.block = s.binding.block ∧
      view.first = s.binding.offset+(ns.sum : Int)+n-size ∧
      view.stop = s.binding.offset+(ns.sum : Int)+n ∧ view.limit = view.stop ∧
      0 ≤ view.first ∧ s.binding.offset ≤ view.first ∧ view.first ≤ view.stop ∧
      view.stop ≤ s.binding.offset+res ∧ view.limit ≤ capacity := by
  dsimp only
  rw [message_interval,matched_fields,advance_prefix decodeStep decode_advance]
  simp [complete,Int.not_le.mpr positive,payload,Span.view] <;> omega
#print axioms offer_exact
#print axioms target_held
#print axioms completed_suffix
#print axioms matched_fields
#print axioms receive_prefix
#print axioms matched_payload
#print axioms partition_view
end Urex.Receive.Source
`
