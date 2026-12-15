/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.Registration

variable {α β : Type}

/-- Histories count whole registrations since the branch was created.
    Each list may have received a different number of entries. -/
theorem revision_iff {view latest : List α} (h : view <+: latest) :
    view.length = latest.length ↔ view = latest :=
  ⟨h.eq_of_length, fun e => congrArg List.length e⟩

/-- Project a whole registration onto one list. Extending the current
    branch publishes past its old end. A stale writer forks at its own end. -/
def extend (emit : α → List β) (base view latest : List α) (a : α) :
    List β × List β :=
  let shared := (base ++ latest).flatMap emit
  if view.length = latest.length then
    let next := shared ++ emit a
    (next, next)
  else
    (shared, (base ++ view).flatMap emit ++ emit a)

/-- Every previously saved view still reads its prefix on the original
    branch. The writer sees precisely one extension of its own history. -/
theorem publish (emit : α → List β) (base : List α) {saved view latest : List α}
    (old : saved <+: latest) (valid : view <+: latest) (a : α) :
    (base ++ saved).flatMap emit <+: (extend emit base view latest a).1 ∧
    (extend emit base view latest a).2 = (base ++ view ++ [a]).flatMap emit := by
  have sharedPrefix : (base ++ saved).flatMap emit <+: (base ++ latest).flatMap emit := by
    obtain ⟨tail, rfl⟩ := old
    exact ⟨tail.flatMap emit, by simp⟩
  unfold extend
  split
  · rename_i eq
    rw [(revision_iff valid).mp eq]
    exact ⟨sharedPrefix.trans ⟨emit a, rfl⟩, by simp⟩
  · exact ⟨sharedPrefix, by simp⟩

/-- Even on a single list of identical entries, an exact writer needs a
    different observable state at every revision up to the available limit.
    If it grants in-place reuse, both visible prefixes must fit in one array
    after appending the opposite entry at the writer's position. -/
theorem distinguish {limit : Nat} (report : Nat → α) (reuse : Nat → α → Prop)
    (current : ∀ i, i < limit → reuse i (report i))
    (safe : ∀ i j, i ≤ j → j ≤ limit → reuse i (report j) →
      ∃ cells, List.replicate j false <+: cells ∧
        (List.replicate i false ++ [true]) <+: cells)
    {i j : Nat} (lt : i < j) (bound : j ≤ limit) : report i ≠ report j := by
  intro eq
  have keep := current i (Nat.lt_of_lt_of_le lt bound)
  rw [eq] at keep
  obtain ⟨cells, left, right⟩ := safe i j (Nat.le_of_lt lt) bound keep
  have clash := (left.getElem (i := i) (by simpa using lt)).trans
    (right.getElem (i := i) (by simp)).symm
  simp [List.getElem_append_right] at clash

/-- One inspection of a graph. A change to its dependencies gives a new shape. -/
structure Request (R H : Type) where
  runtime : R
  shape : H

/-- Each graph shape requests a list of exclusive owner slots. -/
structure Ownership (R H S : Type) where
  slots : H → List S
  held : S → Option R

namespace Ownership

variable {R H S T : Type} [DecidableEq R]

def permits (a : Ownership R H S) (x : Request R H) : Bool :=
  (a.slots x.shape).all fun s => decide (a.held s = none ∨ a.held s = some x.runtime)

def Compatible (a : Ownership R H S) (x y : Request R H) : Prop :=
  x.runtime = y.runtime ∨ ∀ s ∈ a.slots y.shape, s ∉ a.slots x.shape

variable [DecidableEq S] [DecidableEq T]

private def claim (a : Ownership R H S) (x : Request R H) : Ownership R H S :=
  { a with held := fun s => if s ∈ a.slots x.shape then some x.runtime else a.held s }

/-- Each step reports its decision. Only a granted request with the publication
    bit set takes ownership. A check can precede a nested claim during setup. -/
def trace (a : Ownership R H S) : List (Request R H × Bool) → List Bool
  | [] => []
  | (x, publish) :: xs =>
    a.permits x :: trace (if a.permits x && publish then a.claim x else a) xs

variable {a : Ownership R H S} {b : Ownership R H T}

private theorem claim_iff {x : Request R H} (hx : a.permits x = true) (y : Request R H) :
    (a.claim x).permits y = true ↔ a.permits y = true ∧ a.Compatible x y := by
  simp only [permits, List.all_eq_true, decide_eq_true_eq, claim, Compatible] at hx ⊢
  constructor
  · intro after
    have shared (s) (sy : s ∈ a.slots y.shape) (sx : s ∈ a.slots x.shape) :
        x.runtime = y.runtime := by simpa [sx] using after s sy
    constructor
    · intro s sy
      by_cases sx : s ∈ a.slots x.shape
      · rw [← shared s sy sx]
        exact hx s sx
      · simpa [sx] using after s sy
    · by_cases same : x.runtime = y.runtime
      · exact .inl same
      · exact .inr fun s sy sx => same (shared s sy sx)
  · rintro ⟨before, ok⟩ s sy
    apply decide_eq_true
    split
    · rename_i sx
      exact .inr (congrArg some (ok.resolve_right fun disjoint => disjoint s sy sx))
    · exact before s sy

/-- A conflict matters only while both requests are individually possible. -/
structure Agree (a : Ownership R H S) (b : Ownership R H T) : Prop where
  now : ∀ x, a.permits x = b.permits x
  pair : ∀ x y, a.permits x = true → a.permits y = true →
    (a.Compatible x y ↔ b.Compatible x y)

private theorem Agree.claimed (h : Agree a b) {x} (hx : a.permits x = true) :
    Agree (a.claim x) (b.claim x) := by
  have hb := (h.now x).symm.trans hx
  constructor
  · intro y
    apply Bool.eq_iff_iff.mpr
    rw [claim_iff hx, claim_iff hb, ← h.now y]
    exact and_congr_right fun hy => h.pair x y hx hy
  · intro y z hy hz
    exact h.pair y z ((claim_iff hx y).mp hy).1 ((claim_iff hx z).mp hz).1

private theorem agree_of_pairs
    (h : ∀ x y, a.trace [(x, true), (y, false)] = b.trace [(x, true), (y, false)]) :
    Agree a b := by
  have now (x) : a.permits x = b.permits x := (List.cons.inj (h x x)).1
  refine ⟨now, ?_⟩
  intro x y hx hy
  have hb := (now x).symm.trans hx
  have tail : (a.claim x).permits y = (b.claim x).permits y := by
    simpa [trace, hx, hb] using (List.cons.inj (h x y)).2
  have eq := Bool.eq_iff_iff.mp tail
  rw [claim_iff hx, claim_iff hb, ← now y] at eq
  simpa [hy] using eq

/-- The two tables may use different slot types and start partly bound. -/
theorem future_iff : (∀ xs, a.trace xs = b.trace xs) ↔ Agree a b := by
  constructor
  · exact fun h => agree_of_pairs fun x y => h [(x, true), (y, false)]
  · intro h xs
    induction xs generalizing a b with
    | nil => rfl
    | cons step xs ih =>
      obtain ⟨x, publish⟩ := step
      simp only [trace, ← h.now x, List.cons.injEq, true_and]
      split
      · rename_i granted
        simp only [Bool.and_eq_true] at granted
        exact ih (h.claimed granted.1)
      · exact ih h

/-- Claiming one shape and inspecting another suffices to distinguish
    every observable difference in serialized ownership decisions. -/
theorem pairs_iff : (∀ xs, a.trace xs = b.trace xs) ↔
    ∀ x y, a.trace [(x, true), (y, false)] = b.trace [(x, true), (y, false)] :=
  ⟨fun h x y => h [(x, true), (y, false)], fun h => future_iff.mpr (agree_of_pairs h)⟩

/-- Both shapes pass in isolation. Claim the child on one runtime and
    check its wrapper on the other to expose an omitted dependency. -/
theorem one_insufficient :
    ∃ a b : Ownership Bool Bool Unit,
      (∀ x publish, a.trace [(x, publish)] = b.trace [(x, publish)]) ∧
      a.trace [(⟨false, false⟩, true), (⟨true, true⟩, false)] ≠
      b.trace [(⟨false, false⟩, true), (⟨true, true⟩, false)] := by
  refine ⟨⟨fun _ => [()], fun _ => none⟩,
    ⟨fun wrapper => if wrapper then [] else [()], fun _ => none⟩, ?_, by decide⟩
  rintro ⟨_, wrapper⟩ _
  cases wrapper <;> rfl

/-- Two free slots need distinct identities if different owners can claim
    them through two graphs whose demands are disjoint. -/
def Separate (a : Ownership R H S) (s t : S) : Prop :=
  a.held s = none ∧ a.held t = none ∧
  ∃ x y, a.permits x = true ∧ a.permits y = true ∧
    x.runtime ≠ y.runtime ∧ a.Compatible x y ∧
    s ∈ a.slots x.shape ∧ t ∈ a.slots y.shape

/-- A single test on the initial table characterizes all simultaneous
    identifications of owner slots. The new slot lists can drop duplicates. -/
theorem merge_iff (f : S → T)
    (image : ∀ h u, u ∈ b.slots h ↔ ∃ s ∈ a.slots h, f s = u)
    (held : ∀ s, b.held (f s) = a.held s) :
    (∀ xs, a.trace xs = b.trace xs) ↔ ∀ s t, a.Separate s t → f s ≠ f t := by
  rw [future_iff]
  constructor
  · rintro same s t ⟨_, _, x, y, hx, hy, diff, ok, sx, ty⟩ eq
    have apart := ((same.pair x y hx hy).mp ok).resolve_left diff
    exact apart (f t) ((image _ _).mpr ⟨t, ty, rfl⟩) ((image _ _).mpr ⟨s, sx, eq⟩)
  intro distinct
  constructor
  · intro x
    apply Bool.eq_iff_iff.mpr
    simp only [permits, List.all_eq_true, decide_eq_true_eq]
    constructor
    · intro ok u hu
      obtain ⟨s, hs, rfl⟩ := (image _ _).mp hu
      rw [held]
      exact ok s hs
    · intro ok s hs
      rw [← held]
      exact ok (f s) ((image _ _).mpr ⟨s, hs, rfl⟩)
  intro x y hx hy
  by_cases same : x.runtime = y.runtime
  · exact iff_of_true (.inl same) (.inl same)
  constructor
  · intro ok
    right
    intro u uy ux
    obtain ⟨s, sx, es⟩ := (image _ _).mp ux
    obtain ⟨t, ty, et⟩ := (image _ _).mp uy
    have shared : a.held s = a.held t := by rw [← held, ← held t, es, et]
    have free : a.held s = none := by
      simp only [permits, List.all_eq_true, decide_eq_true_eq] at hx hy
      rcases hx s sx with h | h
      · exact h
      rcases hy t ty with k | k
      · exact shared.trans k
      · exact (same (Option.some.inj (h.symm.trans (shared.trans k)))).elim
    exact distinct s t ⟨free, shared.symm.trans free, x, y, hx, hy, same, ok, sx, ty⟩
      (es.trans et.symm)
  · intro ok
    right
    exact fun s sy sx => (ok.resolve_left same) (f s)
      ((image _ _).mpr ⟨s, sy, rfl⟩) ((image _ _).mpr ⟨s, sx, rfl⟩)

end Ownership

namespace Diagnostic

/-- A fresh name fixes the constructor and its service schedule.
    An extension names a graph available through a bound mux. -/
structure Call (R H : Type) where
  runtime : R
  extension : Option H
  deriving DecidableEq

variable {R H S T : Type}

def Call.root (x : Call R H) : Call R H := ⟨x.runtime, none⟩

/-- A slot tests for a foreign owner. An absent key stops inspection
    with a local fault. For a well-formed service missing from this
    runtime's schedule, test its owner immediately before the fault. -/
abbrev Plan (R H S : Type) := Call R H → List (Option S)

inductive Result where
  /-- An extension before construction or reuse of a constructor name. -/
  | outside
  | granted | invalid | bound
  deriving DecidableEq

variable [DecidableEq R] [DecidableEq S] [DecidableEq T]

/-- Only slots before the first fault can report a foreign owner.
    A published call reached the end, so it claimed its entire list. -/
def blocks (p : Plan R H S) (x y : Call R H) : Bool :=
  x.runtime != y.runtime &&
    ((p x).takeWhile Option.isSome).any (p y).contains

private def inspect (p : Plan R H S) (s : List (Call R H)) (x : Call R H) : Result :=
  if s.any (blocks p x) then .bound
  else if none ∈ p x then .invalid
  else .granted

/-- The history contains successful publications in reverse order.
    An extension requires its constructor. A constructor needs a fresh name. -/
def check [DecidableEq H] (p : Plan R H S) (s : List (Call R H)) (x : Call R H) : Result :=
  if decide (x.root ∈ s) != x.extension.isSome then .outside
  else inspect p s x

def trace [DecidableEq H] (p : Plan R H S) (s : List (Call R H)) :
    List (Call R H × Bool) → List Result
  | [] => []
  | (x, publish) :: xs =>
    let d := check p s x
    d :: trace p (if d == .granted && publish then x :: s else s) xs

variable {p : Plan R H S} {q : Plan R H T} {s t : List (Call R H)} {x : Call R H}

/-- A fault-free inspection checks every key. -/
private theorem before_fault {K : Type} {l : List (Option K)} (ok : none ∉ l) :
    l.takeWhile Option.isSome = l := by
  induction l with
  | nil => rfl
  | cons a l ih =>
    cases a with
    | none => simp at ok
    | some v => simp [List.takeWhile, ih (by simpa using ok)]

private theorem granted :
    inspect p s x = .granted ↔ none ∉ p x ∧ ∀ y ∈ s, blocks p x y = false := by
  have clear : (∀ y ∈ s, blocks p x y = false) ↔ ¬s.any (blocks p x) = true := by
    simp [List.any_eq_true]
  rw [clear]
  unfold inspect
  split
  · simp_all
  · split <;> simp_all

/-- Only fault-free calls can publish. For them the conflict test
    reduces to intersection between graphs of different runtimes. -/
private theorem symmetric {y : Call R H} (hx : none ∉ p x) (hy : none ∉ p y) :
    blocks p x y = blocks p y x := by
  apply Bool.eq_iff_iff.mpr
  simp only [blocks, before_fault hx, before_fault hy, Bool.and_eq_true, bne_iff_ne,
    List.any_eq_true, List.contains_iff_mem]
  simp only [ne_comm, and_comm]

private def Compatible (p : Plan R H S) (s : List (Call R H)) : Prop :=
  ∀ y ∈ s, inspect p s y = .granted

private theorem Compatible.add (h : Compatible p s) (ok : inspect p s x = .granted) :
    Compatible p (x :: s) := by
  obtain ⟨clean, clear⟩ := granted.mp ok
  intro y hy
  rw [granted, List.forall_mem_cons]
  rcases List.mem_cons.mp hy with rfl | mem
  · exact ⟨clean, by simp [blocks], clear⟩
  obtain ⟨valid, rest⟩ := granted.mp (h y mem)
  exact ⟨valid, (symmetric valid clean).trans (clear y mem), rest⟩

private theorem Compatible.restrict (h : Compatible p s) (sub : t ⊆ s) (hx : x ∈ s) :
    inspect p t x = .granted := by
  obtain ⟨clean, clear⟩ := granted.mp (h x hx)
  exact granted.mpr ⟨clean, fun y hy => clear y (sub hy)⟩

/-- A common history contains the prerequisite of each extension.
    Every published graph still passes both plans' ownership checks. -/
private structure Joint (p : Plan R H S) (q : Plan R H T) (s : List (Call R H)) : Prop where
  roots : ∀ y ∈ s, y.root ∈ s
  first : Compatible p s
  second : Compatible q s

private theorem Joint.nil : Joint p q [] := by
  constructor <;> simp [Compatible]

/-- Construct a fresh runtime and, for an extension, request the graph on it. -/
def Call.probe (x : Call R H) : List (Call R H × Bool) :=
  if x.extension.isSome then [(x.root, true), (x, true)] else [(x, true)]

private def Call.claims (x : Call R H) : List (Call R H) :=
  if x.extension.isSome then [x, x.root] else [x]

private theorem Joint.contains (joint : Joint p q s) (hx : x ∈ s) : x.claims ⊆ s := by
  simp [Call.claims, apply_ite (· ⊆ s), hx, joint.roots x hx]

/-- A foreign result has one prior publication as witness. The other
    plan can report the same result using that publication or its root. -/
private theorem conflict (joint : Joint p q s)
    (pair : ∀ y ∈ s, x.runtime ≠ y.runtime → inspect p y.claims x = inspect q y.claims x)
    (hit : s.any (blocks p x) = true) : s.any (blocks q x) = true := by
  obtain ⟨y, hy, yes⟩ := List.any_eq_true.mp hit
  have foreign := bne_iff_ne.mp (Bool.and_eq_true_iff.mp yes).1
  have owner : y ∈ y.claims := by simp [Call.claims, apply_ite (y ∈ ·)]
  have h : y.claims.any (blocks p x) = true := List.any_eq_true.mpr ⟨y, owner, yes⟩
  have eq := pair y hy foreign
  by_cases k : y.claims.any (blocks q x) = true
  · obtain ⟨z, hz, block⟩ := List.any_eq_true.mp k
    exact List.any_eq_true.mpr ⟨z, joint.contains hy hz, block⟩
  simp [inspect, h, k] at eq
  split at eq <;> contradiction

variable [DecidableEq H]

private theorem Joint.push (joint : Joint p q s) (hp : check p s x = .granted)
    (hq : check q s x = .granted) : Joint p q (x :: s) := by
  unfold check at hp hq
  split at hp <;> simp_all only [↓reduceIte, reduceCtorEq]
  refine ⟨?_, joint.first.add hp, joint.second.add hq⟩
  intro y hy
  rcases List.mem_cons.mp hy with rfl | mem
  · rcases y with ⟨r, _ | a⟩
    · exact List.mem_cons_self
    · apply List.mem_cons_of_mem
      rename_i ready
      simpa using ready
  exact List.mem_cons_of_mem _ (joint.roots y mem)

private theorem congruent {n : Nat}
    (h : ∀ s, Joint p q s → s.length < n → ∀ x, check p s x = check q s x)
    (joint : Joint p q s) (xs : List (Call R H × Bool)) (len : s.length + xs.length ≤ n) :
    trace p s xs = trace q s xs := by
  induction xs generalizing s with
  | nil => rfl
  | cons step xs ih =>
    obtain ⟨x, publish⟩ := step
    simp only [List.length_cons] at len
    have eq := h s joint (by omega) x
    simp only [trace, ← eq, List.cons.injEq, true_and]
    split
    · rename_i yes
      have ok := beq_iff_eq.mp (Bool.and_eq_true_iff.mp yes).1
      exact ih (joint.push ok (eq.symm.trans ok)) (by simp only [List.length_cons]; omega)
    · exact ih joint (by omega)

/-- The constructor can be moved just before its extension. The extension
    cannot conflict with its own constructor. -/
private theorem Joint.probe (joint : Joint p q s) (sub : t ⊆ s)
    (fresh : x.root ∉ t) (ready : x.extension.isSome → x.root ∈ s)
    {xs : List (Call R H × Bool)}
    (eq : trace p t (x.probe ++ xs) = trace q t (x.probe ++ xs)) :
    inspect p t x = inspect q t x ∧
      (x ∈ s → trace p (x.claims ++ t) xs = trace q (x.claims ++ t) xs) := by
  have step {K : Type} [DecidableEq K] (a : Plan R H K) (good : Compatible a s) :
      trace a t (x.probe ++ xs) =
        (if x.extension.isSome then [.granted] else []) ++
          inspect a t x :: trace a (if inspect a t x == .granted then x.claims ++ t
            else if x.extension.isSome then x.root :: t else t) xs := by
    have same : blocks a x x.root = false := by simp [blocks, Call.root]
    have skip : inspect a (x.root :: t) x = inspect a t x := by simp [inspect, same]
    by_cases late : x.extension.isSome
    · have root := good.restrict sub (ready late)
      have once : x.root.root = x.root := rfl
      have initial : x.root.extension.isSome = false := rfl
      simp [Call.probe, Call.claims, late, trace, check, fresh, once, initial, root, skip]
    · simp [Call.probe, Call.claims, late, trace, check, fresh]
  rw [step p joint.first, step q joint.second] at eq
  simp only [List.append_cancel_left_eq, List.cons.injEq] at eq
  refine ⟨eq.1, fun hx => ?_⟩
  simpa [joint.first.restrict sub hx, joint.second.restrict sub hx] using eq.2

/-- Test each request alone and after one request on a different runtime.
    Request publication throughout, even for traces that permit inspections. -/
theorem probes_iff :
    (∀ xs, trace p [] xs = trace q [] xs) ↔
      ∀ x : Call R H, trace p [] x.probe = trace q [] x.probe ∧
        ∀ y : Call R H, x.runtime ≠ y.runtime →
          trace p [] (y.probe ++ x.probe) = trace q [] (y.probe ++ x.probe) := by
  refine ⟨fun h _ => ⟨h _, fun _ _ => h _⟩,
    fun h xs => congruent (n := xs.length) ?_ .nil xs (by simp)⟩
  intro s joint _ x
  unfold check
  split
  · rfl
  rename_i ok
  have ready : x.extension.isSome → x.root ∈ s := fun late => by simpa [late] using ok
  have solo : inspect p [] x = inspect q [] x :=
    (joint.probe (List.nil_subset _) (by simp) ready (xs := []) (by simpa using (h x).1)).1
  have pair (y) (hy : y ∈ s) (foreign : x.runtime ≠ y.runtime) :
      inspect p y.claims x = inspect q y.claims x := by
    have replay := (joint.probe (x := y) (List.nil_subset _) (by simp)
      (fun _ => joint.roots y hy) ((h x).2 y foreign)).2 hy
    have fresh : x.root ∉ y.claims := by
      have own : ∀ z ∈ y.claims, z.runtime = y.runtime := by
        unfold Call.claims
        split <;> simp [Call.root]
      exact fun hx => foreign (own x.root hx)
    exact (joint.probe (joint.contains hy) fresh ready (xs := []) (by simpa using replay)).1
  have eq : s.any (blocks p x) = s.any (blocks q x) :=
    Bool.eq_iff_iff.mpr ⟨conflict joint pair, conflict ⟨joint.roots, joint.second, joint.first⟩
      (fun y hy ne => (pair y hy ne).symm)⟩
  simp [inspect] at solo
  simp [inspect, eq, solo]

/-- Four calls suffice for fixed graph families, even over different key types. -/
theorem four_iff :
    (∀ xs, trace p [] xs = trace q [] xs) ↔
      ∀ xs, xs.length ≤ 4 → trace p [] xs = trace q [] xs := by
  refine ⟨fun h xs _ => h xs, fun h => probes_iff.mpr ?_⟩
  have short (z : Call R H) : z.probe.length ≤ 2 := by unfold Call.probe; split <;> simp
  intro x
  refine ⟨h _ (Nat.le_trans (short x) (by decide)), fun y _ => ?_⟩
  exact h _ (by rw [List.length_append]; exact Nat.add_le_add (short y) (short x))

/-- Order and multiplicity are immaterial if only acceptance is observed. -/
theorem same_grants {b : Plan R H S} (keys : ∀ x k, k ∈ p x ↔ k ∈ b x)
    (xs : List (Call R H × Bool)) :
    (trace p s xs).map (· == .granted) = (trace b s xs).map (· == .granted) := by
  induction xs generalizing s with
  | nil => rfl
  | cons step xs ih =>
    obtain ⟨x, publish⟩ := step
    have grant : (check p s x == .granted) = (check b s x == .granted) := by
      by_cases fault : none ∈ p x
      · simp only [check, inspect, fault, (keys x none).mp fault, ↓reduceIte]
        split
        · rfl
        · split <;> split <;> rfl
      have eq : blocks p x = blocks b x := by
        funext y
        apply Bool.eq_iff_iff.mpr
        have ok := mt (keys x none).mpr fault
        simp only [blocks, before_fault fault, before_fault ok, Bool.and_eq_true, List.any_eq_true,
          List.contains_iff_mem, keys]
      simp only [check, inspect, eq, keys]
    simp only [trace, List.map_cons, grant, ih]

/-- One shared child and one missing service. The service contributes its
    owner check and a fault, since both constructors are empty. -/
private def examplePlan (serviceFirst : Bool) : Plan Bool Unit Bool
  | ⟨_, none⟩ => []
  | ⟨false, some _⟩ => [some false]
  | ⟨true, some _⟩ =>
    if serviceFirst then [some true, none, some false] else [some false, some true, none]

private def left : Call Bool Unit := ⟨false, some ()⟩
private def right : Call Bool Unit := ⟨true, some ()⟩

private theorem requires_both (s : List (Call Bool Unit)) (x : Call Bool Unit)
    (diff : check (examplePlan false) s x ≠ check (examplePlan true) s x) :
    left ∈ s ∧ right.root ∈ s := by
  by_cases h : x = right
  · subst x
    have child : s.any (blocks (examplePlan false) right) = true ↔ left ∈ s := by
      have only (y) : blocks (examplePlan false) right y = true ↔ y = left := by
        rcases y with ⟨_ | _, _ | ⟨⟨⟩⟩⟩ <;> decide
      simp [List.any_eq_true, only]
    have absent : ¬ s.any (blocks (examplePlan true) right) = true := by
      have no (y) : blocks (examplePlan true) right y = false := by
        rcases y with ⟨_ | _, _ | _⟩ <;> rfl
      simp [List.any_eq_true, no]
    have fault (b) : none ∈ examplePlan b right := by cases b <;> decide
    have late : right.extension.isSome = true := rfl
    simp only [check, inspect, late, child, absent, fault, ↓reduceIte] at diff
    split at diff
    · contradiction
    · rename_i root
      simp at root
      exact ⟨by simpa using diff, root⟩
  · have eq : blocks (examplePlan false) x = blocks (examplePlan true) x := by
      funext y
      rcases x with ⟨_ | _, _ | _⟩ <;> rcases y with ⟨_ | _, _ | _⟩ <;>
        first | rfl | exact (h rfl).elim
    have same : examplePlan false x = examplePlan true x := by
      rcases x with ⟨_ | _, _ | _⟩ <;> first | rfl | exact (h rfl).elim
    exact (diff (by simp only [check, inspect, eq, same])).elim

/-- Three calls can miss a change of diagnostic even when every call
    tests exactly the same keys and all grant traces agree. -/
theorem three_insufficient :
    ∃ a b : Plan Bool Unit Bool,
      (∀ x k, k ∈ a x ↔ k ∈ b x) ∧
      (∀ xs, xs.length ≤ 3 → trace a [] xs = trace b [] xs) ∧
      ∃ xs, xs.length = 4 ∧ trace a [] xs ≠ trace b [] xs := by
  refine ⟨examplePlan false, examplePlan true, ?_, ?_,
    [(left.root, true), (right.root, true), (left, true), (right, true)], rfl, by decide⟩
  · rintro ⟨_ | _, _ | _⟩ k <;> first | rfl | (simp [examplePlan]; grind)
  intro xs len
  refine congruent (n := 3) ?_ .nil xs (by simpa)
  intro s joint small x
  apply Classical.byContradiction
  intro diff
  obtain ⟨hl, hr⟩ := requires_both s x diff
  have root := joint.roots left hl
  have three : [left, left.root, right.root].Nodup := by decide
  have bound := three.length_le_of_subset (l₂ := s) (by
    intro y hy
    simp only [List.mem_cons, List.not_mem_nil, or_false] at hy
    rcases hy with rfl | rfl | rfl <;> assumption)
  exact (Nat.not_le_of_lt small) bound

end Diagnostic

namespace Traversal

/-- A depth-first traversal marks each key before expanding its children.
    The lists are the keys seen, work remaining and ordered first visits. -/
inductive Walk (children : α → List α) : List α → List α → List α → Prop where
  | done {seen} : Walk children seen [] []
  | skip {x seen todo out} (old : x ∈ seen) (rest : Walk children seen todo out) :
      Walk children seen (x :: todo) out
  | visit {x seen todo out} (new : x ∉ seen)
      (rest : Walk children (x :: seen) (children x ++ todo) out) :
      Walk children seen (x :: todo) (x :: out)

variable {children : α → List α} {seen todo out : List α}

theorem Walk.unique (w : Walk children seen todo out) {other : List α}
    (v : Walk children seen todo other) : out = other := by
  induction w generalizing other with
  | done => cases v; rfl
  | skip h _ ih =>
    cases v with
    | skip _ rest => exact ih rest
    | visit h' => exact (h' h).elim
  | visit h _ ih =>
    cases v with
    | skip h' => exact (h h').elim
    | visit _ rest => rw [ih rest]

/-- Installed keys have no fresh children. Dropping them from the work
    list preserves the exact order of fresh visits, even across cycles. -/
theorem Walk.project (w : Walk children seen todo out) (fresh : α → Bool)
    (closed : ∀ x, fresh x = false → (children x).filter fresh = []) :
    Walk (fun x => (children x).filter fresh) (seen.filter fresh)
      (todo.filter fresh) (out.filter fresh) := by
  induction w with
  | done => exact .done
  | @skip x seen todo out old _ ih =>
    cases h : fresh x with
    | false => simpa [h] using ih
    | true =>
      rw [List.filter_cons_of_pos h]
      exact .skip (List.mem_filter.mpr ⟨old, h⟩) ih
  | @visit x seen todo out new _ ih =>
    cases h : fresh x with
    | false => simpa [h, closed x h] using ih
    | true =>
      rw [List.filter_cons_of_pos h, List.filter_cons_of_pos h]
      rw [List.filter_cons_of_pos h, List.filter_append] at ih
      exact .visit (fun hx => new (List.mem_filter.mp hx).1) ih

end Traversal

end Urex.Registration
