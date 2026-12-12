/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.InterestReceiptBounds

namespace Urex.Interest.Disclosure

/-- Each visible row contributes the permissions its publication requires. -/
def required (needs : K → V → P → Prop) (values : K → Option V) (p : P) : Prop :=
  ∃ k v, values k = some v ∧ needs k v p

/-- The source can accumulate requirements while projecting its eligible rows.
    This includes carried values and excludes rows removed before the marker. -/
theorem checkpoint_requires [DecidableEq K] (r : Receiver K V) (revision : Nat)
    (target : K → Option V) (prior next : List K) (reuse : K → Bool)
    (oldKeys : ∀ k, r.staged k ≠ none → k ∈ prior) (newKeys : ∀ k, target k ≠ none → k ∈ next)
    (sound : ∀ k, target k ≠ none → reuse k = true → r.staged k = target k)
    (needs : K → V → P → Prop) (p : P) :
    required needs ((publish ((replacements target (edits target prior next reuse)).foldl applyEdit r)
      revision).published.getD (fun _ => none)) p ↔
      ∃ k ∈ next, ∃ v, target k = some v ∧ needs k v p := by
  rw [published_cut r revision target prior next reuse oldKeys newKeys sound]
  change (∃ k v, target k = some v ∧ needs k v p) ↔ _
  exact ⟨fun ⟨k,v,atKey,h⟩ => ⟨k,newKeys k (by simp [atKey]),v,atKey,h⟩,
    fun ⟨k,_,v,atKey,h⟩ => ⟨k,v,atKey,h⟩⟩

def Covers (use granted : P → Prop) : Prop := ∀ p, use p → granted p

theorem covers_except (use : P → Prop) (p : P) :
    Covers use (fun q => q ≠ p) ↔ ¬use p :=
  ⟨fun ok hp => ok p hp rfl, fun missing _ hq eq => missing (eq ▸ hq)⟩

/-- A summary supports every current grant decision exactly iff it preserves
    the required permission set. A single independent withdrawal separates
    any two different sets, even when all other permissions are granted. -/
theorem summary_iff (encode : W → S) (use : W → P → Prop) :
    (∃ check : S → (P → Prop) → Prop, ∀ w granted,
      check (encode w) granted ↔ Covers (use w) granted) ↔
      ∀ x y, encode x = encode y → use x = use y := by
  constructor
  · rintro ⟨_, exactCheck⟩ x y same
    have agree (granted : P → Prop) : Covers (use x) granted ↔ Covers (use y) granted :=
      (exactCheck x granted).symm.trans (same ▸ exactCheck y granted)
    have xy := (agree (use y)).mpr (fun _ h => h)
    have yx := (agree (use x)).mp (fun _ h => h)
    funext p
    exact propext ⟨xy p, yx p⟩
  · intro same
    refine ⟨fun s granted => ∃ x, encode x = s ∧ Covers (use x) granted, fun w granted => ?_⟩
    exact ⟨fun ⟨x,equal,ok⟩ => same x w equal ▸ ok, fun ok => ⟨w,rfl,ok⟩⟩

/-- Both histories carry the same key without an edit. One retained value
    requires the withdrawn permission and the other does not. -/
theorem unchanged_witness :
    ∃ x y : Unit → Option Bool,
      edits x [()] [()] (fun _ => true) = [] ∧ edits y [()] [()] (fun _ => true) = [] ∧
      ¬Covers (required (fun _ v p => v = p) x) (fun p => p ≠ true) ∧
       Covers (required (fun _ v p => v = p) y) (fun p => p ≠ true) := by
  refine ⟨fun _ => some true, fun _ => some false, ?_⟩
  simp only [covers_except]
  simp [edits, required]

open Wire.Reports Wire.Reports.Receipts

/-- Both peer positions use the same host byte prefix. At the earlier position
    the peer has already applied any reported marker. It may still apply marker i. -/
def CanStillPublish (b : Binding α) (report : Option α) (i : Nat) : Prop :=
  ∃ p before after, Fits b.extent b.samples p ∧
    possible (labelsThrough p b.markers) report before ∧
    before ≤ i ∧ i < after ∧ after ≤ (labelsThrough p b.markers).length

theorem still_publish_iff [DecidableEq α] (b : Binding α) (report : Option α) (i : Nat) :
    CanStillPublish b report i ↔ b.interval.lo ≤ b.interval.hi ∧
      firstConfirmed b.labels report ≤ i ∧ i < b.labels.length := by
  constructor
  · rintro ⟨p,before,after,fit,seen,prior,later,within⟩
    obtain ⟨ok,lo,_⟩ := (publication_range b report before).mp ⟨p,fit,seen⟩
    obtain ⟨_,_,hi⟩ := (publication_range b none after).mp ⟨p,fit,within,trivial⟩
    exact ⟨ok,Nat.le_trans lo prior,Nat.lt_of_lt_of_le later hi⟩
  · rintro ⟨ok,lo,hi⟩
    refine ⟨b.interval.hi,firstConfirmed b.labels report,i+1,
      (fits_iff ..).mpr ⟨ok,Nat.le_refl _⟩,?_,lo,Nat.lt_succ_self _,hi⟩
    exact (possible_iff b.labels report _).mpr ⟨Nat.le_refl _,by omega⟩

/-- Prefix count through the last requiring checkpoint. Zero means none. -/
def lastUse (uses : Nat → Bool) : Nat → Nat
  | 0 => 0
  | n + 1 => if uses n then n + 1 else lastUse uses n

private theorem lt_lastUse (uses : Nat → Bool) (hi lo : Nat) :
    lo < lastUse uses hi ↔ ∃ i, lo ≤ i ∧ i < hi ∧ uses i = true := by
  induction hi with
  | zero => simp [lastUse]
  | succ n ih =>
    rw [lastUse]
    split
    next h =>
      exact ⟨fun lt => ⟨n, Nat.le_of_lt_succ lt, Nat.lt_succ_self _, h⟩,
        fun ⟨_,left,right,_⟩ => Nat.lt_of_le_of_lt left right⟩
    next h =>
      rw [ih]
      constructor
      · rintro ⟨i,after,before,used⟩
        exact ⟨i,after,Nat.lt_succ_of_lt before,used⟩
      · rintro ⟨i,after,before,used⟩
        have ne : i ≠ n := fun eq => h (eq ▸ used)
        exact ⟨i,after,Nat.lt_of_le_of_ne (Nat.le_of_lt_succ before) ne,used⟩

private theorem lastUse_le (uses : Nat → Bool) (hi lo : Nat) :
    lastUse uses hi ≤ lo ↔ ∀ i, lo ≤ i → i < hi → uses i = false := by
  rw [← Nat.not_lt, lt_lastUse]
  simp [not_and]

/-- For the admitted stream, a permission needed only at publication can be
    withdrawn exactly when the confirmed prefix covers its last reachable use. -/
theorem withdraw_iff [DecidableEq α] (b : Binding α) (report : Option α) (uses : Nat → Bool)
    (observed : ∃ n, b.Compatible report n) :
    (∀ i, CanStillPublish b report i → uses i = false) ↔
      lastUse uses b.labels.length ≤ firstConfirmed b.labels report := by
  obtain ⟨n,obs⟩ := observed
  have ok := ((publication_range b report n).mp obs).1
  simp only [lastUse_le, still_publish_iff, ok, true_and, and_imp]

/-- The head and the exits suffice to recover last use. An exit records
    the checkpoint before a requirement disappeared. -/
theorem lastUse_exits (uses : Nat → Bool) (n : Nat) :
    lastUse uses (n + 1) =
      if uses n then n + 1 else lastUse (fun i => uses i && !uses (i + 1)) n := by
  induction n with
  | zero => simp [lastUse]
  | succ n ih =>
    rw [lastUse]
    cases h : uses (n + 1)
    · rw [ih, lastUse]
      simp [h]
    · rfl

/-- From a settled cursor q through checkpoint k under one fixed grant. -/
def PermittedThrough (uses : P → Nat → Bool) (q k : Nat) (grant : P → Prop) : Prop :=
  ∀ i, q ≤ i → i < k → Covers (fun p => uses p i = true) grant

/-- Offset i needs its permissions at checkpoint i+1. A settled cursor q
    has already published q checkpoints. The grant stays fixed during replay. -/
def Replayable (uses : P → Nat → Bool) (head history q : Nat) (grant : P → Prop) : Prop :=
  head - history ≤ q ∧ PermittedThrough uses q head grant

/-- The earliest cursor from which withholding just p permits full replay. -/
def replayFloor (uses : P → Nat → Bool) (head history : Nat) (p : P) : Nat :=
  max (head - history) (lastUse (uses p) head)

theorem replay_iff (uses : P → Nat → Bool) (head history q : Nat) (grant : P → Prop) :
    Replayable uses head history q grant ↔
      head - history ≤ q ∧ Covers (fun p => q < replayFloor uses head history p) grant := by
  have requiredAfter (fits : head - history ≤ q) (p : P) :
      q < replayFloor uses head history p ↔ ∃ i, q ≤ i ∧ i < head ∧ uses p i = true := by
    rw [replayFloor, ← lt_lastUse]
    rw [← Nat.not_le, Nat.max_le, and_iff_right fits, Nat.not_le]
  constructor
  · rintro ⟨fits, safe⟩
    refine ⟨fits, fun p due => ?_⟩
    obtain ⟨i,lo,hi,need⟩ := (requiredAfter fits p).mp due
    exact safe i lo hi p need
  · rintro ⟨fits, safe⟩
    exact ⟨fits, fun i lo hi p need => safe p ((requiredAfter fits p).mpr ⟨i,lo,hi,need⟩)⟩

/-- With common head and retention, replay answers for all settled cursors
    and grants identify exactly the last uses clipped by retention. -/
theorem replay_summary_iff (x y : P → Nat → Bool) (head history : Nat) :
    (∀ q, q ≤ head → ∀ g, Replayable x head history q g ↔ Replayable y head history q g) ↔
      replayFloor x head history = replayFloor y head history := by
  have probe (z : P → Nat → Bool) (p : P) (q : Nat) :
      Replayable z head history q (fun a => a ≠ p) ↔ replayFloor z head history p ≤ q := by
    rw [replay_iff, covers_except]
    exact ⟨fun ⟨_,clear⟩ => Nat.le_of_not_lt clear,
      fun le => ⟨Nat.le_trans (Nat.le_max_left ..) le, Nat.not_lt_of_ge le⟩⟩
  have bound (z : P → Nat → Bool) (p : P) : replayFloor z head history p ≤ head := by
    exact Nat.max_le.mpr ⟨Nat.sub_le .., (lastUse_le _ _ _).mpr
      fun _ lo hi => False.elim (Nat.not_lt_of_ge lo hi)⟩
  constructor
  · intro same
    funext p
    have agree (q : Nat) (le : q ≤ head) :=
      (probe x p q).symm.trans ((same q le _).trans (probe y p q))
    exact Nat.le_antisymm ((agree _ (bound y p)).mpr (Nat.le_refl _))
      ((agree _ (bound x p)).mp (Nat.le_refl _))
  · intro eq q _ grant
    rw [replay_iff, replay_iff, eq]

/-- Observing how far a replay can publish distinguishes exactly the
    per-checkpoint requirements in the retained suffix. -/
theorem replay_prefix_iff (x y : P → Nat → Bool) (head history : Nat) :
    (∀ q, head - history ≤ q → ∀ k, q ≤ k → k ≤ head → ∀ g,
      PermittedThrough x q k g ↔ PermittedThrough y q k g) ↔
    (∀ i, head - history ≤ i → i < head → ∀ p, x p i = y p i) := by
  constructor
  · intro same i retained within p
    have single (z : P → Nat → Bool) :
        PermittedThrough z i (i+1) (fun a => a ≠ p) ↔ z p i = false := by
      rw [← Bool.not_eq_true, ← covers_except (fun a => z a i = true)]
      refine ⟨fun ok => ok i (Nat.le_refl _) (Nat.lt_succ_self _), ?_⟩
      intro ok j lo hi
      have eq := Nat.le_antisymm lo (Nat.le_of_lt_succ hi)
      exact eq ▸ ok
    have agree := (single x).symm.trans
      ((same i retained (i+1) (Nat.le_succ _) within _).trans (single y))
    exact Bool.eq_iff_iff.mpr (by simpa using not_congr agree)
  · intro same q retained k _ within g
    have eq (i) (lo : q ≤ i) (hi : i < k) :=
      same i (Nat.le_trans retained lo) (Nat.lt_of_lt_of_le hi within)
    exact ⟨fun ok i lo hi p need => ok i lo hi p ((eq i lo hi p).trans need),
      fun ok i lo hi p need => ok i lo hi p ((eq i lo hi p).symm.trans need)⟩

end Urex.Interest.Disclosure
