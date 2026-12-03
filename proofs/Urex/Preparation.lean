/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.SendQueue
import Urex.RecordPool

namespace Urex.Preparation
open Receipt Receipt.Ledger Receipt.Custody

/-- After initializing a prefix, each class head is its last inserted index.
    Neither class has spent a generation. Signed heads use -1 for an empty class. -/
private theorem prefix_layout (owner cap controls n : Nat) :
    let s := (List.range n).foldl (prepend controls) (newState owner cap)
    s.head false = (if controls < n then (n : Int) - 1 else -1) ∧
    s.head true = (min controls n : Nat) - (1 : Int) ∧ ∀ j, (s.cells j).generation = 0 := by
  induction n with
  | zero => simp [newState, emptyCell]
  | succ n ih =>
    rcases ih with ⟨ordinary, control, fresh⟩
    simp only [List.range_succ, List.foldl_append, List.foldl_cons, List.foldl_nil]
    refine ⟨?_, ?_, ?_⟩
    · by_cases before : n < controls
      · simp [prepend, change, before, ordinary, show ¬controls < n+1 by omega, show ¬controls < n by omega]
      · simp [prepend, change, before, show controls < n+1 by omega]
    · by_cases before : n < controls
      · simp [prepend, change, before, Nat.min_eq_right (by omega : n+1 ≤ controls)]
      · simp [prepend, change, before, control, Nat.min_eq_left (by omega : controls ≤ n),
          Nat.min_eq_left (by omega : controls ≤ n+1)]
    · intro j
      by_cases eq : j = n <;> simp [prepend, change, emptyCell, eq, fresh]

private def paid (w : Custody.Heap) (ep : Endpoint) (blocks i j : Nat) :=
  attach (attach w .input i ep (Framed.inputAmount blocks) false) .control j ep Framed.controlAmount true

private theorem prefix_balances (s : Ledger.State) (controls : Nat) (indices : List Nat) :
    let t := indices.foldl (prepend controls) s
    t.owner = s.owner ∧ t.used = s.used ∧ t.claims = s.claims := by
  induction indices generalizing s with
  | nil => exact ⟨rfl,rfl,rfl⟩
  | cons i _ ih => exact ih (prepend controls s i)

/-- Start at the constructor, assuming budgets fit, and derive both actual
    booking indices. The provider stores exactly these two original tickets. -/
theorem first_prepare (owner ordinary controls : Nat) (ep : Endpoint) (blocks : Nat) :
    let n := controls + 1 + (ordinary + 1)
    let w := initial owner n (controls+1)
    let i := controls + 1 + ordinary
    let ready := prepare w ep blocks true
    ready = paid w ep blocks i controls ∧
      ready.fields .input = some ⟨⟨some owner,i,1⟩, ep, Framed.inputAmount blocks, false⟩ ∧
      ready.fields .control = some ⟨⟨some owner,controls,1⟩, ep, Framed.controlAmount, true⟩ ∧
      ready.ledger.used false = Framed.inputAmount blocks ∧ ready.ledger.used true = Framed.controlAmount ∧
      ready.ledger.claims = change (fun _ => 0) ep.slot 2 := by
  let i := controls + 1 + ordinary
  let n := controls + 1 + (ordinary + 1)
  let w := initial owner n (controls+1)
  have layout := prefix_layout owner n (controls+1) n
  change w.ledger.head false = _ ∧ w.ledger.head true = _ ∧ (∀ j, (w.ledger.cells j).generation = 0) at layout
  obtain ⟨ordinaryHead, controlHead, fresh⟩ := layout
  have oh : w.ledger.head false = Int.ofNat i := by
    rw [ordinaryHead, ite_eq_left (by dsimp [n]; omega)]
    change (n : Int) - 1 = (i : Int)
    dsimp [i,n]; omega
  have ch : w.ledger.head true = Int.ofNat controls := by
    rw [controlHead, Nat.min_eq_left (by dsimp [n]; omega)]
    change ((controls+1 : Nat) : Int) - 1 = (controls : Int)
    omega
  have inputFresh : (w.ledger.cells i).generation + 1 ≠ 0 := by simp [fresh]
  have alloc := (initial_consistent owner n (controls+1)).allocated
  have cls : (w.ledger.cells i).control = false :=
    (book_head alloc false i ep (Framed.inputAmount blocks) oh inputFresh).2.2
  have sep : controls ≠ i := by dsimp [i]; omega
  let a := attach w .input i ep (Framed.inputAmount blocks) false
  have next : a.ledger.head true = Int.ofNat controls := by simp [a,attach,book,change,cls,ch]
  have nextFresh : (a.ledger.cells controls).generation + 1 ≠ 0 := by simp [a,attach,book,change,sep,fresh]
  have ac : Allocated a.ledger := (book_head alloc false i ep (Framed.inputAmount blocks) oh inputFresh).1
  have cc : (a.ledger.cells controls).control = true :=
    (book_head ac true controls ep Framed.controlAmount next nextFresh).2.2
  have cc' : (w.ledger.cells controls).control = true := by simpa [a,attach,book,change,sep] using cc
  obtain ⟨id,used,claims⟩ := prefix_balances (newState owner n) (controls+1) (List.range n)
  change w.ledger.owner = owner at id
  change w.ledger.used = (fun _ _ => 0) at used
  change w.ledger.claims = (fun _ => 0) at claims
  have field (f : Field) : w.fields f = none := rfl
  have first : acquire w .input ep (Framed.inputAmount blocks) false = a := by
    simp [acquire,field,oh,inputFresh,a]
  have second : acquire a .control ep Framed.controlAmount true = paid w ep blocks i controls := by
    have vacant : a.fields .control = none := rfl
    simp [acquire,vacant,next,nextFresh,paid,a]
  have eq : prepare w ep blocks true = paid w ep blocks i controls := by
    have input : (a.fields .input).isSome = true := rfl
    have control : ((paid w ep blocks i controls).fields .control).isSome = true := rfl
    simp [prepare,field,first,input,second,control]
  change prepare w ep blocks true = _ ∧ _ ∧ _
  rw [eq]
  refine ⟨rfl,?_,?_,?_,?_,?_⟩
  · simp [paid,attach,change,issuedTicket,fresh,id]
    simp [i]
  · simp [paid,attach,book,change,sep,issuedTicket,fresh,id]
  · funext axis
    simp [paid,attach,book,change,sep,cls,cc',used]
  · funext axis
    simp [paid,attach,book,change,sep,cls,cc',used]
  · funext j
    by_cases eq : j = ep.slot <;> simp [paid,attach,book,change,eq,claims]

/-- The first admission uses the zeroed record and pin arrays allocated by
    NewFramed. Reuse of a previously retired resident has a different premise. -/
def resident (o : Retirement.Owner) (w : Custody.Heap) : Retirement.State :=
  ⟨w,fun i => ⟨0,.vacant,⟨false,false,0,none⟩,Framed.nextRecord o.records i,⟨none,0,0⟩,false,⟨0,0⟩⟩,
   0,[],MessagePins.counts [],fun _ => 0,false,OutputBacking.prepare o.outputBlocks o.records,[]⟩

theorem first_resident (o : Retirement.Owner) (owner ordinary controls : Nat) (records : 0 < o.records) :
    let w := initial owner (controls+1+(ordinary+1)) (controls+1)
    let ready := prepare w o.endpoint o.inputBlocks true
    let s := resident o ready
    Retirement.Accounted o s ∧ SendQueue.History o.records ⟨-1,-1⟩ s [] ∧
      RecordPool.Valid ⟨o.records,s.freeHead,fun i => (s.record i).next,fun i => (s.record i).generation⟩
        ready .output := by
  let w := initial owner (controls+1+(ordinary+1)) (controls+1)
  let ready := prepare w o.endpoint o.inputBlocks true
  let s := resident o ready
  have charged := (first_prepare owner ordinary controls o.endpoint o.inputBlocks).1
  have clearMessage (i) : ready.fields (.message i) = none := by
    change (prepare w o.endpoint o.inputBlocks true).fields _ = _
    rw [charged]; rfl
  have clearOutput (i) : ready.fields (.output i) = none := by
    change (prepare w o.endpoint o.inputBlocks true).fields _ = _
    rw [charged]; rfl
  have accounted : Retirement.Accounted o s := {
    heap := prepare_stable (initially_stable ..) ..,
    outputs := by simp [s,resident],
    inputs := by simp [s,resident],
    unique := by simp [s,resident],
    counts := rfl,
    taken := by simp [s,resident],
    messageFields := by simp [s,resident,clearMessage],
    slots := by simp [s,resident],
    mode := by simp [s,resident],
    arena := .prepared,
    empty := by
      intro i _
      by_cases inside : i < o.records <;> simp [s,resident,OutputBacking.Arena.held,OutputBacking.prepare,inside] }
  refine ⟨accounted,.prepared s (by simp [s,resident]),?_⟩
  simpa [s,resident,RecordPool.empty,Nat.ne_of_gt records] using
    (RecordPool.prepare o.records ready .output clearOutput)

/-- Returning an issued head restores both free lists and the resource ledger.
    The returned cell keeps the generation assigned by the successful issue. -/
theorem refunded_head {s : Ledger.State} (ok : Allocated s) (k : Bool) (i : Nat) (e : Endpoint)
    (v : Vector) (head : s.head k = Int.ofNat i) (fresh : (s.cells i).generation+1 ≠ 0) :
    let t := debit .subtract (book s i e v) i
    t.head = s.head ∧ t.used = s.used ∧ t.claims = s.claims ∧
      (t.cells i).next = (s.cells i).next ∧ (t.cells i).generation = (s.cells i).generation+1 ∧
      ∀ j, j ≠ i → t.cells j = s.cells j := by
  obtain ⟨_,heads,used,claims,_⟩ := Lifetime.repaid ok head fresh e v
  refine ⟨heads,used,claims,?_,?_,?_⟩
  · simp [debit,book,change]
  · simp [debit,book,change]
  · intro j ne; simp [debit,book,change,ne]

/-- On control-budget refusal, the saved input ticket returns its own head.
    Unrelated fields, including every caller-held ticket, retain their bindings. -/
theorem control_refusal_at (w : Custody.Heap) (ok : Stable w) (e : Endpoint) (n i : Nat)
    (inputKey controlKey : Field) (distinct : controlKey ≠ inputKey)
    (noInput : w.fields inputKey = none) (noControl : w.fields controlKey = none)
    (head : w.ledger.head false = Int.ofNat i) (fresh : (w.ledger.cells i).generation+1 ≠ 0) :
    let t := prepare w e n false inputKey controlKey
    t.fields = w.fields ∧ t.ledger = debit .subtract (book w.ledger i e (Framed.inputAmount n)) i := by
  let a := attach w inputKey i e (Framed.inputAmount n) false
  let b : Binding := ⟨issuedTicket w.ledger i,e,Framed.inputAmount n,false⟩
  have booked : acquire w inputKey e (Framed.inputAmount n) false = a := by
    simp [acquire,noInput,head,fresh,a]
  have paid : a.fields inputKey = some b := by simp [a,b,attach,change]
  have empty : a.fields controlKey = none := by simp [a,attach,change,distinct,noControl]
  have selected : prepare w e n false inputKey controlKey = detach a inputKey b := by
    simp [prepare,noInput,noControl,booked,paid,empty]
    exact refund_field (attach_consistent ok.toConsistent noInput head fresh) paid
  rw [selected]
  refine ⟨?_,rfl⟩
  funext f
  by_cases eq : f = inputKey <;> simp [detach,a,attach,change,eq,noInput]

theorem control_refusal (w : Custody.Heap) (ok : Stable w) (e : Endpoint) (n i : Nat)
    (noInput : w.fields .input = none) (noControl : w.fields .control = none)
    (head : w.ledger.head false = Int.ofNat i) (fresh : (w.ledger.cells i).generation+1 ≠ 0) :
    let t := prepare w e n false
    t.fields = w.fields ∧ t.ledger = debit .subtract (book w.ledger i e (Framed.inputAmount n)) i :=
  control_refusal_at w ok e n i .input .control (by decide) noInput noControl head fresh

abbrev remaining := Lifetime.remaining

/-- Both successful calls on a populated ledger install the exact tickets in
    the chosen resident's fields. The control head is read after the input booking. -/
theorem booked_pair (w : Custody.Heap) (e : Endpoint) (blocks i j : Nat) (inputKey controlKey : Field)
    (distinct : controlKey ≠ inputKey) (emptyInput : w.fields inputKey = none) (emptyControl : w.fields controlKey = none)
    (inputHead : w.ledger.head false = Int.ofNat i) (inputFresh : (w.ledger.cells i).generation+1 ≠ 0)
    (controlHead : (book w.ledger i e (Framed.inputAmount blocks)).head true = Int.ofNat j)
    (controlFresh : ((book w.ledger i e (Framed.inputAmount blocks)).cells j).generation+1 ≠ 0) :
    let a := attach w inputKey i e (Framed.inputAmount blocks) false
    prepare w e blocks true inputKey controlKey = attach a controlKey j e Framed.controlAmount true := by
  let a := attach w inputKey i e (Framed.inputAmount blocks) false
  have first : acquire w inputKey e (Framed.inputAmount blocks) false = a := by
    simp [acquire,emptyInput,inputHead,inputFresh,a]
  have paid : (a.fields inputKey).isSome = true := by simp [a,attach,change]
  have vacant : a.fields controlKey = none := by simp [a,attach,change,distinct,emptyControl]
  have second : acquire a controlKey e Framed.controlAmount true = attach a controlKey j e Framed.controlAmount true := by
    change a.ledger.head true = Int.ofNat j at controlHead
    change (a.ledger.cells j).generation+1 ≠ 0 at controlFresh
    simp [acquire,vacant,controlHead,controlFresh]
  have stored : ((attach a controlKey j e Framed.controlAmount true).fields controlKey).isSome = true := by
    simp [attach,change]
  simp [prepare,emptyInput,emptyControl,first,paid,second,stored,a]

/-- Observe whether n consecutive, otherwise admissible bookings and returns
    of this head all succeed. Stop at the first quarantine. -/
def retries (g : UInt64) : Nat → Prop
  | 0 => True
  | n+1 => g+1 ≠ 0 ∧ retries (g+1) n

theorem retries_iff (g : UInt64) (n : Nat) : retries g n ↔ n ≤ remaining g := by
  unfold remaining
  induction n generalizing g with
  | zero => simp [retries]
  | succ n ih =>
    rw [retries,ih]
    have ⟨live,step⟩ := Lifetime.next_remaining g
    by_cases fresh : g+1 ≠ 0
    · have := step fresh; simp [fresh]; omega
    · have neg : ¬ 0 < Lifetime.remaining g := fun pos => fresh (live.mpr pos)
      simp [fresh]; omega

/-- A refunded input head and an untouched head agree for every shorter
    retry prefix. The old remaining capacity is the least distinguishing length. -/
theorem first_distinguishing_retry (g : UInt64) (fresh : g+1 ≠ 0) :
    (∀ n < remaining g, retries g n ↔ retries (g+1) n) ∧
      retries g (remaining g) ∧ ¬ retries (g+1) (remaining g) := by
  have step := (Lifetime.next_remaining g).2 fresh
  simp only [retries_iff,remaining]
  constructor
  · intro n bound; omega
  · omega

/-- Each observed success is an actual book followed by its corresponding
    debit. The endpoint, amount and class stay fixed between attempts. -/
inductive Repeat (k : Bool) (i : Nat) (e : Endpoint) (v : Vector) : Ledger.State → Nat → Prop where
  | nil : Repeat k i e v s 0
  | cons (head : s.head k = Int.ofNat i) (fresh : (s.cells i).generation+1 ≠ 0)
      (rest : Repeat k i e v (debit .subtract (book s i e v) i) n) : Repeat k i e v s (n+1)

theorem repeat_iff (ok : Allocated s) (head : s.head k = Int.ofNat i) (n : Nat) :
    Repeat k i e v s n ↔ n ≤ remaining (s.cells i).generation := by
  rw [← retries_iff]
  induction n generalizing s with
  | zero => exact ⟨fun _ => trivial,fun _ => .nil⟩
  | succ n ih =>
    constructor
    · intro run
      cases run with
      | cons h fresh rest =>
        have paid := (refunded_booking ok k i e v h fresh).1
        have frame := refunded_head ok k i e v h fresh
        exact ⟨fresh,frame.2.2.2.2.1 ▸ (ih paid (frame.1 ▸ h)).mp rest⟩
    · rintro ⟨fresh,left⟩
      have paid := (refunded_booking ok k i e v head fresh).1
      have frame := refunded_head ok k i e v head fresh
      exact .cons head fresh ((ih paid (frame.1 ▸ head)).mpr (frame.2.2.2.2.1 ▸ left))

/-- Immediate refusal and a refused second reservation restore the same
    balances. With budgets and head fixed, the first separating observation
    is the last run of same-head returns the untouched allocator can serve. -/
theorem refusal_observations_at (w : Custody.Heap) (ok : Stable w) (e probe : Endpoint) (blocks i : Nat)
    (inputKey controlKey : Field) (distinct : controlKey ≠ inputKey)
    (noInput : w.fields inputKey = none) (noControl : w.fields controlKey = none)
    (head : w.ledger.head false = Int.ofNat i) (fresh : (w.ledger.cells i).generation+1 ≠ 0)
    (request : Vector) :
    let t := prepare w e blocks false inputKey controlKey
    let limit := remaining (w.ledger.cells i).generation
    t.fields = w.fields ∧ t.ledger.head = w.ledger.head ∧ t.ledger.used = w.ledger.used ∧
      t.ledger.claims = w.ledger.claims ∧
      (∀ n < limit, Repeat false i probe request w.ledger n ↔ Repeat false i probe request t.ledger n) ∧
      Repeat false i probe request w.ledger limit ∧ ¬ Repeat false i probe request t.ledger limit := by
  obtain ⟨fields,afterRefund⟩ := control_refusal_at w ok e blocks i inputKey controlKey distinct noInput noControl head fresh
  obtain ⟨heads,used,claims,_,gen,_⟩ := refunded_head ok.allocated false i e (Framed.inputAmount blocks) head fresh
  have allocated := (refunded_booking ok.allocated false i e (Framed.inputAmount blocks) head fresh).1
  refine ⟨fields,afterRefund ▸ heads,afterRefund ▸ used,afterRefund ▸ claims,?_⟩
  rw [afterRefund]
  simp only [repeat_iff ok.allocated head, repeat_iff allocated (heads ▸ head),gen]
  simpa only [retries_iff] using first_distinguishing_retry _ fresh

theorem refusal_observations (w : Custody.Heap) (ok : Stable w) (e : Endpoint) (blocks i : Nat)
    (noInput : w.fields .input = none) (noControl : w.fields .control = none)
    (head : w.ledger.head false = Int.ofNat i) (fresh : (w.ledger.cells i).generation+1 ≠ 0)
    (request : Vector) :
    let t := prepare w e blocks false
    let limit := remaining (w.ledger.cells i).generation
    t.fields = w.fields ∧ t.ledger.head = w.ledger.head ∧ t.ledger.used = w.ledger.used ∧
      t.ledger.claims = w.ledger.claims ∧
      (∀ n < limit, Repeat false i e request w.ledger n ↔ Repeat false i e request t.ledger n) ∧
      Repeat false i e request w.ledger limit ∧ ¬ Repeat false i e request t.ledger limit :=
  refusal_observations_at w ok e e blocks i .input .control (by decide) noInput noControl head fresh request

end Urex.Preparation
