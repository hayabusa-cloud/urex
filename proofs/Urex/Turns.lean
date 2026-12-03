/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Close

namespace Urex.Receipt.Custody
open Ledger

/-- A failed record-generation check refunds a booking that actually succeeded.
    The wrapped allocator head, if any, stays quarantined. -/
def claim (w : Heap) (p : Place) (e : Endpoint) (v : Vector) (cls : Bool) (recordFresh : Bool) : Heap :=
  match w.fields p.field with
  | some _ => w
  | none =>
    let booked := acquire w p.field e v cls
    if recordFresh then booked else refund booked p.field

theorem claim_stable (ok : Stable w) (p : Place) : Stable (claim w p e v cls fresh) := by
  unfold claim
  split
  · exact ok
  · split
    · exact reserve_stable ok p
    · exact give_stable (reserve_stable ok p) p

/-- The provider books input first. If the second call refuses, the first
    booking is returned at its original generation. -/
def prepare (w : Heap) (e : Endpoint) (blocks : Nat) (controlFits : Bool)
    (inputKey : Field := .input) (controlKey : Field := .control) : Heap :=
  if (w.fields inputKey).isSome || (w.fields controlKey).isSome then w
  else
    let a := acquire w inputKey e (Framed.inputAmount blocks) false
    if !(a.fields inputKey).isSome then a
    else
      let b := if controlFits then acquire a controlKey e Framed.controlAmount true else a
      if (b.fields controlKey).isSome then b else refund b inputKey

theorem prepare_stable (ok : Stable w) (e : Endpoint) (blocks : Nat) (fits : Bool)
    (inputKey : Field := .input) (controlKey : Field := .control)
    (keepInput : temporary inputKey = false := by decide) (keepControl : temporary controlKey = false := by decide) :
    Stable (prepare w e blocks fits inputKey controlKey) := by
  let a := acquire w inputKey e (Framed.inputAmount blocks) false
  let b := if fits then acquire a controlKey e Framed.controlAmount true else a
  have ha : Stable a := acquire_stable ok _ keepInput
  have hb : Stable b := by
    unfold b
    split
    · exact acquire_stable ha _ keepControl
    · exact ha
  change Stable (if (w.fields inputKey).isSome || (w.fields controlKey).isSome then w else
    if !(a.fields inputKey).isSome then a else if (b.fields controlKey).isSome then b else refund b inputKey)
  split
  · exact ok
  · split
    · exact ha
    · split
      · exact hb
      · exact refund_stable hb inputKey

/-- An inbox discard can return any finite batch of messages. Each count is
    the number of outstanding spans at the inner inputKey-release call. -/
def discard (p : Reads) (w : Heap) (ended : Bool) (batch : List (Nat × Nat)) : Heap :=
  batch.foldl (fun s m => returnMessage p m.1 ended m.2 s) w

theorem discard_stable (ok : Stable w) (batch : List (Nat × Nat)) :
    Stable (discard proper w ended batch) := by
  induction batch generalizing w with
  | nil => exact ok
  | cons _ _ ih => exact ih (message_stable ok)

inductive Turn where
  | prepare (ep : Endpoint) (blocks : Nat) (controlFits : Bool)
  | arm (slot : Nat) (ep : Endpoint) (spans : Nat) (recordFresh : Bool)
  | borrow (slot : Nat) (ep : Endpoint) (size : Nat) (recordFresh : Bool)
  | returnMessage (slot : Nat) (settled : Bool) (loansAfter : Nat)
  | stop (batch : List (Nat × Nat))
  | settle (closing : Bool) (fd : Int) (routes : List Close.Route) (batch : List (Nat × Nat)) (loans : Nat)
  | returnOutput (slot : Nat) (eligible : Bool)
  | idle

def advance (p : Reads) (scan : Close.Scan) (w : Heap) : Turn → Heap
  | .prepare e n fit => prepare w e n fit
  | .arm i e n fresh => claim w (.message i) e (Framed.messageAmount n) false fresh
  | .borrow i e n fresh => claim w (.output i) e (framedAmount ((n+8191)/8192) 8) false fresh
  | .returnMessage i ended loans => returnMessage p i ended loans w
  | .stop batch => discard p w false batch
  | .settle closing fd routes batch loans =>
    if Close.permits scan closing fd routes then settledTail p loans (discard p w true batch) else w
  | .returnOutput i allowed => if allowed then refund w (.output i) else w
  | .idle => w

theorem advance_stable (ok : Stable w) (op : Turn) : Stable (advance proper Close.checked w op) := by
  cases op with
  | prepare => exact prepare_stable ok ..
  | arm => exact claim_stable ok (.message _)
  | borrow => exact claim_stable ok (.output _)
  | returnMessage => exact message_stable ok
  | stop => exact discard_stable ok _
  | settle => simp only [advance]; split <;> first | exact settled_stable (discard_stable ok _) | exact ok
  | returnOutput => simp only [advance]; split <;> first | exact give_stable ok (.output _) | exact ok
  | idle => exact ok

theorem stable_schedule (ok : Stable w) (schedule : List Turn) :
    Stable (schedule.foldl (advance proper Close.checked) w) := by
  induction schedule generalizing w with
  | nil => exact ok
  | cons t _ ih => exact ih (advance_stable ok t)

theorem initialized_schedule (o n ctl : Nat) (schedule : List Turn) :
    Stable (schedule.foldl (advance proper Close.checked) (initial o n ctl)) :=
  stable_schedule (initially_stable o n ctl) schedule

theorem prepare_other (w : Heap) (e : Endpoint) (n : Nat) (fit : Bool)
    (inputKey controlKey : Field) (offInput : key ≠ inputKey) (offControl : key ≠ controlKey) :
    (prepare w e n fit inputKey controlKey).fields key = w.fields key := by
  let a := acquire w inputKey e (Framed.inputAmount n) false
  let b := if fit then acquire a controlKey e Framed.controlAmount true else a
  have ha : a.fields key = w.fields key := acquire_other w offInput
  have hb : b.fields key = w.fields key := by
    unfold b
    split
    · exact (acquire_other a offControl).trans ha
    · exact ha
  change (if (w.fields inputKey).isSome || (w.fields controlKey).isSome then w else
    if !(a.fields inputKey).isSome then a else if (b.fields controlKey).isSome then b else refund b inputKey).fields _ = _
  split
  · rfl
  · split
    · exact ha
    · split
      · exact hb
      · simpa [refund_fields,offInput] using hb

private theorem existing_output (w : Heap) (p : Place) (stored : w.fields (.output i) = some b) :
    (claim w p e v cls fresh).fields (.output i) = some b := by
  by_cases same : p.field = .output i
  · simp [claim,same,stored]
  · unfold claim
    split
    · exact stored
    · have keep := (acquire_other (e := e) (v := v) (cls := cls) w (Ne.symm same)).trans stored
      split
      · exact keep
      · simpa [refund_fields,Ne.symm same] using keep

private theorem discard_output (w : Heap) (batch : List (Nat × Nat)) :
    (discard proper w ended batch).fields (.output i) = w.fields (.output i) := by
  induction batch generalizing w with
  | nil => rfl
  | cons m rest ih => exact (ih _).trans (message_preserves_output w m.1 i ended m.2)

private theorem tail_output (w : Heap) (loans i : Nat) :
    (settledTail proper loans w).fields (.output i) = w.fields (.output i) := by
  dsimp only [settledTail]
  rw [input_fields _ _ (by simp) (by simp)]
  simp [refund_fields,save,change]

def Turn.returns (i : Nat) : Turn → Bool
  | .returnOutput j eligible => j == i && eligible | _ => false

theorem preserves_output (stored : w.fields (.output i) = some b) (t : Turn) (keep : t.returns i = false) :
    (advance proper Close.checked w t).fields (.output i) = some b := by
  cases t with
  | prepare e n fit => exact (prepare_other w e n fit .input .control (by simp) (by simp)).trans stored
  | arm | borrow => exact existing_output w _ stored
  | returnMessage j ended loans => exact (message_preserves_output w j i ended loans).trans stored
  | stop batch => exact (discard_output w batch).trans stored
  | settle _ _ _ batch loans =>
    simp only [advance]
    split
    · exact (tail_output _ loans i).trans ((discard_output w batch).trans stored)
    · exact stored
  | returnOutput j allowed =>
    cases allowed <;> simp_all [Turn.returns,advance,refund_fields,Ne.symm]
  | idle => exact stored

/-- After arbitrary intervening turns the same physical ticket is still held,
    keeps its exact vector and prevents the endpoint finalizer. -/
theorem held_across_schedule (ok : Stable w) (stored : w.fields (.output i) = some b) (schedule : List Turn)
    (pending : ∀ t ∈ schedule, t.returns i = false) :
    let next := schedule.foldl (advance proper Close.checked) w
    next.fields (.output i) = some b ∧ Owns next.ledger b ∧ next.ledger.claims b.endpoint.slot ≠ 0 := by
  have untouched : (schedule.foldl (advance proper Close.checked) w).fields (.output i) = some b := by
    induction schedule generalizing w with
    | nil => exact stored
    | cons t rest ih =>
      exact ih (advance_stable ok t) (preserves_output stored t (pending _ (by simp)))
        (fun u hu => pending u (by simp [hu]))
  have stable := stable_schedule ok schedule
  exact ⟨untouched,stable.owned _ _ untouched,fun eq =>
    (claims_zero_iff stable.toConsistent _).mp eq _ _ untouched rfl⟩

end Urex.Receipt.Custody
