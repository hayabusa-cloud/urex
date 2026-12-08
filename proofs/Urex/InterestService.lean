/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.InterestSendParts

namespace Urex.Interest.Wire.Service

/-- Priority is a permutation of the stable slot indices. A receipt moves
    just its own slot. The first accepting slot ends the scan. -/
def grant (order : List Nat) (slot : Nat) := order.erase slot ++ [slot]

private theorem grant_perm (h : slot ∈ order) : (grant order slot).Perm order :=
  List.perm_append_comm.trans (List.perm_cons_erase h).symm

/-- Forgetting unrelated slots commutes with replaying the accepted frames. -/
theorem project_grants (keep : Nat → Bool) (order winners : List Nat) :
    (winners.foldl grant order).filter keep = (winners.filter keep).foldl grant (order.filter keep) := by
  induction winners generalizing order with
  | nil => rfl
  | cons w ws ih =>
    rw [List.foldl_cons, ih]
    by_cases accepted : keep w
    · simp [accepted, grant, List.erase_filter]
    · have absent : w ∉ order.filter keep := by simp [accepted]
      simp [accepted, grant, ← List.erase_filter, List.erase_of_not_mem absent]

private theorem lost_opportunity (unique : order.Nodup) (live : target ∈ order)
    (won : order.find? ready = some w) (other : w ≠ target) :
    (grant order w).idxOf target + (ready target).toNat ≤ order.idxOf target := by
  induction order with
  | nil => contradiction
  | cons x xs ih =>
    obtain ⟨fresh, tail⟩ := List.nodup_cons.mp unique
    rcases List.find?_cons_eq_some.mp won with ⟨_, rfl⟩ | ⟨miss, later⟩
    · have mem : target ∈ xs := (List.mem_cons.mp live).resolve_left (Ne.symm other)
      simp [grant, List.idxOf_append, mem, List.idxOf_cons, other]
      cases ready target <;> simp
    · have different : x ≠ w := by
        rintro rfl
        exact fresh (List.mem_of_find?_eq_some later)
      have defer : grant (x :: xs) w = x :: grant xs w := by simp [grant, different]
      rw [defer]
      by_cases same : x = target
      · subst x
        simp_all
      · have bound := ih tail ((List.mem_cons.mp live).resolve_left (Ne.symm same)) later
        simp only [List.idxOf_cons, beq_iff_eq, ite_eq_right same]
        omega

/-- Count eligible visits and target grants. Readiness can change arbitrarily
    between owner visits. A terminal error aborts a visit outside this trace. -/
inductive Visits (target : Nat) (allowed : (Nat → Bool) → Prop) : List Nat → Nat → Nat → List Nat → Prop where
  | nil (order) : Visits target allowed order 0 0 order
  | idle (miss : order.find? ready = none) (ok : allowed ready) : Visits target allowed order k wins finish →
      Visits target allowed order ((ready target).toNat + k) wins finish
  | admit (won : order.find? ready = some w) (ok : allowed ready) : Visits target allowed (grant order w) k wins finish →
      Visits target allowed order ((ready target).toNat + k) ((w == target).toNat + wins) finish

/-- A losing opportunity pays for itself by removing one predecessor. A
    grant elsewhere during a target pause can only improve its priority. -/
theorem visits_budget (h : Visits target allowed order k wins finish) (unique : order.Nodup) (live : target ∈ order) :
    k + finish.idxOf target ≤ order.idxOf target + wins * order.length := by
  induction h with
  | nil => simp
  | idle miss _ _ ih =>
    have unavailable := List.find?_eq_none.mp miss target live
    simpa [Bool.eq_false_iff.mpr unavailable] using ih unique live
  | @admit w ready order k wins finish won _ _ ih =>
    have perm := grant_perm (List.mem_of_find?_eq_some won)
    have bound := ih (perm.nodup_iff.mpr unique) (perm.mem_iff.mpr live)
    rw [perm.length_eq] at bound
    by_cases same : w = target
    · subst w
      have yes := List.find?_some won
      have atBack := List.idxOf_lt_length_of_mem (perm.mem_iff.mpr live)
      rw [perm.length_eq] at atBack
      simp [yes, Nat.add_mul]
      omega
    · have cost := lost_opportunity unique live won same
      have no : (w == target) = false := by simpa using same
      simp [no]
      omega

/-- By this many opportunities the target has obtained its (m+1)st grant. -/
theorem due (h : Visits target allowed order k wins finish) (unique : order.Nodup) (live : target ∈ order)
    (enough : order.idxOf target + 1 + m * order.length ≤ k) : m + 1 ≤ wins := by
  have bound := visits_budget h unique live
  apply Classical.byContradiction
  intro short
  have := Nat.mul_le_mul_right order.length (by omega : wins ≤ m)
  omega

private theorem followed (a : Visits t policy q k w r) (b : Visits t policy r l v s) :
    Visits t policy q (k+l) (w+v) s := by
  induction a with
  | nil => simpa using b
  | idle miss ok _ ih => simpa [Nat.add_assoc] using Visits.idle miss ok (ih b)
  | admit won ok _ ih => simpa [Nat.add_assoc] using Visits.admit won ok (ih b)

def allReady (ready : Nat → Bool) := ready = fun _ => true

/-- When every slot fits, each head moves to the tail in service order. -/
private theorem serve_prefix (front back : List Nat) :
    Visits t allReady (front ++ back) front.length (front.count t) (back ++ front) := by
  induction front generalizing back with
  | nil => simpa using Visits.nil (target := t) (allowed := allReady) back
  | cons x xs ih =>
    have run := ih (back ++ [x])
    have head : (x :: (xs ++ back)).find? (fun _ => true) = some x := rfl
    have step := Visits.admit (allowed := allReady) head rfl (by simpa [grant, List.append_assoc] using run)
    by_cases same : x = t
    · simpa [List.count_cons, Nat.add_comm, same] using step
    · have no : (x == t) = false := by simpa using same
      simpa [List.count_cons, Nat.add_comm, same, no] using step

private theorem rotations (order : List Nat) (unique : order.Nodup) (live : target ∈ order) (m : Nat) :
    Visits target allReady order (m * order.length) m order := by
  induction m with
  | zero => simpa using Visits.nil (target := target) (allowed := allReady) order
  | succ m ih =>
    have round : Visits target allReady order order.length 1 order := by
      simpa [unique.count, live] using serve_prefix (t := target) order []
    simpa [Nat.succ_mul] using followed ih round

/-- One fewer opportunity can still leave the next frame pending. This
    saturated trace attains the bound from any target position. -/
theorem attainable (ahead behind : List Nat) (unique : (ahead ++ target :: behind).Nodup) (m : Nat) :
    Visits target allReady (ahead ++ target :: behind) (m * (ahead ++ target :: behind).length + ahead.length)
      m (target :: behind ++ ahead) := by
  have live : target ∈ ahead ++ target :: behind := by simp
  have absent : target ∉ ahead := fun h => (List.nodup_append.mp unique).2.2 target h target (by simp) rfl
  simpa [List.count_eq_zero.mpr absent] using
    followed (rotations _ unique live m) (serve_prefix (t := target) ahead (target :: behind))

/-- A successful greedy wire split consumes exactly one remaining frame. -/
theorem frame_admission (live : offset < total) (step : nextOffset total offset (41 + room) = some stop) :
    SendParts.positions (total-offset) room =
      1 + (if stop < total then SendParts.positions (total-stop) room else 0) := by
  unfold nextOffset at step
  split at step
  · have target := Option.some.inj step
    rw [show 41 + room - 41 = room by omega] at target
    have positive : 0 < room := by omega
    by_cases last : total-offset ≤ room
    · rw [Nat.min_eq_left last] at target
      have endAt : stop = total := by omega
      have short : total-offset-1 < room := by omega
      simp [endAt, SendParts.positions, Nat.div_eq_of_lt short]
    · rw [Nat.min_eq_right (by omega)] at target
      have rest : stop < total := by omega
      have splitLen : total-offset-1 = (total-stop-1) + room := by omega
      simp only [rest, ↓reduceIte, SendParts.positions, splitLen, Nat.add_div_right _ positive]
      omega
  · contradiction

/-- Target grants for this pinned value, recorded at their actual wire offsets. -/
inductive Fragments (total room : Nat) : Nat → Nat → Nat → Prop where
  | nil (offset) : Fragments total room offset 0 offset
  | cons (live : offset < total) (step : nextOffset total offset (41 + room) = some stop) :
      Fragments total room stop wins last → Fragments total room offset (wins+1) last

private def remaining (total room offset : Nat) :=
  if offset < total then SendParts.positions (total-offset) room else 0

private theorem fragments_account (h : Fragments total room offset wins last) (valid : offset ≤ total) :
    remaining total room offset = wins + remaining total room last ∧ last ≤ total := by
  induction h with
  | nil => simp [valid]
  | @cons before stop wins last live step _ ih =>
    have dec := frame_admission live step
    have bound : stop ≤ total := by
      unfold nextOffset at step
      split at step
      · have endAt := Option.some.inj step
        omega
      · contradiction
    obtain ⟨count, final⟩ := ih bound
    refine ⟨?_, final⟩
    rw [remaining, ite_eq_left live, dec, ← remaining, count]
    omega

/-- Enough eligible visits admit the final byte of the same pinned value,
    including when the trace starts partway through it. -/
theorem value_due (h : Visits target allowed order k wins finish) (unique : order.Nodup) (live : target ∈ order)
    (pinned : offset < total) (bytes : Fragments total room offset wins last)
    (enough : order.idxOf target + 1 + ((total-offset-1) / room) * order.length ≤ k) : last = total := by
  have budget := due h unique live enough
  obtain ⟨count, valid⟩ := fragments_account bytes (Nat.le_of_lt pinned)
  apply Classical.byContradiction
  intro different
  have pending : last < total := by omega
  have extra : 0 < remaining total room last := by
    simp [remaining, pending, SendParts.positions]
  have short := Nat.lt_add_of_pos_right (n := wins) extra
  rw [← count] at short
  exact (Nat.not_lt_of_le budget) (by simpa [remaining, pinned, SendParts.positions] using short)

open Classical in
/-- Slots that can be eligible on a target opportunity, including the target
    itself when it can send. This relation is used only by the proof. -/
noncomputable def competes (target : Nat) (allowed : (Nat → Bool) → Prop) (s : Nat) : Bool :=
  decide (∃ ready, allowed ready ∧ ready target ∧ ready s)

private theorem competes_iff : competes t allowed s ↔ ∃ p, allowed p ∧ p t ∧ p s := by
  classical simp [competes]

private theorem filter_winner {order : List Nat} (won : order.find? p = some w) (kept : keep w = true) :
    (order.filter keep).find? p = some w := by
  obtain ⟨yes, pre, post, rfl, before⟩ := List.find?_eq_some_iff_append.mp won
  exact List.find?_eq_some_iff_append.mpr ⟨yes, pre.filter keep, post.filter keep,
    by simp [kept], fun x hx => before x (List.mem_filter.mp hx).1⟩

/-- Removing slots that cannot compete preserves the counts of both target
    opportunities and accepted target frames. -/
private theorem restrict_visits (h : Visits t allowed order k wins finish) :
    Visits t (fun _ => True) (order.filter (competes t allowed)) k wins (finish.filter (competes t allowed)) := by
  induction h with
  | nil => exact Visits.nil _
  | idle miss _ _ ih =>
    exact Visits.idle (List.find?_eq_none.mpr (fun x hx => List.find?_eq_none.mp miss x (List.mem_filter.mp hx).1)) trivial ih
  | @admit w ready order _ _ _ won ok _ ih =>
    have project := project_grants (competes t allowed) order [w]
    by_cases keep : competes t allowed w
    · rw [show (grant order w).filter _ = grant (order.filter _) w by simpa [keep] using project] at ih
      exact Visits.admit (filter_winner won keep) trivial ih
    · have quiet : ¬ready t := fun yes => keep (competes_iff.mpr ⟨ready, ok, yes, List.find?_some won⟩)
      have other : w ≠ t := fun eq => quiet (eq ▸ List.find?_some won)
      simp [keep] at project
      simpa [project, quiet, beq_eq_false_iff_ne.mpr other] using ih

/-- Only the possible competitors contribute to the last-fragment bound. -/
theorem competition_due (h : Visits target allowed order k wins finish) (unique : order.Nodup)
    (live : target ∈ order) (opportunity : competes target allowed target)
    (pinned : offset < total) (bytes : Fragments total room offset wins last)
    (enough : let rivals := order.filter (competes target allowed)
              rivals.idxOf target + 1 + ((total-offset-1) / room) * rivals.length ≤ k) : last = total :=
  value_due (restrict_visits h) (unique.filter _) (List.mem_filter.mpr ⟨live, opportunity⟩) pinned bytes enough

/-- On a target opportunity, every eligible slot is a possible competitor. -/
private theorem find_among_competitors (order : List Nat) (ok : allowed p) (yes : p t = true) :
    (order.filter (competes t allowed)).find? p = order.find? p := by
  rw [List.find?_filter]
  congr 1
  funext x
  by_cases ready : p x
  · simp [ready, competes_iff.mpr ⟨p, ok, yes, ready⟩]
  · simp [ready]

/-- A saturated rotation of the competitor list is physically realizable
    using allowed sets, even if the whole list is never eligible together. -/
private theorem realize_rotation {allowed : (Nat → Bool) → Prop}
    (h : Visits t allReady rivals k wins finish) (live : t ∈ rivals)
    (view : order.filter (competes t allowed) = rivals) :
    ∃ final, Visits t allowed order k wins final ∧ final.filter (competes t allowed) = finish := by
  induction h generalizing order with
  | nil => exact ⟨order, Visits.nil _, view⟩
  | idle miss all _ _ =>
    have absent := List.find?_eq_none.mp miss t live
    simp [show _ = _ from all] at absent
  | @admit w ready rivals k wins finish won all _ ih =>
    change ready = (fun _ => true) at all
    subst ready
    have mem := List.mem_of_find?_eq_some won
    have kept := (List.mem_filter.mp (view ▸ mem : w ∈ order.filter (competes t allowed))).2
    obtain ⟨p, ok, targetReady, headReady⟩ := competes_iff.mp kept
    have physical : order.find? p = some w := by
      rw [← find_among_competitors order ok targetReady, view]
      cases rivals with
      | nil => simp at won
      | cons x xs => obtain rfl : x = w := by simpa using won
                     simp [headReady]
    have next : (grant order w).filter (competes t allowed) = grant rivals w := by
      simpa [kept, view] using project_grants (competes t allowed) order [w]
    obtain ⟨final, tail, result⟩ := ih ((grant_perm mem).mem_iff.mpr live) next
    exact ⟨final, by simpa [targetReady] using Visits.admit physical ok tail, result⟩

/-- One fewer target opportunity than the restricted bound can leave the
    next grant pending. Each witness turn offers a set from the actual family. -/
theorem competition_attainable (unique : order.Nodup)
    (view : order.filter (competes target allowed) = ahead ++ target :: behind) (m : Nat) :
    ∃ final, Visits target allowed order (m * (ahead ++ target :: behind).length + ahead.length) m final ∧
      final.filter (competes target allowed) = target :: behind ++ ahead :=
  realize_rotation (attainable ahead behind (view ▸ unique.filter _) m) (by simp) view

private theorem replay_tail (desired initial served : List Nat) (perm : initial.Perm desired) :
    desired.foldl grant (initial ++ served) = served ++ desired := by
  induction desired generalizing initial served with
  | nil =>
    have empty := perm.length_eq
    simp [List.length_eq_zero_iff.mp empty]
  | cons w ws ih =>
    have member := perm.mem_iff.mpr (List.mem_cons_self (a := w) (l := ws))
    have rest : (initial.erase w).Perm ws := by simpa using perm.erase w
    have step : grant (initial ++ served) w = initial.erase w ++ (served ++ [w]) := by
      simp [grant, List.erase_append_left _ member, List.append_assoc]
    rw [List.foldl_cons, step, ih _ _ rest]
    simp [List.append_assoc]

/-- Granting each slot once in a chosen order reaches that priority order.
    Each grant can be forced by making only that slot eligible. -/
theorem reachable_order {initial desired : List Nat} (perm : initial.Perm desired) :
    desired.foldl grant initial = desired := by
  simpa using replay_tail desired initial [] perm

def pairChoice (order : List Nat) (a b : Nat) := order.find? fun s => s == a || s == b

private theorem distinguish (unique : left.Nodup) (perm : left.Perm right) (different : left ≠ right) :
    ∃ a ∈ left, ∃ b ∈ left, a ≠ b ∧ pairChoice left a b ≠ pairChoice right a b := by
  induction left generalizing right with
  | nil => simp_all
  | cons x xs ih =>
    cases right with
    | nil => simp at perm
    | cons y ys =>
      by_cases same : x = y
      · subst y
        obtain ⟨fresh, tail⟩ := List.nodup_cons.mp unique
        obtain ⟨a, ha, b, hb, ne, separates⟩ := ih tail perm.cons_inv (by simpa using different)
        have xa : (x == a) = false := by apply beq_eq_false_iff_ne.mpr; rintro rfl; exact fresh ha
        have xb : (x == b) = false := by apply beq_eq_false_iff_ne.mpr; rintro rfl; exact fresh hb
        exact ⟨a, .tail _ ha, b, .tail _ hb, ne, by simpa [pairChoice, xa, xb] using separates⟩
      · exact ⟨x, .head _, y, perm.mem_iff.mpr (.head _), same, by simpa [pairChoice] using same⟩

/-- Even with only two eligible senders, every two reachable orders of
    the same slots have different observable behavior. Any representation
    that implements these pair choices must distinguish all permutations. -/
theorem pair_choices_exact (unique : left.Nodup) (perm : left.Perm right) :
    (∀ a b, a ≠ b → pairChoice left a b = pairChoice right a b) ↔ left = right := by
  constructor
  · intro agree
    apply Classical.byContradiction
    intro different
    obtain ⟨a, _, b, _, ne, separates⟩ := distinguish unique perm different
    exact separates (agree a b ne)
  · rintro rfl _ _ _
    rfl

/-- Named grants seen on a sequence of owner sweeps. An idle sweep emits none. -/
def outcomes : List (Nat → Bool) → List Nat → List (Option Nat)
  | [], _ => []
  | ready :: rest, order =>
    let winner := order.find? ready
    winner :: outcomes rest (match winner with
      | some slot => grant order slot
      | none => order)

private theorem one_round (ready : Nat → Bool) (front served : List Nat)
    (view : order.filter ready = front ++ served) :
    outcomes (List.replicate front.length ready) order = front.map some := by
  induction front generalizing order served with
  | nil => rfl
  | cons x xs ih =>
    have won : order.find? ready = some x := by
      rw [← List.head?_filter, view]; rfl
    have yes := List.find?_some won
    have next : (grant order x).filter ready = xs ++ (served ++ [x]) := by
      simpa [yes, view, grant, List.append_assoc] using project_grants ready order [x]
    simpa [List.replicate_succ, outcomes, won] using congrArg (some x :: ·) (ih _ next)

/-- For any family of repeatable eligibility sets, two orders of the same
    roster give identical grants on every allowed trace exactly when they
    agree after restriction to each set. One round with a differing set
    held eligible exposes the difference. -/
theorem observable_orders (allowed : (Nat → Bool) → Prop) (perm : left.Perm right) :
    (∀ trace, (∀ p ∈ trace, allowed p) → outcomes trace left = outcomes trace right) ↔
    ∀ p, allowed p → left.filter p = right.filter p := by
  constructor
  · intro agree p ok
    have sameLen := (perm.filter p).length_eq
    have obs := agree (List.replicate (left.filter p).length p) (by
      intro q h; have eq := List.eq_of_mem_replicate h; simpa [eq] using ok)
    have first := one_round (order := left) p (left.filter p) [] (by simp)
    have second := one_round (order := right) p (right.filter p) [] (by simp)
    rw [first, sameLen, second] at obs
    simpa using congrArg (List.filterMap id) obs
  · intro views trace
    clear perm
    induction trace generalizing left right with
    | nil => simp [outcomes]
    | cons p ps ih =>
      intro available
      have win : left.find? p = right.find? p := by
        simpa using congrArg List.head? (views p (available p (.head _)))
      have tail (q) (h : q ∈ ps) := available q (.tail _ h)
      cases h : left.find? p with
      | none => simpa [outcomes, ← win, h] using ih views tail
      | some w =>
        have still (q) (ok : allowed q) : (grant left w).filter q = (grant right w).filter q := by
          simpa using (project_grants q left [w]).trans
            ((congrArg (fun xs => ([w].filter q).foldl grant xs) (views q ok)).trans
              (project_grants q right [w]).symm)
        simpa [outcomes, ← win, h] using ih still tail

/-- A priority advanced once per poll always selects the same head if
    one shared credit returns on every roster-length multiple. -/
theorem poll_rotation_starves (peers poll : Nat) :
    (poll * (peers + 1)) % (peers + 1) = 0 := by simp

/-- For a saturated roster, every slot wins in every roster-length window
    exactly when the first window covers the roster and its order repeats.
    The sequence is indexed by accepted frames, including across pauses. -/
theorem full_windows_iff (winner : Nat → Fin (peers + 1)) :
    (∀ start slot, slot ∈ (List.range' start (peers + 1)).map winner) ↔
      (∀ slot, slot ∈ (List.range' 0 (peers + 1)).map winner) ∧
      ∀ start, winner (start + (peers + 1)) = winner start := by
  constructor
  · intro covers
    refine ⟨covers 0, fun start => ?_⟩
    let middle := (List.range' (start + 1) peers).map winner
    have before (slot) : slot = winner start ∨ slot ∈ middle := by
      simpa only [List.range'_succ, List.map_cons, List.mem_cons, middle] using covers start slot
    have missing : winner start ∉ middle := by
      intro present
      have fits := (List.nodup_finRange (peers + 1)).length_le_of_subset (l₂ := middle)
        (fun slot _ => (before slot).elim (fun eq => eq ▸ present) id)
      simp [middle] at fits
      omega
    have after := covers (start + 1) (winner start)
    rw [List.range'_concat, List.map_append, List.mem_append] at after
    simpa [Nat.add_assoc, Nat.add_comm 1 peers, eq_comm] using after.resolve_left missing
  · rintro ⟨first, periodic⟩ start
    induction start with
    | zero => exact first
    | succ start ih =>
      intro slot
      have old := ih slot
      rw [List.range'_succ, List.map_cons, List.mem_cons] at old
      rw [List.range'_concat, List.map_append, List.mem_append]
      rcases old with eq | inMiddle
      · right
        simpa [Nat.add_assoc, Nat.add_comm 1 peers, periodic] using eq
      · exact Or.inl inMiddle

private def scan (n start : Nat) (ready : Nat → Bool) : Option Nat × Nat :=
  let slots := (List.range n).map fun offset => (start + offset) % n
  match slots.find? ready with
  | some slot => (some slot, (slot + 1) % n)
  | none => (none, start)

/-- Slots zero and one share intermittent credit. An unrelated admission
    at slot two can restore the initial priority on every intervening sweep. -/
theorem independent_credit_cycle :
    scan 3 0 (fun _ => true) = (some 0, 1) ∧
    scan 3 1 (fun slot => slot == 2) = (some 2, 0) := by decide

end Urex.Interest.Wire.Service
