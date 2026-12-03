/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.OutputMemory
import Urex.IssuedSend

namespace Urex.DraftView
open OutputMemory

def extent (size segment : Nat) := min 8192 (size - segment*8192)

def start (base : Nat) (ids : List Nat) (k : Nat) := base + (ids[k]?.getD 0)*8192

def address (base : Nat) (ids : List Nat) (j : Nat) := start base ids (j/8192) + j%8192

def ranges (base : Nat) (ids : List Nat) (size : Nat) :=
  (List.range ids.length).map fun k => (start base ids k, extent size k)

variable {ids : List Nat}

private theorem segment_bound (funded : ids.length = OutputIssue.blocks size) (inside : j < size) :
    j/8192 < ids.length := by rw [funded]; unfold OutputIssue.blocks; omega

private theorem address_in_block (base : Nat) (ids : List Nat) (k col : Nat) (within : col < 8192) :
    address base ids (k*8192+col) = start base ids k+col := by
  have div : (k*8192+col)/8192 = k := by omega
  have rem : (k*8192+col)%8192 = col := by omega
  simp only [address,div,rem]

/-- The union of the writable segments is exactly the image of the borrowed logical bytes.
    In particular a short last block contributes none of its unused suffix. -/
theorem footprint (funded : ids.length = OutputIssue.blocks size) (base addr : Nat) :
    (∃ r ∈ ranges base ids size, r.1 ≤ addr ∧ addr < r.1+r.2) ↔
      ∃ j < size, address base ids j = addr := by
  constructor
  · rintro ⟨r,mem,low,high⟩
    obtain ⟨k,_,rfl⟩ := List.mem_map.mp mem
    change start base ids k ≤ addr at low
    change addr < start base ids k + extent size k at high
    let col := addr - start base ids k
    have colBound : col < 8192 := by dsimp [col,extent] at *; omega
    refine ⟨k*8192+col,?_,?_⟩
    · dsimp [extent,col] at *; omega
    · rw [address_in_block _ _ _ _ colBound]
      dsimp [col]
      omega
  · rintro ⟨j,inside,rfl⟩
    refine ⟨_,List.mem_map.mpr ⟨j/8192,List.mem_range.mpr (segment_bound funded inside),rfl⟩,?_⟩
    change start base ids (j/8192) ≤ address base ids j ∧
      address base ids j < start base ids (j/8192) + extent size (j/8192)
    unfold address extent
    omega

private def logical (base : Nat) (ids : List Nat) (a : Nat) :=
  ids.idxOf ((a-base)/8192)*8192 + (a-base)%8192

private theorem logical_address (funded : ids.length = OutputIssue.blocks size) (unique : ids.Nodup)
    (base : Nat) (inside : j < size) : logical base ids (address base ids j) = j := by
  have valid := segment_bound funded inside
  let id := ids[j/8192]
  have offset : address base ids j - base = id*8192+j%8192 := by
    simp [address,start,List.getElem?_eq_getElem valid,id]
    omega
  have block : (id*8192+j%8192)/8192 = id := by omega
  have col : (id*8192+j%8192)%8192 = j%8192 := by omega
  rw [logical,offset,block,col,unique.idxOf_getElem _ valid]
  omega

/-- One overwrite within a live segment. Its bytes are the values to store
    for this operation, including values copied from an overlapping source. -/
structure Edit where
  segment : Nat
  offset : Nat
  count : Nat
  bytes : Nat → UInt8

def Edit.allowed (e : Edit) (size : Nat) :=
  e.segment < OutputIssue.blocks size ∧ e.offset+e.count ≤ extent size e.segment

def Edit.write (e : Edit) (segmentBase : Nat) (m : Nat → UInt8) :=
  overwrite m (segmentBase+e.offset) e.count e.bytes

def applyEdits (segmentBase : Nat → Nat) (initial : Nat → UInt8) (edits : List Edit) :=
  edits.foldl (fun m e => e.write (segmentBase e.segment) m) initial

private theorem write_agrees (funded : ids.length = OutputIssue.blocks size) (unique : ids.Nodup)
    (base : Nat) (e : Edit) (within : e.offset+e.count ≤ extent size e.segment)
    (same : ∀ j < size, heap (address base ids j) = payload j) (j : Nat) (inside : j < size) :
    e.write (start base ids e.segment) heap (address base ids j) = e.write (e.segment*8192) payload j := by
  let first := start base ids e.segment
  let a := address base ids j
  change overwrite heap (first+e.offset) e.count e.bytes a = overwrite payload (e.segment*8192+e.offset) e.count e.bytes j
  unfold extent at within
  by_cases hit : e.segment*8192+e.offset ≤ j ∧ j < e.segment*8192+e.offset+e.count
  · have col : j-e.segment*8192 < 8192 := by omega
    have whereAt : a = first+(j-e.segment*8192) := by
      have eq := address_in_block base ids e.segment _ col
      rwa [Nat.add_sub_of_le (show e.segment*8192 ≤ j by omega)] at eq
    have physical : first+e.offset ≤ a ∧ a < first+e.offset+e.count := by omega
    have index : a-(first+e.offset) = j-(e.segment*8192+e.offset) := by omega
    simp [overwrite,physical,hit,index]
  · have miss : ¬(first+e.offset ≤ a ∧ a < first+e.offset+e.count) := by
      intro phys
      let col := a-first
      have small : col < 8192 := by dsimp [col]; omega
      have live : e.segment*8192+col < size := by dsimp [col]; omega
      have loc : address base ids (e.segment*8192+col) = a := by
        rw [address_in_block _ _ _ _ small]
        change first+(a-first) = a
        omega
      have eq := congrArg (logical base ids) loc
      change logical base ids (address base ids (e.segment*8192+col)) = logical base ids (address base ids j) at eq
      rw [logical_address funded unique base live,logical_address funded unique base inside] at eq
      apply hit
      dsimp [col] at eq
      omega
    simpa [overwrite,miss,hit] using same j inside

/-- Replay the same finite sequence on physical and logical segments. Later
    writes prevail on overlaps and every untouched byte keeps its prior value. -/
theorem replay (funded : ids.length = OutputIssue.blocks size) (unique : ids.Nodup) (base : Nat)
    (edits : List Edit) (legal : ∀ e ∈ edits, e.allowed size)
    (prior : Stores (fun a n => (a,n) ∈ ranges base ids size) initial heap)
    (same : ∀ j < size, heap (address base ids j) = payload j) :
    let final := applyEdits (start base ids) heap edits
    let result := applyEdits (·*8192) payload edits
    Stores (fun a n => (a,n) ∈ ranges base ids size) initial final ∧
      ∀ j < size, final (address base ids j) = result j := by
  induction edits generalizing heap payload with
  | nil => exact ⟨prior,same⟩
  | cons e tail ih =>
    have valid := legal e List.mem_cons_self
    have grant : (start base ids e.segment,extent size e.segment) ∈ ranges base ids size :=
      List.mem_map.mpr ⟨e.segment,List.mem_range.mpr (funded ▸ valid.1),rfl⟩
    exact ih (fun f mem => legal f (List.mem_cons_of_mem _ mem))
      (prior.subrange grant e.offset e.count valid.2 e.bytes) (write_agrees funded unique base e valid.2 same)

private theorem fill_ranges (rs : List (Nat × Nat)) (ok : ∀ r ∈ rs, span r.1 r.2)
    (prior : Stores span initial m)
    (covered : ∀ a, final a ≠ m a → ∃ r ∈ rs, r.1 ≤ a ∧ a < r.1+r.2) :
    Stores span initial final := by
  induction rs generalizing m with
  | nil =>
    have eq : final = m := funext fun a => by
      apply Decidable.byContradiction
      intro ne
      simpa using covered a ne
    exact eq ▸ prior
  | cons r rs ih =>
    let write := fun j => final (r.1+j)
    apply ih (fun s mem => ok s (by simp [mem])) (prior.put (ok r (by simp)) write)
    intro a changed
    by_cases here : r.1 ≤ a ∧ a < r.1+r.2
    · simp [overwrite,here,write,Nat.add_sub_of_le here.1] at changed
    · obtain ⟨s,mem,covers⟩ := covered a (by simpa [overwrite,here] using changed)
      rcases List.mem_cons.mp mem with eq | tail
      · exact (here (eq ▸ covers)).elim
      · exact ⟨s,tail,covers⟩

/-- Every sequence of writes through live views fixes the complement of the draft.
    Conversely, one write per returned segment suffices for any such heap change. -/
theorem writes_iff (funded : ids.length = OutputIssue.blocks size) (base : Nat) :
    Stores (fun a n => (a,n) ∈ ranges base ids size) before after ↔
      ∀ a, after a ≠ before a → ∃ j < size, address base ids j = a := by
  constructor
  · intro writes
    induction writes with
    | idle => exact fun _ changed => (changed rfl).elim
    | @put m start len _ mem value ih =>
      intro a changed
      by_cases inside : start ≤ a ∧ a < start+len
      · exact (footprint funded base a).mp ⟨(start,len),mem,inside⟩
      · exact ih a (by simpa [overwrite,inside] using changed)
  · intro covered
    exact fill_ranges (ranges base ids size) (fun _ mem => mem) .idle
      (fun a changed => (footprint funded base a).mpr (covered a changed))

/-- Distinct funded blocks give each logical byte its own address. Any payload can
    be written through the views from any initial heap, in any physical block order. -/
theorem write_payload (funded : ids.length = OutputIssue.blocks size) (unique : ids.Nodup)
    (base : Nat) (before : Nat → UInt8) (payload : Nat → UInt8) :
    ∃ after, Stores (fun a n => (a,n) ∈ ranges base ids size) before after ∧
      ∀ j < size, after (address base ids j) = payload j := by
  let after := fun a =>
    let j := logical base ids a
    if j < size ∧ address base ids j = a then payload j else before a
  refine ⟨after,(writes_iff funded base).mpr ?_,?_⟩
  · intro a changed
    by_cases hit : logical base ids a < size ∧ address base ids (logical base ids a) = a
    · exact ⟨_,hit⟩
    · exact (changed (by simp [after,hit])).elim
  · intro j inside
    simp [after,logical_address funded unique base inside,inside]

theorem issued_blocks (a : IssuedSend.Borrow o s) (ok : Retirement.Accounted o s) :
    (a.issue.backing.held a.slot).length = OutputIssue.blocks a.size ∧ (a.issue.backing.held a.slot).Nodup := by
  rw [(a.storage ok).2]
  have inventory := ok.arena.partition.nodup_iff.mpr (List.nodup_range ..)
  exact ⟨by simp [List.length_take,Nat.min_eq_left a.room],
    List.Nodup.sublist (List.take_sublist ..) (List.nodup_append.mp inventory).1⟩

/-- A byte in the compiled header or in the committed logical prefix has the
    same value as indexing the caller's length-prefixed message. -/
theorem frame_byte (p : Arrays o shape) (ids : List Nat) (atCommit producer : Nat → UInt8) (n i : Nat)
    (filled : ∀ j < n, atCommit (address p.blockBase ids j) = producer j)
    (inside : i < (OutputIssue.header n).length+n) :
    WirePrefix.byteAt ⟨fun k => ids[k]?.getD 0,p.draftBytes atCommit⟩ 8192 (OutputIssue.header n) i =
      ((OutputIssue.wire ((List.range n).map producer))[i]?).getD 0 := by
  simp only [OutputIssue.wire,List.length_map,List.length_range,WirePrefix.byteAt]
  split
  · next head => rw [List.getElem?_append_left head]
  · next body =>
    have j : i - (OutputIssue.header n).length < n := by omega
    rw [List.getElem?_append_right (Nat.le_of_not_gt body),List.getElem?_map,List.getElem?_range j]
    exact filled _ j

/-- Wire observations distinguish exactly the caller bytes covered by positive completions.
    Equal-length commits share a header, including when a stop credits only part of it. -/
theorem same_prefix (x y : Nat → UInt8) (length credited : Nat) :
    (OutputIssue.wire ((List.range length).map x)).take credited =
        (OutputIssue.wire ((List.range length).map y)).take credited ↔
      ∀ j < min length (credited - (OutputIssue.header length).length), x j = y j := by
  simp only [OutputIssue.wire,List.length_map,List.length_range,List.take_append,List.append_right_inj,
    ← List.map_take,List.take_range,List.map_inj_left,List.mem_range,Nat.min_comm length]

end Urex.DraftView
