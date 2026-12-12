/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Std

namespace Urex.Room

/-- A whole trace, including stateful middleware, factors through resolved actions. -/
theorem aliases {Name Action State : Type} (resolve : Name → Action)
    (run : State → Action → State) (s : State) (xs ys : List Name)
    (same : xs.map resolve = ys.map resolve) :
    xs.foldl (fun t n => run t (resolve n)) s =
    ys.foldl (fun t n => run t (resolve n)) s := by
  simpa only [List.foldl_map, Function.comp_def] using
    congrArg (fun as => List.foldl run s as) same

/-- A word is a code's bits or a path's segments. With a possible owner
    outside the action's branch, a fixed list of prefix checks suffices for
    every reservation map exactly when it covers every possible width. -/
theorem prefix_checks_iff {Token Group : Type} [DecidableEq Token] (word : List Token)
    (branch : List Group) (level : Group → Nat)
    (indexed : ∀ i g, branch[i]? = some g → level g = i)
    (outside : ∃ g, g ∉ branch)
    (active : Nat → Prop) (widths : List Nat)
    (bound : ∀ i ∈ widths, i ≤ word.length) :
    (∀ owner : List Token → Option Group,
      (∀ p g, owner p = some g → active p.length) →
      ((∀ i ∈ widths, ∀ g, owner (word.take i) = some g → branch[level g]? = some g) ↔
       (∀ p, p <+: word → ∀ g, owner p = some g → g ∈ branch))) ↔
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
      apply List.mem_of_getElem? (i := level g)
      apply probes _ asked g
      rwa [← List.prefix_iff_eq_take.mp initial]
    · intro scan i _ g assigned
      obtain ⟨j, atLevel⟩ := List.mem_iff_getElem?.mp (scan _ (List.take_prefix i word) g assigned)
      rwa [indexed j g atLevel]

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
    (right : s.player i = if b then none else some p) :
    Paired (assign s p i b) := by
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

/-- A row published at q and overwritten at u moves to the undo ring at u-2.
    While q is readable, no later overwrite can reuse that circular slot.
    For a one-revision window no overwrite is possible in the premise. -/
theorem row_retained {q u now history : Nat} (positive : 0 < q)
    (later : q < u) (saved : u ≤ now) (live : now < q + history) :
    1 < history ∧ ∀ p, u < p → p ≤ now →
      (u - 2) % (history - 1) ≠ (p - 2) % (history - 1) := by
  refine ⟨by omega, ?_⟩
  intro p after done
  have distinct := (ticket_iff (u - 2) (now - u + 1) (history - 1)
    (by omega)).mpr (by omega)
  exact distinct (u - 2) (p - 2) (by omega) (by omega) (by omega)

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

end Urex.Room
