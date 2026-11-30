/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Routes
import Urex.OutputIssue

namespace Urex.WirePrefix

open Receipt.Framed

/-- The two arrays read by Draft.Bytes and Framed.send. Outside the funded
    block indices the functions are arbitrary. The header is kept separately. -/
structure Backing where
  blockID : Nat → Nat
  cell : Nat → Nat → UInt8

def Backing.payloadByte (s : Backing) (b i : Nat) : UInt8 :=
  s.cell (s.blockID (i / b)) (i % b)

def Backing.payload (s : Backing) (b n : Nat) : List UInt8 :=
  (List.range n).map (s.payloadByte b)

def byteAt (s : Backing) (b : Nat) (header : List UInt8) (i : Nat) : UInt8 :=
  if i < header.length then header[i]?.getD 0 else s.payloadByte b (i-header.length)

/-- The Go full slice fixes the block once, before indexing bytes within
    that request. The selector and local slice start are recovered from Go. -/
def submitted (selectID : (Nat → Nat) → Nat → Nat) (localStart : Nat → Nat → Nat)
    (s : Backing) (b : Nat) (header : List UInt8) (off j : Nat) : UInt8 :=
  if off < header.length then header[off+j]?.getD 0
  else
    let pos := off - header.length
    s.cell (selectID s.blockID (pos/b)) (localStart pos b + j)

theorem funded_index (b n slots i : Nat) (hb : 0 < b) (paid : n ≤ slots*b) (inside : i < n) :
    i/b < slots ∧ i%b < b :=
  ⟨(Nat.div_lt_iff_lt_mul hb).2 (by omega),Nat.mod_lt _ hb⟩

theorem submitted_byte (s : Backing) (header : List UInt8) (b n off j : Nat) (hb : 0 < b)
    (remaining : off < header.length+n) (within : off+j < sliceEnd b header.length n off) :
    submitted (fun ids i => ids i) (· % ·) s b header off j = byteAt s b header (off+j) := by
  by_cases isHeader : off < header.length
  · have bound : off+j < header.length := by simpa [sliceEnd,isHeader] using within
    simp [submitted,byteAt,isHeader,bound]
  · have start := Nat.le_of_not_gt isHeader
    have still : ¬ off+j < header.length := by omega
    have extent := (payload_extent b header.length n off hb start remaining).1
    rw [Nat.mul_comm ((off-header.length)/b) b] at extent
    have division := Nat.mod_add_div (off-header.length) b
    have room : (off-header.length)%b+j < b := by omega
    have decomp : off+j-header.length = ((off-header.length)%b+j) + b*((off-header.length)/b) := by omega
    simp only [submitted,byteAt,isHeader,still,ite_false,Backing.payloadByte]
    rw [decomp,Nat.add_mul_div_left _ _ hb,Nat.div_eq_of_lt room,Nat.zero_add,
      Nat.add_mul_mod_self_left,Nat.mod_eq_of_lt room]

def image (s : Backing) (b : Nat) (h : List UInt8) (off : Nat) :=
  (List.range off).map (byteAt s b h)

theorem image_take (s : Backing) (b : Nat) (h : List UInt8) (n off : Nat) (bound : off ≤ h.length+n) :
    image s b h off = (h ++ s.payload b n).take off := by
  apply List.ext_getElem
  · simp [image,Backing.payload]; omega
  · intro i left right
    simp only [image,List.getElem_map,List.getElem_range,List.getElem_take]
    by_cases before : i < h.length
    · simp [byteAt,before,List.getElem_append_left before]
    · simp [byteAt,before,List.getElem_append_right (Nat.le_of_not_gt before),Backing.payload]

private theorem append_request (s : Backing) (b : Nat) (h : List UInt8) (n off k : Nat)
    (hb : 0 < b) (remaining : off < h.length+n) (bound : off+k ≤ sliceEnd b h.length n off) :
    image s b h off ++ (List.range k).map (submitted (fun ids i => ids i) (· % ·) s b h off) =
      image s b h (off+k) := by
  have same := List.map_congr_left (l := List.range k) (fun j hj =>
    submitted_byte s h b n off j hb remaining (by have := List.mem_range.mp hj; omega))
  rw [same]
  have shift : (List.range k).map (fun j => byteAt s b h (off+j)) =
      (List.range' off k).map (byteAt s b h) := by rw [List.range'_eq_map_range,List.map_map]; rfl
  rw [shift]
  simp only [image,List.range_eq_range',← List.map_append]
  apply congrArg (List.map (byteAt s b h))
  simpa using (List.range'_append_1 (s := 0) (m := off) (n := k))

/-- Which slice remains posted, reconstructed without using the receipt's
    offset. Cancellation and synchronous observation preserve that slice. -/
def pending : List Event → Option Span
  | [] => none
  | .post a :: _ => some a
  | .target .. :: _ => none
  | _ :: past => pending past

/-- Append only bytes credited by a matched target CQE, in issue order.
    The completion count is interpreted against the saved submitted slice. -/
def credited (selectID : (Nat → Nat) → Nat → Nat) (localStart : Nat → Nat → Nat)
    (view : List Event → Backing) (b : Nat) (h : List UInt8) : List Event → List UInt8
  | [] => []
  | .target _ reply :: past =>
    let prior := credited selectID localStart view b h past
    match pending past with
    | none => prior
    | some a => prior ++ (List.range (countBytes reply)).map
        (submitted selectID localStart (view past) b h a.start)
  | _ :: past => credited selectID localStart view b h past

private theorem after_target {f : Flight} {a : Span} (held : loan f.stage = some a)
    (total closed : Nat) (reply : Reply) :
    loan (written total closed f reply).stage = none ∧
      (written total closed f reply).offset = f.offset + countBytes reply := by
  obtain ⟨off,st⟩ := f
  cases st with
  | ready | finished => cases held
  | running =>
    cases reply with
    | retry | failed => simp [written,loan,countBytes]
    | bytes n =>
      cases n with
      | zero => simp [written,loan,countBytes]
      | succ k =>
        by_cases full : off+(k+1) = total <;> simp [written,full,loan,countBytes]
  | stopped => exact ⟨rfl,rfl⟩

/-- One inducted history carries the pending target, byte prefix and offset
    bound through retry, physical cancellation in either order, and late
    positive settlement after stop. The caller has ended writes to the draft. -/
theorem routed_image {w f route b n closed} (s : Backing) (header : List UInt8) (hb : 0 < b)
    (run : Routed b header.length n closed w f route) :
    Safe b header.length n f ∧ pending w = loan f.stage ∧
      credited (fun ids i => ids i) (· % ·) (fun _ => s) b header w = image s b header f.offset := by
  induction run with
  | start => exact ⟨⟨by simp,by simp [loan]⟩,rfl,by simp [credited,image]⟩
  | post _ tok rem ih => exact ⟨step_safe (closed := closed) hb ih.1 (.submit _ tok rem),rfl,ih.2.2⟩
  | stopReady _ ih => exact ⟨step_safe hb ih.1 (.stopReady _),ih.2⟩
  | stopLive _ ih => exact ⟨step_safe hb ih.1 (.stopLive _ _),ih.2⟩
  | target _ held _ reply extent ih =>
    obtain ⟨beginAt,endAt,ordered,last⟩ := ih.1.2 _ held
    have update := after_target held (header.length+n) closed reply
    refine ⟨step_safe hb ih.1 (.settle _ _ _ _ held rfl extent),update.1.symm,?_⟩
    simp only [credited,ih.2.1,held,ih.2.2,beginAt,update.2]
    apply append_request _ _ _ n _ _ hb <;> omega
  | _ => assumption

theorem framed_prefix {w f route b n closed} (s : Backing) (hb : 0 < b)
    (run : Routed b (OutputIssue.header n).length n closed w f route) :
    credited (fun ids i => ids i) (· % ·) (fun _ => s) b (OutputIssue.header n) w =
      (OutputIssue.wire (s.payload b n)).take f.offset := by
  obtain ⟨safe,_,same⟩ := routed_image s _ hb run
  simpa [OutputIssue.wire,Backing.payload] using same.trans (image_take s b _ n f.offset safe.1)

/-- Compare two sequences of physical backing stores at the bytes their
    targets actually credited. Unwritten suffixes and zero-progress events
    impose no condition, even when a callback changes another record. -/
def ReadsAgree (pick : (Nat → Nat) → Nat → Nat) (start : Nat → Nat → Nat)
    (v u : List Event → Backing) (b : Nat) (h : List UInt8) : List Event → Prop
  | [] => True
  | .target _ reply :: past =>
    ReadsAgree pick start v u b h past ∧
      ∀ a, pending past = some a → ∀ j < countBytes reply,
        submitted pick start (v past) b h a.start j = submitted pick start (u past) b h a.start j
  | _ :: past => ReadsAgree pick start v u b h past

private theorem same_reads (v u : List Event → Backing) (w : List Event) :
    credited pick start v b h w = credited pick start u b h w ↔ ReadsAgree pick start v u b h w := by
  induction w with
  | nil => simp [credited,ReadsAgree]
  | cons event past ih =>
    cases event with
    | target tok reply =>
      cases owned : pending past with
      | none => simp [credited,ReadsAgree,owned,ih]
      | some a =>
        simp only [credited,ReadsAgree,owned,Option.some.injEq,forall_eq']
        constructor
        · intro same
          obtain ⟨pre,part⟩ := List.append_inj' same (by simp)
          exact ⟨ih.mp pre,fun j hj => List.map_eq_map_iff.mp part j (List.mem_range.mpr hj)⟩
        · rintro ⟨pre,part⟩
          rw [ih.mpr pre,List.map_congr_left (fun j hj => part j (List.mem_range.mp hj))]
    | _ => exact ih

/-- For an arbitrarily changing backing store, a finite routed send agrees
    with the sealed frame exactly when the credited physical reads agree.
    This does not grant authority to write to a live kernel operand. -/
theorem framed_prefix_iff {w f route b n closed} (s : Backing) (v : List Event → Backing) (hb : 0 < b)
    (run : Routed b (OutputIssue.header n).length n closed w f route) :
    credited (fun ids i => ids i) (· % ·) v b (OutputIssue.header n) w =
        (OutputIssue.wire (s.payload b n)).take f.offset ↔
      ReadsAgree (fun ids i => ids i) (· % ·) v (fun _ => s) b (OutputIssue.header n) w := by
  rw [← framed_prefix s hb run]
  exact same_reads v (fun _ => s) w

/-- For one frame and a fixed terminal error the receipt determines every
    offset beyond the header. Offsets within the header give one observation. -/
theorem same_receipt_iff (h x y reason : Nat) :
    result h ⟨x,.finished (some reason)⟩ = result h ⟨y,.finished (some reason)⟩ ↔
      x = y ∨ x ≤ h ∧ y ≤ h := by
  simp [result]
  omega

/-- On an unsuccessful terminal receipt, exactly the header offsets collapse
    to zero payload progress. Every such offset is reachable in the host
    contract for a nonempty framed payload, with the same close reason. -/
theorem zero_offsets (b h n closed k : Nat) (header : 0 < h) (payload : 0 < n) :
    (∃ w, Routed b h n closed w ⟨k,.finished (some closed)⟩ .free ∧
      (result h ⟨k,.finished (some closed)⟩).written = 0) ↔ k ≤ h := by
  constructor
  · rintro ⟨_,_,z⟩
    simp [result] at z
    omega
  · intro bound
    have zero : (result h ⟨k,.finished (some closed)⟩).written = 0 := by simp [result,Nat.sub_eq_zero_of_le bound]
    cases k with
    | zero => exact ⟨_,.stopReady .start,zero⟩
    | succ j =>
      have postedRun := Routed.post (closed := closed) (b := b) (h := h) (n := n) .start 1 (by omega)
      have arrived := Routed.target postedRun (by rfl) (by rfl) (.bytes (j+1))
        (by simpa [posted,sliceEnd,header,countBytes] using bound)
      have early : j+1 ≠ h+n := by omega
      simp only [written,Nat.zero_add,early,ite_false,consumeTarget] at arrived
      exact ⟨_,.stopReady arrived,zero⟩

/-- The selected record keeps its physical block map while independently
    owned records can be borrowed, written or returned on the same arena. -/
structure Memory where
  arena : OutputBacking.Arena
  cell : Nat → Nat → UInt8

def Memory.store (m : Memory) (i : Nat) : Backing :=
  ⟨fun j => ((m.arena.held i)[j]?).getD 0,m.cell⟩

inductive Siblings (selected : Nat) : Memory → Memory → Prop where
  | initial (m) : Siblings selected m m
  | borrow (old : Siblings selected origin m) (other : i ≠ selected) (inside : i < m.arena.records.length)
      (empty : m.arena.held i = []) (fits : n ≤ m.arena.free.length) :
      Siblings selected origin {m with arena := m.arena.borrow i n}
  | release (old : Siblings selected origin m) (other : i ≠ selected) :
      Siblings selected origin {m with arena := m.arena.release i}
  | write (old : Siblings selected origin m) (other : i ≠ selected) (owns : block ∈ m.arena.held i)
      (pos : Nat) (value : UInt8) : Siblings selected origin
        {m with cell := fun id k => if id = block ∧ k = pos then value else m.cell id k}

theorem Siblings.preserved {i cap : Nat} {origin final : Memory} (steps : Siblings i origin final)
    (initial : origin.arena.Partition cap) :
    final.arena.Partition cap ∧ final.arena.held i = origin.arena.held i ∧
      ∀ id ∈ origin.arena.held i, final.cell id = origin.cell id := by
  induction steps with
  | initial => exact ⟨initial,rfl,fun _ _ => rfl⟩
  | borrow _ other inside empty _ ih =>
    exact ⟨OutputBacking.borrow_partition ih.1 inside empty _,
      (OutputBacking.other_slot _ other.symm).trans ih.2.1,ih.2.2⟩
  | release _ other ih =>
    exact ⟨OutputBacking.release_partition ih.1 _,(OutputBacking.other_slot _ other.symm).trans ih.2.1,ih.2.2⟩
  | write _ other owns _ _ ih =>
    refine ⟨ih.1,ih.2.1,?_⟩
    intro id mem
    have apart := OutputBacking.distinct_records ih.1 other (ih.2.1 ▸ mem) owns
    funext j
    simp [apart,ih.2.2 id mem]

private theorem sibling_request (changes : Siblings i origin m) (initial : origin.arena.Partition cap)
    (paid : n ≤ (origin.arena.held i).length*b) (hb : 0 < b) (h : List UInt8)
    (off j : Nat) (inside : off < h.length+n) :
    submitted (fun ids k => ids k) (· % ·) (m.store i) b h off j =
      submitted (fun ids k => ids k) (· % ·) (origin.store i) b h off j := by
  by_cases header : off < h.length
  · simp [submitted,header]
  · obtain ⟨_,ids,cells⟩ := changes.preserved initial
    have slot := (funded_index b n _ (off-h.length) hb paid (by omega)).1
    have mem := List.getElem_mem (l := origin.arena.held i) (n := (off-h.length)/b) slot
    simp [submitted,header,Memory.store,ids,List.getElem?_eq_getElem slot,cells _ mem]

/-- A positive target names one actual byte-reading cut. There is no premise
    on the heap after final release or at a retry, cancellation or error. -/
def AtReads (P : List Event → Prop) : List Event → Prop
  | [] => True
  | .target _ reply :: past => AtReads P past ∧ (0 < countBytes reply → P past)
  | _ :: past => AtReads P past

theorem sibling_prefix {w f route b n closed cap i} (origin : Memory) (atCut : List Event → Memory)
    (hb : 0 < b) (initial : origin.arena.Partition cap) (paid : n ≤ (origin.arena.held i).length*b)
    (run : Routed b (OutputIssue.header n).length n closed w f route)
    (changes : AtReads (fun past => Siblings i origin (atCut past)) w) :
    credited (fun ids k => ids k) (· % ·) (fun past => (atCut past).store i) b (OutputIssue.header n) w =
      (OutputIssue.wire ((origin.store i).payload b n)).take f.offset := by
  apply (framed_prefix_iff _ _ hb run).2
  induction run with
  | start => trivial
  | @target past f _ a old held _ reply _ ih =>
    obtain ⟨safe,pendingAt,_⟩ := routed_image (origin.store i) _ hb old
    obtain ⟨_,_,ordered,last⟩ := safe.2 a held
    refine ⟨ih changes.1,?_⟩
    intro x found j within
    rw [pendingAt,held] at found
    cases found
    exact sibling_request (changes.2 (by omega)) initial paid hb _ _ _ (by omega)
  | _ => exact ‹_ → _› changes

/-- A shorter commit inherits enough actual IDs from the successful borrow.
    The caller chooses every sealed byte. Future edits to sibling storage
    interleave with partial sends without any global immutable-heap premise. -/
theorem borrowed_prefix {w f route closed cap i n} (a : OutputBacking.Arena) (partition : a.Partition cap)
    (inside : i < a.records.length) (vacant : a.held i = []) (size : Nat) (committed : n ≤ size)
    (room : OutputIssue.blocks size ≤ a.free.length) (bytes : Nat → Nat → UInt8) (atCut : List Event → Memory)
    (run : Routed 8192 (OutputIssue.header n).length n closed w f route) :
    let origin : Memory := ⟨a.borrow i (OutputIssue.blocks size),bytes⟩
    AtReads (fun past => Siblings i origin (atCut past)) w →
      credited (fun ids k => ids k) (· % ·) (fun past => (atCut past).store i) 8192 (OutputIssue.header n) w =
        (OutputIssue.wire ((origin.store i).payload 8192 n)).take f.offset := by
  intro origin changes
  have count : (origin.arena.held i).length = OutputIssue.blocks size := by
    simp [origin,OutputBacking.Arena.borrow,OutputBacking.Arena.replace,OutputBacking.Arena.held,inside,room]
  apply sibling_prefix origin atCut (by decide) (OutputBacking.borrow_partition partition inside vacant _) _ run changes
  rw [count]
  unfold OutputIssue.blocks
  omega

end Urex.WirePrefix
