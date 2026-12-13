/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.Room

/-- A requirement or preference may branch on each typed reply. -/
inductive Query (K : Type) (Q A : K → Type) (V : Type) where
  | done (result : V)
  | ask (i : K) (q : Q i) (resume : A i → Query K Q A V)

section

variable {K V : Type} {Q A : K → Type} (answer : ∀ i, Q i → A i)

def interpret : Query K Q A V → V × List K
  | .done b => (b, [])
  | .ask i q k =>
    let rest := interpret (k (answer i q))
    (rest.1, i :: rest.2)

variable {H E : Type}

/-- Each site can give its own reply. Forwarding and resumption both consume it. -/
def handleQuery (resolve : H → ∀ i, Option (Q i → A i)) (missing : V) :
    List H → Query K Q A V → V
  | _, .done b => b
  | [], .ask .. => missing
  | h :: hs, .ask i q k =>
    handleQuery resolve missing hs (match resolve h i with
      | some f => k (f q)
      | none => .ask i q k)

/-- Selecting a site commutes with every finite history exactly when each
    transition preserves membership in the set of handlers for the operation. -/
theorem binding_iff (accepts : H → Bool) (step : H → E → H) :
    (∀ (hs : List H) (es : List E),
      (hs.map (fun h => es.foldl step h)).find? accepts =
        (hs.find? accepts).map (fun h => es.foldl step h)) ↔
    ∀ h e, accepts (step h e) = accepts h := by
  constructor
  · intro eq h e
    have one := eq [h] [e]
    cases x : accepts (step h e) <;> cases y : accepts h <;>
      simp [List.find?, x, y] at one ⊢
  · intro fixed hs es
    have stable (h : H) : accepts (es.foldl step h) = accepts h := by
      induction es generalizing h with
      | nil => rfl
      | cons e es ih => rw [List.foldl_cons, ih, fixed]
    induction hs with
    | nil => rfl
    | cons h hs ih => cases x : accepts h <;> simp [List.find?, stable, x, ih]

variable (resolve : H → ∀ i, Option (Q i → A i)) (i : K) (q : Q i) (missing : A i)

private theorem primitive (hs : List H) :
    handleQuery resolve missing hs (.ask i q .done) =
      (((hs.find? fun h => (resolve h i).isSome).bind (fun h => resolve h i)).map
        (fun f => f q)).getD missing := by
  induction hs with
  | nil => rfl
  | cons h hs ih => cases x : resolve h i <;> simp [handleQuery, List.find?, x, ih]

/-- A single operation can bind the first matching site before any changes.
    Its reply is computed after the changes, even if other sites disagree. -/
theorem bound_operation (step : H → E → H)
    (fixed : ∀ h e, (resolve (step h e) i).isSome = (resolve h i).isSome)
    (hs : List H) (es : List E) :
    handleQuery resolve missing (hs.map (fun h => es.foldl step h)) (.ask i q .done) =
      (((hs.find? fun h => (resolve h i).isSome).bind
        (fun h => resolve (es.foldl step h) i)).map (fun f => f q)).getD missing := by
  rw [primitive, (binding_iff (fun h => (resolve h i).isSome) step).mpr fixed hs es]
  cases hs.find? (fun h => (resolve h i).isSome) <;> rfl

def shallow [DecidableEq K] (missing : V) : List K → Query K Q A V → V :=
  handleQuery (fun h i => if i = h then some (answer i) else none) missing

/-- With coherent replies a successful program needs precisely a subsequence
    of clauses for its realized trace, including repeated operations. -/
theorem shallow_test_iff [DecidableEq K] (handlers : List K) (p : Query K Q A V)
    (test : V → Prop) (missing : V) (fails : ¬ test missing) :
    test (shallow answer missing handlers p) ↔
      test (interpret answer p).1 ∧ (interpret answer p).2.Sublist handlers := by
  unfold shallow
  induction handlers generalizing p with
  | nil => cases p <;> simp [handleQuery, interpret, fails]
  | cons h hs ih =>
    cases p with
    | done b => simp [handleQuery, interpret]
    | ask i q k =>
      by_cases e : i = h
      · subst h
        simp [handleQuery, interpret, ih, List.cons_sublist_cons]
      · simp [handleQuery, e, ih, interpret, List.sublist_cons_iff]

theorem shallow_grant_iff [DecidableEq K] (handlers : List K) (p : Query K Q A Bool) :
    shallow answer false handlers p = true ↔
      (interpret answer p).1 = true ∧ (interpret answer p).2.Sublist handlers :=
  shallow_test_iff answer handlers p (· = true) false (by decide)

theorem shallow_cost_iff [DecidableEq K] (handlers : List K) (p : Query K Q A Nat)
    (limit top : Nat) (bound : limit ≤ top) :
    shallow answer top handlers p < limit ↔
      (interpret answer p).1 < limit ∧ (interpret answer p).2.Sublist handlers :=
  shallow_test_iff answer handlers p (· < limit) top (Nat.not_lt.mpr bound)

end

variable {R : Type}

/-- Search one class of rooms in default order. Denial has no cost. -/
def prefer (best : Option (R × Nat)) (r : R) (cost : Option Nat) : Option (R × Nat) :=
  match best, cost with
  | _, none => best
  | none, some n => some (r, n)
  | some p, some n => if n < p.2 then some (r, n) else some p

def ranked (price : R → Option Nat) (best : Option (R × Nat)) : List R → Option (R × Nat)
  | [] => best
  | r :: rs => ranked price (prefer best r (price r)) rs

private theorem source_of_prefer {best : Option (R × Nat)} {r q : R} {cost : Option Nat} {n : Nat}
    (h : prefer best r cost = some (q, n)) :
    best = some (q, n) ∨ r = q ∧ cost = some n := by
  unfold prefer at h
  split at h
  · exact .inl h
  · simpa using h
  · split at h
    · right
      simpa using h
    · exact .inl h

private theorem replace {best : Option (R × Nat)} {r : R} {n : Nat}
    (better : ∀ q m, best = some (q, m) → n < m) :
    prefer best r (some n) = some (r, n) := by
  cases best with
  | none => rfl
  | some p => simp [prefer, better p.1 p.2 rfl]

private theorem keep (price : R → Option Nat) (r : R) (n : Nat) (rs : List R)
    (least : ∀ q ∈ rs, ∀ m, price q = some m → n ≤ m) :
    ranked price (some (r, n)) rs = some (r, n) := by
  induction rs with
  | nil => rfl
  | cons q qs ih =>
    have tail := ih (fun x hx => least x (List.mem_cons_of_mem q hx))
    cases h : price q with
    | none => simpa [ranked, prefer, h] using tail
    | some m => simpa [ranked, prefer, h, Nat.not_lt.mpr (least q (by simp) m h)] using tail

/-- A strict improvement beats every earlier grant. Later ties cannot dislodge it. -/
theorem ranked_choice (price : R → Option Nat) (before after : List R) (r : R) (n : Nat)
    (grant : price r = some n)
    (earlier : ∀ q ∈ before, ∀ m, price q = some m → n < m)
    (later : ∀ q ∈ after, ∀ m, price q = some m → n ≤ m) :
    ranked price none (before ++ r :: after) = some (r, n) := by
  suffices ∀ best, (∀ q m, best = some (q, m) → n < m) →
      ranked price best (before ++ r :: after) = some (r, n) from this none (by simp)
  induction before with
  | nil =>
    intro best better
    rw [List.nil_append, ranked, grant, replace better]
    exact keep price r n after later
  | cons x xs ih =>
    intro best better
    rw [List.cons_append, ranked]
    apply ih (fun q hq => earlier q (List.mem_cons_of_mem x hq))
    intro q m h
    rcases source_of_prefer h with old | ⟨rfl, fresh⟩
    · exact better q m old
    · exact earlier _ (by simp) m fresh

def CheckedThroughZero (price : R → Option Nat) (seen : R → Prop) : List R → Prop
  | [] => True
  | r :: rs => seen r ∧ (price r ≠ some 0 → CheckedThroughZero price seen rs)

private theorem excluded (price : R → Option Nat) (r : R) (deny : price r = none)
    (rs : List R) (best : Option (R × Nat)) (absent : ∀ n, best ≠ some (r, n)) :
    (ranked price best rs).map Prod.fst ≠ some r := by
  induction rs generalizing best with
  | nil =>
    cases best with
    | none => simp [ranked]
    | some p => simpa [ranked] using fun h : p.1 = r => absent p.2 (by rw [← h])
  | cons x xs ih =>
    rw [ranked]
    apply ih
    intro n h
    rcases source_of_prefer h with old | ⟨rfl, fresh⟩
    · exact absent n old
    · simp [deny] at fresh

/-- Even observing only the room identity, the first zero is the exact
    stopping boundary for independently variable grants and costs. -/
theorem ranked_prefix_iff (price : R → Option Nat) (seen : R → Prop) (rooms : List R) :
    (∀ other : R → Option Nat, (∀ r, seen r → other r = price r) →
      (ranked other none rooms).map Prod.fst = (ranked price none rooms).map Prod.fst) ↔
      CheckedThroughZero price seen rooms := by
  classical
  suffices ∀ best, (∀ q n, best = some (q, n) → seen q ∧ 0 < n) →
      ((∀ other : R → Option Nat, (∀ r, seen r → other r = price r) →
        (ranked other best rooms).map Prod.fst = (ranked price best rooms).map Prod.fst) ↔
        CheckedThroughZero price seen rooms) from this none (by simp)
  induction rooms with
  | nil => simp [ranked, CheckedThroughZero]
  | cons r rs ih =>
    intro best prior
    have zero (f : R → Option Nat) (h : f r = some 0) :
        ranked f best (r :: rs) = some (r, 0) := by
      rw [ranked, h, replace (fun q m e => (prior q m e).2)]
      exact keep f r 0 rs (by simp)
    have tail (known : seen r) (pos : price r ≠ some 0) :=
      ih (prefer best r (price r)) (by
        intro q n h
        rcases source_of_prefer h with old | ⟨rfl, fresh⟩
        · exact prior q n old
        · exact ⟨known, Nat.pos_of_ne_zero fun e => pos (e ▸ fresh)⟩)
    constructor
    · intro fixed
      have head : seen r := by
        apply Classical.byContradiction
        intro missing
        let vary := fun a q => if q = r then a else price q
        have same (a) := fixed (vary a) (by
          intro q known
          have ne : q ≠ r := fun eq => missing (eq ▸ known)
          simp [vary, ne])
        have eq := (same none).trans (same (some 0)).symm
        rw [zero (vary (some 0)) (by simp [vary])] at eq
        exact excluded (vary none) r (by simp [vary]) (r :: rs) best
          (fun n h => missing (prior r n h).1) eq
      refine ⟨head, fun pos => (tail head pos).mp ?_⟩
      intro other agree
      simpa only [ranked, agree r head] using fixed other agree
    · rintro ⟨head, rest⟩ other agree
      by_cases h : price r = some 0
      · rw [zero other ((agree r head).trans h), zero price h]
      · simpa only [ranked, agree r head] using (tail head h).mpr (rest h) other agree

/-- The first grant may win even at the maximum representable price. -/
def ceiling (top : Nat) : Option (R × Nat) → Nat
  | none => top
  | some p => min top p.2

/-- Each contribution passes only the unused part of the ceiling downstream. -/
def charge : Nat → List Nat → Nat
  | _, [] => 0
  | limit, x :: xs => if limit ≤ x then limit else x + charge (limit - x) xs

theorem charge_eq (limit : Nat) (xs : List Nat) : charge limit xs = min limit xs.sum := by
  induction xs generalizing limit with
  | nil => simp [charge]
  | cons x xs ih =>
    rw [charge, List.sum_cons]
    split
    · omega
    · rw [ih]
      omega

private theorem cap_step (top : Nat) (best : Option (R × Nat)) (r : R) (x : Nat) :
    prefer best r (some (min (ceiling top best) x)) = prefer best r (some (min top x)) := by
  cases best with
  | none => rfl
  | some p =>
    rw [ceiling]
    by_cases h : min top x < p.2
    · rw [show min (min top p.2) x = min top x by omega]
    · simp only [prefer, ite_eq_right h,
        ite_eq_right (show ¬ min (min top p.2) x < p.2 by omega)]

def limited (top : Nat) (terms : R → Option (List Nat)) (best : Option (R × Nat)) :
    List R → Option (R × Nat)
  | [] => best
  | r :: rs =>
    limited top terms (prefer best r ((terms r).map (charge (ceiling top best)))) rs

/-- Clipping within each chain preserves the full winner and its saturated price. -/
theorem limited_ranked (top : Nat) (terms : R → Option (List Nat)) (rooms : List R)
    (best : Option (R × Nat)) :
    limited top terms best rooms =
      ranked (fun r => (terms r).map fun xs => min top xs.sum) best rooms := by
  induction rooms generalizing best with
  | nil => rfl
  | cons r rs ih =>
    rw [limited, ranked, ih]
    cases h : terms r <;> simp [charge_eq, cap_step]

private theorem distinguishes {top a b : Nat} {best : Option (R × Nat)} {r fresh : R}
    (ne : r ≠ fresh) (lt : min (ceiling top best) a < min (ceiling top best) b) :
    (ranked (fun _ => some a) (prefer best r (some (min top a))) [fresh]).map Prod.fst ≠
    (ranked (fun _ => some a) (prefer best r (some (min top b))) [fresh]).map Prod.fst := by
  cases best with
  | none =>
    simp only [ceiling] at lt
    simp [ranked, prefer, show min top a = a by omega, show a < min top b by omega, ne]
  | some p =>
    simp only [ceiling] at lt
    by_cases h : min top b < p.2 <;>
      simp [ranked, prefer, h, show min top a = a by omega, show a < p.2 by omega,
        show a < min top b by omega, ne]

/-- Exactly the clipped price is observable through the identity of the final
    room. One distinct later room matching the cheaper quote separates any
    two different clipped prices, even when both would win immediately. -/
theorem cost_observation_iff (top : Nat) (best : Option (R × Nat)) (r fresh : R)
    (ne : r ≠ fresh) (a b : Nat) :
    (∀ price : R → Option Nat, ∀ rs : List R,
      (ranked price (prefer best r (some (min top a))) rs).map Prod.fst =
      (ranked price (prefer best r (some (min top b))) rs).map Prod.fst) ↔
    min (ceiling top best) a = min (ceiling top best) b := by
  constructor
  · intro same
    rcases Nat.lt_trichotomy (min (ceiling top best) a) (min (ceiling top best) b) with h | h | h
    · exact False.elim (distinguishes ne h (same _ _))
    · exact h
    · exact False.elim (distinguishes ne h (same _ _).symm)
  · intro eq price rs
    rw [← cap_step top best r a, ← cap_step top best r b, eq]

/-- With no suffix, only a strict improvement is observable. In particular,
    the first grant at the end of a class needs no price at all. -/
theorem final_price_iff (best : Option (R × Nat)) (r : R)
    (newRoom : ∀ p ∈ best, r ≠ p.1) (a b : Nat) :
    (prefer best r (some a)).map Prod.fst = (prefer best r (some b)).map Prod.fst ↔
      ∀ p ∈ best, (a < p.2 ↔ b < p.2) := by
  cases best with
  | none => simp [prefer]
  | some p =>
    have ne := newRoom p rfl
    by_cases ha : a < p.2 <;> by_cases hb : b < p.2 <;>
      simp [prefer, ha, hb, ne, Ne.symm ne]

end Urex.Room
