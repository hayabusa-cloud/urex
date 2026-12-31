/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.Room

/-- A pure decision can be split into independent context and body tests
    exactly when crossing two admitted inputs admits every reachable cross. -/
theorem split_guard_iff {C B : Type} (reaches allows : C → B → Prop) :
    (∃ (context : C → Prop) (body : B → Prop),
      ∀ c b, reaches c b → (allows c b ↔ context c ∧ body b)) ↔
    (∀ c b c' b', reaches c b → allows c b → reaches c' b' → allows c' b' →
      reaches c b' → allows c b') := by
  constructor
  · rintro ⟨_, _, split⟩ c b c' b' first yes second also cross
    exact (split c b' cross).mpr
      ⟨((split c b first).mp yes).1, ((split c' b' second).mp also).2⟩
  · intro cross
    refine ⟨fun c => ∃ b, reaches c b ∧ allows c b,
      fun b => ∃ c, reaches c b ∧ allows c b, ?_⟩
    intro c b reached
    constructor
    · exact fun yes => ⟨⟨b, reached, yes⟩, ⟨c, reached, yes⟩⟩
    · rintro ⟨⟨b', first, yes⟩, ⟨c', second, also⟩⟩
      exact cross c b' c' b first yes second also reached

private theorem check_append {G : Type} {m : Type → Type} [Monad m] [LawfulMonad m]
    (check : G → m Bool) (xs ys : List G) :
    (xs ++ ys).allM check = (do if ← xs.allM check then ys.allM check else pure false) := by
  induction xs with
  | nil => simp
  | cons x xs tail =>
    simp only [List.cons_append, List.allM_cons, bind_assoc]
    apply bind_congr
    intro ok
    cases ok <;> simp [tail]

/-- At a fixed incoming view, checking the compiled list preserves even
    the effects of the checks reached before the first refusal. -/
theorem flatten_guards {G : Type} {m : Type → Type} [Monad m] [LawfulMonad m]
    (check : G → m Bool) (groups : List (List G)) :
    groups.flatten.allM check = groups.allM (fun gs => gs.allM check) := by
  induction groups with
  | nil => simp
  | cons gs rest ih =>
    rw [List.flatten_cons, List.allM_cons, ← ih, check_append]

namespace Handoff

/-- After a callback returns approval, stop, proceed, or read whether
    the original admission is still live. -/
inductive Decision where
  | stop | proceed | inspect

def Decision.allows (live : Bool) : Decision → Bool
  | .stop => false
  | .proceed => true
  | .inspect => live

variable {V : Type}

/-- A visible value may include the whole public history. A refusal ends
    the sequence of approvals. Each permitted handoff reaches one more
    callback, including the final handler. -/
def count (choose : V → Decision) : List (V × Bool) → Nat
  | [] => 0
  | (v, live) :: rest =>
    if (choose v).allows live then count choose rest + 1 else 0

/-- Only the prefix through the first retirement is observable. -/
def reached (v : V) (live : Bool) : List (V × Bool) → Prop
  | [] => False
  | (w, b) :: rest => (v = w ∧ live = b) ∨ (b = true ∧ reached v live rest)

private theorem count_iff (choose : V → Decision) (xs : List (V × Bool)) :
    count choose xs = count (fun _ => .inspect) xs ↔
    ∀ v b, reached v b xs → (choose v).allows b = b := by
  induction xs with
  | nil => simp [count, reached]
  | cons head rest ih =>
    obtain ⟨w, b⟩ := head
    cases b <;> cases h : choose w <;>
      simp [count, reached, Decision.allows, or_imp, and_imp, forall_and, h, ih]

variable (runs : List (V × Bool) → Prop)

def possible (v : V) (b : Bool) := ∃ xs, runs xs ∧ reached v b xs

def Exact (choose : V → Decision) :=
  ∀ xs, runs xs → count choose xs = count (fun _ => .inspect) xs

theorem exact_iff (choose : V → Decision) :
    Exact runs choose ↔ ∀ v b, possible runs v b → (choose v).allows b = b := by
  constructor
  · rintro exactRun v b ⟨xs, run, seen⟩
    exact (count_iff choose xs).mp (exactRun xs run) v b seen
  · intro correct xs run
    exact (count_iff choose xs).mpr fun v b seen => correct v b ⟨xs, run, seen⟩

open Classical in
/-- This specification need not decide reachability at runtime. -/
noncomputable def least (v : V) : Decision :=
  if possible runs v true then
    if possible runs v false then .inspect else .proceed
  else .stop

/-- One policy minimizes observations simultaneously on every feasible
    history. Both lifetime results must be possible at the same visible value
    for a read to be forced. -/
theorem least_observation :
    Exact runs (least runs) ∧
    ∀ v, (least runs v = .inspect ↔ possible runs v true ∧ possible runs v false) ∧
      (∀ choose, Exact runs choose → least runs v = .inspect → choose v = .inspect) := by
  constructor
  · rw [exact_iff]
    intro v b seen
    cases b
    · by_cases yes : possible runs v true <;> simp [least, seen, yes, Decision.allows]
    · by_cases no : possible runs v false <;> simp [least, seen, no, Decision.allows]
  · intro v
    have both : least runs v = .inspect ↔ possible runs v true ∧ possible runs v false := by
      by_cases yes : possible runs v true <;> by_cases no : possible runs v false <;>
        simp [least, yes, no]
    refine ⟨both, ?_⟩
    intro choose correct inspect
    obtain ⟨yes, no⟩ := both.mp inspect
    have t := (exact_iff runs choose).mp correct v true yes
    have f := (exact_iff runs choose).mp correct v false no
    cases h : choose v <;> simp [h, Decision.allows] at t f ⊢

end Handoff

namespace Fanout

/-- Each gap records how many times the owner checks the original admission
between adjacent callbacks. After k live returns the next callback retires it.
A missed check can admit more calls, but cannot restore the old admission. -/
def delivered : List Nat → Nat → Nat
  | [], _ => 1
  | n :: ns, 0 => if n = 0 then 1 + delivered ns 0 else 1
  | _ :: ns, k + 1 => 1 + delivered ns k

private theorem positive (ns : List Nat) (k : Nat) : 0 < delivered ns k := by
  cases ns <;> cases k <;> simp [delivered] <;> (try split) <;> omega

def Exact (gaps : List Nat) : Prop :=
  ∀ k, delivered gaps k = 1 + min k gaps.length

/-- Every gap is individually necessary, even if all other gaps are checked. -/
theorem exact_iff (gaps : List Nat) : Exact gaps ↔ ∀ n ∈ gaps, 0 < n := by
  induction gaps with
  | nil => simp [Exact, delivered]
  | cons n ns ih =>
    rw [List.forall_mem_cons, ← ih]
    constructor
    · intro h
      constructor
      · have first := h 0
        have := positive ns 0
        cases n <;> simp [delivered] at first ⊢ <;> omega
      · intro k
        have step := h (k + 1)
        simp only [delivered, List.length_cons] at step
        omega
    · rintro ⟨hne, rest⟩ k
      cases k with
      | zero => simp [delivered, Nat.ne_of_gt hne]
      | succ k =>
        simp only [delivered, List.length_cons, rest k]
        omega

private theorem bound (gaps : List Nat) (h : ∀ n ∈ gaps, 0 < n) :
    gaps.length ≤ gaps.sum ∧
    (gaps.sum = gaps.length ↔ gaps = List.replicate gaps.length 1) := by
  induction gaps with
  | nil => simp
  | cons n ns ih =>
    rw [List.forall_mem_cons] at h
    obtain ⟨le, eq⟩ := ih h.2
    have := h.1
    simp only [List.length_cons, List.sum_cons, List.replicate_succ, List.cons.injEq]
    rw [← eq]
    omega

/-- The unique cheapest exact schedule on a full traversal checks once per
gap and never after the final callback. -/
theorem minimum (gaps : List Nat) (trailing : Nat) (h : Exact gaps) :
    gaps.length ≤ gaps.sum + trailing ∧
    (gaps.sum + trailing = gaps.length ↔
      gaps = List.replicate gaps.length 1 ∧ trailing = 0) := by
  obtain ⟨le, eq⟩ := bound gaps ((exact_iff gaps).mp h)
  rw [← eq]
  omega

inductive Tree where
  | leaf
  | join (left right : Tree)

def Tree.leaves : Tree → Nat
  | .leaf => 1
  | .join l r => l.leaves + r.leaves

def Tree.schedule : Tree → List Nat
  | .leaf => []
  | .join l r => l.schedule ++ 1 :: r.schedule

private theorem append_ones (x y : Nat) :
    List.replicate (x + y) 1 = List.replicate x 1 ++ List.replicate y 1 := by
  induction x with
  | zero => simp
  | succ x ih => simp only [Nat.succ_add, List.replicate_succ, ih, List.cons_append]

/-- Every grouping inserts exactly one check at each boundary. The leading
one counts the first callback, which needs no check. -/
theorem regroup (t : Tree) : 1 :: t.schedule = List.replicate t.leaves 1 := by
  induction t with
  | leaf => rfl
  | join l r left right =>
    rw [Tree.leaves, append_ones, ← left, ← right]
    rfl

end Fanout

namespace Borrow

variable {Token Slot Stamp : Type} (seen active : Token → Prop) (slot : Token → Slot)

/-- Only admissions still visible to a caller constrain a local decision. -/
def Represents (stamp : Token → Stamp) (current : Slot → Option Stamp) : Prop :=
  ∀ x, seen x → (active x ↔ current (slot x) = some (stamp x))

/-- A live admission determines the answer for every visible borrow of its slot.
    This constraint suffices even when several borrows share the slot. -/
theorem exists_iff (stamp : Token → Stamp) (exposed : ∀ x, active x → seen x) :
    (∃ current, Represents seen active slot stamp current) ↔
      ∀ x y, active x → seen y → slot x = slot y → (active y ↔ stamp x = stamp y) := by
  constructor
  · rintro ⟨current, correct⟩ x y hx hy same
    rw [correct y hy, ← same, (correct x (exposed x hx)).mp hx, Option.some.injEq]
  · intro agree
    classical
    refine ⟨fun s => if h : ∃ x, active x ∧ slot x = s then some (stamp h.choose) else none, ?_⟩
    intro y hy
    dsimp only
    split
    · rename_i h
      rw [Option.some.injEq]
      exact agree h.choose y h.choose_spec.1 hy h.choose_spec.2
    · rename_i h
      exact ⟨fun live => (h ⟨y, live, rfl⟩).elim, by simp⟩

/-- A single liveness bit suffices exactly when all visible borrows of a slot
    agree on liveness. -/
theorem alive_iff (exposed : ∀ x, active x → seen x) :
    (∃ current, Represents seen active slot (fun _ => ()) current) ↔
      ∀ x y, active x → seen y → slot x = slot y → active y := by
  rw [exists_iff seen active slot _ exposed]
  simp

end Borrow

namespace Cleanup

variable {S E : Type} (erase : S → S) (callback : E → S → S)

/-- A callback is a present event. An absent event marks a possible
    extra cleanup while forwarding an old notification. -/
def run (late : S → S) (s : S) (events : List (Option E)) : S :=
  events.foldl (fun x event => (event.elim late callback) x) s

/-- The owner has already erased the entry. Every finite trace must
    agree with forwarding the same events without further cleanup. -/
def Transparent (late : S → S) : Prop :=
  ∀ x events, run callback late (erase x) events = run callback id (erase x) events

/-- Two short traces characterize all interleavings of repeated cleanup. -/
theorem repeat_iff :
    Transparent erase callback erase ↔
      (∀ x, erase (erase x) = erase x) ∧
      (∀ e x, erase x = x → erase (callback e x) = callback e x) := by
  constructor
  · intro h
    refine ⟨fun x => h x [none], ?_⟩
    intro e x fixed
    simpa only [fixed] using
      (show erase (callback e (erase x)) = callback e (erase x) from h x [some e, none])
  · rintro ⟨idem, stable⟩ x events
    induction events generalizing x with
    | nil => rfl
    | cons event rest ih =>
      cases event with
      | none =>
        change run callback erase (erase (erase x)) rest = _
        rw [idem]
        exact ih x
      | some e =>
        have step := ih (callback e (erase x))
        rw [stable e _ (idem x)] at step
        exact step

/-- If callbacks can restore every value at a key, the only transparent
    late operation on that projection is the identity. -/
theorem reuse_iff (restore : ∀ y, ∃ x e, callback e (erase x) = y) (late : S → S) :
    Transparent erase callback late ↔ late = id := by
  constructor
  · intro h
    funext y
    obtain ⟨x, e, rfl⟩ := restore y
    exact h x [some e, none]
  · rintro rfl x events
    rfl

end Cleanup

namespace Delivery

variable {E V : Type} (reads : E → Bool) (view : List E → V) (keep : V → Bool)

/-- Start after publication of one identity. Once released, no later
    callback can read that identity again. Record the successful reads. -/
def delivered (past : List E) : List E → List E
  | [] => []
  | e :: rest =>
    if keep (view past) then
      let tail := delivered (past ++ [e]) rest
      if reads e then e :: tail else tail
    else []

private theorem trace_iff (past events : List E) :
    delivered reads view keep past events = events.filter reads ↔
    ∀ left right, events = left ++ right → right.filter reads ≠ [] →
      keep (view (past ++ left)) = true := by
  induction events generalizing past with
  | nil => simp [delivered]
  | cons e rest ih =>
    constructor
    · intro eq left right split future
      have used : (e :: rest).filter reads ≠ [] := by
        rw [split, List.filter_append]
        simp [future]
      have live : keep (view past) = true := by
        apply Decidable.byContradiction
        intro dead
        rw [delivered, ite_eq_right dead] at eq
        exact used eq.symm
      cases left with
      | nil => simpa using live
      | cons x xs =>
        obtain ⟨rfl, rfl⟩ := List.cons.inj split
        have tail : delivered reads view keep (past ++ [e]) (xs ++ right) =
            (xs ++ right).filter reads := by
          cases test : reads e <;> simpa [delivered, live, test] using eq
        simpa using (ih (past ++ [e])).mp tail xs right rfl future
    · intro safe
      by_cases live : keep (view past) = true
      · have tail := (ih (past ++ [e])).mpr (by
          intro left right split future
          simpa using safe (e :: left) right (by simp [split]) future)
        simp [delivered, live, tail, List.filter_cons]
      · rw [delivered, ite_eq_right live]
        cases h : (e :: rest).filter reads with
        | nil => rfl
        | cons x xs =>
          exact False.elim (live (by simpa using safe [] _ rfl (by simp [h])))

/-- A visible history forces retention exactly when some indistinguishable
    prefix admits a future read. The policy sees only `view`, even if callback
    order and suppression affect which extensions are feasible. -/
theorem retention_iff (runs : List E → Prop) :
    (∀ events, runs events →
      delivered reads view keep [] events = events.filter reads) ↔
    (∀ v, (∃ p q, runs (p ++ q) ∧ view p = v ∧ q.filter reads ≠ []) →
      keep v = true) := by
  constructor
  · rintro ok _ ⟨p, q, run, rfl, future⟩
    simpa using (trace_iff reads view keep [] _).mp (ok _ run) p q rfl future
  · intro safe events run
    apply (trace_iff reads view keep [] events).mpr
    rintro p q rfl future
    exact safe _ ⟨p, q, run, rfl, future⟩

end Delivery

namespace Registration

variable {N K : Type} [DecidableEq K] (key : N → K) (asks : N → Bool)

/-- Count registrations of one action. The graph walker visits only the
    first occurrence of each key, whether or not it asks for the action. -/
def count (seen : List K) : List N → Nat
  | [] => 0
  | x :: xs =>
    if key x ∈ seen then count seen xs
    else (if asks x then 1 else 0) + count (key x :: seen) xs

def Once : Prop :=
  ∀ xs, count key asks [] xs = if xs.any asks then 1 else 0

/-- A nonempty request set must be a single whole key class. Failure
    always has a witness with two visits, including late registrations. -/
theorem once_iff : Once key asks ↔
    ∀ x y, asks y = true → (key x = key y ↔ asks x = true) := by
  constructor
  · intro ok x y hy
    have pair := ok [x, y]
    by_cases same : key x = key y <;> cases hx : asks x <;>
      simp_all [count, eq_comm (a := key y)]
  · intro exactKey xs
    have visit (seen : List K) (ys : List N) :
        count key asks seen ys =
          if ys.any (fun y => asks y && decide (key y ∉ seen)) then 1 else 0 := by
      induction ys generalizing seen with
      | nil => simp [count]
      | cons x ys ih =>
        by_cases old : key x ∈ seen
        · simp [count, old, ih]
        cases hx : asks x with
        | true =>
          have done : ys.any (fun y => asks y && decide (key y ∉ key x :: seen)) = false := by
            apply List.any_eq_false.mpr
            intro y _
            cases hy : asks y with
            | false => simp
            | true => simp [(exactKey x y hy).mpr hx]
          rw [count, ite_eq_right old, ih, done]
          simp [hx, old]
        | false =>
          have unchanged : (fun y => asks y && decide (key y ∉ key x :: seen)) =
              (fun y => asks y && decide (key y ∉ seen)) := by
            funext y
            cases hy : asks y with
            | false => simp
            | true =>
              have diff : key y ≠ key x := fun same =>
                Bool.false_ne_true (hx.symm.trans ((exactKey x y hy).mp same.symm))
              simp [diff]
          rw [count, ite_eq_right old, ih, unchanged]
          simp [hx]
    simpa using visit [] xs

/-- Overlap without equality precludes any common first-visit key.
    A reader and publisher both need binding. Only the publisher needs
    cleanup. Their visits must expose the two actions separately. -/
theorem overlap {bind cleanup : N → Bool} {reader publisher : N}
    (r : bind reader = true) (p : bind publisher = true)
    (skip : cleanup reader = false) (install : cleanup publisher = true) :
    ¬ (Once key bind ∧ Once key cleanup) := by
  rintro ⟨b, c⟩
  have same := ((once_iff key bind).mp b reader publisher p).mpr r
  have both := ((once_iff key cleanup).mp c reader publisher install).mp same
  simp [skip] at both

end Registration

namespace Accept

variable {C : Type} [DecidableEq C]

inductive Event (C : Type) where
  | visit (c : C)
  | retire (c : C)

/-- Histories are newest first. The full set remembers every unretired visit. -/
def seen (c : C) : List (Event C) → Bool
  | [] => false
  | .visit d :: xs => if d = c then true else seen c xs
  | .retire d :: xs => if d = c then false else seen c xs

/-- The most recent visit, ignoring retirements. -/
def latest : List (Event C) → Option C
  | [] => none
  | .visit c :: _ => some c
  | .retire _ :: xs => latest xs

/-- One optional descriptor. A retirement never restores an older visit. -/
def saved : List (Event C) → Option C
  | [] => none
  | .visit c :: _ => some c
  | .retire c :: xs => if saved xs = some c then none else saved xs

private theorem saved_iff (xs : List (Event C)) (c : C) :
    saved xs = some c ↔ seen c xs = true ∧ latest xs = some c := by
  induction xs with
  | nil => simp [saved, seen]
  | cons e xs ih =>
    cases e with
    | visit d => by_cases h : d = c <;> simp [saved, seen, latest, h]
    | retire d =>
      by_cases h : d = c
      · subst d
        simp [saved, seen]
      · by_cases hd : saved xs = some d
        · simp [saved, seen, latest, h, hd, ← ih]
        · simp [saved, seen, latest, hd, h, ih]

/-- One answer per visit, in delivery order. True means start. -/
def starts (known : C → List (Event C) → Bool) (past : List (Event C)) :
    List (Event C) → List Bool
  | [] => []
  | .visit c :: xs => (!known c past) :: starts known (.visit c :: past) xs
  | .retire c :: xs => starts known (.retire c :: past) xs

/-- A visit tests and sets its own mark. Retirement clears only that mark. -/
def markedStarts (marked : C → Bool) : List (Event C) → List Bool
  | [] => []
  | .visit c :: xs => (!marked c) :: markedStarts (fun d => if c = d then true else marked d) xs
  | .retire c :: xs => markedStarts (fun d => if c = d then false else marked d) xs

/-- Every interleaving is answered exactly iff the marks describe all
    unretired visits. A single visit distinguishes any disagreement. -/
theorem marked_exact_iff (marked : C → Bool) (past : List (Event C)) :
    (∀ xs, markedStarts marked xs = starts seen past xs) ↔
      ∀ c, marked c = seen c past := by
  constructor
  · intro h c
    simpa [markedStarts, starts] using h [.visit c]
  · intro same xs
    induction xs generalizing marked past with
    | nil => rfl
    | cons e xs ih =>
      cases e with
      | visit c =>
        simp only [markedStarts, starts, List.cons.injEq]
        exact ⟨by rw [same], ih _ _ (fun d => by simp [seen, same])⟩
      | retire c =>
        exact ih _ _ (fun d => by simp [seen, same])

/-- Every repeat belongs to the same uninterrupted block of visits.
    Other descriptors may retire inside a block. -/
def Grouped (past : List (Event C)) : List (Event C) → Prop
  | [] => True
  | .visit c :: xs => (seen c past = true → latest past = some c) ∧
      Grouped (.visit c :: past) xs
  | .retire c :: xs => Grouped (.retire c :: past) xs

theorem exact_iff (past xs : List (Event C)) :
    starts (fun c p => decide (saved p = some c)) past xs = starts seen past xs ↔
      Grouped past xs := by
  induction xs generalizing past with
  | nil => simp [starts, Grouped]
  | cons e xs ih =>
    cases e with
    | retire => exact ih _
    | visit c =>
      simp only [starts, Grouped, List.cons.injEq, ih]
      cases h : seen c past <;> simp [saved_iff, h]

/-- Already the empty history and singleton visits require a distinct
    state for every optional descriptor. All one-visit extensions of
    these histories are grouped. No assumption on longer runs is needed. -/
theorem minimum {S : Type} (initial : S) (after : C → S) (start : S → C → Bool)
    (fresh : ∀ c, start initial c = true)
    (pair : ∀ c d, start (after c) d = decide (c ≠ d)) :
    Function.Injective (fun k : Option C => k.elim initial after) := by
  intro a b same
  have test (c : C) := congrArg (fun s => start s c) same
  cases a with
  | none =>
    cases b with
    | none => rfl
    | some d => simpa [fresh, pair] using test d
  | some c =>
    cases b with
    | none => simpa [fresh, pair] using test c
    | some d => simpa [pair] using test d

variable {P S K : Type} [DecidableEq S] [DecidableEq K]

/-- One initialization decision per delivered path of a single accept. -/
def publications (key : P → S) (past : List P) : List P → List Bool
  | [] => []
  | p :: ps => decide (key p ∉ past.map key) :: publications key (p :: past) ps

/-- After any two prefixes, equal futures require the same visited paths
    and the same partition of the remaining paths. Suffixes of at most two visits already distinguish failures. -/
theorem future_iff (a : P → S) (b : P → K) (xs ys : List P) :
    (∀ ps, publications a xs ps = publications b ys ps) ↔
      (∀ p, a p ∈ xs.map a ↔ b p ∈ ys.map b) ∧
      (∀ p q, a p ∉ xs.map a → (a p = a q ↔ b p = b q)) := by
  constructor
  · intro h
    have seenEq (p : P) : a p ∈ xs.map a ↔ b p ∈ ys.map b := by
      simpa [publications, -List.mem_map] using h [p]
    refine ⟨seenEq, ?_⟩
    intro p q fresh
    have fresh' := mt (seenEq p).mpr fresh
    simpa [publications, fresh, fresh', seenEq q] using h [q, p]
  · rintro ⟨visited, partition⟩ ps
    induction ps generalizing xs ys with
    | nil => rfl
    | cons p ps ih =>
      simp only [publications, List.cons.injEq]
      refine ⟨by simp [visited p], ih _ _ ?_ ?_⟩
      · intro q
        by_cases h : a q ∈ xs.map a
        · simp [h, (visited q).mp h]
        · simp [partition q p h, visited q]
      · intro q r h
        exact partition q r fun old => h (by simp [old])

theorem sharing_iff (store : P → S) (cell : P → K) :
    (∀ ps, publications store [] ps = publications cell [] ps) ↔
      ∀ p q, store p = store q ↔ cell p = cell q := by
  simp [future_iff]

theorem same_future_iff (key : P → S) (xs ys : List P) :
    (∀ ps, publications key xs ps = publications key ys ps) ↔
      ∀ p, key p ∈ xs.map key ↔ key p ∈ ys.map key := by
  simp [future_iff]

end Accept

/-- The span at the action is the last block. Each link points to the
    end of the parent path. Continuing a block extends only its endpoint. -/
inductive GuardPath {G : Type} : List (List G) → List G → Nat → Prop
  | root (gs : List G) : GuardPath [gs] gs 0
  | direct {last above word k} (gs : List G) : GuardPath (last :: above) word k →
      GuardPath ((last ++ gs) :: above) (word ++ gs) k
  | link {path word k} (gs : List G) : GuardPath path word k →
      GuardPath (gs :: path) (word ++ gs) (k + 1)

def checkLinks {G : Type} {m : Type → Type} [Monad m] (check : G → m Bool) :
    List (List G) → m Bool
  | [] => pure true
  | block :: above => do
    if ← checkLinks check above then block.allM check else pure false

/-- The recursive check walks k links. Reading the enclosing path first
    preserves the exact effects up to and including the first refusal. -/
theorem guard_link_order {G : Type} {m : Type → Type} [Monad m] [LawfulMonad m]
    (check : G → m Bool) {path : List (List G)} {word k} (p : GuardPath path word k) :
    path.length = k + 1 ∧ checkLinks check path = word.allM check := by
  have shape : path.length = k + 1 ∧ path.reverse.flatten = word := by
    induction p with
    | root => simp
    | direct _ _ ih =>
      simp only [List.reverse_cons, List.flatten_append, List.flatten_singleton] at ih ⊢
      exact ⟨ih.1, by rw [← ih.2, List.append_assoc]⟩
    | link _ _ ih => simp [ih.1, ih.2]
  refine ⟨shape.1, ?_⟩
  rw [← shape.2]
  clear p shape
  induction path with
  | nil => simp [checkLinks]
  | cons gs above ih =>
    rw [checkLinks, ih, List.reverse_cons, List.flatten_append, List.flatten_singleton,
      check_append]

/-- At most one guarded child can immediately follow its parent. A
    layout chooses such a child with rank d under a link budget of h.
    All remaining children must pay for one link before entering. -/
inductive GuardLayout : List Nat → Nat → Nat → Prop
  | direct {r h rs} : r ≤ h → (∀ x ∈ rs, x < h) → GuardLayout (r :: rs) r h
  | link {r d h rs} : r < h → GuardLayout rs d h → GuardLayout (r :: rs) d h

private theorem GuardLayout.bounds {rs d h} (p : GuardLayout rs d h) :
    d ∈ rs ∧ d ≤ h ∧ ∀ x ∈ rs, x ≤ h := by
  induction p with
  | direct le lt =>
    exact ⟨List.mem_cons_self .., le,
      List.forall_mem_cons.mpr ⟨le, fun x hx => Nat.le_of_lt (lt x hx)⟩⟩
  | link lt _ ih =>
    exact ⟨List.mem_cons_of_mem _ ih.1, ih.2.1,
      List.forall_mem_cons.mpr ⟨Nat.le_of_lt lt, ih.2.2⟩⟩

private theorem GuardLayout.raise {rs d h k} (p : GuardLayout rs d h) (le : h ≤ k) :
    GuardLayout rs d k := by
  induction p with
  | direct hd lt => exact .direct (Nat.le_trans hd le) fun x hx => Nat.lt_of_lt_of_le (lt x hx) le
  | link lt _ ih => exact .link (Nat.lt_of_lt_of_le lt le) (ih le)

structure GuardRank where
  direct : Nat
  cost : Nat

/-- Fold children in reverse registration order. The first child starts
    at its own rank. A strictly greater child takes the direct position. -/
def GuardRank.add (s : GuardRank) (r : Nat) : GuardRank :=
  if s.direct < r then ⟨r, r⟩ else ⟨s.direct, max s.cost (r + 1)⟩

def guardRank (first : Nat) : List Nat → GuardRank
  | [] => ⟨first, first⟩
  | r :: rs => (guardRank first rs).add r

/-- For arbitrary child ranks, the chosen child attains the least
    possible worst-case link count. Charging each child 2^rank leaves
    pays for its parent, so h links need at least 2^h leaves. -/
theorem guard_rank_optimal (first : Nat) (rest : List Nat) :
    let s := guardRank first rest
    let ranks := rest ++ [first]
    GuardLayout ranks s.direct s.cost ∧
    (∀ d h, GuardLayout ranks d h → s.cost ≤ h) ∧
    2 ^ s.cost ≤ (ranks.map (fun r => 2 ^ r)).sum ∧
    (∀ r ∈ ranks, r ≤ s.direct) ∧ s.cost ≤ s.direct + 1 := by
  induction rest with
  | nil =>
    refine ⟨.direct (by simp [guardRank]) (by simp), ?_, by simp [guardRank],
      by simp [guardRank], by simp [guardRank]⟩
    exact fun _ _ alt => alt.bounds.2.2 first (by simp)
  | cons r rs ih =>
    obtain ⟨fits, least, weight, greatest, step⟩ := ih
    simp only [guardRank, List.cons_append, List.map_cons, List.sum_cons, GuardRank.add]
    split <;> simp only
    · rename_i higher
      refine ⟨.direct (by simp) (fun x hx => Nat.lt_of_le_of_lt (greatest x hx) higher),
        fun _ _ alt => alt.bounds.2.2 r (List.mem_cons_self ..), Nat.le_add_right ..,
        List.forall_mem_cons.mpr ⟨Nat.le_refl _, fun x hx =>
          Nat.le_trans (greatest x hx) (Nat.le_of_lt higher)⟩,
        Nat.le_succ _⟩
    · rename_i lower
      have hd := fits.bounds
      refine ⟨.link (Nat.lt_of_succ_le (Nat.le_max_right ..)) (fits.raise (Nat.le_max_left ..)),
        ?_, ?_, List.forall_mem_cons.mpr ⟨by omega, greatest⟩, by omega⟩
      · intro d h alt
        cases alt with
        | direct _ lt =>
          have := lt (guardRank first rs).direct hd.1
          omega
        | link _ tail =>
          have := least _ _ tail
          omega
      · have pay : 2 ^ r ≤ ((rs ++ [first]).map (fun x => 2 ^ x)).sum :=
          Nat.le_trans (Nat.pow_le_pow_right (by decide : 0 < 2) (by omega)) weight
        by_cases h : r + 1 ≤ (guardRank first rs).cost
        · rw [Nat.max_eq_left h]
          exact Nat.le_trans weight (Nat.le_add_left ..)
        · rw [Nat.max_eq_right (by omega), Nat.pow_succ]
          omega

-- An always-granting observer can still distinguish declaration sequences.
private def recordGuard {G : Type} (g : G) : StateM (List G) Bool :=
  fun seen => (true, g :: seen)

private theorem record_all {G : Type} (gs seen : List G) :
    (gs.allM recordGuard seen).2 = gs.reverse ++ seen := by
  induction gs generalizing seen with
  | nil => rfl
  | cons g gs ih =>
    rw [List.allM_cons]
    change (gs.allM recordGuard (g :: seen)).2 = _
    simp [ih]

/-- A key alone selects a local guard word. A representative action reaches
    every used endpoint. Exactly enough keys to distinguish those endpoints
    are necessary and sufficient even when observations stop at refusal. -/
theorem guard_key_capacity {A G : Type} {k : Nat} (bits : Nat)
    (endpoint : A → Fin k) (pick : Fin k → A) (used : ∀ i, endpoint (pick i) = i)
    (word : Fin k → List G) (distinct : Function.Injective word) :
    (∃ key : A → Fin (2^bits), ∃ decode : Fin (2^bits) → List G,
      ∀ (a : A) (m : Type → Type) [Monad m] (check : G → m Bool),
        (decode (key a)).allM check = (word (endpoint a)).allM check) ↔ k ≤ 2^bits := by
  constructor
  · rintro ⟨key, decode, correct⟩
    have recover (i : Fin k) : decode (key (pick i)) = word i := by
      have obs := correct (pick i) (StateM (List G)) recordGuard
      have h := congrArg (fun f : StateM (List G) Bool => (f []).2) obs
      simpa [record_all, used] using h
    have unique : ((List.finRange k).map (fun i => key (pick i))).Nodup := by
      apply List.pairwise_map.mpr
      apply (List.nodup_finRange k).imp
      intro i j ne eq
      exact ne (distinct ((recover i).symm.trans ((congrArg decode eq).trans (recover j))))
    have sub : (List.finRange k).map (fun i => key (pick i)) ⊆ List.finRange (2^bits) :=
      fun i _ => List.mem_finRange i
    simpa using unique.length_le_of_subset sub
  · intro fits
    refine ⟨fun a => Fin.castLE fits (endpoint a),
      fun i => if h : i.val < k then word ⟨i.val, h⟩ else [], ?_⟩
    intro a m inst check
    simp [(endpoint a).isLt]

/-- Read a lane with the same shift and mask as the slot lookup. -/
def guardKey (w lane word : Nat) := (word >>> (lane * w)) &&& (2^w - 1)

/-- Writing into a word by OR affects just the named lane, even with
    truncation to 64 bits. From zero, distinct writes can arrive in any order. -/
theorem guard_key_write {w key : Nat} (word dest lane : Nat)
    (fits : key < 2^w) (inside : (lane + 1) * w ≤ 64) :
    guardKey w lane ((word ||| (key <<< (dest * w))) % 2^64) =
      guardKey w lane word ||| (if dest = lane then key else 0) := by
  apply Nat.eq_of_testBit_eq
  intro i
  simp only [guardKey, Nat.testBit_and, Nat.testBit_or, Nat.testBit_shiftRight,
    Nat.testBit_mod_two_pow, Nat.testBit_shiftLeft, Nat.testBit_two_pow_sub_one]
  have high (j : Nat) (h : w ≤ j) : key.testBit j = false :=
    Nat.testBit_lt_two_pow (Nat.lt_of_lt_of_le fits (Nat.pow_le_pow_right (by decide) h))
  by_cases bit : i < w
  · rw [Nat.add_mul, Nat.one_mul] at inside
    have low : lane * w + i < 64 := by omega
    simp only [bit, low, decide_true, Bool.and_true, Bool.true_and]
    rcases Nat.lt_trichotomy dest lane with lt | eq | gt
    · have le := Nat.mul_le_mul_right w lt
      rw [Nat.succ_mul] at le
      simp [Nat.ne_of_lt lt, high (lane*w+i-dest*w) (by omega)]
    · subst dest
      simp
    · have le := Nat.mul_le_mul_right w gt
      rw [Nat.succ_mul] at le
      have h : ¬ lane * w + i ≥ dest * w := by omega
      simp [h, Nat.ne_of_gt gt]
  · simp [bit, apply_ite (fun n : Nat => n.testBit i), high i (by omega)]

/-- Each declaration occurrence has its own identity, even for identical
    callbacks. Two distinct maximal lists cannot be prefixes of each other. -/
def Incomparable (a b : List G) : Prop := ¬ (a <+: b ∨ b <+: a)

/-- Among representations by contiguous slices of declaration occurrences,
    concatenating incomparable tips uses the fewest cells. The depth of a
    shared occurrence forces both slices to have the same starting offset. -/
theorem minimum_cells {G : Type} (tips : List (List G)) (depth : G → Nat)
    (sep : tips.Pairwise Incomparable)
    (fixed : ∀ w ∈ tips, ∀ i (h : i < w.length), depth w[i] = i) :
    (∀ w : List G, (∃ t ∈ tips, w <+: t) → w <:+: tips.flatten) ∧
    ∀ (cells : List G) (start : List G → Nat),
      (∀ w ∈ tips, w <+: cells.drop (start w)) → tips.flatten.length ≤ cells.length := by
  constructor
  · rintro w ⟨t, mem, pre⟩
    obtain ⟨l, r, rfl⟩ := List.mem_iff_append.mp mem
    rw [List.flatten_append, List.flatten_cons]
    exact pre.isInfix.trans (List.infix_append' ..)
  intro cells start read
  let slots (w : List G) := List.range' (start w) w.length
  have unique : (tips.flatMap slots).Nodup := by
    apply List.pairwise_flatMap.mpr
    refine ⟨fun _ _ => List.nodup_range', sep.imp_of_mem ?_⟩
    intro a b ha hb diff pos pa other pb same
    obtain ⟨i, hi, ei⟩ := List.mem_range'.mp pa
    obtain ⟨j, hj, ej⟩ := List.mem_range'.mp pb
    have eq : start a + i = start b + j := by omega
    have entry : a[i] = b[j] := by
      rw [(read a ha).getElem hi, (read b hb).getElem hj,
        List.getElem_drop, List.getElem_drop]
      simp only [eq]
    have index : i = j := (fixed _ ha i hi).symm.trans
      ((congrArg depth entry).trans (fixed _ hb j hj))
    have aligned : start a = start b := by omega
    exact diff (List.prefix_or_prefix_of_prefix (read a ha) (aligned ▸ read b hb))
  have fits : tips.flatMap slots ⊆ List.range cells.length := by
    intro pos mem
    obtain ⟨w, hw, h⟩ := List.mem_flatMap.mp mem
    obtain ⟨i, hi, eq⟩ := List.mem_range'.mp h
    have le := (read w hw).length_le
    rw [List.length_drop] at le
    exact List.mem_range.mpr (by omega)
  simpa [slots, List.length_flatMap, List.length_flatten] using unique.length_le_of_subset fits

/-- The common path is the greatest lower bound in the prefix order. -/
def CommonPath (paths : List (List G)) (p : List G) : Prop :=
  (∀ w ∈ paths, p <+: w) ∧ ∀ q, (∀ w ∈ paths, q <+: w) → q <+: p

/-- Registration walks the new path back to its deepest active group.
    Only this join and the previous common group need to be compared.
    IDs need only increase along a branch. Siblings can interleave. -/
theorem common_extend {G : Type} {paths : List (List G)} {p b x : List G}
    (old : CommonPath paths p)
    (active : ∃ w ∈ paths, b <+: w) (hit : b <+: x)
    (deepest : ∀ q, q <+: x → (∃ w ∈ paths, q <+: w) → q <+: b)
    (id : List G → Nat)
    (earlier : ∀ a b, a <+: b → (∃ w ∈ paths, b <+: w) → a ≠ b → id a < id b) :
    CommonPath (x :: paths) (if id p ≤ id b then p else b) := by
  obtain ⟨w, hw, bw⟩ := active
  have pw := old.1 w hw
  have bound (q : List G) : (∀ y ∈ x :: paths, q <+: y) ↔ q <+: p ∧ q <+: b := by
    rw [List.forall_mem_cons]
    exact ⟨fun h => ⟨old.2 q h.2, deepest q h.1 ⟨w, hw, h.2 w hw⟩⟩,
      fun h => ⟨h.2.trans hit, fun y hy => h.1.trans (old.1 y hy)⟩⟩
  unfold CommonPath
  simp only [bound]
  split
  · refine ⟨⟨List.prefix_refl _, ?_⟩, fun _ h => h.1⟩
    rcases List.prefix_or_prefix_of_prefix pw bw with le | ge
    · exact le
    · by_cases eq : b = p
      · exact eq ▸ List.prefix_refl _
      · have := earlier b p ge ⟨w, hw, pw⟩ eq
        omega
  · refine ⟨⟨?_, List.prefix_refl _⟩, fun _ h => h.2⟩
    rcases List.prefix_or_prefix_of_prefix pw bw with le | ge
    · have := earlier p b le ⟨w, hw, bw⟩ (by intro eq; subst b; omega)
      omega
    · exact ge

/-- One shared word and one contiguous suffix per action. For k maximal
    suffixes, moving b occurrences back into the suffixes costs at least
    (k - 1) * b extra cells. Concatenating the respective tips attains
    both bounds. A uniform nonempty family has the single tip []. -/
theorem minimum_shared {G : Type} (shared : List G) (tips : List (List G))
    (depth : G → Nat) (nonempty : tips ≠ []) (sep : tips.Pairwise Incomparable)
    (fixed : ∀ t ∈ tips, ∀ i (h : i < (shared ++ t).length), depth (shared ++ t)[i] = i) :
    (∀ w : List G, (∃ t ∈ tips, w <+: t) → w <:+: tips.flatten) ∧
    ∀ (a b cells : List G) (start : List G → Nat), shared = a ++ b →
      (∀ t ∈ tips, b ++ t <+: cells.drop (start t)) →
      shared.length + tips.flatten.length + (tips.length - 1) * b.length =
        a.length + (tips.map (b ++ ·)).flatten.length ∧
      (tips.map (b ++ ·)).flatten.length ≤ cells.length := by
  have align (a b : List G) (cut : shared = a ++ b) :
      ∀ w ∈ tips.map (b ++ ·), ∀ i (h : i < w.length), depth w[i] - a.length = i := by
    intro w hw i hi
    obtain ⟨t, mem, rfl⟩ := List.mem_map.mp hw
    have f := fixed t mem
    rw [cut, List.append_assoc] at f
    have eq := f (a.length + i) (by rw [List.length_append]; omega)
    rw [List.getElem_append_right (by omega)] at eq
    simp only [Nat.add_sub_cancel_left] at eq
    omega
  constructor
  · exact (minimum_cells tips (fun g => depth g - shared.length) sep
      (by simpa using align shared [] (by simp))).1
  intro a b cells start cut read
  have distinct : (tips.map (b ++ ·)).Pairwise Incomparable := by
    apply List.pairwise_map.mpr
    exact sep.imp fun h => by simpa only [Incomparable, List.prefix_append_right_inj] using h
  refine ⟨?_, (minimum_cells _ (fun g => depth g - a.length) distinct
    (align a b cut)).2 cells (fun w => start (w.drop b.length)) ?packed⟩
  case packed =>
    intro w hw
    obtain ⟨t, mem, rfl⟩ := List.mem_map.mp hw
    simpa using read t mem
  have size (ts : List (List G)) :
      (ts.map (b ++ ·)).flatten.length = ts.flatten.length + ts.length * b.length := by
    induction ts with
    | nil => simp
    | cons t ts ih =>
      simp only [List.map_cons, List.flatten_cons, List.length_append, List.length_cons,
        ih, Nat.succ_mul]
      omega
  have pos := List.length_pos_iff.mpr nonempty
  cases hk : tips.length with
  | zero => omega
  | succ k =>
    rw [size, cut, List.length_append, hk, Nat.succ_sub_one, Nat.succ_mul]
    omega

/-- After yielding to a constructor, a builder sees only a saved value
    and a later read. It can implement every interpretation of the pending
    wrappers exactly when these observations distinguish their words. -/
theorem constructor_snapshot_iff {A K B W : Type} (pending : A → List W)
    (save : A → K) (see : A → B → Prop) :
    (∀ (H : Type) (m : Type → Type) [Monad m] [LawfulMonad m] (wrap : W → H → m H),
      ∃ build : K → B → H → m H, ∀ a b, see a b → ∀ h,
        build (save a) b h = (pending a).foldrM wrap h) ↔
    (∀ a a' b, save a = save a' → see a b → see a' b → pending a = pending a') := by
  constructor
  · intro all a a' b same left right
    obtain ⟨build, correct⟩ := all (List W) Id (fun w ws => pure (w :: ws))
    have recover (x : A) (seen : see x b) : (build (save x) b []).run = pending x := by
      simpa using congrArg Id.run (correct x b seen [])
    rw [← recover a left, ← recover a' right, same]
  · intro unique H m _ _ wrap
    classical
    refine ⟨fun k b h => if p : ∃ x, save x = k ∧ see x b then
      (pending p.choose).foldrM wrap h else pure h, ?_⟩
    intro a b seen h
    have p : ∃ x, save x = save a ∧ see x b := ⟨a, rfl, seen⟩
    simp only [dite_eq_left p, unique _ _ b p.choose_spec.1 p.choose_spec.2 seen]

/-- A head identifies its root-to-group declarations. Head zero is empty.
    Other groups may be planned between any two nodes on the branch. -/
inductive Constructors {W : Type} : List (Nat × List W) → Nat → List W → Prop
  | root : Constructors [] 0 []
  | keep {s i ws} (old : Constructors s i ws) (extra : List (Nat × List W)) :
      Constructors (s ++ extra) i ws
  | push {s i ws} (old : Constructors s i ws) (chunk : List W) :
      Constructors (s ++ [(i, chunk)]) (s.length + 1) (ws ++ chunk)

/-- Each group stores a local slice and a one-based outer link. A missing
    or nondecreasing link would give the arbitrary result `bad`. -/
def buildChain {W H : Type} {m : Type → Type} [Monad m]
    (apply : W → H → m H) (bad : m H) (s : List (Nat × List W)) : Nat → H → m H
  | 0, h => pure h
  | i+1, h =>
    match s[i]? with
    | none => bad
    | some (outer, chunk) =>
      if _ : outer ≤ i then
        chunk.foldrM apply h >>= buildChain apply bad s outer
      else bad

/-- A valid head remains valid through any further planning. Walking its
    outer links preserves the order and effects of the flat right fold. -/
theorem constructor_chain {W H : Type} {m : Type → Type} [Monad m] [LawfulMonad m]
    (apply : W → H → m H) (bad : m H) {s : List (Nat × List W)} {i ws}
    (plan : Constructors s i ws) :
    i ≤ s.length ∧ ∀ extra h, buildChain apply bad (s ++ extra) i h = ws.foldrM apply h := by
  induction plan with
  | root => simp [buildChain]
  | keep _ more ih =>
    refine ⟨Nat.le_trans ih.1 (by simp), ?_⟩
    intro extra h
    rw [List.append_assoc]
    exact ih.2 _ h
  | @push s i ws _ chunk ih =>
    refine ⟨by simp, ?_⟩
    intro extra h
    rw [List.append_assoc, buildChain, List.getElem?_append_right (Nat.le_refl _)]
    simp only [Nat.sub_self, List.singleton_append, List.getElem?_cons_zero, dite_eq_left ih.1,
      List.foldrM_append]
    exact bind_congr fun x => ih.2 _ x

/-- A whole trace, including stateful middleware, factors through resolved actions. -/
theorem aliases {Name Action State : Type} (resolve : Name → Action)
    (run : State → Action → State) (s : State) (xs ys : List Name)
    (same : xs.map resolve = ys.map resolve) :
    xs.foldl (fun t n => run t (resolve n)) s =
    ys.foldl (fun t n => run t (resolve n)) s := by
  simpa only [List.foldl_map, Function.comp_def] using
    congrArg (fun as => List.foldl run s as) same

/-- Pick one name per action. To detect every observable alias difference,
    allow arbitrary earlier names but use only the chosen names after the
    substitution. Events can carry the body and current grant unchanged. -/
theorem alias_checks_iff {Event Action Obs : Type} (resolve : Event → Action)
    (pick : Action → Event) (sectionLaw : ∀ a, resolve (pick a) = a)
    (observe : List Event → Obs) :
    (∀ xs ys : List Event, xs.map resolve = ys.map resolve → observe xs = observe ys) ↔
    ∀ past e (future : List Action), observe (past ++ e :: future.map pick) =
      observe (past ++ pick (resolve e) :: future.map pick) := by
  constructor
  · intro same past e future
    apply same
    simp [sectionLaw]
  · intro check
    have normalize (past rest : List Event) :
        observe (past ++ rest) = observe (past ++ (rest.map resolve).map pick) := by
      induction rest generalizing past with
      | nil => simp
      | cons e rest ih =>
        have tail := ih (past ++ [e])
        simp only [List.append_assoc, List.singleton_append] at tail
        exact tail.trans (check past e (rest.map resolve))
    intro xs ys same
    have left := normalize [] xs
    rw [same] at left
    simpa using left.trans (normalize [] ys).symm

/-- Every nontrivial comparison is necessary for unrestricted observations.
    Mark the histories with the specified past, alternative spelling and
    resolved future. Only the specified comparison crosses this boundary. -/
theorem alias_check_needed {Event Action : Type} (resolve : Event → Action)
    (pick : Action → Event) (sectionLaw : ∀ a, resolve (pick a) = a)
    (past : List Event) (e : Event) (future : List Action) (alt : e ≠ pick (resolve e)) :
    ∃ observe : List Event → Prop, (∀ z : List Action, ¬ observe (z.map pick)) ∧
      ∀ p x z, (observe (p ++ x :: z.map pick) ≠ observe (p ++ pick (resolve x) :: z.map pick)) ↔
        p = past ∧ x = e ∧ z = future := by
  have other (a : Action) : pick a ≠ e := by
    intro eq
    apply alt
    rw [← eq, sectionLaw]
  induction past with
  | nil =>
    refine ⟨fun xs => ∃ ys, xs = e :: ys ∧ ys.map resolve = future, ?_, ?_⟩
    · intro z
      cases z <;> simp [other]
    · intro p x z
      cases p <;> simp [and_assoc, other, List.map_map, Function.comp_def, sectionLaw]
  | cons a past ih =>
    obtain ⟨observe, clean, test⟩ := ih
    refine ⟨fun xs => ∃ ys, xs = a :: ys ∧ observe ys, ?_, ?_⟩
    · intro z
      cases z <;> simp [clean]
    · intro p x z
      cases p with
      | nil => simp [and_assoc, clean]
      | cons b p =>
        by_cases h : b = a <;> simp [h, test]

/-- Rotate the wrapped difference by moving the residue above the quotient.
    One comparison then checks both the residue and the window boundary. -/
theorem code_index_iff {n : Nat} (delta : BitVec n) (s width i : Nat)
    (shift : s ≤ n) (bound : width ≤ 2^(n-s)) :
    (let k := (delta.rotateRight s).toNat
     k < width ∧ k = i) ↔ i < width ∧ delta.toNat = 2^s * i := by
  dsimp
  have pos := Nat.two_pow_pos s
  have rotate : (delta.rotateRight s).toNat =
      delta.toNat / 2^s + delta.toNat % 2^s * 2^(n-s) := by
    rcases Nat.eq_or_lt_of_le shift with rfl | lt
    · simp [BitVec.toNat_rotateRight, Nat.shiftLeft_eq,
        Nat.div_eq_of_lt delta.isLt, Nat.mod_eq_of_lt delta.isLt]
    have split : 2^n = 2^s * 2^(n-s) := by rw [← Nat.pow_add, Nat.add_sub_of_le shift]
    have low : delta.toNat / 2^s < 2^(n-s) := by
      rw [Nat.div_lt_iff_lt_mul pos, Nat.mul_comm, ← split]
      exact delta.isLt
    rw [BitVec.toNat_rotateRight, Nat.mod_eq_of_lt lt, Nat.shiftRight_eq_div_pow,
      Nat.shiftLeft_eq, split, Nat.mul_mod_mul_right, Nat.or_comm, Nat.add_comm,
      Nat.mul_comm (delta.toNat % 2^s), Nat.two_pow_add_eq_or_of_lt low]
  rw [rotate]
  constructor
  · rintro ⟨lt, eq⟩
    have zero : delta.toNat % 2^s = 0 := by
      apply Nat.eq_zero_of_not_pos
      intro h
      have lower := Nat.mul_le_mul_right (2^(n-s)) (show 1 ≤ delta.toNat % 2^s from h)
      rw [Nat.one_mul] at lower
      exact Nat.not_le_of_lt (Nat.lt_of_lt_of_le lt bound) (Nat.le_trans lower (Nat.le_add_left _ _))
    rw [eq] at lt
    rw [zero, Nat.zero_mul, Nat.add_zero] at eq
    have div := Nat.mod_add_div delta.toNat (2^s)
    rw [eq, zero, Nat.zero_add] at div
    exact ⟨lt, div.symm⟩
  · rintro ⟨hi, eq⟩
    simp [eq, Nat.mul_div_cancel_left _ pos, hi]

/-- A circular window omits one gap and spans the remaining distance.
    Cutting at a largest gap and counting trailing zeros in the union of
    the truncated steps meets the rotation bound and minimizes the width. -/
theorem shortest_page (n gap s budget : Nat) (gaps : List Nat)
    (cut : gap ∈ gaps) (positive : 0 < gap) (longest : ∀ g ∈ gaps, g ≤ gap)
    (shift : s ≤ n)
    (trailing : let steps := gaps.foldr (fun g acc => g % 2^n ||| acc) 0
                2^s ∣ steps ∧ (s < n → ¬ 2^(s+1) ∣ steps)) :
    (2^n - gap) / 2^s < 2^(n-s) ∧
    ((∃ g ∈ gaps, ∃ t ≤ n, (∀ x ∈ gaps, 2^t ∣ x) ∧
      0 < budget ∧ 2^n - g ≤ (budget - 1) * 2^t) ↔ (2^n - gap) / 2^s < budget) := by
  have common (t : Nat) (ht : t ≤ n) (xs : List Nat) :
      2^t ∣ xs.foldr (fun g acc => g % 2^n ||| acc) 0 ↔ ∀ x ∈ xs, 2^t ∣ x := by
    induction xs with
    | nil => simp
    | cons x xs ih =>
      rw [List.foldr_cons, List.forall_mem_cons, ← ih, Nat.dvd_iff_mod_eq_zero,
        Nat.or_mod_two_pow, Nat.or_eq_zero_iff, Nat.mod_mod_of_dvd _ (Nat.pow_dvd_pow 2 ht)]
      simp only [Nat.dvd_iff_mod_eq_zero]
  constructor
  · rw [Nat.div_lt_iff_lt_mul (Nat.two_pow_pos s), ← Nat.pow_add, Nat.sub_add_cancel shift]
    exact Nat.sub_lt (Nat.two_pow_pos n) positive
  have aligned := (common s shift gaps).mp trailing.1
  have integral := Nat.div_mul_cancel (Nat.dvd_sub (Nat.pow_dvd_pow 2 shift) (aligned gap cut))
  constructor
  · rintro ⟨g, mem, t, ht, divides, nonempty, fits⟩
    have largest : t ≤ s := by
      apply Nat.le_of_not_gt
      intro h
      exact trailing.2 (Nat.lt_of_lt_of_le h ht)
        (Nat.dvd_trans (Nat.pow_dvd_pow 2 h) ((common t ht gaps).mpr divides))
    have more := Nat.mul_le_mul_left (budget - 1) (Nat.pow_le_pow_right (by decide : 0 < 2) largest)
    have le : (2^n - gap) / 2^s ≤ budget - 1 := by
      apply Nat.le_of_mul_le_mul_right _ (Nat.two_pow_pos s)
      rw [integral]
      exact Nat.le_trans (Nat.sub_le_sub_left (longest g mem) _) (Nat.le_trans fits more)
    exact Nat.lt_of_le_of_lt le (Nat.sub_lt nonempty Nat.zero_lt_one)
  · intro room
    refine ⟨gap, cut, s, shift, aligned, Nat.zero_lt_of_lt room, ?_⟩
    simpa only [integral] using Nat.mul_le_mul_right (2^s) (Nat.le_sub_one_of_lt room)

/-- Each target in a bitmap word's interval has exactly one set bit.
    The population below that bit gives the target's relative index. -/
theorem ranked_slot_iff {w : Nat} (word : BitVec w) (base slot : Nat) :
    (base ≤ slot ∧ slot < base + word.cpop.toNat) ↔
    ∃ i, i < w ∧ word.getLsbD i = true ∧ base + (word.setWidth i).cpop.toNat = slot ∧
      ∀ j, j < w → word.getLsbD j = true → base + (word.setWidth j).cpop.toNat = slot → j = i := by
  simp only [BitVec.toNat_cpop, BitVec.cpopNatRec_setWidth_of_le word (Nat.le_refl _)]
  have step (i : Nat) :
      word.cpopNatRec (i+1) 0 = word.cpopNatRec i 0 + (word.getLsbD i).toNat := by
    rw [BitVec.cpopNatRec_succ, Nat.zero_add, BitVec.cpopNatRec_eq (word.getLsbD i).toNat]
  have strict {i j : Nat} (bit : word.getLsbD i = true) (lt : i < j) :
      word.cpopNatRec i 0 < word.cpopNatRec j 0 := by
    have h := BitVec.cpopNatRec_le_of_pos_le (x := word) (acc := 0) (Nat.succ_le_of_lt lt)
    rw [step, bit, Bool.toNat_true] at h
    exact Nat.lt_of_succ_le h
  constructor
  · rintro ⟨lo, hi⟩
    have find (n : Nat) (room : slot < base + word.cpopNatRec n 0) :
        ∃ i, i < n ∧ word.getLsbD i = true ∧ base + word.cpopNatRec i 0 = slot := by
      induction n with
      | zero => simp [Nat.not_lt_of_le lo] at room
      | succ n ih =>
        by_cases prev : slot < base + word.cpopNatRec n 0
        · obtain ⟨i, lt, hit⟩ := ih prev
          exact ⟨i, by omega, hit⟩
        rw [step] at room
        cases bit : word.getLsbD n <;> simp [bit] at room
        · omega
        · exact ⟨n, by omega, bit, by omega⟩
    obtain ⟨i, lt, bit, addr⟩ := find w hi
    refine ⟨i, lt, bit, addr, ?_⟩
    intro j _ set eq
    rcases Nat.lt_trichotomy j i with h | h | h
    · have := strict set h
      omega
    · exact h
    · have := strict bit h
      omega
  · rintro ⟨i, lt, bit, addr, _⟩
    have := strict bit lt
    omega

/-- Occupied offsets fit within their window. In the other direction,
    the final assignments cover every reserved slot. In each case equal
    counts certify an exact placement, even in arbitrary declaration order. -/
theorem placement_iff {required available : List Nat}
    (distinct : required.Nodup) (covered : required ⊆ available) :
    required.length = available.length ↔ required.Perm available := by
  refine ⟨?_, fun p => p.length_eq⟩
  intro size
  induction required generalizing available with
  | nil =>
    rw [List.eq_nil_of_length_eq_zero size.symm]
  | cons x xs ih =>
    obtain ⟨fresh, rest⟩ := List.nodup_cons.mp distinct
    have found : x ∈ available := covered List.mem_cons_self
    refine List.cons_perm_iff_perm_erase.mpr ⟨found, ih rest ?_ ?_⟩
    · intro y hy
      have ne : y ≠ x := fun eq => fresh (eq ▸ hy)
      exact (List.mem_erase_of_ne ne).mpr (covered (List.mem_cons_of_mem _ hy))
    · rw [List.length_erase_of_mem found, ← size, List.length_cons, Nat.add_sub_cancel]

/-- A field of the resolved, zero-based action slot. -/
def slotField (s w i : Nat) := (i >>> s) &&& (2^w - 1)

/-- Compare each slot only with its own endpoint's representative.
    If the field reaches k values, these comparisons also rule out
    collisions between different endpoints and out-of-range keys. -/
theorem guard_projection_iff {n k : Nat} (endpoint : Fin n → Fin k)
    (pick : Fin k → Fin n) (used : ∀ e, endpoint (pick e) = e)
    (s w : Nat) (fits : k ≤ 2^w) :
    let key := fun i : Fin n => slotField s w i.val
    ((∀ i, key i < k) ∧ ∀ i j, endpoint i = endpoint j ↔ key i = key j) ↔
      (k - 1 ≤ (n - 1) >>> s ∧ ∀ i, key i = key (pick (endpoint i))) := by
  intro key
  let labels := (List.finRange k).map (fun e => key (pick e))
  have size : labels.length = k := by simp [labels]
  constructor
  · rintro ⟨_, same⟩
    refine ⟨?_, fun i => (same _ _).mp (used _).symm⟩
    have unique : labels.Nodup := by
      apply List.pairwise_map.mpr
      apply (List.nodup_finRange k).imp
      intro i j ne eq
      exact ne (by simpa only [used] using (same _ _).mpr eq)
    have sub : labels ⊆ List.range (((n - 1) >>> s) + 1) := by
      intro x hx
      obtain ⟨e, _, rfl⟩ := List.mem_map.mp hx
      apply List.mem_range.mpr
      simp only [key, slotField, Nat.and_two_pow_sub_one_eq_mod, Nat.shiftRight_eq_div_pow]
      exact Nat.lt_succ_of_le (Nat.le_trans (Nat.mod_le _ _)
        (Nat.div_le_div_right (by have := (pick e).isLt; omega)))
    have h := unique.length_le_of_subset sub
    rw [size, List.length_range] at h
    exact Nat.sub_le_iff_le_add.mpr h
  · rintro ⟨enough, stable⟩
    have covers : List.range k ⊆ labels := by
      intro j hj
      have lt := List.mem_range.mp hj
      have le : j * 2^s ≤ n - 1 := by
        rw [Nat.shiftRight_eq_div_pow] at enough
        exact (Nat.le_div_iff_mul_le (Nat.pow_pos (by decide))).mp (by omega)
      have := (pick ⟨j, lt⟩).isLt
      let i : Fin n := ⟨j * 2^s, by omega⟩
      refine List.mem_map.mpr ⟨endpoint i, List.mem_finRange _, (stable i).symm.trans ?_⟩
      change slotField s w (j * 2^s) = j
      rw [slotField, Nat.shiftRight_eq_div_pow, Nat.and_two_pow_sub_one_eq_mod,
        Nat.mul_div_cancel _ (Nat.pow_pos (by decide)), Nat.mod_eq_of_lt (Nat.lt_of_lt_of_le lt fits)]
    have perm := (placement_iff List.nodup_range covers).mp (by simp [size])
    have read (e : Fin k) : labels[e.val]'(by simp [size]) = key (pick e) := by
      simp [labels]
    constructor
    · intro i
      apply List.mem_range.mp
      rw [perm.mem_iff, stable i]
      exact List.mem_map.mpr ⟨endpoint i, List.mem_finRange _, rfl⟩
    · intro i j
      rw [stable i, stable j, ← read, ← read, (perm.nodup List.nodup_range).getElem_inj]
      exact Fin.ext_iff

/-- The shift is forced. Bit s agrees within every endpoint, and
    each lower bit separates two slots of the same endpoint. -/
theorem guard_shift_forced {n k : Nat} (endpoint : Fin n → Fin k)
    (s w : Nat) (width : 0 < w) (room : 2^s < n)
    (same : ∀ i j, endpoint i = endpoint j ↔ slotField s w i.val = slotField s w j.val) :
    (∀ i j, endpoint i = endpoint j → i.val.testBit s = j.val.testBit s) ∧
    ∀ b < s, ∃ i j, endpoint i = endpoint j ∧ i.val.testBit b ≠ j.val.testBit b := by
  constructor
  · intro i j eq
    have h := congrArg (fun x : Nat => x.testBit 0) ((same i j).mp eq)
    simpa [slotField, Nat.testBit_two_pow_sub_one, width] using h
  · intro b lt
    have low : 2^b < 2^s := Nat.pow_lt_pow_right (by decide) lt
    refine ⟨⟨0, Nat.lt_trans (Nat.pow_pos (by decide)) room⟩,
      ⟨2^b, Nat.lt_trans low room⟩, (same _ _).mpr ?_, ?_⟩
    · simp [slotField, Nat.shiftRight_eq_div_pow, Nat.div_eq_of_lt low]
    · simp [Nat.testBit_two_pow_self]

private theorem row_lengths {G : Type} (w : Nat) (rows : List (List G))
    (bounded : ∀ r ∈ rows, r.length ≤ w) :
    rows.flatten.length ≤ rows.length * w ∧
    (rows.flatten.length = rows.length * w ↔ ∀ r ∈ rows, r.length = w) := by
  induction rows with
  | nil => simp
  | cons r rs ih =>
    have h := bounded r List.mem_cons_self
    obtain ⟨le, eq⟩ := ih (fun x hx => bounded x (List.mem_cons_of_mem _ hx))
    rw [List.flatten_cons, List.length_append, List.length_cons, Nat.succ_mul,
      List.forall_mem_cons, ← eq]
    omega

/-- Give each local declaration a distinct number. An occurrence serves at
    least one action. The quotient reaches the width bound exactly when
    there is neither sharing between rows nor padding within a row. -/
theorem guard_rows_iff {cells : List Nat} {rows : List (List Nat)} {w : Nat}
    (live : 0 < rows.length) (distinct : cells.Nodup) (used : cells ⊆ rows.flatten)
    (bounded : ∀ r ∈ rows, r.length ≤ w) :
    cells.length / rows.length = w ↔
      cells.Perm rows.flatten ∧ ∀ r ∈ rows, r.length = w := by
  have lo := distinct.length_le_of_subset used
  obtain ⟨hi, exactRows⟩ := row_lengths w rows bounded
  rw [← placement_iff distinct used, ← exactRows]
  constructor
  · intro h
    have full := (Nat.le_div_iff_mul_le live).mp (Nat.le_of_eq h.symm)
    rw [Nat.mul_comm w] at full
    omega
  · rintro ⟨a, b⟩
    rw [a, b, Nat.mul_div_cancel_left _ live]

/-- Paths list declaration identities from the leaf up. A slot can
    store a trailing row without copying a guard used by another slot. -/
def PrivateRows {A G : Type} (path : A → List G) (width : Nat) : Prop :=
  ∀ a i, i < width → ∃ g, (path a)[i]? = some g ∧ ∀ b, g ∈ path b → a = b

/-- Suppose a cut leaves two actions with the same prefix. Any shorter
    row forces the prefix decoder to distinguish every action. A longer
    row would duplicate a declaration or exceed the end of a path. -/
theorem guard_cut_iff {A G : Type} {path : A → List G} {w : Nat}
    (rows : PrivateRows path w)
    (shared : ¬ Function.Injective (fun a => (path a).drop w)) (b : Nat) :
    (PrivateRows path b ↔ b ≤ w) ∧
    (Function.Injective (fun a => (path a).drop b) ↔ b < w) := by
  have shorter {i j} (fits : PrivateRows path j) (lt : i < j) :
      Function.Injective (fun a => (path a).drop i) := by
    intro a a' eq
    obtain ⟨g, here, only⟩ := fits a i lt
    apply only
    apply List.mem_of_getElem? (i := i)
    change (path a).drop i = (path a').drop i at eq
    rw [← List.head?_drop, ← eq, List.head?_drop, here]
  constructor
  · exact ⟨fun fits => Nat.le_of_not_lt (fun lt => shared (shorter fits lt)),
      fun le a i lt => rows a i (Nat.lt_of_lt_of_le lt le)⟩
  · refine ⟨fun inj => ?_, shorter rows⟩
    refine Nat.lt_of_not_ge fun ge => ?_
    apply shared
    intro a a' eq
    apply inj
    have same := congrArg (List.drop (b - w)) eq
    simpa only [List.drop_drop, Nat.add_sub_of_le ge] using same

/-- The logical prefix can include indexed checks stored after all rows.
    Only the physical base and preceding rows determine this slot's offset.
    Reading the row preserves effects through the first refusal. -/
theorem guard_row_read {G : Type} {m : Type → Type} [Monad m] [LawfulMonad m]
    (check : G → m Bool) (base shared : List G) (before path : List (List G))
    (after : List G) {w : Nat} (full : ∀ r ∈ before, r.length = w)
    (size : path.flatten.length = w) :
    let row := path.reverse.foldl (fun rest group => group ++ rest) []
    let guards := (base ++ before.flatten) ++ (row ++ after)
    (do if ← shared.allM check then
          ((guards.drop (base.length + before.length * w)).take w).allM check
        else pure false) = (shared :: path).allM (fun gs => gs.allM check) := by
  have placed : ∀ blocks : List (List G),
      blocks.reverse.foldl (fun rest group => group ++ rest) [] = blocks.flatten := by
    intro blocks
    rw [List.foldl_reverse]
    induction blocks with
    | nil => rfl
    | cons _ _ ih => rw [List.foldr_cons, List.flatten_cons, ih]
  have len := (row_lengths w before (fun r h => Nat.le_of_eq (full r h))).2.mpr full
  dsimp only
  rw [placed, ← len, ← size, ← List.length_append, List.drop_left, List.take_left,
    ← flatten_guards, List.flatten_cons, check_append]

/-- List the action of each distinct code once, by whether it addresses a
    slot directly or stores a target. With one slot per action the lower
    bound is attained exactly when every target has a direct name. Then
    any need for a target leaves room for a miss in the same bit width. -/
theorem alias_targets {width : Nat} {direct other owners : List Nat}
    (slots : direct.Nodup) (unique : owners.Nodup)
    (image : ∀ a, a ∈ owners ↔ a ∈ direct ++ other)
    (domain : direct.length + other.length ≤ 2^width) :
    direct.length + other.length - owners.length ≤ other.length ∧
    (direct.length + other.length - owners.length = other.length ↔ other ⊆ direct) ∧
    (other ⊆ direct → other ≠ [] → owners.length < 2^width) := by
  have into : direct ⊆ owners := fun {_} h => (image _).mpr (List.mem_append_left _ h)
  have small := slots.length_le_of_subset into
  have covered : owners ⊆ direct ++ other := fun {_} h => (image _).mp h
  have large := unique.length_le_of_subset covered
  rw [List.length_append] at large
  have exactSize : direct.length = owners.length ↔ other ⊆ direct := by
    rw [placement_iff slots into]
    constructor
    · exact fun p {_} h => p.symm.subset ((image _).mpr (List.mem_append_right _ h))
    · intro all
      exact (List.perm_ext_iff_of_nodup slots unique).mpr fun a =>
        ⟨fun h => into h, fun h => (List.mem_append.mp (covered h)).elim id (fun x => all x)⟩
  refine ⟨by omega, ?_, ?_⟩
  · rw [← exactSize]
    omega
  · intro all someOther
    have := List.length_pos_iff.mpr someOther
    rw [← exactSize.mpr all]
    omega

/-- Start with the numeric slots. Each literal path either refers back
    to an occupied slot or opens the next slot. This local rule is
    equivalent to exact coverage at every prefix of the sorted paths.
    The number of earlier aliases also determines the direct rank. -/
theorem path_ranks_iff (paths : List Nat) (base : Nat) (redirect : Nat → Bool)
    (count : Nat → Nat) (empty : count 0 = 0)
    (pop : ∀ i, i < paths.length → count (i + 1) = count i + (redirect i).toNat) :
    (∀ i (h : i < paths.length), if redirect i then paths[i] < base + (i - count i)
      else paths[i] = base + (i - count i)) ↔
    ∀ i, i ≤ paths.length → ∀ a, a < base + (i - count i) ↔ a < base ∨ a ∈ paths.take i := by
  have step (i) (h : i < paths.length) :
      (if redirect i then paths[i] < base + (i - count i) else paths[i] = base + (i - count i)) ↔
      ∀ a, a < base + (i + 1 - count (i + 1)) ↔ a < base + (i - count i) ∨ a = paths[i] := by
    have bound (j) (hj : j ≤ paths.length) : count j ≤ j := by
      induction j with
      | zero => exact Nat.le_of_eq empty
      | succ j ih =>
        have := ih (by omega)
        rw [pop j hj]
        cases redirect j <;> simp <;> omega
    have := bound i (Nat.le_of_lt h)
    rw [pop i h]
    constructor
    · intro rule a
      cases e : redirect i <;> simp [e] at rule ⊢ <;> omega
    · intro all
      have old := all paths[i]
      have fresh := all (base + (i - count i))
      cases e : redirect i <;> simp [e] at old fresh ⊢ <;> omega
  constructor
  · intro rule i hi a
    induction i with
    | zero => simp
    | succ i ih =>
      rw [(step i hi).mp (rule i hi), ih (Nat.le_of_lt hi), List.take_succ_eq_append_getElem hi]
      simp only [List.mem_append, List.mem_singleton, or_assoc]
  · intro covered i h
    apply (step i h).mpr
    intro a
    rw [covered (i+1) h, covered i (Nat.le_of_lt h), List.take_succ_eq_append_getElem h]
    simp only [List.mem_append, List.mem_singleton, or_assoc]

/-- Sorted paths can address the final slots by position alone exactly
    when the initial aliases agree with the end of the numeric slots.
    The prefix consumes the entire alias count, forcing every later
    path to open a slot. -/
theorem path_suffix_iff (paths : List Nat) (base : Nat) (redirect : Nat → Bool)
    (count : Nat → Nat) (empty : count 0 = 0)
    (pop : ∀ i, i < paths.length → count (i + 1) = count i + (redirect i).toNat)
    (rank : ∀ i (h : i < paths.length), if redirect i then paths[i] < base + (i - count i)
      else paths[i] = base + (i - count i)) :
    let extra := count paths.length
    (∀ i (h : i < paths.length), paths[i] + extra = base + i) ↔
    (extra ≤ base ∧ ∀ i (h : i < paths.length), i < extra → paths[i] = base - extra + i) := by
  intro extra
  constructor
  · intro all
    have fits : extra ≤ base := by
      by_cases h : 0 < paths.length
      · have := all 0 h
        omega
      · simp [extra, Nat.eq_zero_of_not_pos h, empty]
    exact ⟨fits, fun i h _ => by have := all i h; omega⟩
  rintro ⟨fits, early⟩
  have bound (i j) (le : i ≤ j) (hj : j ≤ paths.length) : count i ≤ count j := by
    induction le with
    | refl => exact Nat.le_refl _
    | @step j _ ih =>
      rw [pop j hj]
      exact Nat.le_trans (ih (by omega)) (Nat.le_add_right _ _)
  have used (i) (h : i ≤ paths.length) : min i extra ≤ count i := by
    induction i with
    | zero => simp
    | succ i ih =>
      have := ih (Nat.le_of_lt h)
      rw [pop i h]
      by_cases lt : i < extra
      · have pos := early i h lt
        have step := rank i h
        cases bit : redirect i <;> simp [bit] at step ⊢ <;> omega
      · omega
  intro i h
  by_cases lt : i < extra
  · have := early i h lt
    omega
  have prior := used i (Nat.le_of_lt h)
  have limit : count (i + 1) ≤ extra := bound _ _ h (Nat.le_refl _)
  rw [pop i h] at limit
  have step := rank i h
  cases bit : redirect i <;> simp [bit] at step limit <;> omega

/-- Keep slots lo through hi and count from the nearest stored position.
    This recovers every slot exactly when both endpoints of each
    non-unit step are stored. Thus the first and last such steps force
    the least interval. With no such steps one position suffices. -/
theorem path_window_iff (slot : Nat → Nat) {n lo hi : Nat} (ordered : lo ≤ hi) (bound : hi < n) :
    (∀ i, i < n → let k := min (max i lo) hi
                  slot i + k = slot k + i) ↔
    ∀ i, i + 1 < n → slot (i + 1) ≠ slot i + 1 → lo ≤ i ∧ i < hi := by
  constructor
  · intro read i h gap
    have left := read i (by omega)
    have right := read (i + 1) h
    by_cases inside : lo ≤ i ∧ i < hi
    · exact inside
    have same : min (max (i + 1) lo) hi = min (max i lo) hi := by omega
    dsimp only at left right
    rw [same] at right
    omega
  intro cover i h
  have run (a b : Nat) (ab : a ≤ b) (hb : b < n) (outside : b ≤ lo ∨ hi ≤ a) :
      slot b + a = slot a + b := by
    induction ab with
    | refl => rfl
    | @step b ab ih =>
      have prev := ih (by omega) (by omega)
      have next : slot (b + 1) = slot b + 1 := by
        by_cases step : slot (b + 1) = slot b + 1
        · exact step
        obtain ⟨left, right⟩ := cover b hb step
        rcases outside with early | late
        · exact absurd early (Nat.not_lt_of_ge left)
        · exact absurd right (Nat.not_lt_of_ge (Nat.le_trans late ab))
      change slot (b + 1) + a = _
      rw [next]
      omega
  dsimp only
  rcases Nat.le_total i lo with before | rest
  · rw [Nat.max_eq_right before, Nat.min_eq_left ordered]
    exact (run i lo before (by omega) (by omega)).symm
  rw [Nat.max_eq_left rest]
  rcases Nat.le_total i hi with inside | after
  · rw [Nat.min_eq_left inside]
  rw [Nat.min_eq_right after]
  exact run hi i after h (by omega)

/-- A fork splits off the first child's subtree. The owner stays with
    its remaining children. A leaf counts the owner alone. -/
inductive Groups where
  | leaf
  | fork (first rest : Groups)

def Groups.size : Groups → Nat
  | .leaf => 1
  | .fork first rest => rest.size + first.size

private theorem Groups.positive (t : Groups) : 0 < t.size := by
  induction t <;> simp only [size] <;> omega

/-- A path of sibling indices locates a group at an offset with a width.
    The first child takes the high block. Empty paths name the owner. -/
inductive GroupRange : Groups → List Nat → Nat → Nat → Prop where
  | owner (t) : GroupRange t [] 0 t.size
  | first {a b p i w} (child : GroupRange a p i w) :
      GroupRange (.fork a b) (0 :: p) (b.size + i) w
  | later {a b k p i w} (child : GroupRange b (k :: p) i w) :
      GroupRange (.fork a b) ((k + 1) :: p) i w

private theorem GroupRange.bounds {t p i w} (g : GroupRange t p i w) :
    i + w ≤ t.size ∧ 0 < w ∧ (i = 0 ↔ p = []) := by
  induction g with
  | owner t => simp [Groups.positive]
  | @first a b _ _ _ _ ih =>
    have := b.positive
    simp [Groups.size] at ih ⊢
    omega
  | later _ ih =>
    simp [Groups.size] at ih ⊢
    omega

/-- A reservation checks the rank of the action group against the owner's
    interval. This is exact even when siblings activate before descendants. -/
theorem owner_interval_iff {t p q i j w v} (owner : GroupRange t p i w)
    (action : GroupRange t q j v) :
    i ≤ j ∧ j < i + w ↔ p <+: q := by
  induction owner generalizing q j v with
  | owner t =>
    have := action.bounds
    simp
    omega
  | @first a b p i w g ih =>
    cases action with
    | owner =>
      have := b.positive
      simp
      omega
    | first h =>
      simpa [List.cons_prefix_cons, Nat.add_assoc] using ih h
    | later h =>
      have := h.bounds
      simp [List.cons_prefix_cons]
      omega
  | later g ih =>
    cases action with
    | owner =>
      have h := g.bounds
      simp at h ⊢
      omega
    | first h =>
      have := g.bounds
      simp [List.cons_prefix_cons]
      omega
    | later h =>
      simpa [List.cons_prefix_cons] using ih h

/-- A word is a code's bits or a path's segments. With a possible owner
    outside the action's branch, a fixed list of prefix checks suffices for
    every reservation map exactly when it covers every possible width. -/
theorem prefix_checks_iff {Token Group : Type} [DecidableEq Token] (word : List Token)
    (onBranch : Group → Prop) (outside : ∃ g, ¬ onBranch g)
    (active : Nat → Prop) (widths : List Nat)
    (bound : ∀ i ∈ widths, i ≤ word.length) :
    (∀ owner : List Token → Option Group,
      (∀ p g, owner p = some g → active p.length) →
      ((∀ i ∈ widths, ∀ g, owner (word.take i) = some g → onBranch g) ↔
       (∀ p, p <+: word → ∀ g, owner p = some g → onBranch g))) ↔
    ∀ i, i ≤ word.length → active i → i ∈ widths := by
  constructor
  · intro exactChecks i within possible
    obtain ⟨g, foreign⟩ := outside
    let single := fun p : List Token => if p = word.take i then some g else none
    have supported : ∀ p h, single p = some h → active p.length := by
      intro p h present
      simp [single] at present
      rwa [present.1, List.length_take_of_le within]
    refine Decidable.byContradiction fun missed => foreign ?_
    refine (exactChecks single supported).mp ?_ _ (List.take_prefix i word) g (by simp [single])
    intro j checked h present
    simp [single, Nat.min_eq_left (bound j checked), Nat.min_eq_left within] at present
    exact (missed (present.1 ▸ checked)).elim
  · intro cover owner supported
    constructor
    · intro probes p initial g assigned
      have asked := cover p.length initial.length_le (supported p g assigned)
      apply probes _ asked g
      rwa [← List.prefix_iff_eq_take.mp initial]
    · intro scan i _ g assigned
      exact scan _ (List.take_prefix i word) g assigned

/-- Every search path follows the resident's digits and has no empty ancestor. -/
def Searchable {Key : Type} (digits : Key → List Bool) (t : List Bool → Option Key) : Prop :=
  (∀ p k, t p = some k → p <+: digits k) ∧
  (∀ p q, t p ≠ none → q <+: p → t q ≠ none)

/-- Fill the retired position with one survivor, leaving all other paths fixed. -/
def promote {Key : Type} (t : List Bool → Option Key) (hole src p : List Bool) : Option Key :=
  if p = hole then t src else if p = src then none else t p

/-- The only legal single relocation is from a descendant leaf. The new search
    paths reach exactly the surviving keys. Removing a leaf needs no move. -/
theorem promotion_iff {Key : Type} {digits : Key → List Bool} {t : List Bool → Option Key}
    (ok : Searchable digits t) {hole src : List Bool} (distinct : hole ≠ src)
    {retired moved : Key} (old : t hole = some retired) (live : t src = some moved)
    (unique : ∀ p, t p = some retired → p = hole) :
    (Searchable digits (promote t hole src) ∧
      ∀ k, (∃ p, promote t hole src p = some k) ↔ k ≠ retired ∧ ∃ p, t p = some k) ↔
    hole <+: src ∧ (∀ p, t p ≠ none → src <+: p → p = src) := by
  have domain (p) : promote t hole src p ≠ none ↔ p ≠ src ∧ t p ≠ none := by
    by_cases h : p = hole
    · subst p
      simp [promote, distinct, old, live]
    simp [promote, h]
  constructor
  · rintro ⟨valid, _⟩
    have leaf (p) (occupied : t p ≠ none) (below : src <+: p) : p = src := by
      refine Decidable.byContradiction fun other => ?_
      have present := (domain p).mpr ⟨other, occupied⟩
      exact ((domain src).mp (valid.2 p src present below)).1 rfl
    refine ⟨?_, leaf⟩
    have atHole := valid.1 hole moved (by simp [promote, live])
    rcases List.prefix_or_prefix_of_prefix atHole (ok.1 src moved live) with h | h
    · exact h
    · exact (distinct (leaf hole (by simp [old]) h)).elim
  · rintro ⟨below, leaf⟩
    refine ⟨⟨?_, ?_⟩, ?_⟩
    · intro p k found
      by_cases h : p = hole
      · subst p
        exact below.trans (ok.1 src k (by simpa [promote] using found))
      by_cases s : p = src
      · simp [promote, s, Ne.symm distinct] at found
      exact ok.1 p k (by simpa [promote, h, s] using found)
    · intro p q present initial
      obtain ⟨other, occupied⟩ := (domain p).mp present
      refine (domain q).mpr ⟨?_, ok.2 p q occupied initial⟩
      rintro rfl
      exact other (leaf p occupied initial)
    · intro k
      constructor
      · rintro ⟨p, found⟩
        have away := ((domain p).mp (by simp [found])).1
        have kept : ∃ q, q ≠ hole ∧ t q = some k := by
          by_cases h : p = hole
          · exact ⟨src, Ne.symm distinct, by simpa [promote, h] using found⟩
          exact ⟨p, h, by simpa [promote, h, away] using found⟩
        obtain ⟨q, other, hit⟩ := kept
        exact ⟨fun e => other (unique q (e ▸ hit)), q, hit⟩
      · rintro ⟨other, p, hit⟩
        have away : p ≠ hole := by
          rintro rfl
          exact other (Option.some.inj (hit.symm.trans old))
        by_cases s : p = src
        · exact ⟨hole, by simpa [promote, s] using hit⟩
        exact ⟨p, by simpa [promote, away, s] using hit⟩

/-- Indices include incarnations. A pair can change only on the owner turn. -/
structure Seating where
  seat : Nat → Option Nat
  player : Nat → Option Nat

def Paired (s : Seating) : Prop :=
  ∀ p i, s.seat p = some i ↔ s.player i = some p

def assign (s : Seating) (p i : Nat) (takeSeat : Bool) : Seating :=
  ⟨fun q => if q = p then (if takeSeat then some i else none) else s.seat q,
   fun j => if j = i then (if takeSeat then some p else none) else s.player j⟩

theorem paired_step (s : Seating) (ok : Paired s) (p i : Nat) (b : Bool)
    (left : s.seat p = if b then none else some i)
    (vacant : b = true → ∀ q, s.seat q ≠ some i) :
    Paired (assign s p i b) := by
  -- Release needs only the forward assignment. No operation reads the inverse.
  have right : s.player i = if b then none else some p := by
    cases b with
    | false => exact (ok p i).mp left
    | true =>
      cases h : s.player i with
      | none => rfl
      | some q => exact (vacant rfl q ((ok q i).mpr h)).elim
  intro q j
  by_cases hp : q = p
  · subst q
    by_cases hi : j = i
    · subst j
      cases b <;> simp [assign]
    · cases b <;> simp [assign, hi, ← ok p j, left, Ne.symm hi]
  · by_cases hi : j = i
    · subst j
      cases b <;> simp [assign, hp, ok q i, right, Ne.symm hp]
    · simpa [assign, hp, hi] using ok q j

theorem exclusive (s : Seating) (ok : Paired s) (p q i : Nat)
    (a : s.seat p = some i) (b : s.seat q = some i) : p = q :=
  Option.some.inj (((ok p i).mp a).symm.trans ((ok q i).mp b))

/-- Rank eligible pairs by room, then by seat number within a room. -/
def BestPair {R : Type} (rank : R → R → Prop) (free eligible : R → Nat → Prop)
    (r : R) (i : Nat) : Prop :=
  free r i ∧ eligible r i ∧
  ∀ q j, free q j → eligible q j → rank r q ∧ (r = q → i ≤ j)

/-- Room selection sees only the existence of an issuable place. -/
def BestRoom {R : Type} (rank : R → R → Prop) (free : R → Nat → Prop)
    (grant : R → Prop) (r : R) : Prop :=
  grant r ∧ (∃ i, free r i) ∧ ∀ q, (∃ j, free q j) → grant q → rank r q

/-- Choosing the room first preserves every winner for every vacancy pattern
    exactly when the eligibility of each pair agrees with its room grant. -/
theorem room_first_iff {R : Type} (rank : R → R → Prop) (refl : ∀ r, rank r r)
    (eligible : R → Nat → Prop) (grant : R → Prop) :
    (∀ free r i, BestPair rank free eligible r i ↔
      BestRoom rank free grant r ∧ free r i ∧ ∀ j, free r j → i ≤ j) ↔
    ∀ r i, eligible r i ↔ grant r := by
  constructor
  · intro same r i
    simpa [BestPair, BestRoom, refl] using same (fun q j => q = r ∧ j = i) r i
  · intro uniform free r i
    constructor
    · rintro ⟨seat, ok, best⟩
      have allowed := (uniform r i).mp ok
      refine ⟨⟨allowed, ⟨i, seat⟩, ?_⟩, seat, ?_⟩
      · rintro q ⟨j, h⟩ g
        exact (best q j h ((uniform q j).mpr g)).1
      · intro j h
        exact (best r j h ((uniform r j).mpr allowed)).2 rfl
    · rintro ⟨⟨allowed, _, best⟩, seat, least⟩
      refine ⟨seat, (uniform r i).mpr allowed, ?_⟩
      intro q j h ok
      exact ⟨best q ⟨j, h⟩ ((uniform q j).mp ok), fun eq => least j (eq.symm ▸ h)⟩

/-- Observe each refusal and the first success, if there is one. -/
def CheckedThroughGrant {R : Type} (grant : R → Bool) (seen : R → Prop) : List R → Prop
  | [] => True
  | r :: rs => seen r ∧ (grant r = false → CheckedThroughGrant grant seen rs)

/-- An observation fixes the choice under every completion of the other
    answers precisely when it includes the prefix through the winner. -/
theorem grant_prefix_iff {R : Type} (grant : R → Bool) (seen : R → Prop) (rooms : List R) :
    (∀ other : R → Bool, (∀ r, seen r → other r = grant r) →
      rooms.find? other = rooms.find? grant) ↔ CheckedThroughGrant grant seen rooms := by
  classical
  induction rooms with
  | nil => simp [CheckedThroughGrant]
  | cons r rs ih =>
    constructor
    · intro fixed
      have head : seen r := by
        apply Classical.byContradiction
        intro missing
        let flip := fun q => if q = r then !(grant q) else grant q
        have same := fixed flip (by
          intro q known
          have ne : q ≠ r := fun eq => missing (eq ▸ known)
          simp [flip, ne])
        cases h : grant r with
        | false =>
          have yes : flip r = true := by simp [flip, h]
          rw [List.find?_cons_of_pos yes] at same
          exact Bool.false_ne_true (h.symm.trans (List.find?_some same.symm))
        | true =>
          rw [List.find?_cons_of_pos h] at same
          have yes := List.find?_some same
          simp [flip, h] at yes
      refine ⟨head, fun denied => ih.mp ?_⟩
      intro other agree
      simpa [agree r head, denied] using fixed other agree
    · rintro ⟨head, tail⟩ other agree
      cases h : grant r with
      | false => simpa [agree r head, h] using ih.mpr (tail h) other agree
      | true => simp [agree r head, h]

/-- One authorized session. Fresh decisions include negative answers.
    The delta is an independent observation, never stored in the ledger. -/
structure Ledger (C D : Type) where
  last : Nat
  row : Option (C × D)

variable {C D W : Type} [DecidableEq C]

def turn (act : W → C → W × D) (w : W) (l : Ledger C D) (n : Nat) (c : C) :
    W × Ledger C D × Option D :=
  if n = l.last + 1 then
    let (u, d) := act w c
    (u, ⟨n, some (c, d)⟩, some d)
  else if n = l.last then
    (w, l, l.row.bind fun (k,d) => if c = k then some d else none)
  else (w, l, none)

theorem replay (act : W → C → W × D) (w later : W) (l : Ledger C D) (c : C) :
    let first := turn act w l (l.last + 1) c
    turn act later first.2.1 (l.last + 1) c = (later, first.2.1, first.2.2) := by
  simp [turn, Option.bind]

/-- A client can observe only transferred replies. Ordered requests place
    the pending number at or beyond the last transfer. Exactly up to a
    window of one, any later number must cross a replay of its predecessor. -/
theorem overlap_bound_iff (window : Nat) :
    (∀ seen sent pending incoming : Nat,
      seen ≤ sent → sent ≤ pending → incoming ≤ seen + window → pending < incoming →
      seen = pending ∧ sent = pending ∧ incoming = pending + 1) ↔ window ≤ 1 := by
  constructor
  · intro h
    have := h 1 1 2 3 (by decide) (by decide)
    omega
  · intros
    omega

/-- The binding already transferred the saved decision. Only an exact
    retry can return another decision at that number. Its turn can then
    be omitted before running the held successor. -/
theorem retry_handoff_iff (act : W → C → W × D) (w : W) (n : Nat)
    (saved retry next : C) (d : D) :
    let l : Ledger C D := ⟨n, some (saved, d)⟩
    let r := turn act w l n retry
    r.2.2.isSome = true ↔ retry = saved ∧ r = (w, l, some d) ∧
      turn act r.1 r.2.1 (n + 1) next = turn act w l (n + 1) next := by
  by_cases same : retry = saved <;> simp [turn, Option.bind, same]

/-- A later retry can probe any one of the waiting sessions. Exactly the
    vector of decoded commands must be recoverable, even when the original
    answers coincide and other sessions change the world before the probe. -/
theorem waiting_summary_iff {H I B : Type} (command : H → I → C) (save : H → B)
    (act : W → C → W × D) (before later : H → I → W) (ledger : I → Ledger C D) :
    (∃ predict : B → I → C → Bool, ∀ h i p,
      let n := (ledger i).last + 1
      let first := turn act (before h i) (ledger i) n (command h i)
      predict (save h) i p = (turn act (later h i) first.2.1 n p).2.2.isSome) ↔
      ∀ a b, save a = save b → command a = command b := by
  classical
  have probe (h : H) (i : I) (p : C) :
      let n := (ledger i).last + 1
      let first := turn act (before h i) (ledger i) n (command h i)
      (turn act (later h i) first.2.1 n p).2.2.isSome = decide (p = command h i) := by
    by_cases same : p = command h i <;> simp [turn, Option.bind, same]
  simp only [probe]
  constructor
  · rintro ⟨predict, correct⟩ a b same
    funext i
    have h := correct a i (command a i)
    rw [same, correct] at h
    simpa using h
  · intro recover
    refine ⟨fun key i p => decide (∃ h, save h = key ∧ p = command h i), ?_⟩
    intro h i p
    have eq : (∃ a, save a = save h ∧ p = command a i) ↔ p = command h i := by
      constructor
      · rintro ⟨a, same, rfl⟩
        exact congrFun (recover a h same) i
      · exact fun hp => ⟨h, rfl, hp⟩
    simp [eq]

/-- With other observations fixed, a family of n distinct vectors of
    pending commands admits exact replay using m states iff n ≤ m.
    A probe observes only whether the owner returned a decision. -/
theorem replay_capacity_iff {I : Type} {n m : Nat} (command : Fin n → I → C)
    (distinct : Function.Injective command)
    (act : W → C → W × D) (before later : Fin n → I → W) (ledger : I → Ledger C D) :
    (∃ save : Fin n → Fin m, ∃ predict : Fin m → I → C → Bool, ∀ h i p,
      let k := (ledger i).last + 1
      let first := turn act (before h i) (ledger i) k (command h i)
      predict (save h) i p = (turn act (later h i) first.2.1 k p).2.2.isSome) ↔ n ≤ m := by
  simp only [waiting_summary_iff command _ act before later ledger]
  constructor
  · rintro ⟨save, recover⟩
    have unique : ((List.finRange n).map save).Nodup := by
      apply List.pairwise_map.mpr
      exact (List.nodup_finRange n).imp fun diff eq => diff (distinct (recover _ _ eq))
    have sub : (List.finRange n).map save ⊆ List.finRange m := fun v _ => List.mem_finRange v
    simpa using unique.length_le_of_subset sub
  · intro fits
    exact ⟨Fin.castLE fits, fun a b h => congrArg command (Fin.ext (congrArg (@Fin.val m) h))⟩

/-- Four unrestricted 32-bit indices and three nonzero 64-bit
    generations in the argument of a well-formed Leave. -/
theorem leave_width (bits : Nat) :
    2 ^ 128 * (2 ^ 64 - 1) ^ 3 ≤ 2 ^ bits ↔ 320 ≤ bits := by
  let count := 2 ^ 128 * (2 ^ 64 - 1) ^ 3
  have size := Nat.log2_lt (n := count - 1) (k := bits) (by decide)
  rw [show (count - 1).log2 = 319 by decide] at size
  omega

-- If one coordinate omits at most 1/m, d coordinates omit at most d/m.
private theorem powerSlack (a b m : Nat) (small : a ≤ b) (step : m * b ≤ m * a + b)
    (d : Nat) : m * b ^ d ≤ m * a ^ d + d * b ^ d := by
  induction d with
  | zero => simp
  | succ d ih =>
    calc
      m * b ^ (d + 1) = m * b * b ^ d := by rw [Nat.pow_succ', Nat.mul_assoc]
      _ ≤ (m * a + b) * b ^ d := Nat.mul_le_mul_right _ step
      _ = a * (m * b ^ d) + b ^ (d + 1) := by
        rw [Nat.add_mul, Nat.pow_succ']
        ac_rfl
      _ ≤ a * (m * a ^ d + d * b ^ d) + b ^ (d + 1) :=
        Nat.add_le_add_right (Nat.mul_le_mul_left _ ih) _
      _ = m * a ^ (d + 1) + a * (d * b ^ d) + b ^ (d + 1) := by
        rw [Nat.mul_add, Nat.pow_succ' (m := a)]
        ac_rfl
      _ ≤ m * a ^ (d + 1) + b * (d * b ^ d) + b ^ (d + 1) :=
        Nat.add_le_add_right (Nat.add_le_add_left (Nat.mul_le_mul_right _ small) _) _
      _ = m * a ^ (d + 1) + (d + 1) * b ^ (d + 1) := by
        rw [Nat.succ_mul, Nat.pow_succ' (m := b)]
        ac_rfl

set_option exponentiation.threshold 320 in
/-- Fix the sessions and sequence numbers. Even a joint code for independent
    Leave commands needs 320 bits per wait at every supported depth. Adding
    Join, Fill, Status and all free links costs no further bits. -/
theorem successor_width (depth bits : Nat) (limit : depth < 2 ^ 32) :
    let leave := 2 ^ 128 * (2 ^ 64 - 1) ^ 3
    let states := leave + (2 ^ 64 * (2 ^ 64 - 1) + 2 ^ 32 + 1 + 2 ^ 32)
    (leave ^ depth ≤ 2 ^ bits ↔ 320 * depth ≤ bits) ∧
    (states ^ depth ≤ 2 ^ bits ↔ 320 * depth ≤ bits) := by
  intro leave states
  have slack := powerSlack leave (2 ^ 320) (2 ^ 33) (by decide) (by decide) depth
  have pos : 0 < (2 ^ 320) ^ depth := Nat.pow_pos (by decide)
  have used := Nat.mul_le_mul_right ((2 ^ 320) ^ depth) (show depth ≤ 2 ^ 32 - 1 by omega)
  have dense : (2 ^ 320) ^ depth < 2 * leave ^ depth := by omega
  have lower : leave ^ depth ≤ 2 ^ bits → 320 * depth ≤ bits := by
    intro fits
    apply Nat.le_of_not_lt
    intro short
    have h := Nat.pow_le_pow_right (by decide : 0 < 2) (show bits + 1 ≤ 320 * depth by omega)
    rw [Nat.pow_succ, Nat.pow_mul] at h
    omega
  have upper : 320 * depth ≤ bits → states ^ depth ≤ 2 ^ bits := by
    intro fits
    apply Nat.le_trans _ (Nat.pow_le_pow_right (by decide : 0 < 2) fits)
    rw [Nat.pow_mul]
    exact Nat.pow_le_pow_left (by decide) _
  have sub := Nat.pow_le_pow_left (by decide : leave ≤ states) depth
  exact ⟨⟨lower, fun h => Nat.le_trans sub (upper h)⟩,
    ⟨fun h => lower (Nat.le_trans sub h), upper⟩⟩

/-- An origin may read any request bit while the owner fills the answer.
    The owner writes only answer bits outside the request. This protocol
    works for arbitrary initial contents exactly when the common bits
    agree and every answer bit beyond the request is written. -/
theorem exchange_fields_iff (q a : Nat) (request answer write : Nat → Bool) :
    ((∀ i, write i = true → q ≤ i ∧ i < a) ∧
      ∀ (initial : Nat → Bool) i, i < a →
        (if write i then answer i else if i < q then request i else initial i) = answer i) ↔
    (∀ i, i < q → i < a → request i = answer i) ∧
      (∀ i, write i = true ↔ q ≤ i ∧ i < a) := by
  constructor
  · rintro ⟨disjoint, exactAnswer⟩
    constructor
    · intro i input output
      have keep : write i ≠ true := fun h => Nat.not_le.mpr input (disjoint i h).1
      simpa [keep, input] using exactAnswer request i output
    · intro i
      refine ⟨disjoint i, fun ⟨outside, output⟩ => ?_⟩
      apply Classical.byContradiction
      intro skipped
      have h := exactAnswer (fun j => !answer j) i output
      simp [skipped, Nat.not_lt.mpr outside] at h
  · rintro ⟨agree, fields⟩
    refine ⟨fun i => (fields i).mp, ?_⟩
    intro initial i output
    by_cases input : i < q
    · simp [fields, input, Nat.not_le.mpr input, agree i input output]
    · simp [fields, Nat.le_of_not_lt input, output]

/-- Reconstruct a full ledger from the live state and the saved result. -/
def expand {R : Type} (reply : W → D → R) (w : W) (l : Ledger C D) : Ledger C R :=
  ⟨l.last, l.row.map fun (c, d) => (c, reply w d)⟩

/-- Expansion commutes with every turn. Fresh replies see the successor state. -/
theorem expand_turn {R : Type} (reply : W → D → R) (act : W → C → W × D)
    (w : W) (l : Ledger C D) (n : Nat) (c : C) :
    turn (fun x k => let (v, d) := act x k; (v, reply v d)) w (expand reply w l) n c =
      let (v, k, a) := turn act w l n c
      (v, expand reply v k, a.map (reply v)) := by
  by_cases fresh : n = l.last + 1
  · simp [turn, expand, fresh]
  by_cases again : n = l.last
  · rcases l with ⟨last, _ | ⟨k, d⟩⟩
    · simp [turn, expand, again]
    · by_cases same : c = k <;> simp [turn, expand, again, same, Option.bind]
  · simp [turn, expand, fresh, again]

def answer (success : D → Bool) (seat : W → Option Nat) (w : W) (d : D) :=
  (d, if success d then seat w else none)

omit [DecidableEq C] in
/-- Exact condition for an intervening operation to preserve every replay. -/
theorem expand_eq_iff (success : D → Bool) (seat : W → Option Nat)
    (l : Ledger C D) (w v : W) :
    expand (answer success seat) w l = expand (answer success seat) v l ↔
      ∀ c d, l.row = some (c, d) → success d = true → seat w = seat v := by
  rcases l with ⟨last, _ | ⟨k, d⟩⟩
  · simp [expand]
  · cases h : success d <;> simp [expand, answer, h]

omit [DecidableEq C] in
theorem expand_other (success : D → Bool) (l : Ledger C D) (s : Seating)
    (p q i : Nat) (other : p ≠ q) (takeSeat : Bool) :
    let view := answer success (fun t : Seating => t.seat p)
    expand view s l = expand view (assign s q i takeSeat) l := by
  apply (expand_eq_iff ..).mpr
  intros
  simp [assign, other]

/-- Each membership reserves one future departure. Even a sequence of
    departures with no intervening admission can finish without wrapping. -/
theorem departures (head occupants limit : Nat) (funded : head + occupants ≤ limit)
    (k : Nat) (h : k ≤ occupants) :
    head + k ≤ limit ∧ head + k + (occupants - k) ≤ limit := by omega

/-- After all seats leave, each unreturned handle still holds one view slot.
    Closing the same original handle again has no effect. -/
def unreturnedViews (owed closed : List Nat) : Nat :=
  (owed.filter fun h => h ∉ closed).length

/-- Try shutdown or a burst of fresh attachments after closing old handles.
    A burst withholds all new handles, even after their actors leave. -/
def ViewTests (slots closes opens : Nat) (a b : List Nat) : Prop :=
  ∀ returned : List Nat, returned.length ≤ closes →
    (unreturnedViews a returned = 0 ↔ unreturnedViews b returned = 0) ∧
    ∀ n, n ≤ opens → (unreturnedViews a returned + n ≤ slots ↔ unreturnedViews b returned + n ≤ slots)

/-- Shutdown first distinguishes different debts by returning the smaller set.
    Admission first distinguishes them one beyond the smaller free capacity.
    Equal counts require returning one disputed handle before that burst. -/
theorem view_tests_iff {slots closes opens : Nat} {a b : List Nat}
    (ua : a.Nodup) (ub : b.Nodup) (fa : a.length ≤ slots) (fb : b.length ≤ slots) :
    ViewTests slots closes opens a b ↔ a.Perm b ∨
      (closes < min a.length b.length ∧
        (max a.length b.length + opens ≤ slots ∨ closes = 0 ∧ a.length = b.length)) := by
  have empty (x r : List Nat) : unreturnedViews x r = 0 ↔ x ⊆ r := by
    simp [unreturnedViews, List.filter_eq_nil_iff, List.subset_def]
  have full (x : List Nat) : unreturnedViews x [] = x.length := by
    apply List.length_filter_eq_length_iff.mpr
    simp
  have size (x r : List Nat) : unreturnedViews x r ≤ x.length := List.length_filter_le ..
  constructor
  · intro tests
    by_cases eq : a.Perm b
    · exact .inl eq
    have short : closes < min a.length b.length := by
      have shutdown (r : List Nat) (hr : r.length ≤ closes) : a ⊆ r ↔ b ⊆ r := by
        simpa only [empty] using (tests r hr).1
      have miss (ha : a.length ≤ closes) : False := by
        have ba := (shutdown a ha).mp (List.Subset.refl _)
        have ab := (shutdown b (Nat.le_trans (ub.length_le_of_subset ba) ha)).mpr (List.Subset.refl _)
        exact eq ((List.perm_ext_iff_of_nodup ua ub).mpr fun _ => ⟨fun h => ab h, fun h => ba h⟩)
      have miss' (hb : b.length ≤ closes) : False := by
        have ab := (shutdown b hb).mpr (List.Subset.refl _)
        exact miss (Nat.le_trans (ua.length_le_of_subset ab) hb)
      exact Nat.lt_min.mpr ⟨Nat.lt_of_not_ge miss, Nat.lt_of_not_ge miss'⟩
    refine .inr ⟨short, ?_⟩
    by_cases room : max a.length b.length + opens ≤ slots
    · exact .inl room
    let n := slots - max a.length b.length + 1
    have probe (r : List Nat) (hr : r.length ≤ closes) := (tests r hr).2 n (by unfold n; omega)
    have burst := probe [] (by simp)
    simp only [full, n] at burst
    have same : a.length = b.length := by
      rw [Nat.max_def] at burst
      split at burst <;> omega
    refine .inr ⟨?_, same⟩
    apply Decidable.byContradiction
    intro h
    apply eq
    refine (List.perm_ext_iff_of_nodup ua ub).mpr fun i => ?_
    have detects (x : List Nat) (hx : x.length = a.length) :
        unreturnedViews x [i] + n ≤ slots ↔ i ∈ x := by
      have less : unreturnedViews x [i] < x.length ↔ i ∈ x := by
        simp [unreturnedViews, List.length_filter_lt_length_iff_exists]
      rw [← less]
      unfold n
      rw [same, Nat.max_self]
      omega
    exact (detects a rfl).symm.trans ((probe [i] (by simp; omega)).trans (detects b same.symm))
  · rintro (eq | ⟨short, room⟩) r hr
    · have same : unreturnedViews a r = unreturnedViews b r := (eq.filter _).length_eq
      simp [same]
    · obtain ⟨small, small'⟩ := Nat.lt_min.mp short
      have left (e : unreturnedViews a r = 0) := ua.length_le_of_subset ((empty a r).mp e)
      have right (e : unreturnedViews b r = 0) := ub.length_le_of_subset ((empty b r).mp e)
      refine ⟨⟨fun e => by have := left e; omega, fun e => by have := right e; omega⟩, ?_⟩
      intro n hn
      rcases room with enough | ⟨zero, same⟩
      · have ha := size a r
        have hb := size b r
        rw [Nat.max_def] at enough
        split at enough <;> omega
      · have er : r = [] := List.length_eq_zero_iff.mp (by omega)
        simp only [er, full, same, iff_self]

/-- The full row includes both the value and its historical eligibility. -/
def patchRow {Row : Type} (base : Nat → Row) (i : Nat) (value : Row) : Nat → Row :=
  fun j => if j = i then value else base j

/-- Replaying the post-value and undoing with the pre-value are exact
    precisely when the step preserves every other actor. -/
theorem patchRow_iff {Row : Type} (before after : Nat → Row) (i : Nat) :
    (patchRow before i (after i) = after ∧ patchRow after i (before i) = before) ↔
    ∀ j, j ≠ i → before j = after j := by
  constructor
  · intro h j other
    simpa [patchRow, other] using congrFun h.1 j
  · intro keep
    constructor <;> funext j <;> by_cases h : j = i
    all_goals first | subst j; simp [patchRow] | simp [patchRow, h, keep j h]

/-- Change the occupancy of a seat, leaving the actor's value alone. -/
def seatStep {S : Type} (seat : S) : Option S → Option S
  | none => some seat
  | some _ => none

/-- The same edit works in both directions exactly on a crossing
    between vacancy and the specified occupancy. -/
theorem seat_step_iff {S : Type} (seat : S) (a b : Option S) :
    (seatStep seat a = b ∧ seatStep seat b = a) ↔
    (a = none ∧ b = some seat) ∨ (a = some seat ∧ b = none) := by
  cases a <;> cases b <;> simp [seatStep, eq_comm]

/-- Fix the actor. One decoder can replay and undo any edit from a mark
    and the current occupancy iff each mark identifies the occupied end.
    The direction of the crossing need not be recoverable from the mark. -/
theorem seat_summary_iff {I S Mark : Type} (before after : I → Option S)
    (seat : I → S) (mark : I → Mark)
    (legal : ∀ i, (before i = none ∧ after i = some (seat i)) ∨
      (before i = some (seat i) ∧ after i = none)) :
    (∃ step : Mark → Option S → Option S, ∀ i,
      step (mark i) (before i) = after i ∧ step (mark i) (after i) = before i) ↔
    ∀ i j, mark i = mark j → seat i = seat j := by
  constructor
  · rintro ⟨step, spec⟩ i j same
    have read (k : I) : step (mark k) none = some (seat k) := by
      rcases legal k with ⟨a, b⟩ | ⟨a, b⟩
      · rw [← a, (spec k).1, b]
      · rw [← b, (spec k).2, a]
    exact Option.some.inj (by rw [← read i, ← read j, same])
  · intro unique
    classical
    refine ⟨fun m => if h : ∃ i, mark i = m then seatStep (seat h.choose) else id, ?_⟩
    intro i
    have h : ∃ j, mark j = mark i := ⟨i, rfl⟩
    dsimp only
    rw [dite_eq_left h, unique _ i h.choose_spec]
    exact (seat_step_iff _ _ _).mpr (legal i)

private theorem skipGrant {α : Type} [DecidableEq α] (p : α → Option Bool)
    (x : α) (xs : List α) (away : x ∉ xs) :
    xs.findSome? (fun k => if k = x then none else p k) = xs.findSome? p := by
  induction xs with
  | nil => rfl
  | cons a tail ih =>
    simp only [List.mem_cons, not_or] at away
    simp only [List.findSome?_cons, ite_eq_right (Ne.symm away.1), ih away.2]

/-- One possible wait and one possible denial distinguish all orders
    of distinct actors. A grant is none, so only the first refusal is observable. -/
theorem check_order_iff {α : Type} [DecidableEq α] (xs ys : List α)
    (left : xs.Nodup) (right : ys.Nodup) :
    (∀ p : α → Option Bool, (∀ i j b, p i = some b → p j = some b → i = j) →
      xs.findSome? p = ys.findSome? p) ↔ xs = ys := by
  refine ⟨?_, by rintro rfl; exact fun _ _ => rfl⟩
  have probe (a b : α) :
      let p := fun k => if k = a then some false else if k = b then some true else none
      ∀ i j c, p i = some c → p j = some c → i = j := by
    intro p i j c hi hj
    dsimp [p] at hi hj
    grind
  intro agree
  induction xs generalizing ys with
  | nil =>
    cases ys with
    | nil => rfl
    | cons b rs =>
      have bad := agree _ (probe b b)
      simp at bad
  | cons a ls ih =>
    cases ys with
    | nil =>
      have bad := agree _ (probe a a)
      simp at bad
    | cons b rs =>
      have same : b = a := by
        apply Decidable.byContradiction
        intro h
        have bad := agree _ (probe a b)
        simp [h] at bad
      subst b
      -- Grant the common head so the experiment reaches both tails.
      obtain ⟨ax, ux⟩ := List.nodup_cons.mp left
      obtain ⟨ay, uy⟩ := List.nodup_cons.mp right
      refine congrArg (List.cons a) (ih _ ux uy ?_)
      intro p special
      have h := agree (fun k => if k = a then none else p k) (by
        intro i j c hi hj
        split at hi
        · contradiction
        split at hj
        · contradiction
        exact special i j c hi hj)
      simp only [List.findSome?_cons] at h
      rwa [skipGrant p a ls ax, skipGrant p a rs ay] at h

/-- Each additional word consumes one bit of its parent. -/
theorem target_words_iff (n w : Nat) :
    max 1 ((n + 61) / 63) ≤ w ↔ 0 < w ∧ n + (w - 1) ≤ 64 * w := by
  omega

/-- Start with a root word. Adding word d+1 replaces terminal bit d by
    its children at the same position in the depth-first walk. -/
def targetBits : Nat → List Nat
  | 0 => List.range' 0 64
  | d + 1 => (targetBits d).flatMap fun i =>
      if i = d then List.range' (64 * (d + 1)) 64 else [i]

def targetFirst : Nat → Nat
  | 0 => 0
  | d + 1 => if d = targetFirst d then 64 * (d + 1) else targetFirst d

/-- Two runs suffice even when one word contains both links and actors. -/
private theorem targetRuns (d : Nat) :
    let b := targetFirst d
    d ≤ b ∧ b < 64 * (d + 1) ∧ targetBits d =
      List.range' b (64 * (d + 1) - b) ++ List.range' d (b - d) := by
  induction d with
  | zero => simp [targetFirst, targetBits]
  | succ d ih =>
    obtain ⟨lo, hi, runs⟩ := ih
    let expand := fun i => if i = d then List.range' (64 * (d + 1)) 64 else [i]
    have keep (s n : Nat) (later : d < s) :
        (List.range' s n).flatMap expand = List.range' s n := by
      induction n generalizing s with
      | zero => simp
      | succ n ih =>
        rw [List.range'_succ, List.flatMap_cons, ih _ (by omega)]
        simp [expand, Nat.ne_of_gt later]
    simp only [targetFirst, targetBits, runs]
    generalize targetFirst d = b at *
    split
    · subst b
      refine ⟨by omega, by omega, ?_⟩
      simp only [Nat.sub_self, List.range'_zero, List.append_nil]
      rw [show 64 * (d + 1) - d = (64 * (d + 1) - (d + 1)) + 1 by omega,
        List.range'_succ (s := d), List.flatMap_cons, keep _ _ (by omega)]
      simp [show 64 * (d + 1 + 1) - 64 * (d + 1) = 64 by omega]
    · refine ⟨by omega, by omega, ?_⟩
      rw [show b - d = b - (d + 1) + 1 by omega,
        List.range'_succ (s := d), List.flatMap_append,
        keep _ _ (by omega), List.flatMap_cons, keep _ _ (by omega), ← List.append_assoc]
      have join := List.range'_append (s := b) (m := 64 * (d + 1) - b) (n := 64) (step := 1)
      rw [show b + 1 * (64 * (d + 1) - b) = 64 * (d + 1) by omega,
        show 64 * (d + 1) - b + 64 = 64 * (d + 1 + 1) - b by omega] at join
      simp [join]

/-- Encoding by one wrap gives exactly the declaration rank visited by the walk. -/
theorem target_rank (d i : Nat) (valid : i < 63 * (d + 1) + 1) :
    let b := targetFirst d
    let slots := 63 * (d + 1) + 1
    let p := if b + i < 64 * (d + 1) then b + i else b + i - slots
    (targetBits d)[i]? = some p ∧ d ≤ p ∧ p < 64 * (d + 1) ∧
      (if p < b then p + slots - b else p - b) = i := by
  obtain ⟨lo, hi, runs⟩ := targetRuns d
  dsimp only
  rw [runs]
  split
  · rw [List.getElem?_append_left (by simp; omega), List.getElem?_range' (by omega)]
    simp only [Nat.one_mul, true_and]
    split <;> omega
  · rw [List.getElem?_append_right (by simp; omega), List.length_range',
      List.getElem?_range' (by omega)]
    simp only [Nat.one_mul, Option.some.injEq]
    split <;> omega

/-- A room starts with a single leaf. Every word replaces one leaf by
    64 children. In a nontrivial room the first leaf is one plus the
    first terminal bit in the target layout. -/
theorem seat_storage (n : Nat) (size : 0 < n ∧ n < 2 ^ 32) :
    let w := (n + 61) / 63
    (∀ u, w ≤ u ↔ n ≤ 63 * u + 1) ∧ (w = 0 ↔ n = 1) ∧
    64 * w < 64 ^ 6 ∧ ∀ d, w = d + 1 → targetFirst d + 1 < 2 ^ 32 := by
  dsimp only
  refine ⟨by omega, by omega, by omega, ?_⟩
  intro d words
  have level (k : Nat) : ∃ h, 63 * (targetFirst k + 1) + 1 = 64 ^ h := by
    induction k with
    | zero => exact ⟨1, rfl⟩
    | succ k ih =>
      obtain ⟨h, eq⟩ := ih
      rw [targetFirst]
      split
      · refine ⟨h + 1, ?_⟩
        rw [Nat.pow_succ, ← eq]
        omega
      · exact ⟨h, eq⟩
  obtain ⟨h, eq⟩ := level d
  have bound := (targetRuns d).2.1
  by_cases short : h ≤ 6
  · have := Nat.pow_le_pow_right (by decide : 0 < 64) short
    omega
  · have := Nat.pow_le_pow_right (by decide : 0 < 64) (show 7 ≤ h by omega)
    omega

/-- A parent needs no change exactly when another child is still
    available. This single test works for either direction of a flip. -/
theorem seat_flip_iff {w : Nat} (old : BitVec w) (i : Nat) (hi : i < w) :
    let mask := 1#w <<< i
    let next := old ^^^ mask
    (next = BitVec.allOnes w ↔ old = BitVec.allOnes w) ↔
      next ||| mask ≠ BitVec.allOnes w := by
  let mask := 1#w <<< i
  let next := old ^^^ mask
  have bit : mask.getLsbD i = true := by simp [mask, hi]
  have masked : next ||| mask = if old.getLsbD i then old else next := by
    apply BitVec.eq_of_getLsbD_eq
    intro j hj
    by_cases eq : j = i
    · subst j
      split <;> simp_all [next]
    · have off : mask.getLsbD j = false := by
        simp [mask, hj, Nat.sub_eq_zero_iff_le]
        omega
      split <;> simp [next, off]
  have cannot (v : BitVec w) (zero : v.getLsbD i = false) : v ≠ BitVec.allOnes w := by
    intro full
    simp [full, hi] at zero
  change (next = _ ↔ old = _) ↔ next ||| mask ≠ _
  cases h : old.getLsbD i with
  | false => simp [masked, h, cannot old h]
  | true =>
    have zero : next.getLsbD i = false := by rw [BitVec.getLsbD_xor, h, bit]; rfl
    simp [masked, h, cannot next zero]

/-- Expand bit d into one word. The parent only tests whether that
    word has a clear bit. Descend into it only if its parent bit wins. -/
def firstClear : Nat → (Nat → Bool) → Option Nat
  | 0, clear => (List.range' 0 64).find? clear
  | d + 1, clear =>
    let children := fun i => if i = d then List.range' (64 * (d + 1)) 64 else [i]
    let pick := fun i => (children i).find? clear
    (firstClear d fun i => (pick i).isSome).bind pick

private theorem firstClear_eq (d : Nat) (clear : Nat → Bool) :
    firstClear d clear = (targetBits d).find? clear := by
  have bind (xs : List Nat) (pick : Nat → Option Nat) :
      (xs.find? fun i => (pick i).isSome).bind pick = xs.findSome? pick := by
    induction xs with
    | nil => rfl
    | cons i xs ih =>
      cases e : pick i <;> simp [List.find?, List.findSome?, e, ih]
  induction d generalizing clear with
  | zero => rfl
  | succ d ih => rw [firstClear, ih, bind, targetBits, List.find?_flatMap]

def seatRank (d p : Nat) : Nat :=
  let b := targetFirst d
  if p < b then p + (63 * (d + 1) + 1) - b else p - b

/-- Clear bits beyond the real prefix are harmless precisely when
    a real position wins first. An empty search must rule out all padding. -/
theorem seat_path_iff (free : Nat → Bool) (n d : Nat) (fits : n ≤ 63 * (d + 1) + 1) :
    (firstClear d (free ∘ seatRank d)).map (seatRank d) = (List.range n).find? free ↔
      (∃ i, i < n ∧ free i) ∨ ∀ i, n ≤ i → i < 63 * (d + 1) + 1 → free i = false := by
  have order : (targetBits d).map (seatRank d) = List.range (63 * (d + 1) + 1) := by
    apply List.ext_getElem?
    intro i
    by_cases valid : i < 63 * (d + 1) + 1
    · obtain ⟨lookup, _, _, rank⟩ := target_rank d i valid
      rw [List.getElem?_map, lookup, List.getElem?_range valid]
      exact congrArg some rank
    · obtain ⟨lo, hi, runs⟩ := targetRuns d
      rw [List.getElem?_eq_none (by simp [runs]; omega), List.getElem?_eq_none (by simp; omega)]
  rw [firstClear_eq, ← List.find?_map, order]
  cases e : (List.range n).find? free with
  | none =>
    rw [List.find?_range_eq_none] at e ⊢
    simp at e ⊢
    constructor
    · exact fun all => .inr fun i _ lt => all i lt
    · rintro (⟨i, lt, yes⟩ | pad) j hj
      · exact (Bool.false_ne_true ((e i lt).symm.trans yes)).elim
      · exact if small : j < n then e j small else pad j (Nat.le_of_not_lt small) hj
  | some i =>
    rw [List.find?_range_eq_some, List.mem_range] at e ⊢
    obtain ⟨yes, lt, prior⟩ := e
    exact iff_of_true ⟨yes, Nat.lt_of_lt_of_le lt fits, prior⟩ (.inl ⟨i, lt, yes⟩)

/-- A single check can represent all departures for every permission rule
    exactly when every lost actor is the one named, with its old tag. -/
theorem leave_iff {Tag : Type} (lost : Nat → Prop) (prior : Nat → Tag)
    (i : Nat) (saved : Tag) :
    (∀ permit : Nat → Tag → Prop,
      (∀ j, lost j → permit j (prior j)) ↔ (lost i → permit i saved)) ↔
    ∀ j, lost j → j = i ∧ saved = prior j := by
  constructor
  · intro same
    exact (same (fun j t => j = i ∧ saved = t)).mpr (fun _ => ⟨rfl, rfl⟩)
  · intro exactLoss permit
    constructor
    · intro all gone
      rw [(exactLoss i gone).2]
      exact all i gone
    · intro one j gone
      obtain ⟨rfl, eq⟩ := exactLoss j gone
      rw [← eq]
      exact one gone

/-- In a fixed view with actor-local visibility, replacing one row leaves
    only the previous identity of that actor to remember on a loss. -/
theorem leave_step_iff {Row Tag : Type} (before after : Nat → Row)
    (shown : Nat → Row → Prop) (tag : Row → Tag) (i : Nat) (saved : Tag)
    (keep : ∀ j, j ≠ i → before j = after j) :
    (∀ permit : Nat → Tag → Prop,
      (∀ j, shown j (before j) ∧ ¬shown j (after j) → permit j (tag (before j))) ↔
      (shown i (before i) ∧ ¬shown i (after i) → permit i saved)) ↔
    (shown i (before i) ∧ ¬shown i (after i) → saved = tag (before i)) := by
  refine (leave_iff (fun j => shown j (before j) ∧ ¬shown j (after j))
    (fun j => tag (before j)) i saved).trans ?_
  constructor
  · exact fun all gone => (all i gone).2
  · intro correct j gone
    by_cases same : j = i
    · subst j
      exact ⟨rfl, correct gone⟩
    · obtain ⟨old, absent⟩ := gone
      rw [keep j same] at old
      exact (absent old).elim

/-- Outstanding positions in one circular array have distinct indices. -/
def Separate (r n cap : Nat) : Prop :=
  ∀ i j, r ≤ i → i < j → j < r + n → i % cap ≠ j % cap

theorem ticket_iff (r n cap : Nat) (positive : 0 < cap) :
    Separate r n cap ↔ n ≤ cap := by
  constructor
  · intro h
    apply Nat.le_of_not_gt
    intro hn
    exact h r (r + cap) (by omega) (by omega) (by omega) (Nat.add_mod_right r cap).symm
  · intro bound i j start lt stop same
    obtain ⟨a, b, e⟩ := Nat.mod_eq_mod_iff.mp same
    by_cases order : a ≤ b
    · have := Nat.mul_le_mul_right cap order
      omega
    · have ha : b + 1 ≤ a := by omega
      have h := Nat.mul_le_mul_right cap ha
      rw [Nat.succ_mul] at h
      omega

/-- Among retained records, the one after the newest in the ring is the
    only one whose preceding image expires on this turn. -/
theorem undo_boundary_iff {start now history : Nat} (begun : start ≤ now)
    (live : now < start + history) :
    start % history = (now + 1) % history ↔ now + 1 = start + history := by
  constructor
  · intro equal
    apply Nat.le_antisymm (by omega)
    apply Nat.le_of_not_gt
    intro earlier
    have distinct := (ticket_iff start history history (by omega)).mpr (Nat.le_refl _)
    exact distinct start (now + 1) (by omega) (by omega) earlier equal
  · intro bound
    rw [bound, Nat.add_mod_right]

/-- A value installed at q and displaced at u survives both directions
    of replay. No later write through now can take the backward link at u
    while the forward record at q is readable. -/
theorem row_retained {q u now history : Nat} (positive : 0 < q)
    (later : q < u) (saved : u ≤ now) (live : now < q + history) :
    1 < history ∧ ∀ p, u < p → p ≤ now →
      (u - 2) % history ≠ (p - 1) % history := by
  refine ⟨by omega, ?_⟩
  intro p after done
  rw [show p - 1 = p - 2 + 1 by omega]
  intro same
  have := (undo_boundary_iff (by omega) (by omega)).mp same
  omega

/-- In a stationary room, every replayed roster must be retained and
    its memberships must still be live. Full identities never return after
    departure. The roster immediately before the last departure already
    names the departing member, so replay may start with that removal. -/
theorem replay_window_iff {M : Type} (live : Nat → M → Prop)
    (q head history last : Nat)
    (fresh : ∀ i m, i < head → live i m → live head m → live (i + 1) m)
    (loss : last = 0 ∨ (last < head ∧ ∃ m, live last m ∧ ¬live (last + 1) m))
    (grow : ∀ i, last < i → i < head → ∀ m, live i m → live (i + 1) m) :
    (∀ i, q < i → i ≤ head → head < i + history ∧ ∀ m, live i m → live head m) ↔
    max (head - history) last ≤ q := by
  constructor
  · intro safe
    have fits : head ≤ q + history := by
      by_cases h : q < head
      · have := (safe (q + 1) (by omega) h).1
        omega
      · omega
    by_cases due : q < last
    · rcases loss with zero | ⟨before, m, seen, gone⟩
      · omega
      · exact (gone (fresh last m before seen ((safe last due (by omega)).2 m seen))).elim
    · omega
  · intro ok i after bound
    have past : last < i := by omega
    refine ⟨by omega, ?_⟩
    intro m seen
    have stays (n : Nat) (lo : i ≤ n) (hi : n ≤ head) : live n m := by
      induction lo with
      | refl => exact seen
      | @step n hn ih => exact grow n (Nat.lt_of_lt_of_le past hn) hi m (ih (by omega))
    exact stays head bound (Nat.le_refl _)

/-- Observed, answered and published positions divide the live interval into
    replies and requests. Moving the answer boundary needs no new ticket. -/
theorem ticket_space (r a p parked ordinary retire d s : Nat)
    (seen : r ≤ a) (ready : a ≤ p) (positive : 0 < d)
    (conserved : (p - a) + (a - r) + parked = ordinary + retire)
    (op : ordinary ≤ d) (rp : retire ≤ s) :
    Separate r (p - r) (d + s) := (ticket_iff _ _ _ (by omega)).mpr (by omega)

/-- Two proposed orders of a given bag of live charges. An ordinary
    exchange can overlap the retirement of its slot, in that order only. -/
def PreservesOrder {I Slot Label : Type} (slot : I → Slot)
    (ordinary : I → Prop) (label : I → Label) : Prop :=
  let before := fun i j => slot i = slot j → ordinary i ∧ ¬ordinary j
  ∀ xs ys : List I, xs.Pairwise before → ys.Pairwise before →
    xs.Perm ys → xs.map label = ys.map label → xs = ys

/-- At a fixed assignment, a label can merge charges exactly within
    one slot. Even a reader given the whole bag must separate slots. -/
theorem ticket_labels_iff {I Slot Label : Type} (slot : I → Slot)
    (ordinary : I → Prop) (label : I → Label) :
    PreservesOrder slot ordinary label ↔ ∀ i j, label i = label j → slot i = slot j := by
  constructor
  · intro keep i j same
    apply Classical.byContradiction
    intro diff
    have eq := keep [i, j] [j, i] (by simp [diff]) (by simp [Ne.symm diff])
      (List.Perm.swap j i []) (by simp [same])
    exact diff (congrArg slot (List.cons.inj eq).1)
  · intro separate
    unfold PreservesOrder
    intro before xs
    induction xs with
    | nil => exact fun ys _ _ h _ => h.symm.eq_nil.symm
    | cons i xs ih =>
      rintro (_ | ⟨j, ys⟩) a b perm tags
      · simp at tags
      rw [List.map_cons, List.map_cons, List.cons.injEq] at tags
      have same := separate i j tags.1
      have eq : i = j := by
        apply Classical.byContradiction
        intro diff
        have hx : j ∈ xs := (List.mem_cons.mp (perm.mem_iff.mpr List.mem_cons_self)).resolve_left (Ne.symm diff)
        have hy : i ∈ ys := (List.mem_cons.mp (perm.mem_iff.mp List.mem_cons_self)).resolve_left diff
        exact ((List.pairwise_cons.mp a).1 j hx same).2 ((List.pairwise_cons.mp b).1 i hy same.symm).1
      subst j
      exact congrArg (i :: ·) (ih ys (List.pairwise_cons.mp a).2 (List.pairwise_cons.mp b).2
        (List.Perm.cons_inv perm) tags.2)

/-- It suffices to test two assignments. Exchange i can belong to slot i
    or the following slot, while each retirement has a permanent slot. -/
theorem ticket_capacity_iff {d s m : Nat} (fit : d ≤ s) (move : 1 < s) :
    let slot := fun (rotate : Bool) (i : Fin (d + s)) =>
      if h : i.val < d then
        if rotate then
          if last : i.val + 1 = s then (⟨0, by omega⟩ : Fin s)
          else ⟨i.val + 1, by omega⟩
        else ⟨i.val, Nat.lt_of_lt_of_le h fit⟩
      else ⟨i.val - d, by omega⟩
    (∃ label : Fin (d + s) → Fin m, ∀ rotate : Bool,
      PreservesOrder (slot rotate) (fun i => i.val < d) label) ↔ d + s ≤ m := by
  intro slot
  simp only [ticket_labels_iff]
  constructor
  · rintro ⟨label, keep⟩
    have inj : Function.Injective label := by
      intro i j eq
      have base := congrArg Fin.val (keep false i j eq)
      have next := congrArg Fin.val (keep true i j eq)
      apply Fin.ext
      by_cases hi : i.val < d <;> by_cases hj : j.val < d <;>
        simp [slot, hi, hj] at base next <;> first | omega | split at next <;> dsimp at next <;> omega
    have unique : ((List.finRange (d + s)).map label).Nodup := by
      apply List.pairwise_map.mpr
      exact (List.nodup_finRange (d + s)).imp fun diff eq => diff (inj eq)
    have sub : (List.finRange (d + s)).map label ⊆ List.finRange m := fun v _ => List.mem_finRange v
    simpa using unique.length_le_of_subset sub
  · intro enough
    exact ⟨Fin.castLE enough, fun r _ _ h => congrArg (slot r) (Fin.ext (congrArg (@Fin.val m) h))⟩

/-- Final publication count after stopping one origin. The indices count
    publications, unretired grants, unresolved claims and the final position.
    Unobserved claims may independently succeed or fail. An early retirement
    pays for both outcomes, so its later result has no further effect. -/
inductive Drain : Nat → Nat → Nat → Nat → Prop where
  | done (p) : Drain p 0 0 p
  | retire {p g u n} : Drain (p+1) g u n → Drain p (g+1) u n
  | early {p g u n} : Drain (p+1) g u n → Drain p g (u+1) n
  | grant {p g u n} : Drain p (g+1) u n → Drain p g (u+1) n
  | refuse {p g u n} : Drain p g u n → Drain p g (u+1) n

theorem drain_iff {p g u n : Nat} :
    Drain p g u n ↔ p + g ≤ n ∧ n ≤ p + g + u := by
  constructor
  · intro h
    induction h <;> omega
  · intro h
    induction u generalizing p with
    | zero =>
      induction g generalizing p with
      | zero =>
        have : n = p := by omega
        subst n
        exact .done p
      | succ g ih => exact .retire (ih (by omega))
    | succ u ih =>
      by_cases low : n = p + g
      · exact .refuse (ih (by omega))
      · exact .early (ih (by omega))

/-- A command needs one position. A claim must also fund its own retirement.
    Between the two thresholds, only a refusal can make the demand fit. -/
theorem admission (p g u cost limit : Nat) :
    (p + g + u + cost ≤ limit ↔ ∀ n, Drain p g u n → n + cost ≤ limit) ∧
    (limit < p + g + cost ↔ ∀ n, Drain p g u n → limit < n + cost) := by
  have low : Drain p g u (p+g) := drain_iff.mpr (by omega)
  have high : Drain p g u (p+g+u) := drain_iff.mpr (by omega)
  refine ⟨⟨?_, fun h => h _ high⟩, ⟨?_, fun h => h _ low⟩⟩
  all_goals
    intro h n d
    have := drain_iff.mp d
    omega

/-- While x stays ready, each other offer takes the head. Cancellations
    filter the tail. Retries and new arrivals join at the back. -/
inductive Bypass (x : Nat) : List Nat → Nat → Prop where
  | stop {q} : x ∈ q → Bypass x q 0
  | offer {y : Nat} {q arrivals : List Nat} {keep : Nat → Bool} {n : Nat} :
      y ≠ x → x ∈ q → keep x = true →
      Bypass x (q.filter keep ++ arrivals) n → Bypass x (y :: q) (n+1)

private theorem filter_rank {x : Nat} {keep : Nat → Bool} (live : keep x = true)
    (q : List Nat) : (q.filter keep).idxOf x ≤ q.idxOf x := by
  induction q with
  | nil => simp
  | cons y q ih =>
    by_cases h : y = x
    · subst y
      simp [live]
    · cases e : keep y <;> simp [e, List.idxOf_cons, h] <;> omega

theorem bypass_iff {x n : Nat} {q : List Nat} (live : x ∈ q) :
    Bypass x q n ↔ n ≤ q.idxOf x := by
  constructor
  · intro h
    clear live
    induction h with
    | stop => exact Nat.zero_le _
    | @offer y tail arrivals keep m other mem kept _ ih =>
      have stays : x ∈ tail.filter keep := List.mem_filter.mpr ⟨mem, kept⟩
      rw [List.idxOf_append, ite_eq_left stays] at ih
      simp [List.idxOf_cons, other]
      exact Nat.le_trans ih (filter_rank kept tail)
  · induction q generalizing n with
    | nil => simp at live
    | cons y tail ih =>
      cases n with
      | zero => exact fun _ => .stop live
      | succ n =>
        intro bound
        by_cases other : y = x
        · simp [other] at bound
        have mem : x ∈ tail := by simpa [Ne.symm other] using live
        simp [List.idxOf_cons, other] at bound
        refine .offer (arrivals := []) (keep := fun _ => true) other mem rfl ?_
        rw [List.append_nil, List.filter_eq_self.mpr (fun _ _ => rfl)]
        exact ih mem bound

theorem offer_bound {x n depth : Nat} {q : List Nat} (live : x ∈ q)
    (capacity : q.length ≤ depth) (wait : Bypass x q n) : n < depth :=
  Nat.lt_of_le_of_lt ((bypass_iff live).mp wait)
    (Nat.lt_of_lt_of_le (List.idxOf_lt_length_of_mem live) capacity)

/-- A bulk wake makes a stalled answer due. Each further change of label
    before its turn needs another refusal ahead of it. Comparing its old
    mark with the current label works exactly when no block of depth + 1
    consecutive labels repeats a value. -/
def WakeLabels {α : Type} (depth : Nat) (label : Nat → α) : Prop :=
  ∀ (x : Nat) (q : List Nat) (offers changes start : Nat),
    q.Nodup → x ∈ q → q.length ≤ depth → Bypass x q offers → changes ≤ offers →
    label start ≠ label (start + changes + 1)

theorem wake_labels_iff {α : Type} (depth : Nat) (label : Nat → α) :
    WakeLabels depth label ↔ ∀ i j, i < j → j ≤ i + depth → label i ≠ label j := by
  constructor
  · intro safe i j lt le
    -- Stall everyone, then recheck after every refusal before the tail.
    let k := j - i - 1
    let q := List.range k ++ [k]
    have live : k ∈ q := by simp [q]
    have trace : Bypass k q k := (bypass_iff live).mpr (by simp [q, List.idxOf_append])
    have short : q.length ≤ depth := by simp [q, k]; omega
    have unique : q.Nodup := by
      rw [show q = List.range (k + 1) by exact List.range_succ.symm]
      exact List.nodup_range
    have h := safe k q k k i unique live short trace (Nat.le_refl _)
    rwa [show i + k + 1 = j by unfold k; omega] at h
  · intro distinct x q offers changes start _ live capacity wait count
    have := offer_bound live capacity wait
    exact distinct _ _ (by omega) (by omega)

/-- A cycle of depth + 1 labels attains the bound. -/
theorem wake_cycle (depth : Nat) : WakeLabels depth (fun i => i % (depth + 1)) := by
  apply (wake_labels_iff _ _).mpr
  intro i j lt le
  let k := j - i
  have small : k < depth + 1 := by unfold k; omega
  have positive : 0 < k := by unfold k; omega
  have bound : i % (depth + 1) < depth + 1 := Nat.mod_lt i (Nat.succ_pos depth)
  change i % (depth + 1) ≠ j % (depth + 1)
  rw [show j = i + k by unfold k; omega, Nat.add_mod, Nat.mod_eq_of_lt small]
  by_cases h : i % (depth + 1) + k < depth + 1
  · rw [Nat.mod_eq_of_lt h]; omega
  · rw [Nat.mod_eq_sub_mod (Nat.le_of_not_lt h), Nat.mod_eq_of_lt (show
        i % (depth + 1) + k - (depth + 1) < depth + 1 by omega)]
    omega

/-- On one queue of distinct credits, two candidate prefixes of replies
    still owed a turn agree on readiness after every possible withdrawal
    exactly when their last credits agree. The empty prefix has no credit. -/
theorem pass_iff (due extra : List Nat) (unique : (due ++ extra).Nodup) :
    (∀ live : Nat → Bool, due.any live = (due ++ extra).any live) ↔
    due.getLast? = (due ++ extra).getLast? := by
  cases last : extra.getLast? with
  | none =>
    have := List.getLast?_eq_none_iff.mp last
    simp [this]
  | some x =>
    have member := List.mem_of_getLast? last
    have fresh : x ∉ due := fun h => (List.nodup_append.mp unique).2.2 x h x member rfl
    have endpoint : (due ++ extra).getLast? = some x := by simp [last]
    constructor
    · intro same
      have present : (due ++ extra).any (· == x) = true := by
        exact List.any_eq_true.mpr ⟨x, List.mem_append_right due member, by simp⟩
      rw [← same] at present
      simp [fresh] at present
    · intro eq
      exact (fresh (List.mem_of_getLast? (eq.trans endpoint))).elim

/-- Count offers while all n replies stall and no other work arrives.
    With cross set, continue past a wait already due when service ends.
    Only the original timer can expire. A fresh interval starts after service. -/
inductive RefusalRun (n : Nat) (cross : Bool) : Bool → Nat → Nat → Prop where
  | stop {armed due} : RefusalRun n cross armed due 0
  | offer {armed due k} :
      RefusalRun n cross armed due k → RefusalRun n cross armed (due + 1) (k + 1)
  | expire {due k} : 0 < n → 0 < due + cross.toNat →
      RefusalRun n cross false (n - 1) k → RefusalRun n cross true due (k + 1)

/-- Expiry just before the last turn permits due + n - 1 offers before
    the first wait. Expiry during that turn permits due + n through
    the already due wait. Both bounds are tight and cover every prefix. -/
theorem refusal_run_iff (n due offers : Nat) (cross armed : Bool) :
    RefusalRun n cross armed due offers ↔
      offers ≤ due ∨ armed = true ∧ 0 < due + cross.toNat ∧ offers < due + n + cross.toNat := by
  have bit : cross.toNat ≤ 1 := by cases cross <;> decide
  constructor
  · intro trace
    induction trace with
    | stop => exact .inl (Nat.zero_le _)
    | offer _ ih =>
      rcases ih with h | ⟨h, _, bound⟩
      · exact .inl (by omega)
      · exact .inr ⟨h, by omega, by omega⟩
    | expire _ allowed _ ih =>
      simp at ih
      exact .inr ⟨rfl, allowed, by omega⟩
  · induction offers generalizing due armed with
    | zero => exact fun _ => .stop
    | succ k ih =>
      intro h
      rcases h with plain | ⟨rfl, allowed, bound⟩
      · cases due with
        | zero => omega
        | succ due => exact .offer (ih _ _ (.inl (by omega)))
      · by_cases fits : k < n
        · exact .expire (by omega) allowed (ih _ _ (.inl (by omega)))
        · cases due with
          | zero => omega
          | succ due => exact .offer (ih _ _ (.inr ⟨rfl, by omega, by omega⟩))

/-- A batch of origins raises the union of their signal bits. -/
def signals {Origin Bit : Type} (mark : Origin → Bit → Prop)
    (batch : Origin → Prop) (b : Bit) : Prop := ∃ i, batch i ∧ mark i b

/-- Starting at i distinguishes all origins from all except i. Thus a union
    summary that identifies every batch needs a private bit for each origin. -/
theorem signals_iff {Origin Bit : Type} (mark : Origin → Bit → Prop) :
    (∀ x y, (∀ b, signals mark x b ↔ signals mark y b) → ∀ i, x i ↔ y i) ↔
    ∀ i, ∃ b, mark i b ∧ ∀ j, mark j b → j = i := by
  constructor
  · intro exactBatch i
    apply Classical.byContradiction
    intro missing
    have same : ∀ b, signals mark (fun _ => True) b ↔ signals mark (· ≠ i) b := by
      intro b
      constructor
      · rintro ⟨j, _, raised⟩
        by_cases eq : j = i
        · subst j
          apply Classical.byContradiction
          intro alone
          exact missing ⟨b, raised, fun k h => by
            apply Classical.byContradiction
            intro other
            exact alone ⟨k, other, h⟩⟩
        · exact ⟨j, eq, raised⟩
      · rintro ⟨j, _, h⟩
        exact ⟨j, trivial, h⟩
    exact (exactBatch _ _ same i).mp trivial rfl
  · intro unique x y same i
    obtain ⟨b, raised, only⟩ := unique i
    have readBit (z : Origin → Prop) : signals mark z b ↔ z i := by
      constructor
      · rintro ⟨j, member, h⟩
        exact only j h ▸ member
      · exact fun h => ⟨i, h, raised⟩
    exact (readBit x).symm.trans ((same b).trans (readBit y))

/-- Order the publisher's position store and signal against the owner's
    clear and final position check. Every interleaving exposes the store to
    that check or leaves a later signal exactly under these two local orders. -/
theorem arrival_order_iff (storeFirst clearFirst : Bool) :
    (∀ store signal clear check : Nat,
      (if storeFirst then store < signal else signal < store) →
      (if clearFirst then clear < check else check < clear) →
      signal ≠ clear → store < check ∨ clear < signal) ↔
    storeFirst = true ∧ clearFirst = true := by
  constructor
  · intro safe
    cases storeFirst <;> cases clearFirst
    · exact absurd (safe 3 0 2 1 (by decide) (by decide) (by decide)) (by decide)
    · exact absurd (safe 3 0 1 2 (by decide) (by decide) (by decide)) (by decide)
    · exact absurd (safe 1 2 3 0 (by decide) (by decide) (by decide)) (by decide)
    · exact ⟨rfl, rfl⟩
  · rintro ⟨rfl, rfl⟩ store signal clear check publish reset distinct
    simp only [ite_true] at publish reset
    omega

end Urex.Room
