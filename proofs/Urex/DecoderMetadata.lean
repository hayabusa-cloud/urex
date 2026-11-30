/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.DecoderTrace

namespace Urex.Decoder.Metadata

structure ChunkMeta where
  flags : Bool × Bool
  length : Nat
  deriving DecidableEq, Repr

def output (s : Step) (declared stored : Nat) : ChunkMeta :=
  ⟨s.flags, match s with
    | .early .. => 0
    | .piece begins _ => if begins then declared else stored⟩

def debtOut (s : Step) := s.nextDebt.getD 0

def lengthOut (v : Visit) (stored : Nat) :=
  match v.result with
  | .piece true _ | .early _ .failed => v.declared
  | _ => stored

def seenAfter (q : Summary) (seen : Nat) := if q.2.2 == .more then seen+q.2.1 else 0

def debtBefore (q : Summary) (after : Nat) := if hasHeader q then 0 else q.2.1+after

def reconstructMeta (q : Summary) (seen after : Nat) : ChunkMeta :=
  let flags := recover q (after != 0)
  let present := flags.1 || flags.2 || decide (0 < q.2.1)
  ⟨flags, if present then seen+q.2.1+after else 0⟩

def readDebt (q : Summary) (m : ChunkMeta) (seen : Nat) : Nat :=
  if q.2.2 == .more then m.length - seenAfter q seen else 0

/-- The delivered prefix is zero at a frame boundary or inside its header.
    Only a live body can read the preceding frame's stored length. -/
def Consistent (stored debt seen : Nat) : Prop :=
  if debt = 0 then seen = 0 else stored = seen+debt

theorem flags_from_debt (h : Legal phase s) :
    recover s.summary (debtOut s != 0) = s.flags := by
  by_cases p : ambiguous s.summary = true
  · cases post : s.nextDebt with
    | none => cases h <;> simp_all [Step.nextDebt, ambiguous, Step.summary]
    | some d =>
      have b := h.pending_debt p post
      simpa [debtOut, post, bne, b] using h.immediate
  · simpa [recover,p] using h.immediate

theorem debt_before (v : Visit) (ok : v.Valid) :
    debtBefore v.result.summary (debtOut v.result) = v.debt := by
  simp only [debtBefore, (v.legal ok).measured_phase]
  by_cases hdr : v.debt = 0
  · simp [hdr]
  · simp [hdr, Visit.result, step, Step.summary, debtOut, Step.nextDebt, body]
    omega

private theorem partial_laws (s : Step) (early : s = .early n status)
    (tag : status = .failed ∨ status = .more) (flags : recover s.summary (debtOut s != 0) = s.flags) :
    reconstructMeta s.summary 0 (debtOut s) = output s declared stored ∧
    readDebt s.summary (output s declared stored) 0 = debtOut s ∧
    Consistent nextStored (debtOut s) (seenAfter s.summary 0) := by
  subst s
  rw [reconstructMeta, flags]
  rcases tag with rfl|rfl <;>
    simp [output, Step.flags, Step.summary, readDebt,
      debtOut, Step.nextDebt, seenAfter, Consistent]

private theorem piece_laws (r : Body) (shape : r = body a h owed)
    (start : if begins then seen = 0 ∧ declared = owed else stored = seen+owed)
    (hasPiece : begins = true ∨ 0 < r.stop-r.first)
    (flags : recover (Step.piece begins r).summary (debtOut (.piece begins r) != 0) =
      (Step.piece begins r).flags) :
    let s := Step.piece begins r
    reconstructMeta s.summary seen (debtOut s) = output s declared stored ∧
    readDebt s.summary (output s declared stored) seen = debtOut s ∧
    Consistent (if begins then declared else stored) (debtOut s) (seenAfter s.summary seen) := by
  dsimp only
  rw [reconstructMeta, flags]
  subst r
  by_cases done : owed - min owed (a-h) = 0 <;> cases begins <;>
    simp_all [Step.flags, output, Step.summary, debtOut, Step.nextDebt, body, readDebt, seenAfter, Consistent] <;> omega

theorem visit_laws (v : Visit) (ok : v.Valid) (coherent : Consistent stored v.debt seen) :
    let s := v.result
    reconstructMeta s.summary seen (debtOut s) = output s v.declared stored ∧
    readDebt s.summary (output s v.declared stored) seen = debtOut s ∧
    Consistent (lengthOut v stored) (debtOut s) (seenAfter s.summary seen) := by
  have legal := v.legal ok
  have flags := flags_from_debt legal
  dsimp only
  cases eq : v.result with
  | early n status =>
    rw [eq] at legal flags
    by_cases hdr : v.debt = 0
    · have zero : seen = 0 := by simpa [Consistent, hdr] using coherent
      subst seen
      rw [hdr] at legal
      simp only [lengthOut, eq]
      cases legal with
      | partialHeader => exact partial_laws _ rfl (.inr rfl) flags
      | rejected => exact partial_laws _ rfl (.inl rfl) flags
    · rw [beq_eq_false_iff_ne.mpr hdr] at legal
      cases legal
  | piece begins r =>
    have shape := piece_origin (show step _ _ _ _ _ _ = _ from eq)
    have phase := legal.measured_phase
    rw [eq] at legal flags phase
    simp only [lengthOut, eq]
    cases begins
    · have d : v.debt ≠ 0 := by
        intro z
        rw [z] at legal
        cases legal
      have emit : 0 < r.stop-r.first := by
        rw [shape]
        have a := ok.1
        simp [body]
        omega
      exact piece_laws r shape (by simpa [Consistent,d] using coherent) (.inr emit) flags
    · have z : v.debt = 0 := by
        by_cases hdr : v.debt = 0
        · exact hdr
        · have b := beq_eq_false_iff_ne.mpr hdr
          rw [b] at legal
          cases legal
      exact piece_laws r shape (by simp_all [Consistent]) (.inl rfl) flags

def counts (vs : List Visit) := vs.map (fun v => v.result.summary)

def reports (stored : Nat) : List Visit → List ChunkMeta
  | [] => []
  | v :: vs => output v.result v.declared stored :: reports (lengthOut v stored) vs

/-- A backward scan recovers debt at every visit. The resulting function reads
    the number of payload bytes already seen and emits the metadata forwards. -/
def restore : List Summary → Nat → Nat × (Nat → List ChunkMeta)
  | [], d => (d, fun _ => [])
  | q :: qs, d =>
    let (next,tail) := restore qs d
    (debtBefore q next, fun seen => reconstructMeta q seen next :: tail (seenAfter q seen))

def finalDebt (d seen : Nat) : List Summary → List ChunkMeta → Nat
  | q :: qs, m :: ms => finalDebt (readDebt q m seen) (seenAfter q seen) qs ms
  | _, _ => d

/-- The next call reads the stored length and remaining debt from this very
    decoder. After terminal rejection only the empty suffix is admitted. -/
inductive Run : Nat → Nat → List Visit → Nat → Prop where
  | nil : Run stored debt [] debt
  | cons (ok : v.Valid) (terminal : v.result.nextDebt = none → vs = [])
      (tail : Run (lengthOut v stored) (debtOut v.result) vs final) :
      Run stored v.debt (v :: vs) final

theorem Run.replay (run : Run stored d vs final) (coherent : Consistent stored d seen) :
    (restore (counts vs) final).1 = d ∧
    (restore (counts vs) final).2 seen = reports stored vs ∧
    finalDebt d seen (counts vs) (reports stored vs) = final := by
  induction run generalizing seen with
  | nil => exact ⟨rfl,rfl,rfl⟩
  | cons ok _ _ ih =>
    obtain ⟨record,read,consistent⟩ := visit_laws _ ok coherent
    obtain ⟨debt,outputEq,last⟩ := ih consistent
    simp only [counts,List.map_cons] at debt outputEq last ⊢
    simp only [restore, reports, finalDebt, debt, record, read, debt_before _ ok, outputEq, last, and_self]

/-- Starting at a known frame boundary, the exact hidden value for the full
    flags-and-Length trace is final payload debt. Both implications are constructive. -/
theorem metadata_iff_debt (x : Run l 0 xs a) (y : Run r 0 ys b) (same : counts xs = counts ys) :
    reports l xs = reports r ys ↔ a = b := by
  have px := x.replay (seen := 0) (by simp [Consistent])
  have py := y.replay (seen := 0) (by simp [Consistent])
  constructor
  · intro m
    rw [← px.2.2, ← py.2.2, same, m]
  · intro d
    rw [← px.2.1, ← py.2.1, same, d]

theorem visit_bound (v : Visit) (fixed : v.configured = k) (positive : 0 < k) (prior : v.debt ≤ k) :
    debtOut v.result ≤ k := by
  have hk := Nat.ne_of_gt positive
  simp only [Visit.result, step, fixed]
  split
  · split
    · exact Nat.zero_le _
    · split
      · exact Nat.zero_le _
      · rename_i within
        simp [hk] at within
        simp [debtOut, Step.nextDebt, body]
        omega
  · simp [debtOut, Step.nextDebt, body]
    omega

theorem Run.bounded (run : Run stored d vs final) (positive : 0 < k) (initial : d ≤ k)
    (fixed : ∀ v ∈ vs, v.configured = k) : final ≤ k := by
  induction run with
  | nil => exact initial
  | cons ok _ _ ih =>
    apply ih (visit_bound _ (fixed _ (by simp)) positive initial)
    exact fun v h => fixed v (by simp [h])

/-- Three bytes of an eight-byte header give debt zero. A complete three-byte
    header can declare every positive length through the configured limit. -/
def threeByteVisit (k d : Nat) : Visit := ⟨3,0,if d = 0 then 8 else 3,d,k,0⟩

theorem prefix_word (within : d ≤ k) :
    (threeByteVisit k d).Valid ∧ (threeByteVisit k d).result.summary = (3,0,.more) ∧
      (output (threeByteVisit k d).result d 0).length = d ∧ debtOut (threeByteVisit k d).result = d := by
  have bound : ¬d > k := by omega
  by_cases zero : d = 0
  · subst d
    simp [threeByteVisit,Visit.Valid,Visit.result,step,headerCut,Step.summary,output,debtOut,Step.nextDebt]
  · simp [threeByteVisit,Visit.Valid,Visit.result,step,headerCut,Step.summary,output,debtOut,Step.nextDebt,body,zero,bound]

/-- A three-byte big-endian header represents each positive witness under the
    native 16 KiB ceiling, with the two following octets in 0..255. -/
theorem two_octets {d k : Nat} (within : d ≤ k) (limit : k ≤ 16384) :
    d/256 < 256 ∧ d%256 < 256 ∧ 256*(d/256)+d%256 = d := by omega

/-- The worst common count transcript under a positive limit k has exactly k+1
    possible final debts. All runs fit the upper bound; a one-call run realizes
    each element. The two-octet witness supplies the native wire range. -/
theorem three_byte_alphabet (positive : 0 < k) :
    (∃ vs, Run 0 0 vs d ∧ counts vs = [(3,0,.more)] ∧ ∀ v ∈ vs, v.configured = k) ↔ d ≤ k := by
  constructor
  · rintro ⟨vs,run,_,fixed⟩
    exact run.bounded positive (Nat.zero_le _) fixed
  · intro within
    obtain ⟨valid,q,_,out⟩ := prefix_word within
    refine ⟨[threeByteVisit k d],?_,by simp [counts,q],?_⟩
    · have initial : (threeByteVisit k d).debt = 0 := rfl
      simpa only [initial, out] using Run.cons (stored := 0) (vs := []) valid (fun _ => rfl) Run.nil
    · simp [threeByteVisit]

end Urex.Decoder.Metadata
