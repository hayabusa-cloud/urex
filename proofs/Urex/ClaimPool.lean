/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Reservation

namespace Urex.Receipt.Ledger

/-- A Go free head is signed. A nonempty list names the precise retained
    next pointers. Its slots are disjoint, in bounds, vacant and of one class. -/
inductive Chain (s : State) (k : Bool) : Int → List Nat → Prop
  | nil : Chain s k (-1) []
  | cons {i xs} (bound : i < s.bound) (free : (s.cells i).live = false)
      (cls : (s.cells i).control = k) (unique : i ∉ xs)
      (tail : Chain s k (s.cells i).next xs) : Chain s k (Int.ofNat i) (i::xs)

theorem Chain.member {s k head xs} (c : Chain s k head xs) (j : Nat) (mem : j ∈ xs) :
    (s.cells j).live = false ∧ (s.cells j).control = k := by
  induction c with
  | nil => simp at mem
  | cons _ free cls _ _ ih =>
    rcases List.mem_cons.mp mem with eq | rest
    · cases eq; exact ⟨free,cls⟩
    · exact ih rest

theorem Chain.transport {s k head xs} (c : Chain s k head xs) (t : State)
    (size : t.bound = s.bound) (same : ∀ j ∈ xs, t.cells j = s.cells j) : Chain t k head xs := by
  induction c with
  | nil => exact .nil
  | @cons i xs bound free cls unique tail ih =>
    have eq := same i (.head _)
    exact .cons (size ▸ bound) (eq ▸ free) (eq ▸ cls) unique
      (eq ▸ ih (fun j mem => same j (.tail _ mem)))

structure Pool (s : State) where
  lists : Bool → List Nat
  chains : ∀ k, Chain s k (s.head k) (lists k)

private def built (o n controls m : Nat) := (List.range m).foldl (prepend controls) (newState o n)

private theorem built_bound (o n k m : Nat) : (built o n k m).bound = n := by
  induction m with
  | zero => rfl
  | succ m ih => simpa [built, List.range_succ, List.foldl_append, prepend] using ih

private theorem built_lists (o n k m : Nat) (hm : m ≤ n) :
    ∃ lists : Bool → List Nat, (∀ cls, Chain (built o n k m) cls ((built o n k m).head cls) (lists cls)) ∧
      (∀ cls j, j ∈ lists cls → j < m) := by
  induction m with
  | zero => exact ⟨fun _ => [],fun _ => .nil, by simp⟩
  | succ m ih =>
    obtain ⟨ls,chains,small⟩ := ih (by omega)
    let s := built o n k m
    let cls := decide (m < k)
    let t := prepend k s m
    rw [show built o n k (m+1) = t by simp [built, List.range_succ, List.foldl_append, t, s]]
    have lift (q : Bool) : Chain t q (s.head q) (ls q) := by
      apply (chains q).transport t rfl
      intro j mem
      have ne : j ≠ m := Nat.ne_of_lt (small q j mem)
      simp [t, s, prepend, change, ne]
    refine ⟨change ls cls (m::ls cls), ?_, ?_⟩
    · intro q
      by_cases eq : q = cls
      · subst q
        have hi : m < s.bound := by rw [show s.bound = n from built_bound o n k m]; omega
        have newHead : Chain t cls (Int.ofNat m) (m::ls cls) :=
          .cons hi (by simp [t, prepend, change, emptyCell])
            (by simp [t, prepend, change, cls])
            (fun mem => Nat.lt_irrefl _ (small cls m mem)) (by simpa [t, prepend, change] using lift cls)
        simpa [t, prepend, cls, change] using newHead
      · simpa [t, prepend, change, ← show decide (m < k) = cls from rfl, eq, cls] using lift q
    · intro q j mem
      by_cases eq : q = cls
      · subst q; simp [change] at mem; rcases mem with rfl | rest
        · omega
        · exact Nat.lt_succ_of_lt (small cls j rest)
      · exact Nat.lt_succ_of_lt (small q j (by simpa [change, eq] using mem))

theorem provision_pool (o n k : Nat) : Nonempty (Pool (provision o n k)) := by
  obtain ⟨lists,chains,_⟩ := built_lists o n k n (by omega)
  exact ⟨⟨lists,chains⟩⟩

theorem Chain.uncons {s k head xs} (c : Chain s k head xs) (i : Nat) (eq : head = Int.ofNat i) :
    ∃ tail, xs = i::tail ∧ i < s.bound ∧ (s.cells i).live = false ∧ (s.cells i).control = k ∧
      i ∉ tail ∧ Chain s k (s.cells i).next tail := by
  cases c with
  | nil => cases eq
  | @cons j rest bound free cls unique tail =>
    have same : j = i := Int.ofNat.inj eq
    cases same
    exact ⟨rest,rfl,bound,free,cls,unique,tail⟩

/-- Pop the selected head while preserving the order of every other free slot. -/
def Pool.pop {s : State} (p : Pool s) (k : Bool) (i : Nat) (head : s.head k = Int.ofNat i)
    (t : State) (size : t.bound = s.bound)
    (nextHead : t.head = change s.head k (s.cells i).next)
    (untouched : ∀ j, j ≠ i → t.cells j = s.cells j) : Pool t := by
  refine ⟨change p.lists k (p.lists k).tail, ?_⟩
  obtain ⟨xs,first,_,_,cls,unique,tail⟩ := (p.chains k).uncons i head
  intro q
  by_cases eq : q = k
  · subst q
    simp [nextHead, change, first]
    exact tail.transport t size (fun j mem => untouched j (fun eq => unique (eq ▸ mem)))
  · simp [nextHead, change, eq]
    apply (p.chains q).transport t size
    intro j mem
    apply untouched
    rintro rfl
    exact eq (((p.chains q).member j mem).2.symm.trans cls)

theorem pop_pool {s : State} (p : Pool s) (k : Bool) (i : Nat) (head : s.head k = Int.ofNat i)
    (t : State) (size : t.bound = s.bound) (nextHead : t.head = change s.head k (s.cells i).next)
    (untouched : ∀ j, j ≠ i → t.cells j = s.cells j) :
    i < s.bound ∧ (s.cells i).live = false ∧ (s.cells i).control = k ∧ Nonempty (Pool t) := by
  obtain ⟨_,_,hi,free,cls,_,_⟩ := (p.chains k).uncons i head
  exact ⟨hi,free,cls,⟨p.pop k i head t size nextHead untouched⟩⟩

/-- A live cell is absent from both free chains. Return prepends precisely it. -/
def Pool.push {s : State} (p : Pool s) (i : Nat) (hi : i < s.bound) (live : (s.cells i).live = true) :
    Pool (debit .subtract s i) := by
  let k := (s.cells i).control
  let t := debit .subtract s i
  have absent (q : Bool) : i ∉ p.lists q := by
    intro mem
    have free := ((p.chains q).member i mem).1
    simp_all
  have lift (q : Bool) : Chain t q (s.head q) (p.lists q) := by
    apply (p.chains q).transport t rfl
    intro j mem
    have ne : j ≠ i := fun eq => absent q (eq ▸ mem)
    exact change_other _ _ _ _ ne
  refine ⟨change p.lists k (i::p.lists k),?_⟩
  intro q
  by_cases eq : q = k
  · subst q
    have chain : Chain t k (Int.ofNat i) (i::p.lists k) :=
      .cons hi (by simp [t, debit, change]) (by simp [t, debit, change, k]) (absent k)
        (by simpa [t, debit, change,k] using lift k)
    simpa [t, debit, change,k] using chain
  · simpa [t,debit,change,k,eq] using lift q

theorem return_pool {s : State} (p : Pool s) (i : Nat) (hi : i < s.bound) (live : (s.cells i).live = true) :
    Nonempty (Pool (debit .subtract s i)) := ⟨p.push i hi live⟩

/-- An accepted reservation names the actual class head. Exhaustion removes
    a free slot even when its generation wraps. Returned handles are validated. -/
inductive Allocated : State → Prop
  | init (owner n controls) : Allocated (provision owner n controls)
  | issue {s} (prior : Allocated s) (k i e amount) (head : s.head k = Int.ofNat i)
      (fresh : (s.cells i).generation + 1 ≠ 0) : Allocated (book s i e amount)
  | wrap {s} (prior : Allocated s) (k i) (head : s.head k = Int.ofNat i)
      (exhausted : (s.cells i).generation + 1 = 0) : Allocated (quarantine s i)
  | giveBack {s} (prior : Allocated s) (t : Reservation) (ok : validTicket s t) :
      Allocated (debit .subtract s t.slot.toNat)

theorem allocator_facts {s} (run : Allocated s) : Reachable s ∧ Nonempty (Pool s) := by
  induction run with
  | init o n k => exact ⟨.init o n k,provision_pool o n k⟩
  | issue _ k i e amount head _ ih =>
    obtain ⟨reach,⟨p⟩⟩ := ih
    obtain ⟨_,_,hi,free,cls,_⟩ := (p.chains k).uncons i head
    exact ⟨.issued reach i e amount hi free, (pop_pool p k i head (book _ i e amount) rfl
      (by simp [book,cls]) (fun j ne => change_other _ _ _ _ ne)).2.2.2⟩
  | wrap _ k i head _ ih =>
    obtain ⟨reach,⟨p⟩⟩ := ih
    obtain ⟨_,_,hi,_,cls,_⟩ := (p.chains k).uncons i head
    exact ⟨.wrapped reach i hi, (pop_pool p k i head (quarantine _ i) rfl
      (by simp [quarantine,cls]) (fun j ne => change_other _ _ _ _ ne)).2.2.2⟩
  | giveBack _ t ok ih =>
    obtain ⟨reach,⟨p⟩⟩ := ih
    exact ⟨.returned reach _ ok.2.2.1 ok.2.2.2.1, return_pool p _ ok.2.2.1 ok.2.2.2.1⟩

theorem book_head {s} (run : Allocated s) (k i e v) (head : s.head k = Int.ofNat i)
    (fresh : (s.cells i).generation+1 ≠ 0) :
    Allocated (book s i e v) ∧ Held (issuedTicket s i) (book s i e v) ∧ (s.cells i).control = k := by
  obtain ⟨reach,⟨p⟩⟩ := allocator_facts run
  obtain ⟨_,_,hi,free,cls,_⟩ := (p.chains k).uncons i head
  exact ⟨.issue run k i e v head fresh,.issue reach i e v hi free fresh,cls⟩

theorem refunded_booking {s} (run : Allocated s) (k i e v) (head : s.head k = Int.ofNat i)
    (fresh : (s.cells i).generation+1 ≠ 0) :
    let booked := book s i e v
    let finalState := debit .subtract booked i
    Allocated finalState ∧ (∀ cls a, finalState.used cls a = s.used cls a) ∧ finalState.claims = s.claims := by
  obtain ⟨allocated,held,_⟩ := book_head run k i e v head fresh
  refine ⟨.giveBack allocated (issuedTicket s i) (held_facts held).2, ?_, ?_⟩
  · intro cls a
    by_cases eq : cls = (s.cells i).control <;> simp [debit,book,change,eq]
  · funext j
    by_cases eq : j = e.slot <;> simp [debit,book,change,eq]

end Urex.Receipt.Ledger
