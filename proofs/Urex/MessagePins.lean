/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.ChunkLoans

namespace Urex.MessagePins
open Receipt

/-- A taken message owns its original slot incarnation and reservation. Each
    stored span contributes one pin, including when a sibling uses that block. -/
structure Taken where
  slot : Nat
  generation : UInt64
  charge : Reservation
  blocks : List Nat

def Taken.binding (m : Taken) (e : Endpoint) (capacity : Nat) : Custody.Binding :=
  ⟨m.charge,e,Framed.messageAmount capacity,false⟩

def counts (blocks : List Nat) := ChunkLoans.inventory id blocks

/-- The counters after any prefix of the actual return loop. The surrounding
    list covers other owners and the unvisited suffix of this message. -/
theorem release_prefix (before visited after : List Nat) :
    visited.foldl ChunkLoans.unpin (counts (before ++ visited ++ after)) = counts (before ++ after) := by
  induction visited with
  | nil => simp
  | cons b bs ih =>
    simp only [List.foldl_cons,List.append_assoc,List.cons_append]
    rw [show ChunkLoans.unpin (counts (before ++ b :: (bs ++ after))) b =
        counts (before ++ bs ++ after) by
      simpa [counts,List.append_assoc] using ChunkLoans.return_counts id before (bs ++ after) b]
    exact ih

private theorem add_at (before after : List Nat) (b : Nat) :
    ChunkLoans.pin (counts (before ++ after)) b = counts (before ++ b :: after) := by
  unfold counts ChunkLoans.pin ChunkLoans.adjust ChunkLoans.inventory
  congr 1
  · simp; omega
  · funext j
    by_cases eq : b = j <;> simp_all [eq_comm] <;> omega

/-- Group the physical pins by their outstanding message. Reserve adds an
    empty group. Extending a contiguous span, queueing, taking and refusing
    preserve the groups. A new span appends a physical ID to its owner. -/
inductive History (add : ChunkLoans.Counts → Nat → ChunkLoans.Counts)
    (release : ChunkLoans.Counts → List Nat → ChunkLoans.Counts) : List (List Nat) → ChunkLoans.Counts → Prop where
  | start : History add release [] (counts [])
  | reserve (prior : History add release groups s) : History add release ([] :: groups) s
  | span (prior : History add release (before ++ owned :: after) s) (b : Nat) :
      History add release (before ++ (owned ++ [b]) :: after) (add s b)
  | unchanged (prior : History add release groups s) : History add release groups s
  | giveBack (prior : History add release (before ++ owned :: after) s) :
      History add release (before ++ after) (release s owned)

theorem History.exact (h : History ChunkLoans.pin (fun s bs => bs.foldl ChunkLoans.unpin s) groups s) :
    s = counts groups.flatten := by
  induction h with
  | start => rfl
  | reserve _ ih => simpa using ih
  | @span before owned after _ _ b ih =>
    rw [ih]
    simpa [List.append_assoc] using add_at (before.flatten ++ owned) after.flatten b
  | unchanged _ ih => exact ih
  | @giveBack before owned after _ _ ih =>
    rw [ih]
    simpa [List.append_assoc] using release_prefix before.flatten owned after.flatten

def remaining (returned : Nat → Bool) (held : List Taken) :=
  held.filter (fun m => !returned m.slot)

def Payload (held : List Taken) (i : Nat) := ∃ m ∈ held, m.slot = i ∧ m.blocks ≠ []
def Ticket (held : List Taken) (i : Nat) := ∃ m ∈ held, m.slot = i

/-- At settlement backing can be released when the surviving spans are
    empty. Every surviving message, even an empty one, still owns a ticket. -/
theorem backing_cut (held : List Taken) (returned : Nat → Bool) :
    (counts ((remaining returned held).flatMap Taken.blocks)).total = 0 ↔
      ∀ i, Payload held i → returned i = true := by
  simp only [counts,ChunkLoans.inventory,Int.natCast_eq_zero,List.length_eq_zero_iff,
    List.flatMap_eq_nil_iff,remaining,List.mem_filter,Bool.not_eq_true']
  constructor
  · rintro h i ⟨m,mem,rfl,nonempty⟩
    cases eq : returned m.slot <;> simp_all
  · intro h m ⟨mem,kept⟩
    by_cases empty : m.blocks = []
    · exact empty
    · have yes := h m.slot ⟨m,mem,rfl,empty⟩
      simp_all

theorem ticket_cut (held : List Taken) (returned : Nat → Bool) :
    remaining returned held = [] ↔ ∀ i, Ticket held i → returned i = true := by
  simp only [remaining,List.filter_eq_nil_iff]
  constructor
  · rintro h i ⟨m,mem,rfl⟩
    simpa using h m mem
  · intro h m mem
    simpa using h _ ⟨m,mem,rfl⟩

/-- For an owner who can keep or return each issued handle, the two sets of
    slot identities are necessary and sufficient for these two eligibility
    observations under every return choice. Keeping just one slot separates
    any difference. Other classes of resident claims are held fixed. -/
theorem same_cuts_iff (xs ys : List Taken) :
    (∀ r, ((counts ((remaining r xs).flatMap Taken.blocks)).total = 0 ↔
           (counts ((remaining r ys).flatMap Taken.blocks)).total = 0) ∧
          (remaining r xs = [] ↔ remaining r ys = [])) ↔
      ∀ i, (Payload xs i ↔ Payload ys i) ∧ (Ticket xs i ↔ Ticket ys i) := by
  simp only [backing_cut,ticket_cut]
  constructor
  · intro same i
    have one (P : Nat → Prop) : (∀ j, P j → (j != i) = true) ↔ ¬ P i := by
      constructor
      · exact fun h p => by simpa using h i p
      · intro h j p
        exact bne_iff_ne.mpr (fun eq => h (eq ▸ p))
    obtain ⟨a,b⟩ := same (fun j => j != i)
    simp only [one] at a b
    have recover {P Q : Prop} (n : ¬ P ↔ ¬ Q) : P ↔ Q := by
      by_cases p : P <;> by_cases q : Q <;> simp_all
    exact ⟨recover a,recover b⟩
  · intro h r
    exact ⟨forall_congr' (fun i => imp_congr_left (h i).1),
      forall_congr' (fun i => imp_congr_left (h i).2)⟩

end Urex.MessagePins
