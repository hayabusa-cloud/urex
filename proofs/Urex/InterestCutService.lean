/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.InterestService

namespace Urex.Interest.Wire.CutService

abbrev Mask := Nat → Bool

/-- One target frame and the receipt-free actions leading to it. A mask
    bounds the peers that can take a receipt when that action could advance. -/
structure Segment where
  prepare : List Mask
  frame : Mask

def Segment.current (s : Segment) : Mask := s.prepare.headD s.frame

def Segment.rivals (s : Segment) (x : Nat) := s.prepare.any (fun p => p x) || s.frame x

def Segment.cost (s : Segment) (ahead : List Nat) :=
  s.prepare.length + 1 + ahead.countP s.rivals

/-- After the target's first receipt, every other slot precedes it. -/
def budget (peers ahead : List Nat) : List Segment → Nat
  | [] => 0
  | s :: ss => s.cost ahead + budget peers peers ss

structure State where
  ahead : List Nat
  behind : List Nat
  work : List Segment

private def serveBehind (p : Mask) (behind : List Nat) :=
  match behind.find? p with
  | none => behind
  | some w => Service.grant behind w

/-- Scan the physical order ahead, target, behind. On a local action the scan
    continues into the suffix and may give that sweep's receipt to a peer. -/
def sweep (q : State) (active : Bool) (p : Mask) : State :=
  match q.work with
  | [] => q
  | s :: ss =>
    match q.ahead.find? p with
    | some w => {q with ahead := q.ahead.erase w, behind := q.behind ++ [w]}
    | none =>
      if active then
        match s.prepare with
        | [] => ⟨q.ahead ++ q.behind, [], ss⟩
        | _ :: rest => ⟨q.ahead, serveBehind p q.behind, ⟨rest, s.frame⟩ :: ss⟩
      else {q with behind := serveBehind p q.behind}

private theorem behind_perm : (serveBehind p back).Perm back := by
  unfold serveBehind
  split
  · rfl
  · rename_i w won
    exact List.perm_append_comm.trans (List.perm_cons_erase (List.mem_of_find?_eq_some won)).symm

private theorem early_perm {w : Nat} (mem : w ∈ front) :
    (front.erase w ++ (back ++ [w])).Perm (front ++ back) := by
  rw [← List.append_assoc]
  exact List.perm_append_comm.trans (List.Perm.append_right back (List.perm_cons_erase mem).symm)

theorem roster (q : State) (active : Bool) (p : Mask) :
    let r := sweep q active p
    (r.ahead ++ r.behind).Perm (q.ahead ++ q.behind) := by
  obtain ⟨front, back, work⟩ := q
  rcases work with _ | ⟨⟨ps, f⟩, ss⟩
  · rfl
  · cases win : front.find? p with
    | some w => exact (by simpa [sweep, win] using early_perm (back := back) (List.mem_of_find?_eq_some win))
    | none =>
      cases active <;> cases ps <;> simp [sweep, win, List.Perm.append_left front (behind_perm (p := p) (back := back))]

def accepts (target : Nat) (offers : Bool) (p : Mask) (x : Nat) :=
  if x = target then offers else p x

private theorem find_peers {xs : List Nat} (absent : target ∉ xs) :
    xs.find? (accepts target offers p) = xs.find? p := by
  induction xs with
  | nil => rfl
  | cons x xs ih =>
    simp only [List.mem_cons, not_or] at absent
    simp [List.find?_cons, accepts, Ne.symm absent.1, ih absent.2]

/-- Reinserting the target gives exactly the first-grant order of the full
    roster. Only a wire offer makes the target eligible for that receipt. -/
theorem sweep_order (q : State) (live : q.work = s :: ss) (absent : t ∉ q.ahead ++ q.behind)
    (active : Bool) (p : Mask) :
    let order := q.ahead ++ t :: q.behind
    let winner := order.find? (accepts t (active && s.prepare.isEmpty) p)
    let r := sweep q active p
    r.ahead ++ t :: r.behind = winner.elim order (Service.grant order) := by
  obtain ⟨front, back, work⟩ := q
  subst_vars
  change t ∉ front ++ back at absent
  simp only [List.mem_append, not_or] at absent
  have pick (b : Bool) : (front ++ t :: back).find? (accepts t b p) =
      (front.find? p).or (if b then some t else back.find? p) := by
    rw [List.find?_append, List.find?_cons, find_peers absent.1, find_peers absent.2]
    cases b <;> simp [accepts]
  cases win : front.find? p with
  | some w =>
    simp [sweep, win, pick, Service.grant, List.erase_append_left _ (List.mem_of_find?_eq_some win), List.append_assoc]
  | none =>
    have suffix : front ++ t :: serveBehind p back =
        (back.find? p).elim (front ++ t :: back) (Service.grant (front ++ t :: back)) := by
      cases wb : back.find? p with
      | none => simp [serveBehind, wb]
      | some w =>
        have no : w ∉ front := fun h => List.find?_eq_none.mp win w h (List.find?_some wb)
        have ne : t ≠ w := fun eq => absent.2 (eq ▸ List.mem_of_find?_eq_some wb)
        simp [serveBehind, wb, Service.grant, List.erase_append_right _ no, ne, List.append_assoc]
    rcases s with ⟨_ | ⟨p', ps⟩, f⟩ <;> cases active <;>
      simp [sweep, win, pick, suffix, Service.grant, List.erase_append_right _ absent.1, List.append_assoc]

private theorem current_rival (s : Segment) (yes : s.current w = true) : s.rivals w = true := by
  obtain ⟨ps, f⟩ := s
  cases ps <;> simp_all [Segment.current, Segment.rivals]

private theorem cost_erase (s : Segment) (h : w ∈ front) :
    s.cost (front.erase w) + (s.rivals w).toNat = s.cost front := by
  have eq := List.Perm.countP_eq s.rivals (List.perm_cons_erase h)
  cases yes : s.rivals w <;> simp_all [Segment.cost] <;> omega

private theorem budget_perm (ss : List Segment) (h : a.Perm b) :
    budget peers a ss = budget peers b ss := by
  cases ss <;> simp [budget, Segment.cost, List.Perm.countP_eq _ h]

/-- Slots that a later action can still encounter already occur in the
    current union. Equality holds if no current competitor remains ahead. -/
private theorem prepare_cost (front : List Nat) (p : Mask) (rest : List Mask) (f : Mask) :
    (Segment.mk rest f).cost front + 1 ≤ (Segment.mk (p :: rest) f).cost front := by
  suffices h : front.countP (Segment.mk rest f).rivals ≤ front.countP (Segment.mk (p :: rest) f).rivals by
    simp [Segment.cost]; omega
  induction front with
  | nil => simp
  | cons x xs ih =>
    cases h : p x <;> cases a : rest.any (fun g => g x) <;> cases b : f x <;>
      simp_all [Segment.rivals] <;> omega

private theorem prepare_exact (front : List Nat) (miss : front.find? p = none) (rest : List Mask) (f : Mask) :
    (Segment.mk rest f).cost front + 1 = (Segment.mk (p :: rest) f).cost front := by
  have eq : front.countP (Segment.mk rest f).rivals = front.countP (Segment.mk (p :: rest) f).rivals :=
    List.countP_congr fun x hx => by simp [Segment.rivals, List.find?_eq_none.mp miss x hx]
  simp [Segment.cost]; omega

/-- An opportunity costs at least one unit of the remaining budget.
    Unavailable turns may have arbitrary receipts elsewhere in the roster. -/
theorem sweep_bound (q : State) (live : q.work = s :: ss) (active : Bool) (p : Mask)
    (perm : (q.ahead ++ q.behind).Perm peers)
    (allowed : active = true → ∀ x, p x = true → s.current x = true) :
    let r := sweep q active p
    budget peers r.ahead r.work + active.toNat ≤ budget peers q.ahead q.work := by
  obtain ⟨front, back, work⟩ := q
  subst_vars
  cases win : front.find? p with
  | some w =>
    have eq := cost_erase s (List.mem_of_find?_eq_some win)
    cases active
    · simp [sweep, win, budget]; omega
    · have yes := current_rival s (allowed rfl w (List.find?_some win))
      simp [yes] at eq
      simp [sweep, win, budget]; omega
  | none =>
    cases active
    · simp [sweep, win]
    · obtain ⟨ps, f⟩ := s
      rcases ps with _ | ⟨p', ps⟩
      · simp [sweep, win, budget, budget_perm ss perm, Segment.cost]
        omega
      · have h := prepare_cost front p' ps f
        simp [sweep, win, budget]; omega

/-- Spend exactly one unit by serving an eligible predecessor whenever
    the current action has one. Peers need not all be ready together. -/
private theorem exact_sweep (q : State) (live : q.work = s :: ss) (perm : (q.ahead ++ q.behind).Perm peers)
    (allowed : ∀ x, p x = true → s.current x = true)
    (drained : q.ahead.find? p = none → q.ahead.find? s.current = none) :
    let r := sweep q true p
    budget peers r.ahead r.work + 1 = budget peers q.ahead q.work := by
  obtain ⟨front, back, work⟩ := q
  subst_vars
  cases win : front.find? p with
  | some w =>
    have h := cost_erase s (List.mem_of_find?_eq_some win)
    simp [current_rival s (allowed w (List.find?_some win))] at h
    simp [sweep, win, budget]; omega
  | none =>
    have exhausted := drained win
    obtain ⟨ps, f⟩ := s
    rcases ps with _ | ⟨head, ps⟩
    · have empty : front.countP f = 0 := by
        exact List.countP_eq_zero.mpr (List.find?_eq_none.mp exhausted)
      have rivals : (Segment.mk [] f).rivals = f := by funext x; simp [Segment.rivals]
      simp [sweep, win, budget, budget_perm ss perm, Segment.cost, rivals, empty, Nat.add_comm]
    · have h := prepare_exact front (p := head) exhausted ps f
      simp [sweep, win, budget]; omega

/-- The allowed peer masks on a target opportunity may depend on the state.
    Peers are unrestricted while the target cannot take its next action. -/
inductive Visits (allows : State → Mask → Prop) : State → Nat → State → Prop where
  | stop (q) : Visits allows q 0 q
  | visit (live : q.work = s :: ss) (ok : active = true → allows q p) :
      Visits allows (sweep q active p) k r → Visits allows q (active.toNat + k) r

def Bounded (allows : State → Mask → Prop) :=
  ∀ q s ss, q.work = s :: ss → ∀ p, allows q p → ∀ x, p x = true → s.current x = true

private theorem visits_budget (h : Visits allows q k r) (bounds : Bounded allows)
    (perm : (q.ahead ++ q.behind).Perm peers) :
    budget peers r.ahead r.work + k ≤ budget peers q.ahead q.work := by
  induction h with
  | stop => simp
  | @visit s ss active q p k r live ok _ ih =>
    have one := sweep_bound q live active p perm (fun yes => bounds q s ss live p (ok yes))
    have rest := ih ((roster q active p).trans perm)
    dsimp at one
    omega

/-- At the budget, the final frame (the checkpoint for a complete cut)
    has been admitted. No assumption on the duration of a pause is used. -/
theorem checkpoint_due (h : Visits allows q k r) (bounds : Bounded allows)
    (enough : budget (q.ahead ++ q.behind) q.ahead q.work ≤ k) : r.work = [] := by
  have rem := visits_budget h bounds (.refl _)
  cases live : r.work with
  | nil => rfl
  | cons s ss => simp [live, budget, Segment.cost] at rem; omega

/-- Each named competitor can be ready on some opportunity for this action.
    At least one opportunity is possible even when there are no competitors. -/
def Available (allows : State → Mask → Prop) :=
  ∀ q s ss, q.work = s :: ss → (∃ p, allows q p) ∧
    ∀ x ∈ q.ahead, s.current x = true → ∃ p, allows q p ∧ p x = true

/-- Some trace of allowed opportunities reaches the final frame exactly at
    the budget. The witness can choose different masks before each frame. -/
theorem attainable (allows : State → Mask → Prop) (bounds : Bounded allows) (can : Available allows)
    (q : State) (perm : (q.ahead ++ q.behind).Perm peers) :
    ∃ r, Visits allows q (budget peers q.ahead q.work) r ∧ r.work = [] := by
  generalize measure : budget peers q.ahead q.work = n
  induction n using Nat.strongRecOn generalizing q with
  | ind n ih =>
    cases work : q.work with
    | nil => exact ⟨q, by simpa [← measure, work, budget] using Visits.stop (allows := allows) q, work⟩
    | cons s ss =>
      obtain ⟨any, exposed⟩ := can q s ss work
      obtain ⟨p, ok, drained⟩ : ∃ p, allows q p ∧ (q.ahead.find? p = none → q.ahead.find? s.current = none) := by
        cases head : q.ahead.find? s.current with
        | none => obtain ⟨p, ok⟩ := any; exact ⟨p, ok, fun _ => rfl⟩
        | some x =>
          have mem := List.mem_of_find?_eq_some head
          obtain ⟨p, ok, yes⟩ := exposed x mem (List.find?_some head)
          exact ⟨p, ok, fun empty => False.elim (List.find?_eq_none.mp empty x mem yes)⟩
      let next := sweep q true p
      have eq : budget peers next.ahead next.work + 1 = n :=
        (exact_sweep q work perm (bounds q s ss work p ok) drained).trans measure
      obtain ⟨r, run, done⟩ := ih _ (by omega : budget peers next.ahead next.work < n)
        next ((roster q true p).trans perm) rfl
      exact ⟨r, by simpa [← eq, Nat.add_comm] using Visits.visit work (fun _ => ok) run, done⟩

/-- A frame preceded by a specified number of local steps, each open to
    competition from the entire roster. -/
def unrestricted (preparations : Nat) : Segment :=
  ⟨List.replicate preparations (fun _ => true), fun _ => true⟩

private theorem unrestricted_cost (r : Nat) (front : List Nat) :
    (unrestricted r).cost front = r + 1 + front.length := by
  have all : (unrestricted r).rivals = fun _ => true := by funext x; simp [Segment.rivals, unrestricted]
  rw [Segment.cost, all]
  simp [unrestricted]

/-- For a nonempty cut with m frames and r local steps, this is
    r + d + 1 + (m - 1)n, where n includes the target and d peers precede it. -/
theorem unrestricted_budget (first : Nat) (rest : List Nat) (peers ahead : List Nat) :
    budget peers ahead ((first :: rest).map unrestricted) =
      (first + rest.sum) + ahead.length + 1 + rest.length * (peers.length + 1) := by
  have tail : budget peers peers (rest.map unrestricted) = rest.sum + rest.length * (peers.length + 1) := by
    induction rest with
    | nil => simp [budget]
    | cons r rs ih => simp [budget, unrestricted_cost, ih, Nat.succ_mul]; omega
  simp [budget, unrestricted_cost, tail]; omega

/-- Each visited row is labeled with the number of frames it emits.
    A zero-label row takes one local step. Finish with the
    checkpoint. The result counts local steps preceding each physical frame. -/
def projection (localSteps : Nat) : List Nat → List Nat
  | [] => [localSteps]
  | 0 :: rows => projection (localSteps + 1) rows
  | (k+1) :: rows => localSteps :: (List.replicate k 0 ++ projection 0 rows)

private theorem projection_counts (localSteps : Nat) (rows : List Nat) :
    (projection localSteps rows).length = rows.sum + 1 ∧
    (projection localSteps rows).sum = localSteps + rows.count 0 := by
  induction rows generalizing localSteps with
  | nil => simp [projection]
  | cons n rows ih =>
    cases n with
    | zero => obtain ⟨len, total⟩ := ih (localSteps+1); simp [projection, len, total]; omega
    | succ k => obtain ⟨len, total⟩ := ih 0; simp [projection, len, total]; omega

private theorem projection_budget (inside : Nat) (rows peers ahead : List Nat) :
    budget peers ahead ((projection (1+inside) rows).map unrestricted) =
      2 + inside + ahead.length + rows.sum * (peers.length + 1) + rows.count 0 := by
  obtain ⟨len, localCount⟩ := projection_counts (1+inside) rows
  cases plan : projection (1+inside) rows with
  | nil => simp [plan] at len
  | cons first rest =>
    simp [plan] at len localCount
    rw [unrestricted_budget, len]
    omega

/-- Start at an available successor with its geometry already covered.
    Acquisition and the marker cost two visits. Capture every spatial member,
    visit the selected rows, and count each fragment after a row's first.
    Only receipts give the peers another chance to get ahead of the target. -/
theorem successor_budget (inside : Nat) (rows peers ahead : List Nat) :
    budget peers ahead ((projection (1+inside) rows).map unrestricted) =
      2 + inside + rows.length + (rows.map (· - 1)).sum + ahead.length + rows.sum * peers.length := by
  have intrinsic : rows.count 0 + rows.sum = rows.length + (rows.map (· - 1)).sum := by
    induction rows with
    | nil => simp
    | cons n rows ih => cases n <;> simp <;> omega
  rw [projection_budget, Nat.mul_add, Nat.mul_one]
  omega

private theorem filter_frames (rows : List Nat) :
    (rows.filter (· != 0)).sum = rows.sum ∧ (rows.filter (· != 0)).count 0 = 0 := by
  induction rows with
  | nil => simp
  | cons k ks ih => cases k <;> simp [ih.1, ih.2]

/-- When visible identities keep their order, visit only updates. Each
    omitted row saves exactly one opportunity, independent of fragmentation
    and competition. The checkpoint is required even for an empty list. -/
theorem ordered_budget (inside : Nat) (rows peers ahead : List Nat) :
    let cost := fun xs => budget peers ahead ((projection (1+inside) xs).map unrestricted)
    cost (rows.filter (· != 0)) = 2 + inside + ahead.length + rows.sum * (peers.length + 1) ∧
    cost rows = cost (rows.filter (· != 0)) + rows.count 0 := by
  obtain ⟨frames, silent⟩ := filter_frames rows
  simp only [projection_budget, frames, silent, Nat.add_zero, and_self]

/-- The common prefix contributes no departures, and only positive
    updates. The old suffix still precedes every update. This preserves
    frame groups and saves one opportunity for each skipped visit. -/
theorem prefix_budget (inside : Nat) (updates old next peers ahead : List Nat) :
    let full := List.replicate updates.length 0 ++ old ++ updates ++ next
    let kept := old ++ updates.filter (· != 0) ++ next
    let cost := fun xs => budget peers ahead ((projection (1+inside) xs).map unrestricted)
    full.filter (· != 0) = kept.filter (· != 0) ∧
    cost full = cost kept + updates.length + updates.count 0 := by
  obtain ⟨frames, silent⟩ := filter_frames updates
  simp [projection_budget, frames, silent]
  omega

end Urex.Interest.Wire.CutService
