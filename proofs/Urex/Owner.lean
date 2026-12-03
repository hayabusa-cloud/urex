/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Custody

namespace Urex.Receipt.Custody
open Ledger

/-- Source operands at the three saved-ticket reads. Indices refer to the same
    connection throughout one serialized call. -/
structure Reads where
  message : Nat → Field
  input : Field
  control : Field

def proper : Reads := ⟨Field.message, .input, .control⟩

def releaseInput (p : Reads) (settled : Bool) (loans : Nat) (w : Heap) : Heap :=
  if settled && loans == 0 && (w.fields .input).isSome then
    refund (save w p.input .input .savedInput) .savedInput
  else w

def returnMessage (p : Reads) (i : Nat) (settled : Bool) (loansAfter : Nat) (w : Heap) : Heap :=
  let saved := save w (p.message i) (.message i) (.savedMessage i)
  refund (releaseInput p settled loansAfter saved) (.savedMessage i)

/-- The preceding stop/discard and selected completion have returned here. -/
def settledTail (p : Reads) (loans : Nat) (w : Heap) : Heap :=
  let saved := save w p.control .control .savedControl
  releaseInput p true loans (refund saved .savedControl)

theorem refund_fields (w : Heap) (k j : Field) :
    (refund w k).fields j = if j = k then none else w.fields j := by
  cases h : w.fields k with
  | none => by_cases eq : j = k <;> simp_all [refund]
  | some _ => simp [refund,h,change]

theorem saved_refund (w : Heap) (src dst : Field) (vacant : w.fields dst = none) (ne : src ≠ dst) :
    refund (save w src src dst) dst = refund w src := by
  cases w with
  | mk ledger fields =>
    change fields dst = none at vacant
    cases h : fields src with
    | none =>
      simp [refund,save,change,h]
      funext k
      by_cases a : k = dst <;> by_cases b : k = src <;> simp_all [change]
    | some v =>
      simp [refund,save,change,h]
      funext k
      by_cases a : k = dst <;> by_cases b : k = src <;> simp_all [change]

/-- The nested input return can observe the outer message temporary. It touches
    neither an output nor the message ticket waiting for its own debit. -/
theorem release_input_effect (w : Heap) (endOfHost : Bool) (loans : Nat) (free : w.fields .savedInput = none) :
    releaseInput proper endOfHost loans w =
      if endOfHost && loans == 0 && (w.fields .input).isSome then refund w .input else w := by
  unfold releaseInput
  split
  · exact saved_refund w .input .savedInput free (by decide)
  · rfl

theorem input_consistent (ok : Consistent w) (free : w.fields .savedInput = none) :
    Consistent (releaseInput proper ended loans w) := by
  rw [release_input_effect w _ _ free]
  split
  · exact refund_consistent ok
  · exact ok

theorem message_consistent (ok : Consistent w) (tmp : w.fields (.savedMessage i) = none)
    (input : w.fields .savedInput = none) : Consistent (returnMessage proper i ended loans w) := by
  apply refund_consistent
  apply input_consistent
  · exact save_consistent ok tmp (by simp [proper])
  · simpa [save,change] using input

theorem tail_consistent (ok : Consistent w) (ctl : w.fields .savedControl = none)
    (input : w.fields .savedInput = none) : Consistent (settledTail proper loans w) := by
  change Consistent (releaseInput proper true loans (refund (save w .control .control .savedControl) .savedControl))
  rw [saved_refund w .control .savedControl ctl (by decide)]
  apply input_consistent (refund_consistent ok)
  simpa [refund_fields] using input

/-- Output ownership is invariant across the whole message call, even when its
    nested input release can invoke an immediate or deferred finalizer. -/
theorem message_preserves_output (w : Heap) (i j : Nat) (ended : Bool) (loans : Nat) :
    (returnMessage proper i ended loans w).fields (.output j) = w.fields (.output j) := by
  unfold returnMessage
  rw [refund_fields]
  simp only [reduceCtorEq,ite_false]
  unfold releaseInput
  split <;> simp [refund_fields,save,change]

/-- At the exact finalizer recheck, every extant field or saved ticket of the
    resident forbids release. The iff also gives the converse at zero claims. -/
theorem finalizer_cut (ok : Consistent w) (i depth : Nat) :
    Framed.finishQueued true depth (w.ledger.claims i) = true ↔
      depth = 0 ∧ ∀ f b, w.fields f = some b → b.endpoint.slot ≠ i := by
  rw [(Framed.finalizer_cut true true true (w.ledger.claims i)).2,claims_zero_iff ok]

inductive Place where | input | control | message (i : Nat) | output (i : Nat)

def Place.field : Place → Field
  | .input => .input | .control => .control | .message i => .message i | .output i => .output i

def temporary : Field → Bool
  | .savedInput | .savedControl | .savedMessage _ => true | _ => false

structure Stable (w : Heap) : Prop extends Consistent w where
  stack : ∀ k, temporary k = true → w.fields k = none

theorem initially_stable (o cap ctl : Nat) : Stable (initial o cap ctl) :=
  ⟨initial_consistent ..,fun _ _ => rfl⟩

theorem acquire_other (w : Heap) (different : j ≠ k) :
    (acquire w k e v cls).fields j = w.fields j := by
  unfold acquire
  split
  · split <;> simp [attach,exhausted,change,different]
  · rfl

theorem acquire_stable (ok : Stable w) (key : Field) (durable : temporary key = false) :
    Stable (acquire w key e v cls) := by
  refine ⟨acquire_consistent ok.toConsistent,?_⟩
  intro j tmp
  have ne : j ≠ key := fun eq => by simp [eq,durable] at tmp
  rw [acquire_other w ne]
  exact ok.stack j tmp

theorem reserve_stable (ok : Stable w) (p : Place) : Stable (acquire w p.field e v cls) :=
  acquire_stable ok _ (by cases p <;> rfl)

theorem refund_stable (ok : Stable w) (key : Field) : Stable (refund w key) := by
  refine ⟨refund_consistent ok.toConsistent,?_⟩
  intro j tmp
  rw [refund_fields]
  split
  · rfl
  · exact ok.stack j tmp

theorem give_stable (ok : Stable w) (p : Place) : Stable (refund w p.field) :=
  refund_stable ok _

theorem input_fields (w : Heap) (k : Field) (neq : k ≠ .input) (localNe : k ≠ .savedInput) :
    (releaseInput proper ended loans w).fields k = w.fields k := by
  unfold releaseInput
  split <;> simp [refund_fields,save,change,neq,localNe]

theorem message_stable (ok : Stable w) : Stable (returnMessage proper i ended loans w) := by
  refine ⟨message_consistent ok.toConsistent (ok.stack _ rfl) (ok.stack _ rfl),?_⟩
  intro k tmp
  unfold returnMessage
  rw [refund_fields]
  split
  · rfl
  · rename_i ne
    cases k <;> simp [temporary] at tmp
    case savedInput =>
      unfold releaseInput
      split <;> simp [refund_fields,save,change,ok.stack .savedInput rfl]
    case savedControl => rw [input_fields _ _ (by decide) (by decide)]; simpa [save,change] using ok.stack .savedControl rfl
    case savedMessage j =>
      rw [input_fields _ _ (by simp) (by simp)]
      simpa [save,change,ne] using ok.stack (.savedMessage j) rfl

theorem input_stable (ok : Stable w) : Stable (releaseInput proper ended loans w) := by
  rw [release_input_effect w _ _ (ok.stack _ rfl)]
  split
  · exact give_stable ok .input
  · exact ok

theorem settled_stable (ok : Stable w) : Stable (settledTail proper loans w) := by
  change Stable (releaseInput proper true loans (refund (save w .control .control .savedControl) .savedControl))
  rw [saved_refund w _ _ (ok.stack _ rfl) (by decide)]
  exact input_stable (give_stable ok .control)

/-- A constructor-reachable witness. Message and output are both live. Their
    vectors agree, so checking aggregate resource usage would miss the swap. -/
def witnessEndpoint : Endpoint := ⟨some 1, 0, 1⟩
def witnessHeap : Heap :=
  let w := initial 1 4 1
  let v := Framed.messageAmount 1
  acquire (acquire w (.output 0) witnessEndpoint v false) (.message 0) witnessEndpoint v false

def keepsSelected (p : Reads) : Bool :=
  match witnessHeap.fields (.output 0) with
  | none => false
  | some b =>
    let w := returnMessage p 0 false 0 witnessHeap
    decide (validTicket w.ledger b.ticket) &&
      !(w.ledger.cells 2).live && w.ledger.claims 0 == 1

theorem witness_reachable : Consistent witnessHeap := by
  unfold witnessHeap
  exact acquire_consistent (acquire_consistent (initial_consistent 1 4 1))

theorem correct_message_ticket : keepsSelected proper = true := by decide
theorem other_live_ticket_fails : keepsSelected {proper with message := fun _ => .output 0} = false := by decide

end Urex.Receipt.Custody
