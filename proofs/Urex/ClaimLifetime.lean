/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.ClaimPool

namespace Urex.Receipt.Ledger.Lifetime

/-- The free lists distinguish a virgin generation-zero cell from a cell
    permanently removed when its unsigned generation wrapped. -/
def rank {s : State} (p : Pool s) (i : Nat) : Nat :=
  let c := s.cells i
  if c.live then 2*c.generation.toNat
  else if i ∈ p.lists c.control then 2*c.generation.toNat+1 else 2*UInt64.size

private theorem chain_determined {s k head xs ys} (a : Chain s k head xs) (b : Chain s k head ys) : xs = ys := by
  induction a generalizing ys with
  | nil => cases b; rfl
  | @cons i xs bound free cls unique tail ih =>
    obtain ⟨rest,first,_,_,_,_,next⟩ := b.uncons i rfl
    rw [first,ih next]

private theorem pool_determined {s} (a b : Pool s) : a = b := by
  have lists : a.lists = b.lists := funext fun k => chain_determined (a.chains k) (b.chains k)
  cases a; cases b; congr

private theorem generation_step (g : UInt64) :
    (g+1 ≠ 0 → (g+1).toNat = g.toNat+1) ∧ (g+1 = 0 → g.toNat+1 = UInt64.size) := by
  have bound := g.toNat_lt_size
  have value := UInt64.toNat_add g 1
  have zero : g+1 = 0 ↔ (g+1).toNat = 0 := UInt64.toNat_inj.symm
  change (g+1).toNat = (g.toNat+1) % 18446744073709551616 at value
  change g.toNat < 18446744073709551616 at bound
  change _ ∧ (_ → _ = 18446744073709551616)
  by_cases fits : g.toNat+1 < 18446744073709551616
  · rw [Nat.mod_eq_of_lt fits] at value
    rw [ne_eq,zero]; omega
  · have last : g.toNat+1 = 18446744073709551616 := by omega
    rw [last,Nat.mod_self] at value
    rw [ne_eq,zero]; omega

private theorem untouched {s z : State} (p : Pool s) (q : Pool z) (j : Nat) (cell : z.cells j = s.cells j)
    (same : ∀ k, j ∈ q.lists k ↔ j ∈ p.lists k) : rank q j = rank p j := by simp [rank,cell,same]

private theorem pop_other {s : State} (p : Pool s) (k : Bool) (i : Nat) (head : s.head k = Int.ofNat i)
    (z : State) (size next other) (j : Nat) (different : j ≠ i) (cls : Bool) :
    j ∈ (p.pop k i head z size next other).lists cls ↔ j ∈ p.lists cls := by
  obtain ⟨xs,first,_,_,_,_,_⟩ := (p.chains k).uncons i head
  by_cases same : cls=k <;> simp [Pool.pop,change,first,same,different]

private theorem booked {s : State} (p : Pool s) (k : Bool) (i : Nat) (ep : Endpoint) (v : Vector)
    (head : s.head k = Int.ofNat i) (fresh : (s.cells i).generation+1 ≠ 0) (q : Pool (book s i ep v)) (j : Nat) :
    rank q j = rank p j + if j=i then 1 else 0 := by
  obtain ⟨xs,first,_,free,cls,_,_⟩ := (p.chains k).uncons i head
  let after := p.pop k i head (book s i ep v) rfl (by simp [book,cls])
    (fun a ne => change_other _ _ _ _ ne)
  rw [pool_determined q after]
  by_cases same : j=i
  · subst j
    simp [rank,book,change,free,cls,first,(generation_step _).1 fresh,Nat.mul_add]
  · simpa [same] using untouched p after j (change_other _ _ _ _ same) (pop_other p k i head _ _ _ _ j same)

private theorem exhausted {s : State} (p : Pool s) (k : Bool) (i : Nat) (head : s.head k = Int.ofNat i)
    (wrap : (s.cells i).generation+1 = 0) (q : Pool (quarantine s i)) (j : Nat) :
    rank q j = rank p j + if j=i then 1 else 0 := by
  obtain ⟨xs,first,_,free,cls,absent,_⟩ := (p.chains k).uncons i head
  let after := p.pop k i head (quarantine s i) rfl (by simp [quarantine,cls])
    (fun a ne => change_other _ _ _ _ ne)
  rw [pool_determined q after]
  by_cases same : j=i
  · subst j
    have last := (generation_step _).2 wrap
    simp [rank,quarantine,change,free,cls,first,after,Pool.pop,absent]
    omega
  · simpa [same] using untouched p after j (change_other _ _ _ _ same) (pop_other p k i head _ _ _ _ j same)

private theorem returned {s : State} (p : Pool s) (i : Nat) (bound : i < s.bound) (live : (s.cells i).live = true)
    (q : Pool (debit .subtract s i)) (j : Nat) : rank q j = rank p j + if j=i then 1 else 0 := by
  rw [pool_determined q (p.push i bound live)]
  by_cases same : j=i
  · subst j; simp [rank,debit,change,live,Pool.push]
  · simp only [same,↓reduceIte,Nat.add_zero]
    apply untouched p _ j (change_other _ _ _ _ same)
    intro k
    by_cases cls : k=(s.cells i).control <;> simp [Pool.push,change,cls,same]

/-- One physical change. An overflow consumes the free head even though Go
    reports a refusal. An invalid Return performs no physical change. -/
inductive Step : State → Nat → State → Prop where
  | grant (k i e v) (head : s.head k = Int.ofNat i) (fresh : (s.cells i).generation+1 ≠ 0) :
    Step s i (book s i e v)
  | wrap (k i) (head : s.head k = Int.ofNat i) (zero : (s.cells i).generation+1 = 0) :
    Step s i (quarantine s i)
  | spend (t : Reservation) (valid : validTicket s t) : Step s t.slot.toNat (debit .subtract s t.slot.toNat)

theorem Step.allocated {s i z} (move : Step s i z) (before : Allocated s) : Allocated z := by
  cases move with
  | grant k i e v head fresh => exact .issue before k i e v head fresh
  | wrap k i head zero => exact .wrap before k i head zero
  | spend t valid => exact .giveBack before t valid

theorem rank_step {s i z} (move : Step s i z) (p : Pool s) (q : Pool z) (j : Nat) :
    rank q j = rank p j + if j=i then 1 else 0 := by
  cases move with
  | grant k i e v head fresh => exact booked p k i e v head fresh q j
  | wrap k i head zero => exact exhausted p k i head zero q j
  | spend t valid => exact returned p _ valid.2.2.1 valid.2.2.2.1 q j

inductive Trace : State → List Nat → State → Prop where
  | nil : Trace s [] s
  | cons (move : Step s i m) (rest : Trace m word z) : Trace s (i::word) z

theorem Trace.allocated {s word z} (trace : Trace s word z) (before : Allocated s) : Allocated z := by
  induction trace with
  | nil => exact before
  | cons move _ ih => exact ih (move.allocated before)

/-- The exact number of physical changes to every slot is observable from
    its two endpoint ranks, regardless of intervening operations on siblings. -/
theorem rank_trace {s word z} (trace : Trace s word z) (start : Allocated s) (p : Pool s) (q : Pool z) (j : Nat) :
    rank q j = rank p j + word.count j := by
  induction trace with
  | nil => simp [pool_determined q p]
  | @cons s i m word z move rest ih =>
    obtain ⟨middle⟩ := (allocator_facts (move.allocated start)).2
    rw [ih (move.allocated start) middle q,rank_step move p middle j]
    by_cases same : j=i <;> simp [same,Ne.symm,Nat.add_assoc,Nat.add_comm]

/-- Handle bounds and the policy identity come from issuance. Given these,
    exact equality to a live rank is precisely the Go live/generation test. -/
theorem valid_iff_rank {s : State} (p : Pool s) (t : Reservation) (owner : t.owner = some s.owner)
    (signed : 0 ≤ t.slot) (bound : t.slot.toNat < s.bound) :
    validTicket s t ↔ rank p t.slot.toNat = 2*t.generation.toNat := by
  have limit := t.generation.toNat_lt_size
  cases live : (s.cells t.slot.toNat).live with
  | false =>
    simp only [validTicket,live,Bool.false_eq_true,false_and,and_false,rank,ite_false,false_iff]
    split <;> omega
  | true =>
    simp [validTicket,rank,live,owner,signed,bound]
    rw [← UInt64.toNat_inj]
    omega

private theorem shape {s word z} (trace : Trace s word z) : z.owner=s.owner ∧ z.bound=s.bound := by
  induction trace with
  | nil => exact ⟨rfl,rfl⟩
  | cons move _ ih => cases move <;> exact ih

/-- Copies validate after a history exactly when their slot has not changed.
    The statement includes arbitrarily many reuses and generation overflow. -/
theorem valid_through {s word z t} (trace : Trace s word z) (start : Allocated s) (valid : validTicket s t) :
    validTicket z t ↔ word.count t.slot.toNat = 0 := by
  obtain ⟨p⟩ := (allocator_facts start).2
  obtain ⟨q⟩ := (allocator_facts (trace.allocated start)).2
  have old := (valid_iff_rank p t valid.1 valid.2.1 valid.2.2.1).mp valid
  obtain ⟨owner,bound⟩ := shape trace
  rw [valid_iff_rank q t (owner ▸ valid.1) valid.2.1 (bound ▸ valid.2.2.1),rank_trace trace start p q,old]
  omega

theorem spent_forever {s t} (start : Allocated s) (valid : validTicket s t)
    (later : Trace (debit .subtract s t.slot.toNat) word z) : ¬validTicket z t := by
  rw [valid_through (.cons (.spend _ valid) later) start valid]
  simp

structure Program where
  advance : UInt64 → UInt64
  relinkOverflow : Bool
  accepts : Bool → Bool → Bool
  debit : Debit

def checked : Program := ⟨(·+1),false,(· && ·),.subtract⟩

inductive Operation where
  | reserve (cls : Bool) (endpoint : Endpoint) (amount : Vector)
  | give (ticket : Reservation)

inductive Event where
  | issued (ticket : Reservation)
  | exhausted (slot : Nat)
  | returned (ticket : Reservation)

def Event.slot : Event → Nat
  | .issued t | .returned t => t.slot.toNat
  | .exhausted i => i

def Event.grant : Event → Option Reservation
  | .issued t => some t
  | _ => none

private def stamp (s : State) (i : Nat) (g : UInt64) : State :=
  {s with cells := change s.cells i {(s.cells i) with generation := g}}

private theorem stamp_same (s : State) (i : Nat) : stamp s i (s.cells i).generation = s := by
  have cells : change s.cells i (s.cells i) = s.cells := by
    funext j; by_cases same : j=i <;> simp [change,same]
  simp [stamp,cells]

/-- A reserve that reaches head selection, or a return on this owner.
    Overflow reports a failed reservation while changing the physical state. -/
def execute (p : Program) (s : State) : Operation → Option (Event × State)
  | .reserve cls ep amount =>
    if s.head cls < 0 then none else
      let i := (s.head cls).toNat
      let g := p.advance (s.cells i).generation
      if g = 0 then
        let z := quarantine s i
        some (.exhausted i, if p.relinkOverflow then {z with head := s.head} else z)
      else some (.issued ⟨some s.owner,Int.ofNat i,g⟩,stamp (book s i ep amount) i g)
  | .give t =>
    let c := s.cells t.slot.toNat
    if t.owner = some s.owner ∧ 0 ≤ t.slot ∧ t.slot.toNat < s.bound ∧
        p.accepts c.live (c.generation == t.generation) = true then
      some (.returned t, debit p.debit s t.slot.toNat)
    else none

theorem execute_head (head : s.head cls = Int.ofNat i) (ep : Endpoint) (amount : Vector) :
    execute checked s (.reserve cls ep amount) =
      if (s.cells i).generation+1 = 0 then some (.exhausted i,quarantine s i)
      else some (.issued (issuedTicket s i),book s i ep amount) := by
  have gen : ((book s i ep amount).cells i).generation = (s.cells i).generation+1 := by simp [book,change]
  have written := stamp_same (book s i ep amount) i
  rw [gen] at written
  have nonnegative : ¬ s.head cls < 0 := head ▸ Int.not_lt.mpr (Int.natCast_nonneg i)
  simp only [execute,nonnegative,↓reduceIte]
  simp [checked,head,issuedTicket,written]

theorem execute_give (s : State) (t : Reservation) :
    execute checked s (.give t) =
      if validTicket s t then some (.returned t,debit .subtract s t.slot.toNat) else none := by
  simp [execute,checked,validTicket]

def headroom (cap used : Vector) : Vector := fun a => cap a - used a

/-- Eligible callers share one class budget and return each actual ticket
    before the next booking. Endpoints and resource vectors may vary. -/
inductive Rounds (p : Program) (gate : Vector → Vector → Prop) (cap : Vector) (cls : Bool) :
    State → List (Endpoint × Vector) → State → Prop where
  | nil : Rounds p gate cap cls s [] s
  | cons (fits : gate amount (headroom cap (s.used cls)))
      (grant : execute p s (.reserve cls ep amount) = some (.issued t,live))
      (give : execute p live (.give t) = some (.returned t,back))
      (tail : Rounds p gate cap cls back xs z) : Rounds p gate cap cls s ((ep,amount)::xs) z

def remaining (g : UInt64) := UInt64.size - 1 - g.toNat

theorem next_remaining (g : UInt64) :
    (g+1 ≠ 0 ↔ 0 < remaining g) ∧ (g+1 ≠ 0 → remaining (g+1) + 1 = remaining g) := by
  have step := generation_step g
  have bound := (g+1).toNat_lt_size
  unfold remaining
  constructor
  · constructor
    · intro fresh
      have next := step.1 fresh
      omega
    · intro fits wrap
      have last := step.2 wrap
      omega
  · intro fresh
    have next := step.1 fresh
    omega

/-- A round restores both free heads, both seven-component totals, and every
    resident's claim count. The selected cell has one fewer usable generation. -/
theorem repaid (start : Allocated s) (head : s.head cls = Int.ofNat i)
    (fresh : (s.cells i).generation+1 ≠ 0) (ep : Endpoint) (amount : Vector) :
    let back := debit .subtract (book s i ep amount) i
    Allocated back ∧ back.head = s.head ∧ back.used = s.used ∧ back.claims = s.claims ∧
      remaining (back.cells i).generation + 1 = remaining (s.cells i).generation := by
  obtain ⟨back,usage,claims⟩ := refunded_booking start cls i ep amount head fresh
  have kind := (book_head start cls i ep amount head fresh).2.2
  refine ⟨back,?_,funext (fun k => funext (usage k)),claims,?_⟩
  · funext k
    by_cases eq : k = cls <;> simp [debit,book,change,kind,eq,head]
  · simpa [debit,book,change] using (next_remaining _).2 fresh

/-- Count against the current head's remaining generations. Check each vector
    against the original class headroom because each grant is repaid in full. -/
theorem rounds_iff (gate : Vector → Vector → Prop) (cap : Vector) (start : Allocated s)
    (head : s.head cls = Int.ofNat i) (xs : List (Endpoint × Vector)) :
    (∃ z, Rounds checked gate cap cls s xs z) ↔ xs.length ≤ remaining (s.cells i).generation ∧
      ∀ req ∈ xs, gate req.2 (headroom cap (s.used cls)) := by
  induction xs generalizing s with
  | nil => exact ⟨fun _ => by simp,fun _ => ⟨_,.nil⟩⟩
  | cons req xs ih =>
    obtain ⟨ep,amount⟩ := req
    simp only [List.length_cons,List.forall_mem_cons]
    by_cases wrap : (s.cells i).generation+1 = 0
    · have empty : ¬ 0 < remaining (s.cells i).generation := fun pos => (next_remaining _).1.mpr pos wrap
      constructor
      · rintro ⟨z,h⟩
        cases h with
        | cons _ grant => simp [execute_head head,wrap] at grant
      · intro impossible
        omega
    · let t := issuedTicket s i
      let live := book s i ep amount
      let back := debit .subtract live i
      have grant : execute checked s (.reserve cls ep amount) = some (.issued t,live) := by
        simp [execute_head head,wrap,t,live]
      have valid : validTicket live t := (held_facts (book_head start cls i ep amount head wrap).2.1).2
      have give : execute checked live (.give t) = some (.returned t,back) := by
        rw [execute_give,ite_eq_left valid]
        rfl
      obtain ⟨allocated,heads,usage,_,left⟩ := repaid start head wrap ep amount
      have tail := ih allocated (heads ▸ head)
      rw [usage] at tail
      constructor
      · rintro ⟨z,h⟩
        cases h with
        | cons fits booked spent rest =>
          rw [grant] at booked
          cases booked
          rw [give] at spent
          cases spent
          obtain ⟨count,smaller⟩ := tail.mp ⟨z,rest⟩
          exact ⟨by omega,fits,smaller⟩
      · rintro ⟨count,fits,smaller⟩
        obtain ⟨z,rest⟩ := tail.mpr ⟨by omega,smaller⟩
        exact ⟨z,.cons fits grant give rest⟩

/-- Bookings available before the first refusal on immediately repaid calls.
    Quarantine can reveal a successor to a later, separate call. -/
def available (s : State) (cls : Bool) : Nat :=
  match s.head cls with
  | .ofNat i => remaining (s.cells i).generation
  | .negSucc _ => 0

theorem available_iff (gate : Vector → Vector → Prop) (cap : Vector) (start : Allocated s)
    (cls : Bool) (xs : List (Endpoint × Vector)) :
    (∃ z, Rounds checked gate cap cls s xs z) ↔ xs.length ≤ available s cls ∧
      ∀ req ∈ xs, gate req.2 (headroom cap (s.used cls)) := by
  cases head : s.head cls with
  | ofNat i => simpa only [available,head] using rounds_iff gate cap start head xs
  | negSucc n =>
    cases xs with
    | nil => exact ⟨fun _ => by simp,fun _ => ⟨_,.nil⟩⟩
    | cons r rs =>
      constructor
      · rintro ⟨_,run⟩
        cases run with
        | cons _ grant => simp [execute,head] at grant
      · simp [available,head]

def Fits (amount room : Vector) : Prop := ∀ a, 0 ≤ amount a ∧ amount a ≤ room a

def Admits (count : Nat) (room : Vector) (requests : List (Endpoint × Vector)) : Prop :=
  requests.length ≤ count ∧ ∀ r ∈ requests, Fits r.2 room

private theorem empty_bookings (ep : Endpoint) (legal : ∀ a, 0 ≤ room a) (n k : Nat) :
    Admits n room (List.replicate k (ep,fun _ => 0)) ↔ k ≤ n := by
  constructor
  · intro h; simpa using h.1
  · intro fits
    refine ⟨by simpa using fits,?_⟩
    intro r member
    rw [List.eq_of_mem_replicate member]
    exact fun a => ⟨Int.le_refl _,legal a⟩

private theorem one_unit (ep : Endpoint) (legal : ∀ a, 0 ≤ room a) (n : Nat) (i : Fin 7) (v : Int) :
    Admits n room [(ep,change (fun _ => 0) i v)] ↔ 0 < n ∧ 0 ≤ v ∧ v ≤ room i := by
  simp only [Admits,List.length_cons,List.length_nil,List.mem_singleton,forall_eq]
  constructor
  · rintro ⟨count,fits⟩
    exact ⟨count,by simpa [change] using fits i⟩
  · rintro ⟨count,positive,fits⟩
    refine ⟨count,fun j => ?_⟩
    by_cases eq : j = i
    · simpa [change,eq] using And.intro positive fits
    · simpa [change,eq] using And.intro (Int.le_refl 0) (legal j)

/-- The observation is success of the entire list, stopping at the first
    refusal. Zero-cost calls distinguish counts. With a grant available, one
    request in one resource unit distinguishes unequal headroom in that unit. -/
theorem admissions_equal_iff (ep : Endpoint) (n m : Nat) (left right : Vector)
    (leftValid : ∀ a, 0 ≤ left a) (rightValid : ∀ a, 0 ≤ right a) :
    (∀ requests, Admits n left requests ↔ Admits m right requests) ↔
      n = m ∧ (0 < n → left = right) := by
  constructor
  · intro same
    have counts k := (empty_bookings ep leftValid n k).symm.trans
      ((same _).trans (empty_bookings ep rightValid m k))
    have eq := Nat.le_antisymm ((counts n).mp (Nat.le_refl _)) ((counts m).mpr (Nat.le_refl _))
    subst m
    refine ⟨rfl,fun positive => funext fun i => ?_⟩
    have coordinate v := (one_unit ep leftValid n i v).symm.trans
      ((same _).trans (one_unit ep rightValid n i v))
    exact Int.le_antisymm ((coordinate _).mp ⟨positive,leftValid i,Int.le_refl _⟩).2.2
      ((coordinate _).mpr ⟨positive,rightValid i,Int.le_refl _⟩).2.2
  · rintro ⟨rfl,agree⟩ requests
    cases n with
    | zero => cases requests <;> simp [Admits]
    | succ n => rw [agree (Nat.zero_lt_succ n)]

def replay (p : Program) (s : State) : List Operation → List Event × State
  | [] => ([],s)
  | op::ops =>
    match execute p s op with
    | none => replay p s ops
    | some (event,mid) => let last := replay p mid ops; (event::last.1,last.2)

structure Changed (s : State) (event : Event) (z : State) : Prop where
  step : Step s event.slot z
  grant : ∀ t, event = .issued t → validTicket z t

private theorem execute_changed {s op event z} (start : Allocated s)
    (ran : execute checked s op = some (event,z)) : Changed s event z := by
  cases op with
  | reserve cls ep amount =>
    by_cases empty : s.head cls < 0
    · simp [execute,empty] at ran
    let i := (s.head cls).toNat
    have head : s.head cls = Int.ofNat i := by dsimp [i]; omega
    rw [execute_head head] at ran
    by_cases wrap : (s.cells i).generation+1 = 0
    · simp [wrap] at ran
      obtain ⟨rfl,rfl⟩ := ran
      exact ⟨.wrap cls i head wrap,by simp⟩
    · simp only [wrap,↓reduceIte,Option.some.injEq,Prod.mk.injEq] at ran
      obtain ⟨rfl,rfl⟩ := ran
      refine ⟨.grant cls i ep amount head wrap,?_⟩
      intro t eq
      cases eq
      exact (held_facts (book_head start cls i ep amount head wrap).2.1).2
  | give t =>
    rw [execute_give] at ran
    by_cases valid : validTicket s t
    · simp [valid] at ran
      obtain ⟨rfl,rfl⟩ := ran
      exact ⟨.spend t valid,by simp⟩
    · simp [valid] at ran

inductive Execution : State → List Event → State → Prop where
  | nil : Execution s [] s
  | cons (change : Changed s e m) (rest : Execution m events z) : Execution s (e::events) z

theorem replay_checked (s : State) (start : Allocated s) (ops : List Operation) :
    Execution s (replay checked s ops).1 (replay checked s ops).2 := by
  induction ops generalizing s with
  | nil => exact .nil
  | cons op ops ih =>
    cases step : execute checked s op with
    | none => simpa [replay,step] using ih s start
    | some pair =>
      obtain ⟨event,mid⟩ := pair
      have changed := execute_changed start step
      simpa [replay,step] using Execution.cons changed (ih mid (changed.step.allocated start))

theorem Execution.trace {s events z} (run : Execution s events z) : Trace s (events.map Event.slot) z := by
  induction run with
  | nil => exact .nil
  | cons changed _ ih => exact .cons changed.step ih

private theorem witnessed {s events z} (run : Execution s events z) {t : Reservation} (mem : Event.issued t ∈ events) :
    ∃ word mid, Trace s word mid ∧ t.slot.toNat ∈ word ∧ validTicket mid t := by
  induction run with
  | nil => simp at mem
  | cons ch _ ih =>
    rcases List.mem_cons.mp mem with same | later
    · exact ⟨_,_,.cons ch.step .nil,by simp [← same,Event.slot],ch.grant t same.symm⟩
    · obtain ⟨word,mid,path,hit,valid⟩ := ih later
      exact ⟨_,mid,.cons ch.step path,List.mem_cons_of_mem _ hit,valid⟩

theorem no_reissue {s events z t} (start : Allocated s) (valid : validTicket s t) (run : Execution s events z) :
    Event.issued t ∉ events := by
  intro occurrence
  obtain ⟨_,_,path,hit,live⟩ := witnessed run occurrence
  exact (Nat.ne_of_gt (List.count_pos_iff.mpr hit)) ((valid_through path start valid).mp live)

/-- No two successful bookings issue the same complete Go handle, even
    across both allocation classes, intervening refunds, and overflow. -/
theorem distinct_grants {s events z} (start : Allocated s) (run : Execution s events z) :
    (events.filterMap Event.grant).Nodup := by
  induction run with
  | nil => simp
  | @cons s e m events z ch rest ih =>
    have post := ch.step.allocated start
    cases e with
    | issued t =>
      have apart := no_reissue post (ch.grant t rfl) rest
      simp only [List.filterMap_cons,Event.grant,List.nodup_cons]
      refine ⟨?_,ih post⟩
      intro member
      obtain ⟨ev,occurs,selected⟩ := List.mem_filterMap.mp member
      cases ev <;> simp [Event.grant] at selected
      subst_vars; exact apart occurs
    | exhausted i => exact ih post
    | returned t => exact ih post

end Urex.Receipt.Ledger.Lifetime
