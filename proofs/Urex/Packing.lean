/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex

namespace Urex.Packing

/-- A contiguous payload beginning at an offset within a block. Zero bytes pin
    no block, including when the header ends on a block boundary. -/
def spans (b offset bytes : Nat) : Nat :=
  if bytes = 0 then 0 else (offset+(bytes-1))/b+1

def envelope (b limit : Nat) := spans b (b-1) limit

theorem bounded (hb : 0 < b) (within : offset < b) (allowed : bytes ≤ limit) :
    spans b offset bytes ≤ envelope b limit := by
  by_cases zero : bytes = 0
  · simp [spans,zero]
  · have pos : limit ≠ 0 := by omega
    simp only [envelope,spans,ite_eq_right zero,ite_eq_right pos,Nat.add_le_add_iff_right]
    exact Nat.div_le_div_right (by omega)

theorem least_uniform (hb : 0 < b) (limit k : Nat) :
    (∀ offset < b, ∀ bytes ≤ limit, spans b offset bytes ≤ k) ↔ envelope b limit ≤ k := by
  constructor
  · intro h; exact h (b-1) (by omega) limit (by omega)
  · intro h o ho n hn; exact Nat.le_trans (bounded hb ho hn) h

/-- The native single-block path can pause on any loan. Its only admitted
    assembly limit completes as soon as a payload byte is pinned. -/
theorem envelope_one (hb : 1 < b) (positive : 0 < limit) :
    envelope b limit = 1 ↔ limit = 1 := by
  simp [envelope,spans,Nat.ne_of_gt positive,Nat.div_eq_zero_iff]
  omega

/-- At a full block, one more byte requires one more span. Host fragmentation
    inside that block cannot create another physical pin for the same payload. -/
theorem at_boundary (hb : 0 < b) (hn : 0 < n) (edge : offset+n = b*j) :
    spans b offset (n+1) = spans b offset n + 1 := by
  cases j with
  | zero => simp at edge; omega
  | succ j =>
    rw [Nat.mul_succ] at edge
    have prev : offset+(n-1) = b*j+(b-1) := by omega
    simp [spans,Nat.ne_of_gt hn,prev,Nat.mul_add_div hb,edge,Nat.div_self hb,Nat.div_eq_of_lt (by omega : b-1 < b)]

/-- Before taking another block, the prefix uses strictly less than its
    provision. This covers both header-only progress and unfinished payload. -/
theorem rotation_room (hb : 0 < b) (offsetIn : offset < b) (unfinished : n < limit)
    (boundary : n = 0 ∨ ∃ j, offset+n = b*j) :
    spans b offset n < envelope b limit := by
  rcases boundary with zero | ⟨j,edge⟩
  · have hl : limit ≠ 0 := by omega
    simp [zero,spans,envelope,hl]
  · by_cases hn : n = 0
    · have hl : limit ≠ 0 := by omega
      simp [hn,spans,envelope,hl]
    · have bigger := bounded hb offsetIn (show n+1 ≤ limit by omega)
      rw [at_boundary hb (by omega : 0<n) edge] at bigger
      omega

/-- The old spans may overlap. Counting each separately still leaves an
    unpinned block whenever the unfinished admission must rotate. -/
theorem arena_room (hb : 0 < b) (offsetIn : offset < b) (unfinished : n < limit)
    (boundary : n = 0 ∨ ∃ j, offset+n = b*j) (held : List Nat)
    (slot : held.length < slots) (fits : ∀ x ∈ held, x ≤ envelope b limit) :
    held.sum + spans b offset n < slots * envelope b limit := by
  have old := Retention.sum_bound held (envelope b limit) fits
  have next := rotation_room hb offsetIn unfinished boundary
  have room := Nat.mul_le_mul_right (envelope b limit) (show held.length+1 ≤ slots by omega)
  rw [Nat.succ_mul] at room
  omega

/-- A fresh physical index exists even when several outstanding spans name
    the same block. No count of distinct pinned blocks is needed at admission. -/
theorem writable_block (hb : 0 < b) (offsetIn : offset < b) (unfinished : n < limit)
    (boundary : n = 0 ∨ ∃ j, offset+n = b*j) (older : List (List Nat)) (current : List Nat)
    (free : older.length < slots) (fits : ∀ r ∈ older, r.length ≤ envelope b limit)
    (prefixPins : current.length = spans b offset n) :
    ∃ i < slots*envelope b limit, i ∉ older.flatten ++ current := by
  have room := arena_room hb offsetIn unfinished boundary (older.map List.length)
    (by simpa using free) (by simpa using fits)
  apply Classical.byContradiction
  intro denied
  have cover : List.range (slots*envelope b limit) ⊆ older.flatten ++ current := by
    intro i hi
    exact Classical.byContradiction (fun missing => denied ⟨i,List.mem_range.mp hi,missing⟩)
  have many := List.nodup_range.length_le_of_subset cover
  simp [prefixPins] at many
  omega

/-- Empty and retained frames have explicit wire widths. An empty frame
    occupies a slot until its immediate return. A retained frame records
    its payload start and may be returned in any order. -/
inductive Wire (padding header limit slots : Nat) : Nat → List Nat → Prop
  | start : Wire padding header limit slots 0 []
  | empty : Wire padding header limit slots pos held → held.length < slots →
      Wire padding header limit slots (pos+padding) held
  | keep : Wire padding header limit slots pos held → held.length < slots →
      Wire padding header limit slots (pos+header+limit) ((pos+header)::held)
  | give : Wire padding header limit slots pos held → x ∈ held →
      Wire padding header limit slots pos (held.erase x)

private theorem pad (run : Wire d h l m pos held) (free : held.length < m) (k : Nat) :
    Wire d h l m (pos+d*k) held := by
  induction k with
  | zero => simpa
  | succ k ih => simpa [Nat.mul_succ,Nat.add_assoc] using Wire.empty ih free

def covers (b limit : Nat) (held : List Nat) (j : Nat) : Prop :=
  0 < limit ∧ ∃ start ∈ held, start/b ≤ j ∧ j ≤ (start+(limit-1))/b

private theorem covers_cons (positive : 0 < l) : covers b l (x::xs) j ↔
    (x/b ≤ j ∧ j ≤ (x+(l-1))/b) ∨ covers b l xs j := by
  simp only [covers,positive,true_and]
  constructor
  · rintro ⟨t,mem,bounds⟩
    rcases List.mem_cons.mp mem with rfl | tail
    · exact Or.inl bounds
    · exact Or.inr ⟨t,tail,bounds⟩
  · rintro (bounds | ⟨t,tail,bounds⟩)
    · exact ⟨x,by simp,bounds⟩
    · exact ⟨t,List.mem_cons_of_mem _ tail,bounds⟩

/-- A peer language attains the full bound if, with one free slot, its
    receive-and-return cycles realize every sufficiently large byte gap.
    The prefix of a fresh block must fit the threshold and the next header. -/
theorem padding_saturation (Run : Nat → List Nat → Prop) (initial : Run 0 [])
    (padding : ∀ {pos held}, Run pos held → held.length < slots →
      ∀ gap, threshold ≤ gap → Run (pos+gap) held)
    (keep : ∀ {pos held}, Run pos held → held.length < slots →
      Run (pos+header+limit) ((pos+header)::held))
    (payload : 0 < limit) (roomForHeader : threshold+header < b)
    (k : Nat) (slotsFree : k ≤ slots) :
    ∃ pos held, Run pos held ∧ held.length = k ∧
      pos ≤ b*(k*envelope b limit) ∧ ∀ j, covers b limit held j ↔ j < k*envelope b limit := by
  have hb : 0 < b := by omega
  induction k with
  | zero => exact ⟨0,[],initial,rfl,by simp,by simp [covers]⟩
  | succ k ih =>
    obtain ⟨pos,held,run,count,upto,old⟩ := ih (by omega)
    let q := k*envelope b limit
    let first := b*q + (b-1)
    have headerAt : pos+threshold ≤ first-header := by dsimp [first]; change pos ≤ b*q at upto; omega
    have free : held.length < slots := by omega
    have padded := padding run free (first-header-pos) (by omega)
    rw [show pos+(first-header-pos) = first-header by omega] at padded
    have beginAt : first-header+header = first := by dsimp [first]; omega
    have next := keep padded free
    rw [beginAt] at next
    have left : first/b = q := by
      simp [first,Nat.mul_add_div hb,Nat.div_eq_of_lt (by omega : b-1 < b)]
    have right : (first+(limit-1))/b+1 = q+envelope b limit := by
      simp [first,Nat.add_assoc,Nat.mul_add_div hb,envelope,spans,Nat.ne_of_gt payload]
    have inside : first+limit ≤ b*(q+envelope b limit) := by
      have bound := (Nat.div_lt_iff_lt_mul hb).mp
        (show (first+(limit-1))/b < q+envelope b limit by omega)
      rw [Nat.mul_comm] at bound
      omega

    refine ⟨first+limit,first::held,next,by simp [count],?_,?_⟩
    · simpa [Nat.succ_mul,q] using inside
    · intro j
      rw [covers_cons payload,old,left,Nat.succ_mul]
      change (q ≤ j ∧ _ ∨ j < q) ↔ j < q+envelope b limit
      omega

/-- A one-byte empty frame realizes every gap without retaining a block. -/
theorem disjoint_wire (payload : 0 < limit) (headerFits : header < b)
    (k : Nat) (slotsFree : k ≤ slots) :
    ∃ pos held, Wire 1 header limit slots pos held ∧ held.length = k ∧
      pos ≤ b*(k*envelope b limit) ∧ ∀ j, covers b limit held j ↔ j < k*envelope b limit := by
  apply padding_saturation (threshold := 0) (Wire 1 header limit slots) Wire.start
    _ (fun run free => Wire.keep run free) payload (by omega) k slotsFree
  intro pos held run free gap _
  simpa using pad run free gap

private theorem wire_slots (run : Wire d h l slots pos held) : held.length ≤ slots := by
  induction run with
  | start => simp
  | empty _ free _ => omega
  | keep _ free _ => simp only [List.length_cons]; omega
  | give _ mem ih => simpa [List.length_erase_of_mem mem] using (show _ - 1 ≤ slots by omega)

private theorem wire_cells (run : Wire d h l slots pos held) (width : h+l = d) :
    (∃ i, pos = d*i) ∧ ∀ x ∈ held, ∃ i, x = d*i+h := by
  induction run with
  | start => exact ⟨⟨0,by simp⟩,by simp⟩
  | empty _ _ ih =>
    obtain ⟨⟨i,rfl⟩,saved⟩ := ih
    exact ⟨⟨i+1,by rw [Nat.mul_succ]⟩,saved⟩
  | keep _ _ ih =>
    obtain ⟨⟨i,rfl⟩,saved⟩ := ih
    refine ⟨⟨i+1,by rw [Nat.add_assoc,width,Nat.mul_succ]⟩,?_⟩
    intro x hx
    rcases List.mem_cons.mp hx with rfl | tail
    · exact ⟨i,rfl⟩
    · exact saved x tail
  | give _ _ ih => exact ⟨ih.1,fun x hx => ih.2 x (List.mem_of_mem_erase hx)⟩

private theorem cell_block (positive : 0 < d) (inside : byte < d) :
    (d*i+byte)/(d*cells) = i/cells := by
  rw [← Nat.div_div_eq_div_mul,Nat.mul_add_div positive,Nat.div_eq_of_lt inside,Nat.add_zero]

/-- When frame widths partition blocks into cells, the wire itself proves
    one block per payload across arbitrary returns. -/
theorem cell_upper (run : Wire d h l slots pos held) (width : h+l = d) (payload : 0 < l) :
    ∃ blocks : List Nat, blocks.length ≤ slots ∧
      ∀ j, covers (d*cells) l held j ↔ j ∈ blocks := by
  refine ⟨held.map (·/(d*cells)),by simpa using wire_slots run,?_⟩
  have ends : ∀ start ∈ held, (start+(l-1))/(d*cells) = start/(d*cells) := by
    intro start mem
    obtain ⟨i,rfl⟩ := (wire_cells run width).2 start mem
    rw [Nat.add_assoc,cell_block (by omega) (by omega),cell_block (by omega) (by omega)]
  intro j
  simp only [covers,payload,true_and,List.mem_map]
  constructor
  · rintro ⟨x,hx,lo,hi⟩
    rw [ends x hx] at hi
    exact ⟨x,hx,by omega⟩
  · rintro ⟨x,hx,rfl⟩
    exact ⟨x,hx,by omega,by rw [ends x hx]; omega⟩

/-- Keeping the last cell in each consecutive block attains the upper bound
    while all earlier messages remain held. -/
theorem cell_saturation (width : h+l = d) (payload : 0 < l) (nonempty : 0 < cells)
    (k : Nat) (space : k ≤ slots) :
    ∃ held, Wire d h l slots (d*cells*k) held ∧ held.length = k ∧
      ∀ j, covers (d*cells) l held j ↔ j < k := by
  obtain ⟨c,rfl⟩ := Nat.exists_eq_succ_of_ne_zero (Nat.ne_of_gt nonempty)
  let b := d*(c+1)
  have pos : 0 < b := Nat.mul_pos (by omega) (by omega)
  have widthB : b = d*c+d := Nat.mul_succ _ _
  induction k with
  | zero => exact ⟨[],by simpa using (Wire.start : Wire d h l slots 0 []),rfl,by simp [covers]⟩
  | succ k ih =>
    obtain ⟨held,run,count,old⟩ := ih (by omega)
    have free : held.length < slots := by omega
    have kept := Wire.keep (pad run free c) free
    let start := b*k+d*c+h
    have endAt : start+l = b*(k+1) := by
      dsimp [start]; rw [Nat.mul_succ]; omega
    change Wire d h l slots (start+l) (start::held) at kept
    rw [endAt] at kept
    have left : start/b = k := by
      simp [start,Nat.add_assoc,Nat.mul_add_div pos,Nat.div_eq_of_lt (by omega : d*c+h < b)]
    have right : (start+(l-1))/b = k := by
      rw [show start+(l-1) = b*k+(b-1) by dsimp [start]; omega]
      simp [Nat.mul_add_div pos,Nat.div_eq_of_lt (by omega : b-1 < b)]
    refine ⟨start::held,kept,by simp [count],?_⟩
    intro j
    change covers b l (start::held) j ↔ j < k+1
    rw [covers_cons payload,left,right,old]
    omega

/-- Two accepted BinaryStream languages with the same message limit and slot
    count have different sharp retained-block bounds at the native block size. -/
theorem seven_byte_separation (slots : Nat) :
    (∃ pos held, Wire 1 1 7 slots pos held ∧ held.length = slots ∧
      ∀ j, covers 8192 7 held j ↔ j < slots*2) ∧
    (∀ {pos held}, Wire 8 1 7 slots pos held →
      ∃ blocks : List Nat, blocks.length ≤ slots ∧ ∀ j, covers 8192 7 held j ↔ j ∈ blocks) ∧
    (∃ held, Wire 8 1 7 slots (8192*slots) held ∧ held.length = slots ∧
      ∀ j, covers 8192 7 held j ↔ j < slots) := by
  obtain ⟨pos,held,run,count,_,occupied⟩ :=
    disjoint_wire (by decide : 0 < 7) (by decide : 1 < 8192) slots (Nat.le_refl slots)
  refine ⟨⟨pos,held,run,count,occupied⟩,?_,?_⟩
  · intro pos held word
    exact cell_upper (cells := 1024) word (by decide) (by decide)
  · exact cell_saturation (cells := 1024) (by decide : 1+7 = 8) (by decide) (by decide) slots (Nat.le_refl slots)


end Urex.Packing
