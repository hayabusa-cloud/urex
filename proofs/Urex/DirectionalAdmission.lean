/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Residency

namespace Urex.Residency.Directions

/-- Remaining policy capacity for admissions that keep their permits and slots. -/
structure Capacity where
  inbound : Nat
  outbound : Nat
  residents : Nat
  deriving DecidableEq

def Allows (c : Capacity) (i o : Nat) : Prop :=
  i ≤ c.inbound ∧ o ≤ c.outbound ∧ i + o ≤ c.residents

instance (c : Capacity) (i o : Nat) : Decidable (Allows c i o) := by
  unfold Allows; infer_instance

def single (c : Capacity) (outbound : Bool) : Bool :=
  if outbound then decide (Allows c 0 1) else decide (Allows c 1 0)

def spend (c : Capacity) (outbound : Bool) : Capacity :=
  if outbound then {c with outbound := c.outbound - 1, residents := c.residents - 1}
  else {c with inbound := c.inbound - 1, residents := c.residents - 1}

def replies (c : Capacity) : List Bool → List Bool
  | [] => []
  | d :: rest => if single c d then true :: replies (spend c d) rest else false :: replies c rest

/-- Each coordinate is an attainable maximum. The third records competition
    for physical slots when both directions retain successful admissions. -/
def canonical (c : Capacity) : Capacity :=
  ⟨min c.inbound c.residents, min c.outbound c.residents, min (c.inbound+c.outbound) c.residents⟩

private theorem inclusion (a b : Capacity) (covers : ∀ i o, Allows a i o → Allows b i o) :
    (canonical a).inbound ≤ (canonical b).inbound ∧ (canonical a).outbound ≤ (canonical b).outbound ∧
    (canonical a).residents ≤ (canonical b).residents := by
  let i := min a.inbound a.residents
  let o := min a.outbound a.residents
  let total := min (a.inbound + a.outbound) a.residents
  have first := covers i 0 (by dsimp [Allows,i]; omega)
  have second := covers 0 o (by dsimp [Allows,o]; omega)
  have both := covers i (total - i) (by dsimp [Allows,i,total]; omega)
  dsimp [Allows,i,o,total,canonical] at *
  omega

theorem all_requests (c : Capacity) (ds : List Bool) :
    replies c ds = List.replicate ds.length true ↔ Allows c (ds.count false) (ds.count true) := by
  induction ds generalizing c with
  | nil => simp [replies, Allows]
  | cons d rest ih =>
    cases d <;> simp [replies, single, List.replicate_succ] <;>
      split <;> simp_all [Allows, spend] <;> omega

private theorem congruent_replies (a b : Capacity) (ds : List Bool)
    (h : ∀ i o, Allows a i o ↔ Allows b i o) : replies a ds = replies b ds := by
  induction ds generalizing a b with
  | nil => rfl
  | cons d ds ih =>
    have eq : single a d = single b d := by simp [single,h]
    simp only [replies,← eq]
    split
    next ok =>
      congr 1
      apply ih
      intro i o
      cases d with
      | false =>
        have first := h 1 0
        have next := h (i+1) o
        simp [single,Allows,spend] at *
        omega
      | true =>
        have first := h 0 1
        have next := h i (o+1)
        simp [single,Allows,spend] at *
        omega
    next => rw [ih a b h]

theorem same_replies_iff (a b : Capacity) :
    (∀ ds, replies a ds = replies b ds) ↔ canonical a = canonical b := by
  constructor
  · intro same
    have supports (i o : Nat) : Allows a i o ↔ Allows b i o := by
      let ds := List.replicate i false ++ List.replicate o true
      have eq := (all_requests a ds).symm.trans ((same ds) ▸ all_requests b ds)
      simpa [ds,List.count_replicate] using eq
    obtain ⟨ai,ao,atotal⟩ := inclusion a b (fun i o => (supports i o).1)
    obtain ⟨bi,bo,btotal⟩ := inclusion b a (fun i o => (supports i o).2)
    exact Capacity.mk.injEq .. |>.mpr ⟨Nat.le_antisymm ai bi,Nat.le_antisymm ao bo,
      Nat.le_antisymm atotal btotal⟩
  · intro eq ds
    apply congruent_replies
    intro i o
    have reduced (c : Capacity) : Allows c i o ↔ Allows (canonical c) i o := by
      simp only [Allows,canonical]
      omega
    rw [reduced a,eq,← reduced b]

/-- Each direction, tried alone, observes one success in both policies.
    The mixed two-admission history distinguishes the shared physical limit. -/
theorem shared_limit :
    (∀ d, ∀ n, replies ⟨1,1,1⟩ (List.replicate n d) = replies ⟨1,1,2⟩ (List.replicate n d)) ∧
    replies ⟨1,1,1⟩ [false,true] = [true,false] ∧
    replies ⟨1,1,2⟩ [false,true] = [true,true] := by
  refine ⟨?_,by decide,by decide⟩
  intro d n
  cases n with
  | zero => rfl
  | succ n =>
    cases d <;> simp [List.replicate_succ, replies, single, Allows, spend]
    all_goals
      induction n with
      | zero => rfl
      | succ n ih => simpa [List.replicate_succ,replies,single,Allows] using ih

structure Window where
  inbound : Nat
  outbound : Nat
  free : List UInt64

def Window.capacity (w : Window) : Capacity := ⟨w.inbound,w.outbound,w.free.length⟩

/-- Policy admission from remaining directional permits. The Go source
    selects the direction independently for the capacity test and the debit. -/
def run (p : Admission.Program) (test debit : Bool → Bool) (w : Window) : List Bool → List Bool
  | [] => []
  | d :: rest =>
    let limit := if test d then w.outbound else w.inbound
    let (ok,s) := Admission.attempt p limit ⟨0,w.free⟩
    ok :: run p test debit
      ⟨if ok && !debit d then w.inbound-1 else w.inbound,
       if ok && debit d then w.outbound-1 else w.outbound,s.free⟩ rest

theorem usable_slots (ds : List Bool) (w : Window) (fresh : ∀ g ∈ w.free, g+1 ≠ 0) :
    run Admission.checked id id w ds = replies w.capacity ds := by
  induction ds generalizing w with
  | nil => rfl
  | cons d ds ih =>
    obtain ⟨inbound,outbound,free⟩ := w
    cases free with
    | nil =>
      cases d <;>
        simpa [run, Admission.attempt, Admission.checked, replies, single, Allows, Window.capacity] using
          ih ⟨inbound,outbound,[]⟩ fresh
    | cons g rest =>
      have head := fresh g (List.Mem.head _)
      have tail : ∀ x ∈ rest, x+1 ≠ 0 := fun x hx => fresh x (.tail _ hx)
      cases d with
      | false =>
        cases inbound with
        | zero =>
          simpa [run,Admission.attempt,Admission.checked,replies,single,Allows,Window.capacity] using
            ih ⟨0,outbound,g::rest⟩ fresh
        | succ m =>
          simpa [run,Admission.attempt,Admission.checked,replies,single,Allows,Window.capacity,spend,head] using
            ih ⟨m,outbound,rest⟩ tail
      | true =>
        cases outbound with
        | zero =>
          simpa [run,Admission.attempt,Admission.checked,replies,single,Allows,Window.capacity] using
            ih ⟨inbound,0,g::rest⟩ fresh
        | succ m =>
          simpa [run,Admission.attempt,Admission.checked,replies,single,Allows,Window.capacity,spend,head] using
            ih ⟨inbound,m,rest⟩ tail

end Urex.Residency.Directions
