/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.WirePrefix

namespace Urex.SendOperand

/-- The ordinary socket send, on a machine with representable addresses. -/
structure Operand where
  fd : Int32
  token : UInt64
  addr : Nat
  length : Nat
  deriving DecidableEq, Repr

/-- A schedule admits a prefix length for a particular request at a possible
    read instant. Distinct requests can name overlapping physical storage. -/
abbrev Schedule := Nat → Operand → Nat → Prop
abbrev Memory := Nat → Nat → UInt8

def needed (allow : Schedule) (time addr : Nat) : Prop :=
  ∃ q k j, allow time q k ∧ j < k ∧ addr = q.addr + j

def readBytes (m : Memory) (time : Nat) (q : Operand) (k : Nat) : List UInt8 :=
  (List.range k).map (fun j => m time (q.addr + j))

def sameReads (allow : Schedule) (m n : Memory) : Prop :=
  ∀ t q k, allow t q k → readBytes m t q k = readBytes n t q k

def agreeOn (cells : Nat → Nat → Prop) (m n : Memory) : Prop :=
  ∀ t a, cells t a → m t a = n t a

theorem reads_iff (allow : Schedule) (m n : Memory) :
    sameReads allow m n ↔ agreeOn (needed allow) m n := by
  constructor
  · intro reads t a ⟨q,k,j,ok,inside,addr⟩
    subst a
    have eq := congrArg (fun l : List UInt8 => l[j]?) (reads t q k ok)
    simpa [readBytes, List.getElem?_eq_getElem, inside] using eq
  · intro cells t q k ok
    apply List.map_congr_left
    intro j inside
    exact cells t (q.addr+j) ⟨q,k,j,ok,List.mem_range.mp inside,rfl⟩

/-- Necessary and sufficient also for observations that encode storage or
    share it between targets. The observer can have any result type. -/
theorem observation_iff {α : Type} (observe : Memory → α) (allow : Schedule) :
    (∀ m n, observe m = observe n → sameReads allow m n) ↔
    (∀ m n, observe m = observe n → agreeOn (needed allow) m n) := by
  simp only [reads_iff]

/-- Every omitted required address has a one-byte, one-instant counterexample. -/
theorem protects_iff (cells : Nat → Nat → Prop) (allow : Schedule) :
    (∀ m n, agreeOn cells m n → sameReads allow m n) ↔
    ∀ t a, needed allow t a → cells t a := by
  constructor
  · intro safe t a need
    classical
    apply Classical.byContradiction
    intro absent
    let changed : Memory := fun t' a' => if t' = t ∧ a' = a then 1 else 0
    have eq := safe (fun _ _ => 0) changed (by
      intro t' a' kept
      have other : ¬(t' = t ∧ a' = a) := by rintro ⟨rfl,rfl⟩; exact absent kept
      simp [changed,other])
    have impossible := ((reads_iff _ _ _).mp eq) t a need
    simp [changed] at impossible
  · intro cover m n same
    exact (reads_iff _ _ _).mpr (fun t a used => same t a (cover t a used))

def shortReads (live : Nat → Operand → Prop) : Schedule :=
  fun t q k => live t q ∧ k ≤ q.length

/-- Prior to settlement the host can accept any prefix. The least physical
    set is the union of the live slices at each possible read instant. -/
theorem live_footprint (live : Nat → Operand → Prop) (t a : Nat) :
    needed (shortReads live) t a ↔ ∃ q, live t q ∧ q.addr ≤ a ∧ a < q.addr + q.length := by
  constructor
  · rintro ⟨q,k,j,⟨active,bound⟩,inside,rfl⟩
    exact ⟨q,active,by omega,by omega⟩
  · rintro ⟨q,active,lo,hi⟩
    exact ⟨q,q.length,a-q.addr,⟨active,Nat.le_refl _⟩,by omega,by omega⟩

/-- A prefix can be copied in pieces while other requests are in flight. -/
def timedRead (m : Memory) (tick : Nat → Nat) (q : Operand) (k : Nat) : List UInt8 :=
  (List.range k).map (fun j => m (tick j) (q.addr+j))

def sameTimedReads (live : Nat → Operand → Prop) (m n : Memory) : Prop :=
  ∀ q k (tick : Nat → Nat), k ≤ q.length → (∀ i j, i ≤ j → tick i ≤ tick j) →
    (∀ j, j < k → live (tick j) q) → timedRead m tick q k = timedRead n tick q k

/-- Permitting a different sample time for each byte preserves the least required
    agreement. Constant clocks witness necessity. -/
theorem timed_reads_iff (live : Nat → Operand → Prop) (m n : Memory) :
    sameTimedReads live m n ↔ agreeOn (needed (shortReads live)) m n := by
  constructor
  · intro reads
    apply (reads_iff _ _ _).mp
    intro t q k ⟨active,bound⟩
    exact reads q k (fun _ => t) bound (by simp) (fun _ _ => active)
  · intro cells q k tick bound _ active
    apply List.map_congr_left
    intro j inside
    have hj := List.mem_range.mp inside
    exact cells (tick j) (q.addr+j) ⟨q,k,j,⟨active j hj,bound⟩,hj,rfl⟩

theorem snapshot_gap (live : Nat → Operand → Prop) {start t stop : Nat} {q : Operand}
    (before : start < t) (after : t < stop) (active : live t q) (nonempty : 0 < q.length) :
    ∃ m n : Memory, m start = n start ∧ m stop = n stop ∧ ¬ sameTimedReads live m n := by
  let changed : Memory := fun u a => if u = t ∧ a = q.addr then 1 else 0
  refine ⟨fun _ _ => 0, changed, ?_, ?_, ?_⟩
  · funext a
    simp [changed,Nat.ne_of_lt before]
  · funext a
    simp [changed,Ne.symm (Nat.ne_of_lt after)]
  · intro same
    have used := (live_footprint live t q.addr).mpr ⟨q,active,Nat.le_refl _,by omega⟩
    have eq := (timed_reads_iff ..).mp same t q.addr used
    simp [changed] at eq

def samples {d : Nat} (site : Fin d → Nat × Nat) (m : Memory) (i : Fin d) : UInt8 :=
  m (site i).1 (site i).2

/-- Fix the bytes already observed. The remaining read histories are in
    bijection, up to equality of host reads, with all byte vectors on the
    distinct missing time-address pairs. The extension keeps the fixed values. -/
theorem missing_bytes {d : Nat} (live : Nat → Operand → Prop) (seen : Nat → Nat → Prop)
    (site : Fin d → Nat × Nat) (distinct : Function.Injective site)
    (missing : ∀ t a, (needed (shortReads live) t a ∧ ¬ seen t a) ↔ ∃ i, site i = (t,a))
    (base : Memory) :
    (∀ m n, agreeOn seen m n → (sameTimedReads live m n ↔ samples site m = samples site n)) ∧
    ∃ extend : (Fin d → UInt8) → Memory,
      (∀ v, agreeOn seen (extend v) base) ∧ ∀ v, samples site (extend v) = v := by
  classical
  constructor
  · intro m n known
    rw [timed_reads_iff]
    constructor
    · intro cells
      funext i
      exact cells _ _ ((missing _ _).mpr ⟨i,Prod.ext rfl rfl⟩).1
    · intro eq t a used
      by_cases h : seen t a
      · exact known t a h
      · obtain ⟨i,atSite⟩ := (missing t a).mp ⟨used,h⟩
        simpa [samples,atSite] using congrFun eq i
  · let extend (v : Fin d → UInt8) : Memory := fun t a =>
      if h : ∃ i, site i = (t,a) then v h.choose else base t a
    refine ⟨extend, ?_, ?_⟩
    · intro v t a known
      have noSite : ¬ ∃ i, site i = (t,a) := fun h => ((missing t a).mpr h).2 known
      simp [extend,noSite]
    · intro v
      funext i
      have h : ∃ j, site j = ((site i).1,(site i).2) := ⟨i,Prod.ext rfl rfl⟩
      have id : h.choose = i := distinct h.choose_spec
      simp [samples,extend,h,id]

/-- Any exact supplementary observation must distinguish every possible
    vector, even among histories that agree with the same fixed evidence. -/
theorem recovery_bound {d : Nat} {α : Type} (live : Nat → Operand → Prop) (seen : Nat → Nat → Prop)
    (site : Fin d → Nat × Nat) (distinct : Function.Injective site)
    (missing : ∀ t a, (needed (shortReads live) t a ∧ ¬ seen t a) ↔ ∃ i, site i = (t,a))
    (base : Memory) (observe : Memory → α)
    (sufficient : ∀ m n, agreeOn seen m base → agreeOn seen n base →
      observe m = observe n → sameTimedReads live m n) :
    ∃ encode : (Fin d → UInt8) → α, Function.Injective encode := by
  obtain ⟨exactly,extend,fixed,restore⟩ := missing_bytes live seen site distinct missing base
  refine ⟨fun v => observe (extend v), ?_⟩
  intro v w equal
  have known : agreeOn seen (extend v) (extend w) :=
    fun t a h => (fixed v t a h).trans (fixed w t a h).symm
  have eq := (exactly _ _ known).mp (sufficient _ _ (fixed v) (fixed w) equal)
  rwa [restore,restore] at eq

def delivers {ι : Type} (m : Memory) (op : ι → Operand) (live : Nat → ι → Prop)
    (byte : ι → Nat → UInt8) : Prop :=
  ∀ i k (tick : Nat → Nat), k ≤ (op i).length → (∀ x y, x ≤ y → tick x ≤ tick y) →
    (∀ j, j < k → live (tick j) i) → timedRead m tick (op i) k = (List.range k).map (byte i)

theorem delivers_iff {ι : Type} (m : Memory) (op : ι → Operand) (live : Nat → ι → Prop)
    (byte : ι → Nat → UInt8) : delivers m op live byte ↔
    ∀ t i j, live t i → j < (op i).length → m t ((op i).addr+j) = byte i j := by
  constructor
  · intro all t i j active inside
    have read := all i (op i).length (fun _ => t) (Nat.le_refl _) (by simp) (fun _ _ => active)
    have cell := congrArg (fun l : List UInt8 => l[j]?) read
    simpa [timedRead,List.getElem?_eq_getElem,inside] using cell
  · intro point i k tick bound _ liveAt
    apply List.map_congr_left
    intro j inside
    have hj := List.mem_range.mp inside
    exact point (tick j) i j (liveAt j hj) (Nat.lt_of_lt_of_le hj bound)

/-- Occurrences retain their own committed image even if a raw name is reused.
    A single memory history meets every promise exactly when co-live occurrences
    agree wherever their physical byte ranges overlap. -/
theorem realizable_iff {ι : Type} (op : ι → Operand) (live : Nat → ι → Prop)
    (byte : ι → Nat → UInt8) :
    (∃ m : Memory, delivers m op live byte) ↔
    ∀ t i j i' j', live t i → j < (op i).length → live t i' → j' < (op i').length →
      (op i).addr+j = (op i').addr+j' → byte i j = byte i' j' := by
  simp only [delivers_iff]
  constructor
  · rintro ⟨m,mem⟩ t i j i' j' left bound right bound' addr
    rw [← mem t i j left bound, ← mem t i' j' right bound',addr]
  · intro overlap
    classical
    let claim (t a : Nat) (v : UInt8) :=
      ∃ i j, live t i ∧ j < (op i).length ∧ (op i).addr+j = a ∧ byte i j = v
    let m : Memory := fun t a => if h : ∃ v, claim t a v then h.choose else 0
    refine ⟨m, ?_⟩
    intro t i j active bound
    have h : ∃ v, claim t ((op i).addr+j) v := ⟨byte i j,i,j,active,bound,rfl,rfl⟩
    obtain ⟨i',j',active',bound',addr,value⟩ := h.choose_spec
    simpa [m,h,← value] using overlap t i' j' i j active' bound' active bound addr

structure Layout where
  header : Nat
  block : Nat → Nat

def frame (layout : Layout) (ids : Nat → Nat) (fd : Int32) (token : UInt64)
    (b h n off : Nat) : Operand :=
  let pos := off-h
  let addr := if off < h then layout.header+off else layout.block (ids (pos/b)) + pos%b
  ⟨fd,token,addr,Receipt.Framed.sliceEnd b h n off - off⟩

theorem frame_count (l ids fd token b h n off) (positive : 0 < b) (more : off < h+n) :
    let q := frame l ids fd token b h n off
    0 < q.length ∧ q.length ≤ max h b := by
  change 0 < Receipt.Framed.sliceEnd b h n off - off ∧ _ ≤ max h b
  have bounds := Receipt.Framed.slice_bounds b h n off positive more
  refine ⟨by omega, ?_⟩
  change Receipt.Framed.sliceEnd b h n off - off ≤ max h b
  by_cases inHeader : off < h
  · simp only [Receipt.Framed.sliceEnd,inHeader,ite_true]
    omega
  · have extent := (Receipt.Framed.payload_extent b h n off positive (by omega) more).2
    rw [← extent]
    omega

/-- Bytes selected by this one SEND. A payload attempt stays in one block,
    even when the committed frame spans two blocks. -/
def sliceAgrees (mem : Nat → UInt8) (l : Layout) (s : WirePrefix.Backing)
    (b : Nat) (header : List UInt8) (n off : Nat) : Prop :=
  ∀ j < Receipt.Framed.sliceEnd b header.length n off - off,
    if off < header.length then mem (l.header + off + j) = header[off+j]?.getD 0
    else
      let pos := off - header.length
      let id := s.blockID (pos/b)
      mem (l.block id + pos%b + j) = s.cell id (pos%b+j)

/-- Every allowed timed copy returns its committed prefix exactly when the
    selected bytes agree at each instant when this attempt is live. -/
theorem frame_reads_iff (m : Memory) (live : Nat → Prop) (l : Layout) (s : WirePrefix.Backing)
    (fd : Int32) (token : UInt64) (b : Nat) (header : List UInt8) (n off : Nat)
    (positive : 0 < b) (more : off < header.length+n) :
    delivers m (fun _ : Unit => frame l s.blockID fd token b header.length n off)
      (fun t _ => live t) (fun _ j => WirePrefix.byteAt s b header (off+j)) ↔
      ∀ t, live t → sliceAgrees (m t) l s b header n off := by
  rw [delivers_iff]
  have atByte (j : Nat) (inside : j < Receipt.Framed.sliceEnd b header.length n off - off) :=
    WirePrefix.submitted_byte s header b n off j positive more (by omega)
  constructor
  · intro reads t active j inside
    have eq := reads t () j active inside
    rw [← atByte j inside] at eq
    split <;> rename_i branch <;> simpa [frame, WirePrefix.submitted, branch] using eq
  · intro agree t _ j active inside
    have eq := agree t active j inside
    rw [← atByte j inside]
    by_cases branch : off < header.length <;> simpa [frame, WirePrefix.submitted, branch] using eq

def represents (mem : Nat → UInt8) (l : Layout) (s : WirePrefix.Backing)
    (b : Nat) (header : List UInt8) : Prop :=
  (∀ i, i < header.length → mem (l.header+i) = header[i]?.getD 0) ∧
  (∀ id i, i < b → mem (l.block id+i) = s.cell id i)

/-- The physical read through one framed operand recovers the corresponding
    wire byte. The premise relates live addresses to the committed storage. -/
theorem frame_byte {mem l s b header} (resident : represents mem l s b header)
    (fd : Int32) (token : UInt64) (n off j : Nat) (hb : 0 < b)
    (remaining : off < header.length+n)
    (inside : j < (frame l s.blockID fd token b header.length n off).length) :
    mem ((frame l s.blockID fd token b header.length n off).addr + j) =
      WirePrefix.byteAt s b header (off+j) := by
  change j < Receipt.Framed.sliceEnd b header.length n off - off at inside
  have bound : off+j < Receipt.Framed.sliceEnd b header.length n off := by omega
  rw [← WirePrefix.submitted_byte s header b n off j hb remaining bound]
  by_cases first : off < header.length
  · have h : off+j < header.length := by simpa [Receipt.Framed.sliceEnd,first] using bound
    simpa [frame,WirePrefix.submitted,first,Nat.add_assoc] using resident.1 (off+j) h
  · have extent := (Receipt.Framed.payload_extent b header.length n off hb (by omega) remaining).1
    rw [Nat.mul_comm ((off-header.length)/b) b] at extent
    have split := Nat.mod_add_div (off-header.length) b
    have room : (off-header.length)%b+j < b := by omega
    simpa [frame,WirePrefix.submitted,first,Nat.add_assoc] using
      resident.2 (s.blockID ((off-header.length)/b)) ((off-header.length)%b+j) room

end Urex.SendOperand
