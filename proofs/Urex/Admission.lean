/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Framed

namespace Urex.Receipt.Framed
open Ledger

def inputAmount (n : Nat) : Vector := fun a => ([Int.ofNat (8192*n),n,0,0,2,0,0] : List Int)[a.val]!
def controlAmount : Vector := fun a => ([0,0,0,0,2,0,0] : List Int)[a.val]!
def messageAmount (spans : Nat) : Vector := fun a => ([0,0,1,Int.ofNat spans,0,0,1] : List Int)[a.val]!

def ordinaryColumns : List (Nat × Nat) := [(8192,8),(1,0),(0,1),(1,1),(0,0),(0,1),(0,0)]
def evalColumns (columns : List (Nat × Nat)) (n : Nat) : Vector := fun a =>
  let term := columns[a.val]!
  Int.ofNat (term.1*n + term.2)

theorem ordinary_amount (n : Nat) : evalColumns ordinaryColumns n = framedAmount n 8 := by
  funext ⟨j,bound⟩
  have cases : j = 0 ∨ j = 1 ∨ j = 2 ∨ j = 3 ∨ j = 4 ∨ j = 5 ∨ j = 6 := by omega
  rcases cases with h|h|h|h|h|h|h <;> subst j <;> simp [evalColumns,ordinaryColumns,framedAmount]

/-- The two successful calls in prepare book different classes. A failed
    control booking refunds the input using the saved ticket. A wrapped
    control head can independently be quarantined by the allocator. -/
theorem prepare_charges {s} (prior : Allocated s) (i j : Nat) (e : Endpoint) (n : Nat)
    (ih : s.head false = Int.ofNat i) (ig : (s.cells i).generation+1 ≠ 0)
    (ch : (book s i e (inputAmount n)).head true = Int.ofNat j)
    (cg : ((book s i e (inputAmount n)).cells j).generation+1 ≠ 0) :
    let a := book s i e (inputAmount n)
    let prepared := book a j e controlAmount
    Allocated prepared ∧ Held (issuedTicket s i) prepared ∧ Held (issuedTicket a j) prepared ∧ i ≠ j := by
  obtain ⟨a,input,_⟩ := book_head prior false i e (inputAmount n) ih ig
  obtain ⟨prepared,control,_⟩ := book_head a true j e controlAmount ch cg
  obtain ⟨_,⟨pool⟩⟩ := allocator_facts a
  obtain ⟨_,_,bound,free,_⟩ := (pool.chains true).uncons j ch
  have ne : i ≠ j := by rintro rfl; simp [book,change] at free
  exact ⟨prepared, .issueOther input j e controlAmount bound free ne,control,ne⟩

/-- The accepted echo builds its output while its input message is held. The
    input Return between Commit and TrySend preserves the chosen output ticket. -/
theorem workflow_prefix {s} (prior : Allocated s) (message out : Nat) (e : Endpoint)
    (spans size header closed : Nat) (mh : s.head false = Int.ofNat message) (mg : (s.cells message).generation+1 ≠ 0)
    (oh : (book s message e (messageAmount spans)).head false = Int.ofNat out)
    (og : ((book s message e (messageAmount spans)).cells out).generation+1 ≠ 0) :
    let msg := book s message e (messageAmount spans)
    let output := book msg out e (framedAmount ((size+8191)/8192) 8)
    let entered := debit .subtract output message
    Allocated entered ∧ Prefix 8192 header size closed (issuedTicket msg out) ⟨0,.ready⟩ entered := by
  obtain ⟨msg,input,_⟩ := book_head prior false message e (messageAmount spans) mh mg
  obtain ⟨next,held,_⟩ := book_head msg false out e (framedAmount ((size+8191)/8192) 8) oh og
  obtain ⟨_,⟨pool⟩⟩ := allocator_facts msg
  obtain ⟨_,_,bound,free,_⟩ := (pool.chains false).uncons out oh
  have ne : message ≠ out := by rintro rfl; simp [book,change] at free
  have carry := Held.issueOther input out e (framedAmount ((size+8191)/8192) 8) bound free ne
  have valid := (held_facts carry).2
  exact ⟨.giveBack next (issuedTicket s message) valid,
    .queued (.returnOther held message valid.2.2.1 valid.2.2.2.1 ne.symm)⟩

/-- The Go payload slice uses an in-block offset and a capacity-limited end. -/
theorem payload_extent (b h n off : Nat) (positive : 0 < b) (start : h ≤ off) (remaining : off < h+n) :
    let localOff := off-h
    let base := localOff/b*b
    let finish := min b (n-base)
    sliceEnd b h n off = h+base+finish ∧ finish-localOff%b = sliceEnd b h n off-off := by
  have division := Nat.mod_add_div (off-h) b
  have remainder := Nat.mod_lt (off-h) positive
  simp only [sliceEnd, Nat.not_lt.mpr start, ite_false, Nat.add_mul, Nat.one_mul]
  rw [Nat.mul_comm ((off-h)/b) b]
  omega

/-- At a cut the arrays implement Go's bounded indexing. Updating one
    selected cell preserves arbitrary pre-existing sibling contents. -/
structure Slots where
  outside : Heap
  provider : Nat
  owner : Nat
  endpointGeneration : UInt64
  recordGeneration : UInt64
  connections : Array Conn
  residents : Array Resident
  index : Fin connections.size
  residentIndex : index.val < residents.size
  slot : Fin connections[index].records.size
  endpointFresh : endpointGeneration ≠ 0

def Slots.endpoint (x : Slots) : Endpoint := ⟨some x.owner,x.index,x.endpointGeneration⟩
def Slots.handle (x : Slots) : Handle := ⟨some x.provider,x.endpoint,x.slot,x.recordGeneration⟩

def recordAt (x : Slots) (h n : Nat) (t : Reservation) (f : Flight) : Record :=
  ⟨x.recordGeneration, match f.stage with | .finished _ => .receipt | _ => .queued, result h f, -1, t,
   (match f.stage with | .running _ | .stopped .. => true | _ => false), ⟨n,f.offset⟩⟩

def Slots.heap (x : Slots) (r : Record) : Heap :=
  let c := x.connections[x.index]
  let updated := {c with endpoint := x.endpoint, records := c.records.set x.slot r}
  ⟨change x.outside.providers x.provider ⟨some x.owner, x.connections.set x.index updated⟩,
   change x.outside.residents x.owner (x.residents.set x.index ⟨x.endpointGeneration,true⟩ x.residentIndex)⟩

theorem selected_cell (x : Slots) (h n : Nat) (t : Reservation) (f : Flight) :
    matching (x.heap (recordAt x h n t f)) x.handle = some (recordAt x h n t f) := by
  simp [matching,Slots.heap,Slots.handle,Slots.endpoint,recordAt,x.endpointFresh,x.residentIndex,change]

/-- Storage in other providers has no observable role in this one-provider
    profile. The returned reservation is the one carried at admission. -/
theorem completed_prefix (p : Program) (cert : Certified p) (x : Slots) {h n closed t f s}
    (run : Prefix 8192 h n closed t f s) (done : f.stage = .finished why) :
    let r := recordAt x h n t f
    let w := x.heap r
    ∃ c cut next, (w.providers x.provider).connections[x.index.val]? = some c ∧ Published p x.handle c r cut ∧
      cut.ticket = t ∧ returnTicket .subtract s t = some next ∧ Balanced next ∧ returnTicket .subtract next t = none ∧
      (∀ j, j ≠ t.slot.toNat → next.cells j = s.cells j) ∧
      (∀ axis, next.used (s.cells t.slot.toNat).control axis = s.used (s.cells t.slot.toNat).control axis - (s.cells t.slot.toNat).amount axis) := by
  let r := recordAt x h n t f
  obtain ⟨provider,c,cut,next,owner,conn,pub,debitResult,balanced,once,others,used⟩ := prefix_returns
    (by decide : 0 < 8192) p cert (x.heap r) x.handle r run (selected_cell x h n t f)
    (by simp [r,recordAt,done]) rfl done
  have same : provider = x.provider := (Option.some.inj owner).symm
  have ticket : cut.ticket = t := pub.ticket
  subst provider
  exact ⟨c,cut,next,conn,pub,ticket,ticket ▸ debitResult,balanced,ticket ▸ once,ticket ▸ others,ticket ▸ used⟩

end Urex.Receipt.Framed
