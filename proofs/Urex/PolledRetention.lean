/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.PolledRetention

variable {ι : Type} [DecidableEq ι]

/-- The terminal deliveries still missing from a sealed batch. -/
def remaining (batch done : List ι) := batch.filter (fun x => decide (x ∉ done))

@[simp] theorem mem_remaining {batch done : List ι} {x : ι} :
    x ∈ remaining batch done ↔ x ∈ batch ∧ x ∉ done := by simp [remaining]

/-- A completed context costs a slot until every control that names it is reaped.
    Select the ordinary pool, the private credit, or both with `counted`. -/
def held (target : ι → Option ι) (counted : ι → Bool) (done pending : List ι) :=
  done.filter (fun x => counted x && pending.any (fun c => target c == some x))

@[simp] theorem mem_held {target : ι → Option ι} {counted : ι → Bool} {done pending : List ι} {x : ι} :
    x ∈ held target counted done pending ↔
      x ∈ done ∧ counted x = true ∧ ∃ c ∈ pending, target c = some x := by
  simp [held]

theorem partition_perm {batch used : List ι} (hb : batch.Nodup)
    (hu : used.Nodup) (sub : used ⊆ batch) : (used ++ remaining batch used).Perm batch := by
  apply (List.perm_ext_iff_of_nodup _ hb).mpr
  · intro x
    by_cases h : x ∈ used
    · simp [h, sub h]
    · simp [h]
  · apply List.nodup_append.mpr
    exact ⟨hu, List.filter_sublist.nodup hb, fun a ha b h eq => (mem_remaining.mp h).2 (eq ▸ ha)⟩

/-- Each head is a target and its witness is a different control. All endpoints
    are distinct, including when control identities can themselves be targets. -/
structure Matching (batch : List ι) (target : ι → Option ι) (counted : ι → Bool) where
  heads : List ι
  source : ι → ι
  distinct : (heads ++ heads.map source).Nodup
  members : ∀ x ∈ heads, x ∈ batch ∧ source x ∈ batch
  edge : ∀ x ∈ heads, target (source x) = some x ∧ counted x = true

variable {batch : List ι} {target : ι → Option ι} {counted : ι → Bool}

private def Matching.take (m : Matching batch target counted) (k : Nat) : Matching batch target counted where
  heads := m.heads.take k
  source := m.source
  distinct := ((List.take_sublist k m.heads).append ((List.take_sublist k m.heads).map m.source)).nodup m.distinct
  members x hx := m.members x (List.mem_of_mem_take hx)
  edge x hx := m.edge x (List.mem_of_mem_take hx)

/-- The cut is computed by identity. An outstanding control can witness at most
    one held context, even when many controls name that same context. -/
private theorem matching_at_cut {done : List ι} (hd : done.Nodup) (sub : done ⊆ batch) :
    ∃ m : Matching batch target counted,
      m.heads = held target counted done (remaining batch done) ∧
      ∀ x ∈ m.heads, m.source x ∈ remaining batch done := by
  classical
  let pending := remaining batch done
  let heads := held target counted done pending
  let source (x : ι) := if h : ∃ c ∈ pending, target c = some x then h.choose else x
  have spec (x) (hx : x ∈ heads) : source x ∈ pending ∧ target (source x) = some x := by
    have h := (mem_held.mp hx).2.2
    simpa only [source, dite_eq_left h] using h.choose_spec
  have hn : heads.Nodup := List.filter_sublist.nodup hd
  have tn : (heads.map source).Nodup := by
    apply List.pairwise_map.mpr
    apply hn.imp_of_mem
    intro x y hx hy ne eq
    exact ne (Option.some.inj ((spec x hx).2.symm.trans ((congrArg target eq).trans (spec y hy).2)))
  have separate : (heads ++ heads.map source).Nodup := by
    apply List.nodup_append.mpr
    refine ⟨hn,tn,?_⟩
    intro x hx c hc eq
    obtain ⟨y,hy,rfl⟩ := List.mem_map.mp hc
    exact (mem_remaining.mp (spec y hy).1).2 (eq ▸ (mem_held.mp hx).1)
  exact ⟨⟨heads,source,separate,
    fun x hx => ⟨sub (mem_held.mp hx).1,(mem_remaining.mp (spec x hx).1).1⟩,
    fun x hx => ⟨(spec x hx).2,(mem_held.mp hx).2.1⟩⟩,rfl,fun x hx => (spec x hx).1⟩

/-- A cut of exactly `d` terminal deliveries from the original batch. -/
def Attainable (batch : List ι) (target : ι → Option ι) (counted : ι → Bool) (d k : Nat) :=
  ∃ done : List ι, done.Nodup ∧ done ⊆ batch ∧ done.length = d ∧
    k ≤ (held target counted done (remaining batch done)).length

/-- Put the matched targets first and their respective controls last in reverse
    order. The middle contains every other operation exactly once. -/
def Matching.order (m : Matching batch target counted) : List ι :=
  let controls := m.heads.map m.source
  m.heads ++ (remaining batch (m.heads ++ controls) ++ controls.reverse)

theorem Matching.order_perm (m : Matching batch target counted) (hb : batch.Nodup) :
    m.order.Perm batch := by
  let controls := m.heads.map m.source
  let rest := remaining batch (m.heads ++ controls)
  have sub : m.heads ++ controls ⊆ batch := by
    intro x hx
    rcases List.mem_append.mp hx with h | h
    · exact (m.members x h).1
    · obtain ⟨y,hy,rfl⟩ := List.mem_map.mp h
      exact (m.members y hy).2
  have swapped : (rest ++ controls.reverse).Perm (controls ++ rest) :=
    ((List.reverse_perm controls).append_left rest).trans List.perm_append_comm
  apply (swapped.append_left m.heads).trans
  simpa only [List.append_assoc] using partition_perm hb m.distinct sub

/-- The first k matched heads have already completed while the last k matched
    controls still name them. The same order witnesses every feasible k and d. -/
private theorem Matching.prefix_retains (m : Matching batch target counted) (hb : batch.Nodup)
    {d k : Nat} (km : k ≤ m.heads.length) (kd : k ≤ d) (kn : d + k ≤ batch.length) :
    m.heads.take k ⊆ held target counted (m.order.take d) (remaining batch (m.order.take d)) := by
  let heads := m.heads.take k
  have hl : heads.length = k := by simp [heads, Nat.min_eq_left km]
  have perm := m.order_perm hb
  have first : heads.IsPrefix m.order :=
    List.prefix_append_of_prefix (List.take_prefix k m.heads)
  have last : ((heads.map m.source).reverse).IsSuffix m.order :=
    List.suffix_append_of_suffix (List.suffix_append_of_suffix
      (((List.take_prefix k m.heads).map m.source).reverse))
  have inside := List.prefix_of_prefix_length_le first (List.take_prefix d m.order)
    (by simp only [List.length_take, hl, perm.length_eq]; omega)
  have outside := List.suffix_of_suffix_length_le last (List.drop_suffix d m.order)
    (by simp only [List.length_reverse, List.length_map, List.length_drop, hl, perm.length_eq]; omega)
  have split : (m.order.take d ++ m.order.drop d).Nodup := by simpa using perm.symm.nodup hb
  intro x hx
  have original := List.mem_of_mem_take hx
  have pending : m.source x ∈ m.order.drop d :=
    outside.subset (List.mem_reverse.mpr (List.mem_map.mpr ⟨x,hx,rfl⟩))
  exact mem_held.mpr ⟨inside.subset hx,(m.edge x original).2,m.source x,
    mem_remaining.mpr ⟨(m.members x original).2,
      fun observed => (List.nodup_append.mp split).2.2 _ observed _ pending rfl⟩,
    (m.edge x original).1⟩

private theorem Matching.prefix_holds (m : Matching batch target counted) (hb : batch.Nodup)
    {d k : Nat} (km : k ≤ m.heads.length) (kd : k ≤ d) (kn : d + k ≤ batch.length) :
    k ≤ (held target counted (m.order.take d) (remaining batch (m.order.take d))).length := by
  have nd := (List.take_sublist k m.heads).nodup (List.nodup_append.mp m.distinct).1
  simpa [Nat.min_eq_left km] using nd.length_le_of_subset (m.prefix_retains hb km kd kn)

/-- Exact feasibility at a prescribed prefix length. Terminal flags with MORE
    still set, new admissions, and recycled names are outside this batch. -/
theorem attainable_iff (hb : batch.Nodup) {d k : Nat} (hd : d ≤ batch.length) :
    Attainable batch target counted d k ↔
      (∃ m : Matching batch target counted, m.heads.length = k) ∧ k ≤ d ∧ k ≤ batch.length - d := by
  constructor
  · rintro ⟨done,nd,sub,rfl,h⟩
    obtain ⟨m,heads,tailPending⟩ := matching_at_cut (target := target) (counted := counted) nd sub
    have km : k ≤ m.heads.length := heads ▸ h
    have first := List.length_filter_le (fun x => counted x &&
      (remaining batch done).any (fun c => target c == some x)) done
    have tailSub : m.heads.map m.source ⊆ remaining batch done := by
      intro c hc
      obtain ⟨x,hx,rfl⟩ := List.mem_map.mp hc
      exact tailPending x hx
    have second := (List.nodup_append.mp m.distinct).2.1.length_le_of_subset tailSub
    rw [List.length_map] at second
    have n := (partition_perm hb nd sub).length_eq
    rw [List.length_append] at n
    exact ⟨⟨m.take k,by simp [Matching.take, Nat.min_eq_left km]⟩,
      Nat.le_trans h first,by omega⟩
  · rintro ⟨⟨m,rfl⟩,a,b⟩
    have perm := m.order_perm hb
    exact ⟨m.order.take d,(List.take_sublist _ _).nodup (perm.symm.nodup hb),
      fun _ hx => perm.mem_iff.mp (List.mem_of_mem_take hx),
      by simp [perm.length_eq, Nat.min_eq_left hd],m.prefix_holds hb (Nat.le_refl _) a (by omega)⟩

/-- For a prescribed collection of names, simultaneous retention has a local
    criterion. Each target needs a naming control outside the entire collection.
    The chosen witnesses for different targets are automatically distinct. -/
theorem named_cut_iff (hb : batch.Nodup) {wanted : List ι} (nd : wanted.Nodup)
    {d : Nat} (hd : d ≤ batch.length) :
    (∃ done : List ι, done.Nodup ∧ done ⊆ batch ∧ done.length = d ∧
      wanted ⊆ held target counted done (remaining batch done)) ↔
    wanted ⊆ batch ∧ wanted.length ≤ d ∧ wanted.length ≤ batch.length - d ∧
      ∀ x ∈ wanted, counted x = true ∧ ∃ c ∈ batch, c ∉ wanted ∧ target c = some x := by
  constructor
  · rintro ⟨done,hn,sub,rfl,h⟩
    have inside : wanted ⊆ done := fun _ hx => (mem_held.mp (h hx)).1
    have size : Attainable batch target counted done.length wanted.length :=
      ⟨done,hn,sub,rfl,nd.length_le_of_subset h⟩
    obtain ⟨_,front,back⟩ := (attainable_iff hb hd).mp size
    refine ⟨fun _ hx => sub (inside hx),front,back,?_⟩
    intro x hx
    obtain ⟨_,yes,c,hc,edge⟩ := mem_held.mp (h hx)
    obtain ⟨member,outside⟩ := mem_remaining.mp hc
    exact ⟨yes,c,member,fun inSet => outside (inside inSet),edge⟩
  · rintro ⟨sub,front,back,guards⟩
    have allHeld : held target counted wanted (remaining batch wanted) = wanted := by
      apply List.filter_eq_self.mpr
      intro x hx
      obtain ⟨yes,c,member,outside,edge⟩ := guards x hx
      exact Bool.and_eq_true_iff.mpr ⟨yes,List.any_eq_true.mpr
        ⟨c,mem_remaining.mpr ⟨member,outside⟩,beq_iff_eq.mpr edge⟩⟩
    obtain ⟨m,heads,_⟩ := matching_at_cut (target := target) (counted := counted) nd sub
    have eq := heads.trans allHeld
    have perm := m.order_perm hb
    refine ⟨m.order.take d,(List.take_sublist _ _).nodup (perm.symm.nodup hb),
      fun _ hx => perm.mem_iff.mp (List.mem_of_mem_take hx),
      by simp [perm.length_eq, Nat.min_eq_left hd],?_⟩
    simpa only [List.take_length, eq] using
      m.prefix_retains hb (Nat.le_refl m.heads.length) (eq ▸ front) (by rw [eq]; omega)

omit [DecidableEq ι] in
/-- A largest matching exists even for an empty batch or an empty resource class. -/
theorem maximum_exists (batch : List ι) (target : ι → Option ι) (counted : ι → Bool) :
    ∃ m : Matching batch target counted, ∀ q : Matching batch target counted, q.heads.length ≤ m.heads.length := by
  let P (k : Nat) := ∃ m : Matching batch target counted, m.heads.length = k
  have empty : P 0 := ⟨⟨[],id,by simp,by simp,by simp⟩,rfl⟩
  have best (n : Nat) : ∃ k, P k ∧ ∀ j ≤ n, P j → j ≤ k := by
    induction n with
    | zero => exact ⟨0,empty,fun _ hj _ => hj⟩
    | succ n ih =>
      by_cases possible : P (n+1)
      · exact ⟨n+1,possible,fun _ hj _ => hj⟩
      · obtain ⟨k,hk,prior⟩ := ih
        refine ⟨k,hk,fun j hj h => prior j ?_ h⟩
        have ne : j ≠ n+1 := fun eq => possible (eq ▸ h)
        omega
  obtain ⟨k,⟨m,rfl⟩,maximal⟩ := best batch.length
  refine ⟨m,fun q => maximal _ ?_ ⟨q,rfl⟩⟩
  exact (List.nodup_append.mp q.distinct).1.length_le_of_subset (fun x hx => (q.members x hx).1)

/-- Sharp upper bound for any terminal order, including orders restricted by a poller. -/
theorem retained_upper (hb : batch.Nodup) (m : Matching batch target counted)
    (maximum : ∀ q : Matching batch target counted, q.heads.length ≤ m.heads.length)
    {done : List ι} (nd : done.Nodup) (sub : done ⊆ batch) :
    (held target counted done (remaining batch done)).length ≤
      min m.heads.length (min done.length (batch.length - done.length)) := by
  have reachable : Attainable batch target counted done.length
      (held target counted done (remaining batch done)).length := ⟨done,nd,sub,rfl,Nat.le_refl _⟩
  obtain ⟨⟨q,size⟩,front,back⟩ := (attainable_iff hb (nd.length_le_of_subset sub)).mp reachable
  have cap := maximum q
  omega

/-- One permutation attains the pointwise maximum at *every* prefix. It can
    replay the entire worst-case storage profile without resubmitting a batch. -/
theorem worst_order (hb : batch.Nodup) (m : Matching batch target counted)
    (maximum : ∀ q : Matching batch target counted, q.heads.length ≤ m.heads.length) (d : Nat)
    (bound : d ≤ batch.length) :
    (held target counted (m.order.take d) (remaining batch (m.order.take d))).length =
      min m.heads.length (min d (batch.length - d)) := by
  have perm := m.order_perm hb
  have len : (m.order.take d).length = d := by simp [perm.length_eq, Nat.min_eq_left bound]
  apply Nat.le_antisymm
  · rw [← len]
    simpa only [len] using retained_upper hb m maximum ((List.take_sublist d m.order).nodup (perm.symm.nodup hb))
      (fun _ hx => perm.mem_iff.mp (List.mem_of_mem_take hx))
  · exact m.prefix_holds hb (by omega) (by omega) (by omega)

end Urex.PolledRetention
