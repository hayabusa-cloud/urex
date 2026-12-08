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

private theorem lastUse_le (uses : Nat → Bool) (hi lo : Nat) :
    lastUse uses hi ≤ lo ↔ ∀ i, lo ≤ i → i < hi → uses i = false := by
  induction hi with
  | zero => simp [lastUse]
  | succ n ih =>
    cases h : uses n with
    | true =>
      simp only [lastUse, h, ↓reduceIte]
      constructor
      · intro bound i after before
        omega
      · intro all
        by_cases after : lo ≤ n
        · have bad := all n after (Nat.lt_succ_self _)
          simp [h] at bad
        · omega
    | false =>
      simp only [lastUse, h, Bool.false_eq_true, ↓reduceIte, ih]
      constructor
      · intro all i after before
        by_cases eq : i = n
        · simpa [eq] using h
        · exact all i after (by omega)
      · intro all i after before
        exact all i after (by omega)

/-- For the admitted stream, a permission needed only at publication can be
    withdrawn exactly when the confirmed prefix covers its last reachable use. -/
theorem withdraw_iff [DecidableEq α] (b : Binding α) (report : Option α) (uses : Nat → Bool)
    (observed : ∃ n, b.Compatible report n) :
    (∀ i, CanStillPublish b report i → uses i = false) ↔
      lastUse uses b.labels.length ≤ firstConfirmed b.labels report := by
  obtain ⟨n,obs⟩ := observed
  have ok := ((publication_range b report n).mp obs).1
  simp only [lastUse_le, still_publish_iff, ok, true_and, and_imp]

end Urex.Interest.Disclosure
