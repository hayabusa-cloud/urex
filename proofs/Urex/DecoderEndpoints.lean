/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.DecoderTrace

namespace Urex.Decoder.Endpoints

/-- Whether a transcript carries a significant last Begin value is observable
    from the summaries together with the reconstructed flag sequence. -/
private def observedBit : List Summary → List (Bool × Bool) → Bool
  | [q], [f] => ambiguous q && f.1
  | _ :: q :: qs, _ :: f :: fs => observedBit (q :: qs) (f :: fs)
  | _, _ => false

private theorem observedBit_map (ss : List Step) :
    observedBit (ss.map Step.summary) (ss.map Step.flags) = lastBit ss := by
  induction ss with
  | nil => rfl
  | cons s ss ih => cases ss <;> first | rfl | exact ih

/-- The local last bit is a complete invariant of flag traces with common counts. -/
theorem flags_iff_bit (hx : Trace p xs) (hy : Trace q ys)
    (same : xs.map Step.summary = ys.map Step.summary) :
    xs.map Step.flags = ys.map Step.flags ↔ lastBit xs = lastBit ys := by
  constructor
  · intro flags
    rw [← observedBit_map xs, ← observedBit_map ys, same, flags]
  · intro bit
    rw [← hx.reconstruct, ← hy.reconstruct, same, bit]

/-- The endpoint may impose further local restrictions on its runs. -/
def Fits (allowed : List Step → Prop) (counts : List Summary) (xs : List Step) : Prop :=
  allowed xs ∧ xs.map Step.summary = counts ∧ ∃ phase, Trace phase xs

def Possible (allowed : List Step → Prop) (counts : List Summary) (b : Bool) : Prop :=
  ∃ xs, Fits allowed counts xs ∧ lastBit xs = b

def Unresolved (allowed : List Step → Prop) (counts : List Summary) : Prop :=
  Possible allowed counts false ∧ Possible allowed counts true

universe u v
variable {ι : Type u} (allowed : ι → List Step → Prop) (counts : ι → List Summary)

abbrev Pending := {i : ι // Unresolved (allowed i) (counts i)}

/-- All combinations of individually admissible traces may run on the fixed
    endpoint schedule. A policy coupling their choices requires a separate
    realizability argument before this product applies. -/
abbrev Family := {runs : ι → List Step // ∀ i, Fits (allowed i) (counts i) (runs i)}

def side (runs : Family allowed counts) (i : Pending allowed counts) : Bool := lastBit (runs.val i.val)

theorem same_flags_iff (x y : Family allowed counts) :
    (∀ i, (x.val i).map Step.flags = (y.val i).map Step.flags) ↔ side allowed counts x = side allowed counts y := by
  have localEq (i : ι) := flags_iff_bit (x.property i).2.2.choose_spec (y.property i).2.2.choose_spec
    ((x.property i).2.1.trans (y.property i).2.1.symm)
  constructor
  · intro same
    funext i
    exact (localEq i).mp (same i)
  · intro code i
    apply (localEq i).mpr
    by_cases h : Unresolved (allowed i) (counts i)
    · exact congrFun code ⟨i,h⟩
    · cases a : lastBit (x.val i) <;> cases b : lastBit (y.val i) <;> first | rfl | exfalso
      · exact h ⟨⟨x.val i,x.property i,a⟩,⟨y.val i,y.property i,b⟩⟩
      · exact h ⟨⟨y.val i,y.property i,b⟩,⟨x.val i,x.property i,a⟩⟩

/-- Every word on the unresolved endpoints occurs; the code above has no
    unreachable combinations. For k finite unresolved endpoints its image has
    exactly 2^k flag classes, regardless of the length of the transcript. -/
theorem side_onto (base : Family allowed counts) :
    Function.Surjective (side allowed counts) := by
  classical
  intro bits
  have chooseRun (i : ι) : ∃ xs, Fits (allowed i) (counts i) xs ∧
      ∀ h : Unresolved (allowed i) (counts i), lastBit xs = bits ⟨i,h⟩ := by
    by_cases h : Unresolved (allowed i) (counts i)
    · have witness : Possible (allowed i) (counts i) (bits ⟨i,h⟩) := by
        cases e : bits ⟨i,h⟩ with
        | false => exact h.1
        | true => exact h.2
      obtain ⟨xs,fits,bit⟩ := witness
      exact ⟨xs,fits,fun _ => bit⟩
    · exact ⟨base.val i,base.property i,fun u => False.elim (h u)⟩
  refine ⟨⟨fun i => (chooseRun i).choose,fun i => (chooseRun i).choose_spec.1⟩,?_⟩
  funext i
  exact (chooseRun i.val).choose_spec.2 i.property

/-- Any sufficient shared code must distinguish every independent assignment
    of pending bits, even if it encodes all endpoints together. -/
theorem sufficient_injection (base : Family allowed counts) {C : Type v}
    (code : Family allowed counts → C)
    (sufficient : ∀ x y, code x = code y → ∀ i, (x.val i).map Step.flags = (y.val i).map Step.flags) :
    ∃ encode : (Pending allowed counts → Bool) → C, Function.Injective encode := by
  classical
  let select := fun bits => (side_onto allowed counts base bits).choose
  have recover (bits) : side allowed counts (select bits) = bits := (side_onto allowed counts base bits).choose_spec
  refine ⟨fun bits => code (select bits),?_⟩
  intro a b eq
  exact (recover a).symm.trans (((same_flags_iff allowed counts _ _).mp (sufficient _ _ eq)).trans (recover b))

/-- Numbering k independent unresolved endpoints forces at least 2^k
    distinguishable values in any sufficient shared representation. -/
theorem finite_capacity (base : Family allowed counts) {C : Type v} {k : Nat}
    (number : Pending allowed counts → Fin k) (allNumbers : Function.Surjective number)
    (code : Family allowed counts → C)
    (sufficient : ∀ x y, code x = code y → ∀ i, (x.val i).map Step.flags = (y.val i).map Step.flags) :
    ∃ word : Fin (2^k) → C, Function.Injective word := by
  obtain ⟨encode, unique⟩ := sufficient_injection allowed counts base code sufficient
  let bits := fun (word : Fin (2^k)) (i : Pending allowed counts) => (BitVec.ofFin word).getLsbD (number i)
  refine ⟨fun word => encode (bits word),?_⟩
  intro a b eq
  have same := unique eq
  apply congrArg BitVec.toFin (a₁ := BitVec.ofFin a) (a₂ := BitVec.ofFin b)
  apply BitVec.eq_of_getLsbD_eq
  intro j hj
  obtain ⟨i,hi⟩ := allNumbers ⟨j,hj⟩
  simpa [bits,hi] using congrFun same i

/-- A coupled deployment can rule out combinations even when each local bit
    is ambiguous. Its sharp shared alphabet is precisely the image of the
    attainable side words. -/
abbrev ReachableWords (joint : Family allowed counts → Prop) :=
  {word : Pending allowed counts → Bool // ∃ x, joint x ∧ side allowed counts x = word}

theorem coupled_capacity (joint : Family allowed counts → Prop) {C : Type v}
    (code : {x : Family allowed counts // joint x} → C)
    (sufficient : ∀ x y, code x = code y → ∀ i, (x.val.val i).map Step.flags = (y.val.val i).map Step.flags) :
    ∃ embed : ReachableWords allowed counts joint → C, Function.Injective embed := by
  classical
  let pick (word : ReachableWords allowed counts joint) : {x : Family allowed counts // joint x} :=
    ⟨word.property.choose,word.property.choose_spec.1⟩
  have meaning (word : ReachableWords allowed counts joint) :
      side allowed counts (pick word).val = word.val := word.property.choose_spec.2
  refine ⟨fun word => code (pick word),?_⟩
  intro a b same
  apply Subtype.ext
  exact (meaning a).symm.trans (((same_flags_iff allowed counts _ _).mp
    (sufficient (pick a) (pick b) same)).trans (meaning b))

/-- Actual fresh-header branches for wire byte 02 or fe, both under limit two. -/
def first (b : Bool) : Visit := if b then ⟨1,0,1,2,2,0⟩ else ⟨1,0,3,0,2,0⟩

theorem first_pair (b : Bool) : (first b).Valid ∧ (first b).result.summary = (1,0,.more) ∧
    lastBit [(first b).result] = b := by cases b <;> unfold Visit.Valid <;> decide

theorem fresh_unresolved : Unresolved (fun _ => True) [(1,0,.more)] := by
  have each (b : Bool) : Possible (fun _ => True) [(1,0,.more)] b := by
    obtain ⟨valid,count,bit⟩ := first_pair b
    exact ⟨[(first b).result],⟨trivial,by simp [count],_,Trace.last ((first b).legal valid)⟩,bit⟩
  exact ⟨each false,each true⟩

/-- At any fixed tag order, one visit to each fresh endpoint can independently
    realize either bit without changing any tagged summary in the transcript. -/
theorem tagged_frontiers (order : List ι) (bits : ι → Bool) :
    (order.map (fun i => (i,(first (bits i)).result.summary))) = order.map (fun i => (i,(1,0,Status.more))) ∧
    (order.map (fun i => (i,lastBit [(first (bits i)).result]))) = order.map (fun i => (i,bits i)) := by
  constructor <;> apply List.map_congr_left <;> intro i _ <;> simp [(first_pair (bits i)).2]

/-- After a target's single-byte prefix a different endpoint can process any
    number of complete empty frames. Neither their summaries nor their flags
    can supply the missing target flag. -/
theorem unrelated_delay (n : Nat) :
    let noise := (⟨1,0,1,0,2,0⟩ : Visit).result
    let run := fun b => (false,(first b).result) :: List.replicate n (true,noise)
    (run false).map (fun (i,s) => (i,s.summary)) = (run true).map (fun (i,s) => (i,s.summary)) ∧
    (run false).map (fun (i,s) => (i,s.flags)) ≠ (run true).map (fun (i,s) => (i,s.flags)) ∧
    Trace true (List.replicate n noise) := by
  dsimp only
  refine ⟨rfl,fun same => ?_,?_⟩
  · have h := (List.cons.inj same).1
    contradiction
  · induction n with
    | zero => exact .nil
    | succ n ih =>
      rw [List.replicate_succ]
      have legal := (Visit.legal (⟨1,0,1,0,2,0⟩ : Visit) (by unfold Visit.Valid; decide))
      cases n with
      | zero => exact .last legal
      | succ k => exact .next legal (d := 0) rfl ih

end Urex.Decoder.Endpoints
