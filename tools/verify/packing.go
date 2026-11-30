// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"strconv"
)

func packingSource(decls map[string]ast.Node) (string, error) {
	envelope, ok := decls["inputEnvelope"].(*ast.FuncDecl)
	if !ok || len(envelope.Body.List) != 1 {
		return "", fmt.Errorf("missing payload envelope")
	}
	ret, ok := envelope.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return "", fmt.Errorf("unsupported payload envelope")
	}
	newFramed, ok := decls["NewFramed"].(*ast.FuncDecl)
	if !ok {
		return "", fmt.Errorf("missing framed constructor")
	}
	minimum, err := localDefinition(newFramed, "minimum")
	if err != nil {
		return "", err
	}
	array, ok := decls["messageRecord.spans"].(*ast.ArrayType)
	if !ok || array.Len == nil || syntax(array.Elt) != "inputSpan" {
		return "", fmt.Errorf("missing message span array")
	}
	slots, err := strconv.Atoi(syntax(array.Len))
	if err != nil || slots < 0 {
		return "", fmt.Errorf("unsupported message span array length")
	}
	// On the positive admitted length and block size these numerators are
	// nonnegative. The constructor checks the slot product before multiplying.
	// An arbitrary signed subexpression has no such interpretation in Nat.
	perMessage, defined := map[string]string{
		"1 + (length+iobuf.BufferSizeMedium-2)/iobuf.BufferSizeMedium": "(1 + ((limit+b-2)/b))",
		"1 + (length-1)/iobuf.BufferSizeMedium":                        "(1 + ((limit-1)/b))",
	}[syntax(ast.Unparen(ret.Results[0]))]
	arena, counted := map[string]string{
		"o.Messages * spans": "(slots * perMessage)", "o.Messages*spans - 1": "(slots * perMessage - 1)",
	}[syntax(ast.Unparen(minimum.Rhs[0]))]
	if !defined || !counted {
		return "", fmt.Errorf("unsupported packing arithmetic: %s, %s", syntax(ret.Results[0]), syntax(minimum.Rhs[0]))
	}
	minimum.Rhs[0], err = parser.ParseExpr("o.Messages * spans")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`
namespace Urex.Packing.Source
def backingPerMessage (b limit : Nat) : Nat := %s
def provision (slots perMessage : Nat) : Nat := %s
def metadataSlots : Nat := %d

theorem span_bound_correct (b limit : Nat) (block : 1 < b) (positive : 0 < limit) :
    backingPerMessage b limit = envelope b limit := by
  have offset : limit+b-2 = b-1+(limit-1) := by omega
  simp [backingPerMessage,envelope,spans,Nat.ne_of_gt positive,offset,Nat.add_comm 1]

theorem arena_correct (slots perMessage : Nat) : provision slots perMessage = slots*perMessage := by rfl

theorem metadata_fits (positive : 0 < limit) (allowed : limit ≤ 16384) :
    backingPerMessage 8192 limit ≤ metadataSlots := by
  rw [span_bound_correct _ _ (by decide) positive]
  exact Nat.le_trans (bounded (by decide : 0 < 8192) (by decide : 8191 < 8192) allowed) (by decide)

theorem source_room (block : 1 < b) (offsetIn : offset < b) (unfinished : n < limit)
    (boundary : n = 0 ∨ ∃ j, offset+n = b*j) (held : List Nat)
    (free : held.length < slots) (fits : ∀ x ∈ held, x ≤ backingPerMessage b limit) :
    held.sum + spans b offset n < provision slots (backingPerMessage b limit) := by
  rw [arena_correct,span_bound_correct _ _ block (by omega)]
  simp only [span_bound_correct _ _ block (by omega : 0 < limit)] at fits
  exact arena_room (by omega) offsetIn unfinished boundary held free fits

theorem source_writable (block : 1 < b) (offsetIn : offset < b) (unfinished : n < limit)
    (boundary : n = 0 ∨ ∃ j, offset+n = b*j) (older : List (List Nat)) (current : List Nat)
    (free : older.length < slots) (fits : ∀ r ∈ older, r.length ≤ backingPerMessage b limit)
    (prefixPins : current.length = spans b offset n) :
    ∃ i < provision slots (backingPerMessage b limit), i ∉ older.flatten ++ current := by
  rw [arena_correct,span_bound_correct _ _ block (by omega)]
  rw [span_bound_correct _ _ block (by omega : 0 < limit)] at fits
  exact writable_block (by omega) offsetIn unfinished boundary older current free fits prefixPins

theorem source_saturation (block : 1 < b) (positive : 0 < limit) (headerFits : header < b) (slots : Nat) :
    ∃ pos held, Wire 1 header limit slots pos held ∧ held.length = slots ∧
      ∀ j, covers b limit held j ↔ j < provision slots (backingPerMessage b limit) := by
  rw [arena_correct,span_bound_correct _ _ block positive]
  obtain ⟨pos,held,run,len,_,occupied⟩ := disjoint_wire positive headerFits slots (Nat.le_refl slots)
  exact ⟨pos,held,run,len,occupied⟩
#print axioms metadata_fits
#print axioms source_writable
#print axioms source_saturation
end Urex.Packing.Source
`, perMessage, arena, slots), nil
}
