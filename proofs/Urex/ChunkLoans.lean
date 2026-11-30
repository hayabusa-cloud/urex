/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Custody

namespace Urex.ChunkLoans

universe u
variable {ι : Type u}

/-- The owner's endpoint-wide count and count for each physical block. -/
structure Counts where
  total : Int
  onBlock : Nat → Int

def inventory (place : ι → Nat) (held : List ι) : Counts :=
  ⟨held.length, fun b => (held.map place).count b⟩

def adjust (total block : Int → Int) (s : Counts) (b : Nat) : Counts :=
  ⟨total s.total, fun j => if j = b then block (s.onBlock j) else s.onBlock j⟩

def pin := adjust (· + 1) (· + 1)
def unpin := adjust (· - 1) (· - 1)

theorem retain_counts (place : ι → Nat) (held : List ι) (id : ι) :
    pin (inventory place held) (place id) = inventory place (id :: held) := by
  unfold pin adjust inventory
  congr 1
  funext b
  by_cases eq : place id = b <;> simp_all [eq_comm]

theorem return_counts (place : ι → Nat) (before after : List ι) (id : ι) :
    unpin (inventory place (before ++ id :: after)) (place id) = inventory place (before ++ after) := by
  unfold unpin adjust inventory
  congr 1
  · simp
    omega
  · funext b
    by_cases eq : place id = b <;> simp_all [eq_comm] <;> omega

/-- The identifiers denote independent issued tickets. Copies use the same
    identifier; returning an absent ticket has no effect on these counters. -/
inductive History (place : ι → Nat) (add sub : Counts → Nat → Counts) : List ι → Counts → Prop where
  | start : History place add sub [] (inventory place [])
  | retain {id : ι} (prior : History place add sub held s) (fresh : id ∉ held) :
      History place add sub (id :: held) (add s (place id))
  | giveBack {id : ι} (prior : History place add sub (before ++ id :: after) s) :
      History place add sub (before ++ after) (sub s (place id))
  | refused (prior : History place add sub held s) : History place add sub held s

theorem History.exact (h : History place pin unpin held s) : s = inventory place held := by
  induction h with
  | start => rfl
  | retain _ _ ih => rw [ih,retain_counts]
  | giveBack _ ih => rw [ih,return_counts]
  | refused _ ih => exact ih

abbrev Tickets (ι : Type u) := ι → Prop

def Includes (small large : Tickets ι) := ∀ i, small i → large i

private theorem inc_self (s : Tickets ι) : Includes s s := fun _ h => h
private theorem inc_trans {s t u : Tickets ι} (h : Includes s t) (k : Includes t u) :
    Includes s u := fun i hi => k i (h i hi)

/-- A candidate block can be used when all its blockers were returned. -/
def Ready (blocks : List (Tickets ι)) (returned : Tickets ι) :=
  ∃ blockers ∈ blocks, Includes blockers returned

def Minimal (blocks : List (Tickets ι)) (r : Tickets ι) :=
  Ready blocks r ∧ ∀ s, Ready blocks s → Includes s r → Includes r s

private theorem minimalMember (xs : List (Tickets ι)) (h : Ready xs r) :
    ∃ s ∈ xs, Includes s r ∧ ∀ t ∈ xs, Includes t s → Includes s t := by
  classical
  induction xs with
  | nil => simp [Ready] at h
  | cons b bs ih =>
    by_cases tail : Ready bs r
    · obtain ⟨s,hs,sr,least⟩ := ih tail
      by_cases below : Includes b s
      · refine ⟨b,List.mem_cons_self,inc_trans below sr,?_⟩
        intro t ht tb
        obtain rfl | ht := List.mem_cons.mp ht
        · exact inc_self _
        · exact inc_trans below (least _ ht (inc_trans tb below))
      · refine ⟨s,List.mem_cons_of_mem _ hs,sr,?_⟩
        intro t ht ts
        obtain rfl | ht := List.mem_cons.mp ht
        · exact (below ts).elim
        · exact least _ ht ts
    · obtain ⟨s,hs,sr⟩ := h
      obtain rfl | hs := List.mem_cons.mp hs
      · refine ⟨s,List.mem_cons_self,sr,?_⟩
        intro t ht ts
        obtain rfl | ht := List.mem_cons.mp ht
        · exact inc_self _
        · exact (tail ⟨_,ht,inc_trans ts sr⟩).elim
      · exact (tail ⟨_,hs,sr⟩).elim

theorem minimal_suffices (xs : List (Tickets ι)) (r : Tickets ι) :
    Ready xs r ↔ ∃ m, Minimal xs m ∧ Includes m r := by
  constructor
  · intro h
    obtain ⟨m,hm,mr,least⟩ := minimalMember xs h
    refine ⟨m,⟨⟨m,hm,inc_self _⟩,?_⟩,mr⟩
    rintro s ⟨t,ht,ts⟩ sm
    exact inc_trans (least t ht (inc_trans ts sm)) ts
  · rintro ⟨_,⟨⟨b,hb,bm⟩,_⟩,mr⟩
    exact ⟨b,hb,inc_trans bm mr⟩

/-- The inclusion-minimal return sets are the exact observation of future
    yes/no rotation over all return choices, including overlapping blockers. -/
theorem admission_iff_minimal (xs ys : List (Tickets ι)) :
    (∀ r, Ready xs r ↔ Ready ys r) ↔ (∀ m, Minimal xs m ↔ Minimal ys m) := by
  constructor
  · intro h m
    simp only [Minimal,h]
  · intro h r
    rw [minimal_suffices xs, minimal_suffices ys]
    simp only [h]

def fiber (place : ι → Nat) (held : List ι) (b : Nat) : Tickets ι :=
  fun i => i ∈ held ∧ place i = b

def returned (r : ι → Bool) (held : List ι) := held.filter (fun i => !r i)

theorem block_free (place : ι → Nat) (r : ι → Bool) (held : List ι) (b : Nat) :
    (inventory place (returned r held)).onBlock b = 0 ↔ Includes (fiber place held b) (fun i => r i) := by
  simp only [inventory,returned,Int.natCast_eq_zero,List.count_eq_zero,List.mem_map,List.mem_filter,
    Bool.not_eq_true',not_exists,not_and,Includes,fiber]
  constructor
  · intro h i hi
    cases e : r i
    · exact False.elim (h i ⟨hi.1,e⟩ hi.2)
    · rfl
  · intro h i hi eq
    have y := h i ⟨hi.1,eq⟩
    simp_all

theorem rotation_iff (place : ι → Nat) (held : List ι) (eligible : List Nat) (r : ι → Bool) :
    (∃ b ∈ eligible, (inventory place (returned r held)).onBlock b = 0) ↔
      Ready (eligible.map (fiber place held)) (fun i => r i) := by
  constructor
  · rintro ⟨b,hb,free⟩
    exact ⟨_,List.mem_map.mpr ⟨b,hb,rfl⟩,(block_free ..).mp free⟩
  · rintro ⟨f,hf,fr⟩
    obtain ⟨b,hb,rfl⟩ := List.mem_map.mp hf
    exact ⟨b,hb,(block_free ..).mpr fr⟩

/-- The active block is tried first, then each positive cyclic offset. -/
def otherBlocks (n active : Nat) :=
  (List.range (n-1)).map (fun j => (active+(j+1)) % n)

theorem cyclic_members (activeIn : active < n) (b : Nat) :
    b ∈ active :: otherBlocks n active ↔ b < n := by
  simp only [otherBlocks,List.mem_cons,List.mem_map,List.mem_range]
  constructor
  · rintro (rfl | ⟨_,_,rfl⟩)
    · exact activeIn
    · exact Nat.mod_lt _ (by omega)
  · intro bound
    by_cases equal : b = active
    · exact Or.inl equal
    · right
      by_cases later : active < b
      · refine ⟨b-active-1,by omega,?_⟩
        rw [show active+(b-active-1+1) = b by omega, Nat.mod_eq_of_lt bound]
      · refine ⟨n-active+b-1,by omega,?_⟩
        rw [show active+(n-active+b-1+1) = n+b by omega, Nat.add_mod_left, Nat.mod_eq_of_lt bound]

/-- If each eligible block is initially pinned, one distinct-ticket fiber per
    block is necessary to identify readiness. The observation forgets the
    physical block names. -/
theorem saturated_partition (place : ι → Nat) (held : List ι) (eligible : List Nat)
    (pinned : ∀ b ∈ eligible, ∃ i, fiber place held b i) (r : Tickets ι) :
    Minimal (eligible.map (fiber place held)) r ↔
      ∃ b ∈ eligible, ∀ i, r i ↔ fiber place held b i := by
  constructor
  · rintro ⟨⟨f,hf,fr⟩,least⟩
    obtain ⟨b,hb,rfl⟩ := List.mem_map.mp hf
    have back := least _ ⟨_,List.mem_map.mpr ⟨b,hb,rfl⟩,inc_self _⟩ fr
    exact ⟨b,hb,fun i => ⟨back i,fr i⟩⟩
  · rintro ⟨b,hb,same⟩
    refine ⟨⟨_,List.mem_map.mpr ⟨b,hb,rfl⟩,fun i hi => (same i).mpr hi⟩,?_⟩
    rintro s ⟨f,hf,fs⟩ sr
    obtain ⟨c,hc,rfl⟩ := List.mem_map.mp hf
    obtain ⟨i,pinC⟩ := pinned c hc
    have pinB := (same i).mp (sr i (fs i pinC))
    have eq := pinC.2.symm.trans pinB.2
    subst c
    exact fun j hj => fs j ((same j).mp hj)

/-- Every return set is selectable by the holder of the live tickets.
    Two saturated layouts agree on all those choices exactly when their
    families of nonempty ticket groups agree, independent of physical labels. -/
theorem partition_iff (p q : ι → Nat) (xs ys : List ι) (bs cs : List Nat)
    (hp : ∀ b ∈ bs, ∃ i, fiber p xs b i) (hq : ∀ c ∈ cs, ∃ i, fiber q ys c i) :
    (∀ r : ι → Bool, Ready (bs.map (fiber p xs)) (fun i => r i) ↔
                     Ready (cs.map (fiber q ys)) (fun i => r i)) ↔
    (∀ group : Tickets ι, (∃ b ∈ bs, ∀ i, group i ↔ fiber p xs b i) ↔
                          (∃ c ∈ cs, ∀ i, group i ↔ fiber q ys c i)) := by
  classical
  simp only [← saturated_partition p xs bs hp, ← saturated_partition q ys cs hq, ← admission_iff_minimal]
  constructor
  · intro h group
    simpa only [decide_eq_true_eq] using h (fun i => decide (group i))
  · exact fun h r => h (fun i => r i)

open Receipt.Custody

def waiterAmount : Receipt.Ledger.Vector := fun axis => if axis.val = 6 then 1 else 0

theorem retain_cut {w : Heap} {id slot : Nat} (ok : Consistent w)
    (empty : w.fields (.chunkLoan id) = none) (head : w.ledger.head false = Int.ofNat slot)
    (fresh : (w.ledger.cells slot).generation+1 ≠ 0) (ep : Receipt.Endpoint) :
    let booked := acquire w (.chunkLoan id) ep waiterAmount false
    Consistent booked ∧ booked.fields (.chunkLoan id) =
      some ⟨Receipt.Ledger.issuedTicket w.ledger slot,ep,waiterAmount,false⟩ := by
  refine ⟨acquire_consistent ok,?_⟩
  simp [acquire,empty,head,fresh,attach,Receipt.Ledger.change]

/-- At settled last return, the backing ticket can be refunded first. The
    caller's separate waiter ticket still validates at the intermediate cut. -/
def backingCut (w : Heap) (settled : Bool) (left : Int) :=
  if settled && left == 0 then refund w .input else w

theorem return_cut {w : Heap} {id : Nat} (ok : Consistent w) (ticket : w.fields (.chunkLoan id) = some loan)
    (settled : Bool) (left : Int) :
    let mid := backingCut w settled left
    Consistent mid ∧ mid.fields (.chunkLoan id) = some loan ∧
    (Receipt.Ledger.returnTicket .subtract mid.ledger loan.ticket =
      some (refund mid (.chunkLoan id)).ledger) ∧
    (Receipt.Ledger.returnTicket .subtract (refund mid (.chunkLoan id)).ledger loan.ticket = none) := by
  let mid := backingCut w settled left
  have basis : Consistent mid := by
    dsimp [mid,backingCut]
    split <;> first | exact refund_consistent ok | exact ok
  have saved : mid.fields (.chunkLoan id) = some loan := by
    dsimp [mid,backingCut]
    split
    · cases old : w.fields .input with
      | none => simpa [refund,old] using ticket
      | some backing => rw [refund_field ok old]; simpa [detach,Receipt.Ledger.change] using ticket
    · exact ticket
  have debits := return_field basis saved
  change Consistent mid ∧ mid.fields (.chunkLoan id) = some loan ∧
    Receipt.Ledger.returnTicket .subtract mid.ledger loan.ticket =
      some (refund mid (.chunkLoan id)).ledger ∧
    Receipt.Ledger.returnTicket .subtract (refund mid (.chunkLoan id)).ledger loan.ticket = none
  rw [refund_field basis saved]
  exact ⟨basis,saved,debits.2.1,debits.2.2.1⟩

end Urex.ChunkLoans
