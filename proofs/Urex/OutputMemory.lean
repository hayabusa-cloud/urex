/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Retirement
import Urex.SendOperand

namespace Urex.OutputMemory
open Receipt Retirement

structure ArrayRegion where
  base : Nat
  count : Nat
  stride : Nat

def ArrayRegion.byte (r : ArrayRegion) (i j : Nat) := r.base + i*r.stride + j
def ArrayRegion.Contains (r : ArrayRegion) (address : Nat) :=
  r.base ≤ address ∧ address < r.base + r.count*r.stride

private theorem ArrayRegion.ordered (r : ArrayRegion) (row : i < k) (col : j < r.stride) (l : Nat) :
    r.byte i j < r.byte k l := by
  have next := Nat.mul_le_mul_right r.stride (Nat.succ_le_of_lt row)
  simp only [Nat.succ_mul] at next
  unfold ArrayRegion.byte
  omega

theorem ArrayRegion.contains_byte (r : ArrayRegion) (row : i < r.count) (col : j < r.stride) :
    r.Contains (r.byte i j) :=
  ⟨by unfold byte; omega,by simpa [byte] using r.ordered row col 0⟩

theorem ArrayRegion.same_byte (r : ArrayRegion) (a : j < r.stride) (b : l < r.stride)
    (same : r.byte i j = r.byte k l) : i = k ∧ j = l := by
  have row : i = k := by
    apply Nat.le_antisymm
    · exact Nat.le_of_not_lt (fun after => Nat.ne_of_lt (r.ordered after b j) same.symm)
    · exact Nat.le_of_not_lt (fun before => Nat.ne_of_lt (r.ordered before a l) same)
  exact ⟨row,by simpa [row,byte] using same⟩

/-- Geometry of the inline header in one compiled Go record. -/
structure RecordShape where
  stride : Nat
  headerOffset : Nat
  headerSize : Nat
  fits : headerOffset + headerSize ≤ stride

/-- Two live backing allocations of one framed resident, in either address order. -/
structure Arrays (o : Owner) (shape : RecordShape) where
  recordBase : Nat
  blockBase : Nat
  apart : recordBase + o.records*shape.stride ≤ blockBase ∨ blockBase + o.outputBlocks*8192 ≤ recordBase

def Arrays.records (p : Arrays o shape) : ArrayRegion := ⟨p.recordBase,o.records,shape.stride⟩
def Arrays.blocks (p : Arrays o shape) : ArrayRegion := ⟨p.blockBase,o.outputBlocks,8192⟩
def Arrays.layout (p : Arrays o shape) (slot : Nat) : SendOperand.Layout :=
  ⟨p.records.byte slot shape.headerOffset,fun id => p.blocks.byte id 0⟩

private theorem Arrays.separate (p : Arrays o shape) (r : p.records.Contains a) (b : p.blocks.Contains a) : False := by
  have apart := p.apart
  simp only [records,blocks,ArrayRegion.Contains] at r b
  omega

inductive SealedByte (p : Arrays o shape) (slot : Nat) (ids : List Nat) : Nat → Prop where
  | header (inside : j < shape.headerSize) : SealedByte p slot ids (p.records.byte slot (shape.headerOffset+j))
  | payload {id : Nat} (owned : id ∈ ids) (inside : j < 8192) : SealedByte p slot ids (p.blocks.byte id j)

/-- Byte writes admitted by the draft, record and owner APIs. A whole-record
    clear can touch the inline header. A queued record admits only metadata stores. -/
inductive Writable (p : Arrays o shape) (s : State) : Nat → Prop where
  | record (row : i < o.records) (col : j < shape.stride)
      (allowed : (s.record i).phase ≠ .queued ∨ j < shape.headerOffset ∨ shape.headerOffset+shape.headerSize ≤ j) :
      Writable p s (p.records.byte i j)
  | draft {id : Nat} (phase : (s.record i).phase = .draft) (owned : id ∈ s.backing.held i) (inside : j < 8192) :
      Writable p s (p.blocks.byte id j)
  | outside (record : ¬ p.records.Contains addr) (block : ¬ p.blocks.Contains addr) : Writable p s addr

theorem writes_disjoint (p : Arrays o shape) (ok : Accounted o s) (row : slot < o.records)
    (queued : (s.record slot).phase = .queued) (stored : SealedByte p slot (s.backing.held slot) addr) :
    ¬ Writable p s addr := by
  have headerCol {j : Nat} (hj : j < shape.headerSize) : shape.headerOffset+j < p.records.stride := by
    have := shape.fits
    change shape.headerOffset+j < shape.stride
    omega
  have blockRow {id i : Nat} (owned : id ∈ s.backing.held i) : id < p.blocks.count :=
    OutputBacking.held_bound ok.arena.partition owned
  have otherDraft {i : Nat} (draft : (s.record i).phase = .draft) : i ≠ slot := by
    rintro rfl
    rw [queued] at draft
    contradiction
  suffices disjoint : ∀ {other}, Writable p s other → addr = other → False from fun w => disjoint w rfl
  intro other write
  cases stored with
  | header inside =>
    have loc := p.records.contains_byte row (headerCol inside)
    cases write with
    | record row' col allowed =>
      intro eq
      obtain ⟨r,c⟩ := p.records.same_byte (headerCol inside) col eq
      simp only [← r,← c,queued,ne_eq,not_true_eq_false,false_or] at allowed
      omega
    | draft _ owned col => exact fun eq => p.separate (eq ▸ loc) (p.blocks.contains_byte (blockRow owned) col)
    | outside record _ => exact fun eq => record (eq ▸ loc)
  | payload owned inside =>
    have loc := p.blocks.contains_byte (blockRow owned) inside
    cases write with
    | record row' col _ => exact fun eq => p.separate (p.records.contains_byte row' col) (eq ▸ loc)
    | draft phase other col =>
      intro eq
      obtain ⟨id,_⟩ := p.blocks.same_byte inside col eq
      exact OutputBacking.distinct_records ok.arena.partition (otherDraft phase) owned other id
    | outside _ block => exact fun eq => block (eq ▸ loc)

/-- Every store changing an address in this transition has an owner. This
    also describes bulk writes and changes outside both resident arrays. -/
def Writes (p : Arrays o shape) (s : State) (before after : Nat → UInt8) :=
  ∀ addr, after addr ≠ before addr → Writable p s addr

theorem Writes.sealed {p : Arrays o shape} (write : Writes p s before after) (ok : Accounted o s)
    (row : slot < o.records) (queued : (s.record slot).phase = .queued)
    (byte : SealedByte p slot (s.backing.held slot) addr) : after addr = before addr :=
  Decidable.byContradiction fun changed => writes_disjoint p ok row queued byte (write addr changed)

def overwrite (m : Nat → UInt8) (start length : Nat) (value : Nat → UInt8) (addr : Nat) : UInt8 :=
  if start ≤ addr ∧ addr < start+length then value (addr-start) else m addr

/-- The owner may perform any finite sequence of stores before the next
    sample. A subrange write keeps the old values elsewhere in its span. -/
inductive Stores (span : Nat → Nat → Prop) (initial : Nat → UInt8) : (Nat → UInt8) → Prop where
  | idle : Stores span initial initial
  | put (prior : Stores span initial m) (region : span start length) (value : Nat → UInt8) :
      Stores span initial (overwrite m start length value)

/-- A caller can modify any subslice of a granted span and preserve the
    surrounding bytes, including through overlapping successive writes. -/
theorem Stores.subrange (prior : Stores span initial m) (region : span start capacity)
    (offset n : Nat) (fits : offset+n ≤ capacity) (value : Nat → UInt8) :
    Stores span initial (overwrite m (start+offset) n value) := by
  let next := overwrite m (start+offset) n value
  have eq : overwrite m start capacity (fun j => next (start+j)) = next := by
    funext addr
    by_cases hit : start ≤ addr ∧ addr < start+capacity
    · simp [overwrite,hit,Nat.add_sub_of_le hit.1]
    · have miss : ¬(start+offset ≤ addr ∧ addr < start+offset+n) := by omega
      simp [next,overwrite,hit,miss]
  change Stores span initial next
  rw [← eq]
  exact prior.put region _

theorem Stores.writes (stores : Stores span initial final)
    (allowed : ∀ {start length}, span start length → ∀ j < length, Writable p s (start+j)) :
    Writes p s initial final := by
  induction stores with
  | idle => exact fun _ changed => (changed rfl).elim
  | @put m start length _ region value ih =>
    intro addr changed
    by_cases inside : start ≤ addr ∧ addr < start+length
    · have offset := allowed region (addr-start) (by omega)
      rwa [Nat.add_sub_of_le inside.1] at offset
    · exact ih addr (by simpa [overwrite,inside] using changed)

theorem sealed_through (p : Arrays o shape) (row : slot < o.records) (m : SendOperand.Memory)
    (steps : ∀ t < limit, ∃ s, Accounted o s ∧ (s.record slot).phase = .queued ∧ s.backing.held slot = ids ∧
      Writes p s (m t) (m (t+1))) (time : t ≤ limit) (sealed : SealedByte p slot ids addr) :
    m t addr = m 0 addr := by
  induction t with
  | zero => rfl
  | succ t ih =>
    obtain ⟨s,ok,queued,idsAt,write⟩ := steps t (by omega)
    exact (write.sealed ok row queued (idsAt ▸ sealed)).trans (ih (by omega))

/-- Transfer agreement on this issued slice from publication to a later
    sample. Padding, unused capacity and adjacent blocks need no initial values. -/
theorem slice_preserved (p : Arrays o shape) (slot : Nat) (ids : List Nat) (bytes : Nat → Nat → UInt8)
    (header : List UInt8) (n off : Nat) (size : header.length ≤ shape.headerSize)
    (paid : n ≤ ids.length*8192) (more : off < header.length+n)
    (stable : ∀ addr, SealedByte p slot ids addr → current addr = initial addr)
    (sealed : SendOperand.sliceAgrees initial (p.layout slot) ⟨fun i => ids[i]?.getD 0,bytes⟩ 8192 header n off) :
    SendOperand.sliceAgrees current (p.layout slot) ⟨fun i => ids[i]?.getD 0,bytes⟩ 8192 header n off := by
  intro j inside
  have eq := sealed j inside
  have bound : off+j < Framed.sliceEnd 8192 header.length n off := by omega
  by_cases first : off < header.length
  · have valid : off+j < header.length := by simpa [Framed.sliceEnd,first] using bound
    have keep := stable _ (.header (j := off+j) (Nat.lt_of_lt_of_le valid size))
    simp only [first,ite_true,Arrays.layout,ArrayRegion.byte,Nat.add_assoc] at keep eq ⊢
    exact keep.trans eq
  · have pos := (WirePrefix.funded_index 8192 n ids.length (off-header.length) (by decide) paid (by omega)).1
    have owned : ids[(off-header.length)/8192]?.getD 0 ∈ ids := by simp [List.getElem?_eq_getElem pos]
    have extent := (Framed.payload_extent 8192 header.length n off (by decide) (by omega) more).1
    have room : (off-header.length)%8192+j < 8192 := by omega
    have keep := stable _ (.payload owned room)
    simp only [first,ite_false,Arrays.layout,ArrayRegion.byte,Nat.add_zero,Nat.add_assoc] at keep eq ⊢
    exact keep.trans eq

/-- Byte contents on entry to a successful framed commit, before it writes its header. -/
def Arrays.draftBytes (p : Arrays o shape) (before : Nat → UInt8) (id j : Nat) :=
  before (p.blocks.byte id j)

/-- Encoding into the inline header preserves the producer’s physical payload on every funded slice. -/
theorem header_store_slice (p : Arrays o shape) (slot : Nat) (row : slot < o.records)
    (ids : List Nat) (bounded : ∀ id ∈ ids, id < o.outputBlocks) (h : List UInt8)
    (fits : h.length ≤ shape.headerSize) (n off : Nat) (paid : n ≤ ids.length*8192)
    (more : off < h.length+n) (before : Nat → UInt8) :
    SendOperand.sliceAgrees (overwrite before (p.layout slot).header h.length (fun j => h[j]?.getD 0))
      (p.layout slot) ⟨fun i => ids[i]?.getD 0,p.draftBytes before⟩ 8192 h n off := by
  intro j inside
  have bound : off+j < Framed.sliceEnd 8192 h.length n off := by omega
  by_cases head : off < h.length
  · have valid : off+j < h.length := by simpa [Framed.sliceEnd,head] using bound
    simp only [head,ite_true,overwrite]
    rw [ite_eq_left (by omega)]
    congr 2 <;> omega
  · have segment := (WirePrefix.funded_index 8192 n ids.length (off-h.length) (by decide) paid (by omega)).1
    let id := ids[(off-h.length)/8192]?.getD 0
    let col := (off-h.length)%8192+j
    have member : id ∈ ids := by simp [id,List.getElem?_eq_getElem segment]
    have extent := (Framed.payload_extent 8192 h.length n off (by decide) (by omega) more).1
    have room : col < 8192 := by dsimp [col]; omega
    have loc := p.blocks.contains_byte (bounded id member) room
    have outside : ¬ ((p.layout slot).header ≤ p.blocks.byte id col ∧
        p.blocks.byte id col < (p.layout slot).header+h.length) := by
      intro ⟨lo,hi⟩
      let delta := p.blocks.byte id col - (p.layout slot).header
      have diff : (p.layout slot).header + delta = p.blocks.byte id col := by
        dsimp [delta]; omega
      have within : shape.headerOffset+delta < shape.stride := by
        have limit := shape.fits
        omega
      have record := p.records.contains_byte row (j := shape.headerOffset+delta) within
      have place : p.records.byte slot (shape.headerOffset+delta) = (p.layout slot).header+delta := by
        simp [Arrays.layout,ArrayRegion.byte,Nat.add_assoc]
      rw [place,diff] at record
      exact p.separate record loc
    have same : overwrite before (p.layout slot).header h.length (fun j => h[j]?.getD 0) (p.blocks.byte id col) =
        before (p.blocks.byte id col) := ite_eq_right outside
    simpa only [head,ite_false,Arrays.draftBytes,Arrays.layout,ArrayRegion.byte,Nat.add_zero,Nat.add_assoc,id,col] using same

end Urex.OutputMemory
