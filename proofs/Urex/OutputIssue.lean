/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Preparation

namespace Urex.OutputIssue
open Receipt Receipt.Custody Retirement
open Receipt.Ledger (change framedAmount issuedTicket)

def blocks (size : Nat) := (size + 8191) / 8192

def slots (o : Owner) (s : State) : RecordPool.Slots :=
  ⟨o.records,s.freeHead,fun i => (s.record i).next,fun i => (s.record i).generation⟩

/-- The physical record head names a vacant record, even when the resident
    already has sealed or queued siblings and outstanding input loans. -/
theorem head_vacant (ok : Accounted o s) (pool : RecordPool.Valid (slots o s) s.custody .output)
    (head : s.freeHead = Int.ofNat i) :
    i < o.records ∧ s.custody.fields (.output i) = none ∧ (s.record i).phase = .vacant := by
  obtain ⟨xs, chain⟩ := pool
  change RecordPool.Chain _ _ _ s.freeHead xs at chain
  rw [head] at chain
  cases chain with
  | cons bound empty _ _ =>
    refine ⟨bound,empty,?_⟩
    by_cases active : (s.record i).phase = .vacant
    · exact active
    obtain ⟨b,stored,_⟩ := ok.outputs i active
    change s.custody.fields (.output i) = none at empty
    simp [empty] at stored

/-- The successful Go branch. The signed record and claim heads, room in
    the active block stack and both generation tests are checked at entry. -/
def issue (o : Owner) (s : State) (i claim size : Nat) : State :=
  let r := s.record i
  let amount := framedAmount (blocks size) 8
  {s with custody := attach s.custody (.output i) claim o.endpoint amount false
          record := change s.record i
            ⟨r.generation+1,.draft,⟨false,false,0,none⟩,-1,issuedTicket s.custody.ledger claim⟩
          freeHead := r.next
          backing := s.backing.borrow i (blocks size)}

theorem issue_accounted (ok : Accounted o s) (pool : RecordPool.Valid (slots o s) s.custody .output)
    (head : s.freeHead = Int.ofNat i) (claimHead : s.custody.ledger.head false = Int.ofNat j)
    (claimFresh : (s.custody.ledger.cells j).generation + 1 ≠ 0)
    (recordFresh : (s.record i).generation + 1 ≠ 0) (size : Nat) (legal : size ≤ 16384)
    (room : blocks size ≤ s.backing.free.length) :
    let t := issue o s i j size
    Accounted o t ∧ RecordPool.Valid (slots o t) t.custody .output ∧
      t.backing.held i = s.backing.free.take (blocks size) ∧ t.backing.free = s.backing.free.drop (blocks size) ∧
      (let (p,w) := RecordPool.take (slots o s) s.custody .output o.endpoint (framedAmount (blocks size) 8)
       p.head = t.freeHead ∧ p.generation = (slots o t).generation ∧ w = t.custody ∧
         (∀ k ≠ i, p.next k = (t.record k).next) ∧ (t.record i).next = -1) := by
  obtain ⟨inside,empty,vacant⟩ := head_vacant ok pool head
  let n := blocks size
  let v := framedAmount n 8
  let t := issue o s i j size
  have storage : i < s.backing.records.length := by rwa [ok.arena.record_count]
  have limit : n ≤ 2 := by dsimp [n,blocks]; omega
  have get : acquire s.custody (.output i) o.endpoint v false = t.custody := by
    simp [acquire,empty,claimHead,claimFresh,t,issue,v,n]
  have stable : Stable t.custody := get ▸ (reserve_stable ok.heap (.output i))
  have held : t.backing.held i = s.backing.free.take n := by
    simp [t,issue,OutputBacking.Arena.borrow,OutputBacking.Arena.replace,OutputBacking.Arena.held,storage,n]
  have same (k : Nat) (ne : k ≠ i) : t.record k = s.record k ∧
      t.custody.fields (.output k) = s.custody.fields (.output k) ∧ t.backing.held k = s.backing.held k := by
    simp [t,issue,change,attach,ne,OutputBacking.Arena.borrow,OutputBacking.other_slot _ ne]
  have account : Accounted o t := {
    heap := stable
    outputs := by
      intro k active
      by_cases eq : k = i
      · subst k
        refine ⟨⟨issuedTicket s.custody.ledger j,o.endpoint,v,false⟩,?_,?_,rfl,rfl,?_⟩
        · simp [t,issue,attach,change,v,n]
        · simp [t,issue,change]
        · intro _
          rw [held,List.length_take,Nat.min_eq_left room]
          rfl
      · obtain ⟨r,f,b⟩ := same k eq
        simpa [r,f,b] using ok.outputs k (r ▸ active)
    inputs := by intro l hl; simpa [t,issue,attach,change] using ok.inputs l hl
    unique := ok.unique
    counts := ok.counts
    taken := by intro m hm; simpa [t,issue,attach,change] using ok.taken m hm
    messageFields := by intro k b f ep; exact ok.messageFields k b (by simpa [t,issue,attach,change] using f) ep
    slots := ok.slots
    mode := ok.mode
    arena := .borrow ok.arena storage (ok.empty i (.inl vacant)) room limit
    empty := by
      intro k done
      by_cases eq : k = i
      · simp [t,issue,change,eq] at done
      · obtain ⟨r,_,b⟩ := same k eq
        exact b.trans (ok.empty k (r ▸ done)) }
  have valid : RecordPool.Valid (slots o t) t.custody .output := by
    obtain ⟨xs,chain⟩ := pool
    change RecordPool.Chain _ _ _ s.freeHead xs at chain
    rw [head] at chain
    cases chain with
    | @cons _ tail _ _ unique rest =>
      refine ⟨tail, rest.transport (slots o t) t.custody rfl ?_ ?_⟩
      · intro k mem
        exact congrArg Record.next (same k (fun eq => unique (eq ▸ mem))).1
      · intro k mem
        exact (same k (fun eq => unique (eq ▸ mem))).2.1.trans (rest.member k mem)
  refine ⟨account,valid,held,rfl,?_⟩
  have stored : (t.custody.fields (.output i)).isSome = true := by simp [t,issue,attach,change]
  have first : (slots o s).head = Int.ofNat i := head
  have fresh : ((slots o s).generation i + 1 != 0) = true := by simpa [slots] using recordFresh
  change acquire s.custody (.output i) o.endpoint (framedAmount (blocks size) 8) false = t.custody at get
  simp only [RecordPool.take,first,RecordPool.takeFrom,RecordPool.Kind.place,Place.field,get,stored,
    fresh,Bool.true_or,ite_true]
  refine ⟨rfl,?_,rfl,fun k ne => congrArg Record.next (same k ne).1.symm,?_⟩
  · funext k
    by_cases eq : k = i <;> simp [RecordPool.pop,slots,issue,change,eq]
  · simp [issue,change]

def sealRecord (s : State) (i : Nat) : State :=
  {s with record := change s.record i {(s.record i) with phase := .sealed}}

/-- The capacity argument is the original record size. Validating the signed
    length does not change the ticket, payload backing or free lists. -/
def commit (o : Owner) (s : State) (h : Handle) (size : Nat) (length : Int) : Option (State × Nat) :=
  if h.provider = some o.provider ∧ h.endpoint = o.endpoint ∧
      h.generation = (s.record h.slot).generation ∧ (s.record h.slot).phase = .draft ∧
      0 ≤ length ∧ length ≤ (size : Int) then some (sealRecord s h.slot,length.toNat) else none

theorem seal_accounted (ok : Accounted o s) (draft : (s.record i).phase = .draft) :
    Accounted o (sealRecord s i) := by
  refine {ok with outputs := ?_, empty := ?_}
  · intro j active
    by_cases eq : j = i
    · subst j
      simpa [sealRecord,change] using ok.outputs i (by simp [draft])
    · simpa [sealRecord,change,eq] using ok.outputs j (by simpa [sealRecord,change,eq] using active)
  · intro j released
    apply ok.empty
    by_cases eq : j = i
    · subst j
      exact .inr (.inr (by simpa [sealRecord,change] using released))
    · simpa [sealRecord,change,eq] using released

private theorem seal_pool (pool : RecordPool.Valid (slots o s) s.custody .output) (i : Nat) :
    RecordPool.Valid (slots o (sealRecord s i)) s.custody .output := by
  obtain ⟨xs,chain⟩ := pool
  refine ⟨xs,chain.transport _ _ rfl ?_ (chain.member)⟩
  intro j _
  by_cases eq : j = i <;> simp [slots,sealRecord,change,eq]

/-- The only old record whose link can change at enqueue is the old queue
    tail. Both it and the newly sealed record have paid bindings, so neither
    can belong to the available record chain. -/
private theorem enqueue_pool (ok : Accounted o s) (fifo : SendQueue.History o.records ends s xs)
    (pool : RecordPool.Valid (slots o s) s.custody .output) (sealed : (s.record i).phase = .sealed) :
    RecordPool.Valid (slots o (SendQueue.enqueue ends.tail i s)) s.custody .output := by
  obtain ⟨free,chain⟩ := pool
  refine ⟨free,chain.transport _ _ rfl ?_ chain.member⟩
  intro k mem
  have empty : s.custody.fields (.output k) = none := chain.member _ mem
  have vacant : (s.record k).phase = .vacant := by
    by_cases phase : (s.record k).phase = .vacant
    · exact phase
    obtain ⟨_,field,_⟩ := ok.outputs k phase
    simp [empty] at field
  have different : k ≠ i := by intro eq; simp [eq,sealed] at vacant
  have away : (k : Int) ≠ ends.tail := by
    intro same
    have pending := fifo.represents.tail_queued same.symm
    simp [vacant] at pending
  simp [slots,SendQueue.enqueue,different,away]

/-- Issue, shorten, then admit on the same resident. The free record's
    generation and the ordinary head's original ticket occur in the FIFO. -/
theorem borrow_commit_enqueue (ok : Accounted o s) (fifo : SendQueue.History o.records ends s xs)
    (pool : RecordPool.Valid (slots o s) s.custody .output)
    (head : s.freeHead = Int.ofNat i) (claimHead : s.custody.ledger.head false = Int.ofNat j)
    (fresh : (s.custody.ledger.cells j).generation+1 ≠ 0) (recFresh : (s.record i).generation+1 ≠ 0)
    (size k : Nat) (legal : size ≤ 16384) (fits : k ≤ size) (room : blocks size ≤ s.backing.free.length) :
    let d := issue o s i j size
    let h := handle o i ((s.record i).generation+1)
    let r := sealRecord d i
    let b : Binding := ⟨issuedTicket s.custody.ledger j,o.endpoint,framedAmount (blocks size) 8,false⟩
    commit o d h size k = some (r,k) ∧ Accounted o r ∧
      r.custody.fields (.output i) = some b ∧ r.backing.held i = s.backing.free.take (blocks size) ∧
      SendQueue.History o.records (ends.push i) (SendQueue.enqueue ends.tail i r)
        (xs ++ [⟨i,h.generation,b⟩]) ∧
      Accounted o (SendQueue.enqueue ends.tail i r) ∧
      RecordPool.Valid (slots o (SendQueue.enqueue ends.tail i r)) r.custody .output := by
  obtain ⟨inside,_,vacant⟩ := head_vacant ok pool head
  let d := issue o s i j size
  let r := sealRecord d i
  have draft : (d.record i).phase = .draft := by simp [d,issue,change]
  have sealed : (r.record i).phase = .sealed := by simp [r,sealRecord,change]
  obtain ⟨balance,available,ids,_⟩ := issue_accounted ok pool head claimHead fresh recFresh size legal room
  have toSeal : SendQueue.History o.records ends r xs := fifo.other (by
    intro x mem
    have pending := fifo.represents.chain.phase mem
    have away : x.slot ≠ i := by intro eq; simp [eq,vacant] at pending
    simp [Preserves,r,d,sealRecord,issue,attach,change,away]) (by
    intro m _ queued
    by_cases eq : m = i
    · simp [eq,sealed] at queued
    · simpa [r,d,sealRecord,issue,change,eq] using queued)
  have gen : (r.record i).generation = (s.record i).generation+1 := by simp [r,d,sealRecord,issue,change]
  have field : r.custody.fields (.output i) =
      some ⟨issuedTicket s.custody.ledger j,o.endpoint,framedAmount (blocks size) 8,false⟩ := by
    simp [r,d,sealRecord,issue,attach,change]
  have paid := seal_accounted balance draft
  refine ⟨?_,paid,field,ids,toSeal.accept ⟨i,_,_⟩ inside sealed gen field ?_,
    SendQueue.enqueue_accounted paid sealed _, enqueue_pool paid toSeal (seal_pool available i) sealed⟩
  · simp [commit,handle,issue,change,fits]
  · simp [r,d,sealRecord,issue,change]

/-- BinaryStream's compact headers in the range admitted by NewFramed. -/
def header (n : Nat) : List UInt8 :=
  if n ≤ 253 then [n.toUInt8] else [254,(n/256).toUInt8,n.toUInt8]

def width (n : Nat) := if n ≤ 253 then 1 else 3

theorem header_length (n : Nat) : (header n).length = width n := by
  by_cases short : n ≤ 253 <;> simp [header,width,short]

theorem storage_iff (capacity max : Nat) :
    (∀ k ≤ max, (header k).length ≤ capacity) ↔ width max ≤ capacity := by
  simp only [header_length]
  constructor
  · intro h; exact h max (Nat.le_refl _)
  · intro h k bound
    unfold width at *
    split <;> split at h <;> omega

def wire (p : List UInt8) := header p.length ++ p

theorem wire_injective {p q : List UInt8} (same : wire p = wire q) : p = q := by
  have lengths := congrArg List.length same
  simp only [wire,List.length_append,header_length,width] at lengths
  have eq : p.length = q.length := by split at lengths <;> split at lengths <;> omega
  simpa [wire,eq] using same

/-- Each further one-block request runs the physical borrow on the next
    spare record. Budget, fresh slots and owner eligibility suffice for the
    probes. The experiment stops on its first refusal or when fuel runs out. -/
def probes (a : OutputBacking.Arena) (slot : Nat) : Nat → Nat
  | 0 => 0
  | n+1 => if a.free.isEmpty then 0 else 1 + probes (a.borrow slot 1) (slot+1) n

theorem probe_count (a : OutputBacking.Arena) (slot fuel : Nat) :
    probes a slot fuel = min fuel a.free.length := by
  induction fuel generalizing a slot with
  | zero => rfl
  | succ n ih =>
    cases free : a.free with
    | nil => simp [probes,free]
    | cons b tail => simp [probes,free,ih,OutputBacking.Arena.borrow,OutputBacking.Arena.replace]; omega

/-- On a two-block arena with two spare probe records, the peer bytes and
    one fixed caller experiment recover exactly the committed payload and the
    original block count. Unused suffix contents, addresses and time are hidden. -/
def observe (a : OutputBacking.Arena) (i size : Nat) (p : List UInt8) :=
  (wire p,probes (a.borrow i (blocks size)) (i+1) 2)

theorem same_observations_iff (a b : OutputBacking.Arena) (i j x y : Nat) (p q : List UInt8)
    (left : a.free.length = 2) (right : b.free.length = 2) (xmax : x ≤ 16384) (ymax : y ≤ 16384) :
    observe a i x p = observe b j y q ↔ p = q ∧ blocks x = blocks y := by
  have xb : blocks x ≤ 2 := by unfold blocks; omega
  have yb : blocks y ≤ 2 := by unfold blocks; omega
  simp only [observe,Prod.mk.injEq,probe_count,OutputBacking.Arena.borrow,OutputBacking.Arena.replace,
    List.length_drop,left,right]
  constructor
  · rintro ⟨w,count⟩
    exact ⟨wire_injective w,by omega⟩
  · rintro ⟨rfl,equal⟩; simp [equal]

/-- Every retained block count between the committed and configured size
    classes is achievable by an actual requested size. -/
theorem possible_charges (k max b : Nat) (allowed : k ≤ max) :
    (∃ size, k ≤ size ∧ size ≤ max ∧ blocks size = b) ↔ blocks k ≤ b ∧ b ≤ blocks max := by
  unfold blocks
  constructor
  · rintro ⟨size,lo,hi,eq⟩; omega
  · rintro ⟨lo,hi⟩
    cases b with
    | zero => exact ⟨k,Nat.le_refl _,allowed,by omega⟩
    | succ n =>
      by_cases first : k ≤ 8192*n+1
      · exact ⟨8192*n+1,first,by omega,by omega⟩
      · exact ⟨k,Nat.le_refl _,allowed,by omega⟩

end Urex.OutputIssue
