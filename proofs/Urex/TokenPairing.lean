/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.TokenReclaim

namespace Urex.Receipt.Reclaim.Pairing

/-- A frozen batch has one live target and one accepted cancel for each index. -/
structure Assignment (ι : Type) where
  partner : ι → ι
  unique : Function.Injective partner
  covers : Function.Surjective partner

inductive Label (ι : Type) where | target (i : ι) | control (j : ι) deriving DecidableEq
open Label

def Returned (p : Assignment ι) (word : List (Label ι)) : Label ι → Prop
  | .target i => target i ∈ word ∧ control (p.partner i) ∈ word
  | .control c => control c ∈ word

def name (t c : ι → Nat) : Label ι → Nat | .target i => t i | .control j => c j

/-- This observation is derived from the runtime table at a paired cut. -/
theorem physical_target {a : Close.Table} (wf : Coherent a) {t c : ι → Nat} (ids : Function.Injective (name t c))
    (p : Assignment ι) (i : ι) {e} (initial : a (t i) = some e) (paired : NamesTarget a (c (p.partner i)) (t i))
    (word : List (Label ι)) {b} (run : Deliveries Close.exactPeer a (word.map (name t c)) b) :
    Free b (t i) ↔ Returned p word (.target i) := by
  rw [free_after run]
  simp only [pair_support wf initial paired,Returned]
  have mem (label : Label ι) : name t c label ∈ word.map (name t c) ↔ label ∈ word := by
    constructor
    · rintro h; obtain ⟨u,hu,eq⟩ := List.mem_map.mp h; exact ids eq ▸ hu
    · exact fun h => List.mem_map.mpr ⟨_,h,rfl⟩
  constructor
  · intro h; exact ⟨(mem (.target i)).mp (h _ (Or.inl rfl)),(mem (.control (p.partner i))).mp (h _ (Or.inr rfl))⟩
  · rintro ⟨ht,hc⟩ k (rfl | rfl)
    · exact (mem (.target i)).mpr ht
    · exact (mem (.control (p.partner i))).mpr hc

theorem physical_control {a : Close.Table} (wf : Coherent a) {t c : ι → Nat} (ids : Function.Injective (name t c))
    {j : ι} {e : Close.Entry} (live : a (c j) = some e) (ctl : e.route.kind = .cancel) (word : List (Label ι)) {b}
    (run : Deliveries Close.exactPeer a (word.map (name t c)) b) : Free b (c j) ↔ control j ∈ word := by
  rw [free_after run]
  have single (k) : Blocks a (c j) k ↔ k = c j := by
    rw [blocks_iff]; constructor
    · rintro (h | ⟨f,h,fc,peer⟩)
      · exact h.1
      · exact False.elim ((wf.paired h fc (peer ▸ live)).1 ctl)
    · rintro rfl; exact Or.inl ⟨rfl,_,live⟩
  constructor
  · intro h; obtain ⟨l,hl,id⟩ := List.mem_map.mp (h _ ((single _).mpr rfl))
    have eq : l = control j := ids (show name t c l = name t c (control j) from id)
    exact eq ▸ hl
  · intro present k h; rw [(single k).mp h]; exact List.mem_map.mpr ⟨.control j,present,rfl⟩

def SameTrace (p q : Assignment ι) (w : List (Label ι)) :=
  ∀ pre, pre <+: w → ∀ label, Returned p pre label ↔ Returned q pre label

def Identifies (p : Assignment ι) (w : List (Label ι)) :=
  ∀ q, SameTrace p q w → p.partner = q.partner

/-- A deterministic experiment can choose its next event using every earlier
    label and pool observation. Equal observations along its chosen prefix
    yield the same decision, including its decision to stop. -/
def log (p : Assignment ι) (w : List (Label ι)) :=
  w.zipIdx.map fun (e,i) => (e,Returned p (w.take (i+1)))

theorem same_log {p q : Assignment ι} {w} (same : SameTrace p q w) : log p w = log q w := by
  apply List.map_congr_left
  rintro ⟨e,i⟩ _
  exact congrArg (Prod.mk e) (funext fun label => propext (same _ (List.take_prefix _ _) label))

theorem same_decision {p q : Assignment ι} {w} (same : SameTrace p q w)
    (choose : List (Label ι × (Label ι → Prop)) → Option (Label ι)) {pre} (part : pre <+: w) :
    choose (log p pre) = choose (log q pre) :=
  congrArg choose (same_log (fun v sub => same v (sub.trans part)))

private def swap [DecidableEq ι] (x y i : ι) : ι := if i = x then y else if i = y then x else i

private theorem involution [DecidableEq ι] (x y i : ι) : swap x y (swap x y i) = i := by
  by_cases hx : i = x <;> by_cases hy : i = y <;> by_cases h : x = y <;> simp_all [swap]

private def transpose [DecidableEq ι] (x y : ι) : Assignment ι :=
  ⟨swap x y,fun {i j} eq => (involution x y i).symm.trans ((congrArg (swap x y) eq).trans (involution x y j)),
   fun i => ⟨swap x y i,involution x y i⟩⟩

private def compose (p q : Assignment ι) : Assignment ι :=
  ⟨p.partner ∘ q.partner,p.unique.comp q.unique,p.covers.comp q.covers⟩

/-- Two never-delivered targets can exchange their assigned controls without
    changing any pool observation in this execution. -/
theorem missing_targets [DecidableEq ι] {p : Assignment ι} {w : List (Label ι)} {x y : ι}
    (different : x ≠ y) (hx : target x ∉ w) (hy : target y ∉ w) :
    ∃ q, SameTrace p q w ∧ p.partner ≠ q.partner := by
  let q := compose p (transpose x y)
  refine ⟨q,?_,?_⟩
  · intro pre part label
    cases label with
    | control => rfl
    | target i =>
      by_cases a : i = x
      · subst i; simp [Returned,show target x ∉ pre from fun h => hx (part.subset h)]
      · by_cases b : i = y
        · subst i; simp [Returned,show target y ∉ pre from fun h => hy (part.subset h)]
        · simp [Returned,q,compose,transpose,swap,a,b]
  · intro eq; have atX := congrFun eq x
    exact different (p.unique (by simpa [q,compose,transpose,swap] using atX))

theorem missing_controls [DecidableEq ι] {p : Assignment ι} {w : List (Label ι)} {x y : ι}
    (different : x ≠ y) (hx : control x ∉ w) (hy : control y ∉ w) :
    ∃ q, SameTrace p q w ∧ p.partner ≠ q.partner := by
  let q := compose (transpose x y) p
  refine ⟨q,?_,?_⟩
  · intro pre part label
    cases label with
    | control => rfl
    | target i =>
      have ax : control x ∉ pre := fun h => hx (part.subset h)
      have ay : control y ∉ pre := fun h => hy (part.subset h)
      by_cases a : p.partner i = x <;> by_cases b : p.partner i = y <;> simp_all [Returned,q,compose,transpose,swap]
  · intro eq; obtain ⟨i,hi⟩ := p.covers x; have atI := congrFun eq i
    exact different (by simpa [q,compose,transpose,swap,hi] using atI)

def targetList : List (Label ι) → List ι := List.filterMap fun l => match l with | .target i => some i | .control _ => none
def controlList : List (Label ι) → List ι := List.filterMap fun l => match l with | .target _ => none | .control i => some i

private theorem target_mem (w : List (Label ι)) (i : ι) : i ∈ targetList w ↔ target i ∈ w := by
  induction w with | nil => simp [targetList] | cons a l ih => cases a <;> simp [targetList] at * <;> grind

private theorem control_mem (w : List (Label ι)) (i : ι) : i ∈ controlList w ↔ control i ∈ w := by
  induction w with | nil => simp [controlList] | cons a l ih => cases a <;> simp [controlList] at * <;> grind

private theorem counts (w : List (Label ι)) : (targetList w).length + (controlList w).length = w.length := by
  induction w with | nil => rfl | cons l w ih => cases l <;> simp [targetList,controlList] at * <;> omega

private theorem one_missing {n : Nat} (l : List (Fin n)) (one : ∀ i j, i ∉ l → j ∉ l → i = j) : n ≤ l.length+1 := by
  by_cases missing : ∃ i, i ∉ l
  · obtain ⟨i,h⟩ := missing
    have incl : List.finRange n ⊆ i::l := by
      intro j _; by_cases m : j ∈ l
      · simp [m]
      · simp [one j i m h]
    simpa using (List.nodup_finRange n).length_le_of_subset incl
  · have incl : List.finRange n ⊆ l := by intro j _; by_cases m : j ∈ l; exact m; exact False.elim (missing ⟨j,m⟩)
    have le := (List.nodup_finRange n).length_le_of_subset incl; simp at le; omega

theorem identification_lower {n} {p : Assignment (Fin n)} {w} (unique : Identifies p w) : 2*(n-1) ≤ w.length := by
  have t := one_missing (targetList w) (by
    intro i j ai aj; by_cases eq : i = j
    · exact eq
    · obtain ⟨q,same,other⟩ := missing_targets (p:=p) eq (fun h => ai ((target_mem w i).mpr h)) (fun h => aj ((target_mem w j).mpr h))
      exact False.elim (other (unique q same)))
  have c := one_missing (controlList w) (by
    intro i j ai aj; by_cases eq : i = j
    · exact eq
    · obtain ⟨q,same,other⟩ := missing_controls (p:=p) eq (fun h => ai ((control_mem w i).mpr h)) (fun h => aj ((control_mem w j).mpr h))
      exact False.elim (other (unique q same)))
  have both := counts w; omega

private theorem rectangle {p q : Assignment ι} {x y : ι}
    (same : ∀ i j, i ≠ x → j ≠ y → (p.partner i = j ↔ q.partner i = j)) : p.partner = q.partner := by
  have rows (i) (hi : i ≠ x) : p.partner i = q.partner i := by
    by_cases h : p.partner i = y
    · by_cases k : q.partner i = y
      · exact h.trans k.symm
      · exact (same i _ hi k).mpr rfl
    · exact ((same i _ hi h).mp rfl).symm
  funext i; by_cases h : i = x
  · subst i; obtain ⟨v,hv⟩ := q.covers (p.partner x)
    by_cases vx : v = x
    · simpa [vx] using hv.symm
    · exact False.elim (vx (p.unique ((rows v vx).trans hv)))
  · exact rows i h

private def schedule (ts cs : List ι) := ts.map Label.target ++ cs.map Label.control

private theorem phase_read (ts cs : List ι) (p : Assignment ι) (i : ι) :
    Returned p (schedule ts cs) (target i) ↔ i ∈ ts ∧ p.partner i ∈ cs := by
  simp [Returned,schedule,List.mem_map]

private theorem same_edge {p q : Assignment ι} {ts cs : List ι} (clean : cs.Nodup)
    (same : SameTrace p q (schedule ts cs)) {i j : ι} (ti : i ∈ ts) (cj : j ∈ cs) : p.partner i = j → q.partner i = j := by
  obtain ⟨l,r,eq⟩ := List.append_of_mem cj
  have newJ : j ∉ l := by rw [eq] at clean; exact fun h => (List.nodup_append.mp clean).2.2 j h j (by simp) rfl
  have before : schedule ts l <+: schedule ts cs := ⟨(j::r).map control,by simp [schedule,eq,List.append_assoc]⟩
  have after : schedule ts (l++[j]) <+: schedule ts cs := ⟨r.map control,by simp [schedule,eq,List.append_assoc]⟩
  intro pEdge
  have fresh : ¬ Returned p (schedule ts l) (target i) := by simp [phase_read,pEdge,newJ]
  have ready : Returned p (schedule ts (l++[j])) (target i) := by simp [phase_read,ti,pEdge]
  have former := mt (same _ before (.target i)).mpr fresh
  have latter := (same _ after (.target i)).mp ready
  simp [phase_read,ti] at former latter
  exact latter.resolve_left former

/-- Deliver every target except one, then every control except one. The
    change in pool membership at each control determines its matching edge. -/
theorem identification_upper {n : Nat} (x y : Fin (n+1)) :
    ∃ w : List (Label (Fin (n+1))), w.Nodup ∧ w.length = 2*n ∧ ∀ p, Identifies p w := by
  let all := List.finRange (n+1)
  let t := all.erase x
  let c := all.erase y
  have nd : all.Nodup := List.nodup_finRange _
  have listed (i : Fin (n+1)) : i ∈ all := by simp [all]
  refine ⟨schedule t c,?_,?_,?_⟩
  · apply List.nodup_append.mpr
    refine ⟨(nd.erase x).map Label.target (fun _ _ ne h => ne (Label.target.inj h)),
      (nd.erase y).map Label.control (fun _ _ ne h => ne (Label.control.inj h)),?_⟩
    rintro u hu v hv eq; obtain ⟨i,_,rfl⟩ := List.mem_map.mp hu; obtain ⟨j,_,rfl⟩ := List.mem_map.mp hv; contradiction
  · simp [schedule,t,c,List.length_erase_of_mem (listed _),all]; omega
  · intro p q seen; apply rectangle (x:=x) (y:=y)
    intro i j ix jy
    have hi : i ∈ t := (nd.mem_erase_iff).mpr ⟨ix,listed _⟩
    have hj : j ∈ c := (nd.mem_erase_iff).mpr ⟨jy,listed _⟩
    exact ⟨same_edge (nd.erase _) seen hi hj, same_edge (nd.erase _) (fun pre h label => (seen pre h label).symm) hi hj⟩


private def targetRow (peer : Nat) : Close.Entry := ⟨⟨0,.send⟩,peer,none⟩
private def cancelRow (t : Nat) : Close.Entry := ⟨⟨0,.cancel⟩,t,none⟩

def keys (pairs : List (Nat × Nat)) := pairs.flatMap fun (t,c) => [t,c]

private theorem listed_pair {xs : List (Nat × Nat)} {t c} (h : (t,c) ∈ xs) : t ∈ keys xs ∧ c ∈ keys xs :=
  ⟨List.mem_flatMap.mpr ⟨(t,c),h,by simp⟩,List.mem_flatMap.mpr ⟨(t,c),h,by simp⟩⟩

private theorem run_append {p a b c u v} (r : Run p a u b) (s : Run p b v c) : Run p a (u ++ v) c := by
  induction r with
  | nil => exact s
  | cons h _ ih => exact .cons h (ih s)

/-- Every finite matching of pairwise distinct nonzero physical names is the
    image of admissions from the empty runtime table. -/
theorem build_pairs {xs : List (Nat × Nat)} (unique : (keys xs).Nodup) (positive : ∀ k ∈ keys xs, k ≠ 0) :
    ∃ events a, Run Close.exactPeer (fun _ => none) events a ∧
      (∀ t c, (t,c) ∈ xs → a t = some (targetRow c) ∧ a c = some (cancelRow t)) ∧
      ∀ k, k ∉ keys xs → Free a k := by
  induction xs with
  | nil => exact ⟨[],_,.nil _,by simp,by simp [Free,Blocks]⟩
  | cons pair xs ih =>
    rcases pair with ⟨t,c⟩
    change (t :: c :: keys xs).Nodup at unique
    change (∀ k ∈ t :: c :: keys xs, k ≠ 0) at positive
    obtain ⟨nt,rest⟩ := List.nodup_cons.mp unique
    obtain ⟨nc,tail⟩ := List.nodup_cons.mp rest
    have tc : t ≠ c := by intro h; subst t; exact nt (by simp)
    obtain ⟨events,a,run,known,fresh⟩ := ih tail (by intro k h; exact positive _ (by simp [h]))
    have ft := fresh t (fun h => nt (by simp [h]))
    have fc := fresh c nc
    let a₁ := Ledger.change a t (some (targetRow 0))
    have hit : a₁ t = some (targetRow 0) := by simp [a₁,Ledger.change]
    have ord : (targetRow 0).route.kind ≠ .cancel := by decide
    have issue : Step Close.exactPeer a (.issue t) a₁ := .issue ft (positive _ (by simp)) ord rfl rfl
    have freshC : Free a₁ c := by
      intro k h; rcases (issue_row (free_vacancy ft) ord c k).mp h with old | new
      · exact fc k old
      · exact tc new.2.symm
    let a₂ := Close.request a₁ t c (targetRow 0)
    have add : Step Close.exactPeer a₁ (.cancel t c) a₂ := .cancel hit ord rfl freshC (positive _ (by simp))
    refine ⟨events++[.issue t,.cancel t c],a₂,run_append run (.cons issue (.cons add (.nil _))),?_,?_⟩
    · intro u v pair
      rcases List.mem_cons.mp pair with eq | old
      · cases eq; simp [a₂,a₁,Close.request,Ledger.change,targetRow,cancelRow,tc]
      · obtain ⟨hu,hv⟩ := listed_pair old
        have noT : ∀ k ∈ keys xs, k ≠ t ∧ k ≠ c := by intro k h; grind
        obtain ⟨ut,uc⟩ := noT u hu; obtain ⟨vt,vc⟩ := noT v hv
        simpa [a₂,a₁,Close.request,Ledger.change,targetRow,ut,uc,vt,vc] using known u v old
    · intro x freeX k atK
      change x ∉ t :: c :: keys xs at freeX
      simp only [List.mem_cons,not_or] at freeX
      rcases (cancel_row hit ord rfl (free_vacancy freshC) tc x k).mp atK with h | h
      · rcases (issue_row (free_vacancy ft) ord x k).mp h with orig | new
        · exact fresh x freeX.2.2 k orig
        · exact freeX.1 new.2
      · exact h.2.elim freeX.2.1 freeX.1

end Urex.Receipt.Reclaim.Pairing
