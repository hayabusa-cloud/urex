/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.InterestWire

namespace Urex.Interest.Parts

/- One cut, initially empty, with equal-length zero-filled values. Enter
   assigns the next free row and observation in order. Update can select any
   occupied row. The published view stays empty. All common row and payload
   storage is determined by the occupied count in this family. -/

inductive Kind where | enter | update deriving DecidableEq
structure Origin where
  kind : Kind
  row : Nat
deriving DecidableEq
structure Part where
  origin : Origin
  next : Nat
deriving DecidableEq
structure State where
  rows : Nat
  part : Option Part
deriving DecidableEq

private def prepare (capacity : Nat) (s : State) (o : Origin) (offset : Nat) : Option Nat :=
  match s.part with
  | some p => if o = p.origin ∧ offset = p.next then some s.rows else none
  | none => if offset = 0 then
      match o.kind with
      | .enter => if o.row = s.rows ∧ s.rows < capacity then some (s.rows + 1) else none
      | .update => if o.row < s.rows then some s.rows else none
    else none

private def written (rows size : Nat) (o : Origin) (next : Nat) : State :=
  ⟨rows, if next = size then none else some ⟨o, next⟩⟩

/-- One complete, positive-sized fragment. All fragments here use the same
    generation, revision and declared value size. -/
def advance (capacity size : Nat) (s : State) (o : Origin) (offset count : Nat) : Option State :=
  if 0 < count ∧ offset + count ≤ size then
    (prepare capacity s o offset).map fun rows => written rows size o (offset + count)
  else none

/-- An admitted positive span can occupy a single sender message exactly
    when its header and body fit the profile. -/
theorem wire_span_iff (ok : advance capacity size s o offset count = some next)
    (wire : size < 2^32) :
    (∃ limit, Wire.nextOffset size offset limit = some (offset + count)) ↔ 41 + count ≤ 16384 := by
  have bounds : 0 < count ∧ offset + count ≤ size := by
    by_cases h : 0 < count ∧ offset + count ≤ size
    · exact h
    · simp [advance, h] at ok
  rw [Wire.fragment_extent_iff wire]
  simp [bounds.2, Nat.ne_of_gt bounds.1]

/-- Dividing a positive span at an interior byte preserves both rejection
    and the resulting control state. The caller supplies the same edit. -/
theorem split_span (s : State) (o : Origin) (offset : Nat) (a : 0 < first) (b : 0 < second) :
    ((advance capacity size s o offset first).bind fun t =>
      advance capacity size t o (offset + first) second) =
      advance capacity size s o offset (first + second) := by
  by_cases joint : offset + first + second ≤ size
  · have before : offset + first < size := by omega
    have whole : 0 < first + second ∧ offset + (first + second) ≤ size := by omega
    simp only [advance, ite_eq_left (And.intro a (Nat.le_of_lt before)), ite_eq_left (And.intro b joint),
      ite_eq_left whole]
    cases prepare capacity s o offset with
    | none => rfl
    | some rows => simp [written, prepare, Nat.ne_of_lt before, Nat.add_assoc]
  · have tooLong : ¬ offset + (first + second) ≤ size := by omega
    have noNext (t : State) : advance capacity size t o (offset + first) second = none := by
      simp [advance, joint]
    rw [show advance capacity size s o offset (first + second) = none by simp [advance, tooLong]]
    cases advance capacity size s o offset first <;> simp [noNext]

inductive Reached (capacity size maxSpan : Nat) : State → Prop where
  | initial : Reached capacity size maxSpan ⟨0, none⟩
  | span {s t o offset count} (prior : Reached capacity size maxSpan s)
      (fits : count ≤ maxSpan) (ok : advance capacity size s o offset count = some t) :
      Reached capacity size maxSpan t

private def owner (rows : Nat) (o : Origin) : Prop :=
  match o.kind with
  | .enter => o.row + 1 = rows
  | .update => o.row < rows

private def Valid (capacity size : Nat) (s : State) : Prop :=
  s.rows ≤ capacity ∧ ∀ p, s.part = some p → 0 < p.next ∧ p.next < size ∧ owner s.rows p.origin

private theorem prepared {s : State} (h : Valid capacity size s)
    (ok : prepare capacity s o offset = some rows) : rows ≤ capacity ∧ owner rows o := by
  cases active : s.part with
  | none =>
    simp only [prepare, active] at ok
    split at ok <;> try contradiction
    cases kind : o.kind <;> simp only [kind] at ok <;> split at ok <;> simp_all [owner, Valid]
    all_goals omega
  | some p =>
    simp only [prepare, active] at ok
    split at ok
    · rename_i same
      obtain ⟨rfl, _⟩ := same
      cases ok
      exact ⟨h.1, (h.2 p active).2.2⟩
    · contradiction

private theorem valid (h : Reached capacity size budget s) : Valid capacity size s := by
  induction h with
  | initial => simp [Valid]
  | @span s t o offset count _ _ ok ih =>
    simp only [advance] at ok
    split at ok
    · rename_i bounds
      cases choose : prepare capacity s o offset with
      | none => simp [choose] at ok
      | some rows =>
        simp only [choose, Option.map_some, Option.some.injEq] at ok
        subst t
        obtain ⟨room, own⟩ := prepared ih choose
        refine ⟨room, ?_⟩
        intro p hp
        by_cases endAt : offset + count = size
        · simp [written, endAt] at hp
        · simp [written, endAt] at hp
          subst p
          exact ⟨by dsimp; omega, by dsimp; omega, own⟩
    · contradiction

/-- Any proper prefix or full value can be realized using one-byte fragments. -/
private theorem prefix_reachable (h : Reached capacity size budget ⟨rows, none⟩)
    (ready : prepare capacity ⟨rows, none⟩ o 0 = some chosen) (budgetPos : 0 < budget)
    (used : Nat) (positive : 0 < used) (fits : used ≤ size) :
    Reached capacity size budget (written chosen size o used) := by
  induction used with
  | zero => omega
  | succ k ih =>
    by_cases zero : k = 0
    · subst k
      apply Reached.span (o := o) (offset := 0) (count := 1) h budgetPos
      simp [advance, ready, fits]
    · have before := ih (by omega) (by omega)
      apply Reached.span (o := o) (offset := k) (count := 1) before budgetPos
      simp [advance, prepare, written, show k ≠ size by omega, fits]

private theorem fill (room : rows ≤ capacity) (sizePos : 0 < size) (budgetPos : 0 < budget) :
    Reached capacity size budget ⟨rows, none⟩ := by
  induction rows with
  | zero => exact .initial
  | succ k ih =>
    have base := ih (by omega)
    have choose : prepare capacity ⟨k, none⟩ ⟨.enter, k⟩ 0 = some (k+1) := by
      simp [prepare, show k < capacity by omega]
    simpa [written] using prefix_reachable base choose budgetPos size sizePos (Nat.le_refl _)

/-- `none` selects the last Enter, and `some row` selects an Update. -/
abbrev Target (last : Nat) := Option (Fin (last+1))
/-- With capacity last+1 and size width+1, an unfinished positive prefix
    has next offset in 1 through width. The outer none denotes an idle cut. -/
abbrev Choice (last width : Nat) := Option (Target last × Fin width)

private def origin : Target last → Origin
  | none => ⟨.enter, last⟩
  | some row => ⟨.update, row.val⟩

def representative (last width : Nat) (c : Choice last width) : State :=
  ⟨last+1, c.map fun (t, k) => ⟨origin t, k.val+1⟩⟩

theorem attainable (c : Choice last width) (room : 0 < budget) :
    Reached (last+1) (width+1) budget (representative last width c) := by
  have sizePos : 0 < width+1 := by omega
  cases c with
  | none => exact fill (Nat.le_refl _) sizePos room
  | some pair =>
    obtain ⟨target,k⟩ := pair
    have short : k.val+1 < width+1 := by have := k.isLt; omega
    cases target with
    | none =>
      have base := fill (capacity := last+1) (rows := last) (by omega) sizePos room
      have ready : prepare (last+1) ⟨last,none⟩ ⟨.enter,last⟩ 0 = some (last+1) := by simp [prepare]
      simpa [written, representative, origin, Nat.ne_of_lt k.isLt] using
        prefix_reachable base ready room (k.val+1) (Nat.zero_lt_succ _) (Nat.le_of_lt short)
    | some row =>
      have base := fill (Nat.le_refl (last+1)) sizePos room
      have ready : prepare (last+1) ⟨last+1,none⟩ ⟨.update,row.val⟩ 0 = some (last+1) := by
        simp [prepare, row.isLt]
      simpa [written, representative, origin, Nat.ne_of_lt k.isLt] using
        prefix_reachable base ready room (k.val+1) (Nat.zero_lt_succ _) (Nat.le_of_lt short)

theorem covered (h : Reached (last+1) (width+1) budget s) (full : s.rows = last+1) :
    ∃ c : Choice last width, representative last width c = s := by
  have inv := valid h
  obtain ⟨rows,part⟩ := s
  dsimp at full
  subst rows
  cases part with
  | none => exact ⟨none,rfl⟩
  | some p =>
    obtain ⟨⟨kind,row⟩,next⟩ := p
    obtain ⟨pos, bound, own⟩ := inv.2 _ rfl
    dsimp at pos bound
    let k : Fin width := ⟨next-1, by omega⟩
    have cursor : k.val+1 = next := by dsimp [k]; omega
    cases kind with
    | enter =>
      simp [owner] at own
      exact ⟨some (none,k), by simp [representative, origin, own, cursor]⟩
    | update =>
      simp [owner] at own
      exact ⟨some (some ⟨row,own⟩,k), by simp [representative, origin, cursor]⟩

/-- The idle probe asks for a checkpoint. An active probe offers one byte at
    the specified offset, which fits every positive fragment budget. -/
def probe (s : State) : Choice last width → Bool
  | none => s.part.isNone
  | some (t,k) => (advance (last+1) (width+1) s (origin t) (k.val+1) 1).isSome

private theorem same_origin (x y : Target last) : origin x = origin y ↔ x = y := by
  cases x <;> cases y <;> simp [origin, Fin.ext_iff]

theorem probe_iff (c d : Choice last width) :
    probe (representative last width c) d = true ↔ c = d := by
  cases c with
  | none =>
    cases d with
    | none => simp [probe, representative]
    | some d =>
      obtain ⟨target,k⟩ := d
      simp [probe, representative, advance, prepare, Nat.succ_le_succ k.isLt]
  | some c =>
    obtain ⟨x,i⟩ := c
    cases d with
    | none => simp [probe, representative]
    | some d =>
      obtain ⟨y,j⟩ := d
      have room : j.val+1+1 ≤ width+1 := Nat.succ_le_succ j.isLt
      simp only [probe, representative, Option.map_some, advance, room, Nat.zero_lt_succ,
        and_self, ite_true, prepare, same_origin, Nat.succ.injEq, Option.some.injEq, Prod.mk.injEq]
      by_cases same : y = x ∧ j.val = i.val
      · obtain ⟨rfl,eq⟩ := same
        have := Fin.ext eq
        simp_all
      · simp [same, Fin.ext_iff]
        exact fun xy ij => same ⟨xy.symm, ij.symm⟩

private def targets (last : Nat) : List (Target last) :=
  none :: (List.finRange (last + 1)).map some

private def offsets (width : Nat) (t : Target last) : List (Choice last width) :=
  (List.finRange width).map fun k => some (t, k)

def choices (last width : Nat) : List (Choice last width) :=
  none :: (targets last).flatMap (offsets width)

theorem mem_choices (c : Choice last width) : c ∈ choices last width := by
  cases c with
  | none => simp [choices]
  | some p =>
    obtain ⟨t, k⟩ := p
    apply List.mem_cons_of_mem
    apply List.mem_flatMap.mpr
    refine ⟨t, ?_, List.mem_map.mpr ⟨k, List.mem_finRange _, rfl⟩⟩
    cases t <;> simp [targets, List.mem_finRange]

theorem choices_distinct (last width : Nat) : (choices last width).Nodup := by
  have ts : (targets last).Nodup := by
    apply List.nodup_cons.mpr
    refine ⟨by simp, (List.nodup_finRange _).map _ ?_⟩
    exact fun _ _ ne eq => ne (Option.some.inj eq)
  apply List.nodup_cons.mpr
  constructor
  · simp [offsets]
  · apply List.pairwise_flatMap.mpr
    constructor
    · intro t _
      apply (List.nodup_finRange width).map
      exact fun _ _ ne eq => ne (congrArg Prod.snd (Option.some.inj eq))
    · apply ts.imp
      intro a b ne x hx y hy eq
      obtain ⟨_, _, rfl⟩ := List.mem_map.mp hx
      obtain ⟨_, _, rfl⟩ := List.mem_map.mp hy
      exact ne (congrArg Prod.fst (Option.some.inj eq))

/-- For N occupied rows of equal B-byte values, one idle state and
    (N+1)(B−1) unfinished values have different one-input continuations. -/
theorem class_count (last width : Nat) :
    (choices last width).length = (last+2)*width+1 := by
  have len (ts : List (Target last)) : (ts.flatMap (offsets width)).length = ts.length * width := by
    induction ts with
    | nil => simp
    | cons t ts ih =>
      simp only [List.flatMap_cons, List.length_append, ih, offsets, List.length_map,
        List.length_finRange, List.length_cons, Nat.succ_mul]
      exact Nat.add_comm _ _
  unfold choices
  rw [List.length_cons, len]
  simp [targets]

/-- Any bounded summary answering these probes must distinguish each choice. -/
theorem summary_bound (save : State → Fin cardinality)
    (answer : Fin cardinality → Choice last width → Bool)
    (correct : ∀ c d, answer (save (representative last width c)) d =
      probe (representative last width c) d) :
    (last+2)*width+1 ≤ cardinality := by
  let key (c : Choice last width) := save (representative last width c)
  have distinct : ((choices last width).map key).Nodup := by
    apply (choices_distinct last width).map
    intro c d ne eq
    apply ne
    apply (probe_iff c d).mp
    have accepted := (probe_iff d d).mpr rfl
    change save (representative last width c) = save (representative last width d) at eq
    rw [← correct c d, eq, correct d d]
    exact accepted
  have room := distinct.length_le_of_subset (l₂ := List.finRange cardinality)
    (fun k _ => List.mem_finRange k)
  simpa only [List.length_map, List.length_finRange, class_count] using room

end Urex.Interest.Parts
