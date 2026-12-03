/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.PacketRetry

/-- Histories are newest first. Each observation is made at an owner boundary
    after the named TX target and any referencing control have settled. -/
inductive Event (Host : Type) where
  | send (host : Host) (wouldBlock : Bool)
  | poll (host : Host) (ready : Bool)
  | refused (host : Host)

variable {Host : Type} [DecidableEq Host]

private def Event.update (host : Host) : Event Host → Option Bool
  | .send h blocked => if h = host then some blocked else none
  | .poll h ready => if h = host then some (!ready) else none
  | .refused _ => none

/-- Whether a parked producer still needs a socket observation. -/
def needsWatch (host : Host) : List (Event Host) → Bool
  | [] => false
  | e :: past => (e.update host).getD (needsWatch host past)

inductive Intent where | offer | park
inductive Action where | publish | wake | watch
  deriving DecidableEq

/-- At the decision, the bound host is open, TX is idle, the sealed packet is
    eligible, and an SQ entry and ordinary context are free. A park observes
    the owner's service of a successfully registered submission wait. -/
def action (past : List (Event Host)) (host : Host) : Intent → Action
  | .offer => .publish
  | .park => if needsWatch host past then .watch else .wake

/-- Compare decisions after every common suffix of the projected events.
    A park query requires an available registration and a writability callback.
    A caller can separately inspect the result of a retained attempt. -/
def Equivalent (canPark : Host → Prop) (left right : List (Event Host)) : Prop :=
  ∀ (later : List (Event Host)) (h : Host) (i : Intent), (i = .park → canPark h) →
    action (later ++ left) h i = action (later ++ right) h i

private theorem after_common {left right : List (Event Host)} {h : Host}
    (same : needsWatch h left = needsWatch h right) (later : List (Event Host)) :
    needsWatch h (later ++ left) = needsWatch h (later ++ right) := by
  induction later with
  | nil => exact same
  | cons e rest ih => simp only [List.cons_append, needsWatch, ih]

theorem equivalent_iff (canPark : Host → Prop) (left right : List (Event Host)) :
    Equivalent canPark left right ↔
      ∀ h, canPark h → needsWatch h left = needsWatch h right := by
  constructor
  · intro eq h allowed
    have test := eq [] h .park (fun _ => allowed)
    cases a : needsWatch h left <;> cases b : needsWatch h right <;>
      simp_all [action]
  · intro agree later h i allowed
    cases i with
    | offer => rfl
    | park => simp only [action, after_common (agree h (allowed rfl)) later]

/-- Independent send outcomes realize every combination on a finite set
    of hosts. This makes every coordinate in the equivalence test necessary. -/
theorem realize (hosts : List Host) (blocked : Host → Bool) (h : Host) (mem : h ∈ hosts) :
    needsWatch h (hosts.map (fun k => Event.send k (blocked k))) = blocked h := by
  induction hosts with
  | nil => simp at mem
  | cons k ks ih =>
    by_cases same : k = h
    · subst k
      simp [needsWatch, Event.update]
    · have tail : h ∈ ks := (List.mem_cons.mp mem).resolve_left (Ne.symm same)
      simp [needsWatch, Event.update, same, ih tail]

/-- A single predicate cannot mean both permission to publish and permission
    to wake without a socket observation, even with just one host. -/
theorem no_shared_gate :
    ¬ ∃ gate : List (Event Unit) → Bool, ∀ past,
      (gate past = true ↔ action past () .offer = .publish) ∧
      (gate past = true ↔ action past () .park = .wake) := by
  rintro ⟨_, valid⟩
  obtain ⟨offer, park⟩ := valid [.send () true]
  have wake := park.mp (offer.mpr rfl)
  cases wake

end Urex.PacketRetry
