/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Decoder

namespace Urex.Decoder

abbrev Summary := Nat × Nat × Status

def Step.flags : Step → Bool × Bool
  | .early .. => (false, false)
  | .piece begin r => (begin, r.ended)

/-- Payload debt on return. Zero includes an unfinished header and a fresh
    frame boundary. A size failure has no live successor. -/
def Step.nextDebt : Step → Option Nat
  | .early _ .more => some 0
  | .early .. => none
  | .piece _ r => some r.remaining

structure Visit where
  available : Nat
  read : Nat
  width : Nat
  declared : Nat
  configured : Nat
  debt : Nat

def Visit.result (v : Visit) := step v.available v.read v.width v.declared v.configured v.debt

def Visit.Valid (v : Visit) : Prop :=
  0 < v.available ∧ (v.debt = 0 → v.read < v.width ∧ v.width ≤ 8)

/-- The input phase records whether this call had to consume header bytes. -/
inductive Legal : Bool → Step → Prop where
  | partialHeader (pos : 0 < used) (short : used < 8) : Legal true (.early used .more)
  | rejected (pos : 0 < used) : Legal true (.early used .failed)
  | beginFrame (pos : 0 < h) (fits : h ≤ a) : Legal true (.piece true (body a h len))
  | continueFrame (input : 0 < a) (owing : 0 < debt) : Legal false (.piece false (body a 0 debt))

theorem header_progress {a r w : Nat} (input : 0 < a) (openHeader : r < w) :
    let (filled, used) := headerCut a r w (r == 0)
    0 < used ∧ used ≤ a ∧ used ≤ filled ∧ filled ≤ w := by
  by_cases fresh : r = 0 <;> simp [headerCut, fresh] <;> omega

/-- Exact mathematical subtraction and conversion bounds for the source copy.
    Header read/write indices fit uint8, and consumption fits Go's slice length. -/
theorem header_copy_range {a r w : Nat} (input : 0 < a) (openHeader : r < w) (width : w ≤ 8) :
    let first := if r = 0 then 1 else 0
    let prior := if r = 0 then 1 else r
    let n := min (w-prior) (a-first)
    (w : Int) - prior = ((w-prior : Nat) : Int) ∧
      (a : Int) - first = ((a-first : Nat) : Int) ∧ prior+n ≤ 8 ∧ first+n ≤ a := by
  by_cases fresh : r = 0 <;> simp [fresh] <;> omega

theorem body_arithmetic_range {a h debt : Nat} (fits : h ≤ a) :
    let n := min debt (a-h)
    (a : Int) - h = ((a-h : Nat) : Int) ∧ n ≤ a ∧ h+n ≤ a ∧
      (debt : Int) - n = ((debt-n : Nat) : Int) := by
  dsimp only
  omega

theorem Visit.legal (v : Visit) (ok : v.Valid) : Legal (v.debt == 0) v.result := by
  obtain ⟨input, width⟩ := ok
  by_cases hdr : v.debt = 0
  · obtain ⟨openHeader, maxWidth⟩ := width hdr
    have h := header_progress input openHeader
    simp only [Visit.result, step, hdr, beq_self_eq_true, ↓reduceIte]
    dsimp only at h ⊢
    split
    · apply Legal.partialHeader h.1
      rename_i short
      simp at short
      omega
    · split
      · exact Legal.rejected h.1
      · exact Legal.beginFrame h.1 h.2.1
  · have neg : (v.debt == 0) = false := beq_eq_false_iff_ne.mpr hdr
    simpa [Visit.result, step, neg] using Legal.continueFrame input (Nat.pos_of_ne_zero hdr)

def hasHeader (q : Summary) : Bool := decide (q.2.1 < q.1)

def ambiguous (q : Summary) : Bool :=
  decide (0 < q.1 ∧ q.1 < 8 ∧ q.2.1 = 0 ∧ q.2.2 = .more)

def recover (q : Summary) (beginBit : Bool) : Bool × Bool :=
  (if q.2.2 == .failed then false else if ambiguous q then beginBit else hasHeader q,
   q.2.2 == .ok)

theorem Legal.measured_phase (h : Legal phase s) : hasHeader s.summary = phase := by
  cases h <;> simp [hasHeader, Step.summary, body, *] <;> omega

theorem Legal.immediate (h : Legal phase s) : recover s.summary s.flags.1 = s.flags := by
  cases h <;> simp_all [recover, ambiguous, hasHeader, Step.summary, Step.flags, body]
  all_goals split <;> rename_i result <;> simp [result, beq_eq_false_iff_ne.mpr]

/-- The only lost boundary bit distinguishes continued header reading from a
    validated positive length whose payload has yet to start. -/
theorem Legal.pending_debt (h : Legal phase s) (pending : ambiguous s.summary)
    (post : s.nextDebt = some d) : s.flags.1 = !(d == 0) := by
  have zero := (of_decide_eq_true pending).2.2.1
  have more := (of_decide_eq_true pending).2.2.2
  cases h with
  | partialHeader => simp_all [Step.flags, Step.nextDebt]
  | rejected => contradiction
  | beginFrame =>
    simp only [Step.nextDebt, Option.some.injEq] at post
    simp only [Step.flags, Step.summary, body] at more post ⊢
    split at more <;> simp_all
  | @continueFrame a debt input owing =>
    simp [Step.summary, body] at zero
    omega

theorem Legal.one_later (h : Legal phase s) (post : s.nextDebt = some d)
    (next : Legal (d == 0) t) :
    recover s.summary (!hasHeader t.summary) = s.flags := by
  rw [next.measured_phase]
  by_cases pending : ambiguous s.summary = true
  · rw [← h.pending_debt pending post]
    exact h.immediate
  · simpa [recover, pending] using h.immediate

theorem Legal.empty_from_header (h : Legal phase s) (empty : s.summary.2.1 = 0) : phase = true := by
  cases h <;> simp_all [Step.summary, body] <;> omega

/-- Two successive header-only summaries need no earlier hidden-state premise:
    any preceding ErrMore must have returned from the partial-header branch. -/
theorem Legal.before_empty (h : Legal phase s) (post : s.nextDebt = some d)
    (next : Legal (d == 0) t) (more : s.summary.2.2 = .more) (empty : t.summary.2.1 = 0) :
    ∃ used, s = .early used .more := by
  have debt : d = 0 := by simpa using next.empty_from_header empty
  subst d
  cases h with
  | partialHeader => exact ⟨_, rfl⟩
  | rejected => contradiction
  | beginFrame | continueFrame =>
    simp only [Step.nextDebt, Option.some.injEq] at post
    simp [Step.summary, body] at more post
    simp [post] at more

/-- Any legal finite sequence of live nonempty visits to the same decoder.
    It may stop after any visit. -/
inductive Trace : Bool → List Step → Prop where
  | nil : Trace phase []
  | last (ok : Legal phase s) : Trace phase [s]
  | next (ok : Legal phase s) (post : s.nextDebt = some d)
      (rest : Trace (d == 0) (t :: ts)) : Trace phase (s :: t :: ts)

theorem Trace.head_legal (trace : Trace phase (s :: ss)) : Legal phase s := by
  cases trace <;> assumption

def reconstruct : List Summary → Bool → List (Bool × Bool)
  | [], _ => []
  | [q], last => [recover q last]
  | q :: next :: tail, last =>
    recover q (!hasHeader next) :: reconstruct (next :: tail) last

def lastBit : List Step → Bool
  | [] => false
  | [s] => ambiguous s.summary && s.flags.1
  | _ :: t :: ts => lastBit (t :: ts)

/-- A transcript of any length costs at most one extra boundary bit, carried
    only if its last summary is ambiguous. Earlier flags have a one-call decoder. -/
theorem Trace.reconstruct (trace : Trace phase ss) :
    Decoder.reconstruct (ss.map Step.summary) (lastBit ss) = ss.map Step.flags := by
  induction trace with
  | nil => rfl
  | @last _ s ok =>
    simp only [List.map, Decoder.reconstruct, lastBit, List.cons.injEq, and_true]
    by_cases b : ambiguous s.summary = true
    · simpa [b] using ok.immediate
    · simpa [recover, b] using ok.immediate
  | next ok post rest ih =>
    simp only [List.map_cons, Decoder.reconstruct, lastBit, ok.one_later post rest.head_legal]
    exact congrArg (_ :: ·) ih

theorem lastBit_append (ss : List Step) (s : Step) :
    lastBit (ss ++ [s]) = (ambiguous s.summary && s.flags.1) := by
  induction ss with
  | nil => rfl
  | cons v vs ih => cases vs <;> exact ih

theorem Trace.unambiguous_end (trace : Trace phase (ss ++ [s])) (last : ambiguous s.summary = false) :
    Decoder.reconstruct ((ss ++ [s]).map Step.summary) false = (ss ++ [s]).map Step.flags := by
  simpa [lastBit_append, last] using trace.reconstruct

/-- Sharp even for visits with the same available input and configured limit. A
    fresh eight-byte header can be incomplete after k bytes. A saved header with
    8-k bytes already read can validate a positive length at that same cut. -/
theorem ambiguous_iff (q : Summary) :
    ambiguous q = true ↔ ∃ v w : Visit, v.Valid ∧ w.Valid ∧
      v.result.summary = q ∧ w.result.summary = q ∧ v.result.flags ≠ w.result.flags := by
  constructor
  · rcases q with ⟨k,p,status⟩
    simp only [ambiguous, decide_eq_true_eq]
    rintro ⟨pos,short,rfl,rfl⟩
    refine ⟨⟨k,0,8,1,2,0⟩, ⟨k,8-k,8,1,2,0⟩, ?_⟩
    have cases : k=1 ∨ k=2 ∨ k=3 ∨ k=4 ∨ k=5 ∨ k=6 ∨ k=7 := by omega
    rcases cases with h|h|h|h|h|h|h <;> subst k <;> unfold Visit.Valid <;> decide
  · rintro ⟨v,w,vok,wok,vq,wq,different⟩
    have hv := (v.legal vok).immediate
    have hw := (w.legal wok).immediate
    rw [vq] at hv
    rw [wq] at hw
    cases same : ambiguous q with
    | true => rfl
    | false =>
      simp [recover, same] at hv hw
      exact False.elim (different (hv.symm.trans hw))

/-- A header copy is a saturating advance even on the marker-reading visit. -/
theorem header_normal {a r w : Nat} (input : 0 < a) (openHeader : r < w) :
    headerCut a r w (r == 0) = (min (r+a) w, min a (w-r)) := by
  by_cases fresh : r = 0 <;> simp [headerCut, fresh] <;> omega

def savedHeader (a read width : Nat) : Option Nat :=
  let filled := (headerCut a read width (read == 0)).1
  if filled != width then some filled else none

def readPrefixWith (save : Nat → Nat → Nat → Option Nat) (width read : Nat) : List Nat → Option Nat
  | [] => some read
  | a :: tail => (save a read width).bind (fun filled => readPrefixWith save width filled tail)

abbrev readPrefix := readPrefixWith savedHeader

theorem read_prefix_exact {w r : Nat} (openHeader : r < w) (positive : ∀ a ∈ cuts, 0 < a) :
    readPrefix w r cuts = if r+cuts.sum < w then some (r+cuts.sum) else none := by
  induction cuts generalizing r with
  | nil => simp [readPrefix, readPrefixWith, openHeader]
  | cons a tail ih =>
    have input := positive a (by simp)
    have rest : ∀ n ∈ tail, 0 < n := fun n hn => positive n (by simp [hn])
    simp only [readPrefix, readPrefixWith, savedHeader, header_normal input openHeader, List.sum_cons]
    by_cases short : r+a < w
    · have ne : r+a ≠ w := by omega
      simp [Nat.min_eq_left (Nat.le_of_lt short), ne, ih short rest, Nat.add_assoc] <;> rfl
    · have full : w ≤ r+a := by omega
      have too : ¬r+(a+tail.sum) < w := by omega
      simp [Nat.min_eq_right full, too]

def WireWidth (w : Nat) := w = 1 ∨ w = 3 ∨ w = 8

/-- A prefix starts at a known frame boundary. Each earlier nonempty call
    returned inside the header; the current call consumed a bytes, returned
    ErrMore and emitted zero payload. -/
def HeaderAtWith (widths : Nat → Prop) (save : Nat → Nat → Nat → Option Nat)
    (run : Nat → Nat → Nat → Nat → Nat → Nat → Step) (cuts : List Nat) (a : Nat) (bit : Bool) : Prop :=
  ∃ w read declared limit, widths w ∧ readPrefixWith save w 0 cuts = some read ∧
    let s := run a read w declared limit 0
    s.summary = (a, 0, .more) ∧ s.flags.1 = bit

abbrev HeaderAt := HeaderAtWith WireWidth savedHeader step

private theorem header_observation {a r w declared limit : Nat} (input : 0 < a) (opened : r < w)
    (obs : (step a r w declared limit 0).summary = (a,0,.more)) :
    r+a ≤ w ∧ (step a r w declared limit 0).flags.1 = decide (r+a = w) := by
  simp only [step, beq_self_eq_true, ↓reduceIte, header_normal input opened] at obs ⊢
  by_cases incomplete : r+a < w
  · have ne : r+a ≠ w := by omega
    simp [Nat.min_eq_left (Nat.le_of_lt incomplete), ne, Step.flags, Nat.le_of_lt incomplete]
  · have full : w ≤ r+a := by omega
    simp only [Nat.min_eq_right full, bne_self_eq_false, Bool.false_eq_true, ↓reduceIte] at obs ⊢
    split at obs
    · simp [Step.summary] at obs
    · rename_i valid
      simp [valid, Step.flags]
      simp [Step.summary, body] at obs
      omega

theorem header_at_iff {a : Nat} {widths : Nat → Prop} (widthPos : ∀ w, widths w → 0 < w)
    (input : 0 < a) (positive : ∀ n ∈ cuts, 0 < n) :
    HeaderAtWith widths savedHeader step cuts a bit ↔ ∃ w, widths w ∧ cuts.sum+a ≤ w ∧ decide (cuts.sum+a = w) = bit := by
  constructor
  · rintro ⟨w,r,d,l,width,prior,obs,flag⟩
    have pos := widthPos w width
    change readPrefix w 0 cuts = some r at prior
    rw [read_prefix_exact pos positive, Nat.zero_add] at prior
    split at prior <;> simp_all only [Option.some.injEq, reduceCtorEq]
    rename_i openHeader
    obtain ⟨fits, same⟩ := header_observation input openHeader obs
    exact ⟨w,width,fits,same.symm.trans flag⟩
  · rintro ⟨w,width,fits,rfl⟩
    have opened : cuts.sum < w := by omega
    have pos : 0 < w := by omega
    refine ⟨w,cuts.sum,1,0,width,?_,?_⟩
    · change readPrefix w 0 cuts = some cuts.sum
      simp [read_prefix_exact pos positive, opened]
    · have allUsed : a ≤ w-cuts.sum := by omega
      simp only [step, beq_self_eq_true, ↓reduceIte, header_normal input opened,
        Nat.min_eq_left fits, Nat.min_eq_left allUsed]
      by_cases full : cuts.sum+a = w <;> simp [full, Step.summary, Step.flags, body]

/-- For any allowed header widths, an immediate observer needs a bit exactly
    at a possible completion length that is also a proper prefix length. -/
theorem ambiguity_spectrum {a : Nat} {widths : Nat → Prop} (widthPos : ∀ w, widths w → 0 < w)
    (input : 0 < a) (positive : ∀ n ∈ cuts, 0 < n) :
    (HeaderAtWith widths savedHeader step cuts a false ∧ HeaderAtWith widths savedHeader step cuts a true) ↔
      widths (cuts.sum+a) ∧ ∃ w, widths w ∧ cuts.sum+a < w := by
  rw [header_at_iff widthPos input positive, header_at_iff widthPos input positive]
  simp only [decide_eq_false_iff_not, decide_eq_true_eq]
  constructor
  · rintro ⟨⟨u,wu,hu,ne⟩,⟨w,ww,_,eq⟩⟩
    exact ⟨eq ▸ ww,u,wu,by omega⟩
  · rintro ⟨exactWidth,u,wu,short⟩
    exact ⟨⟨u,wu,by omega,by omega⟩,⟨_,exactWidth,Nat.le_refl _,rfl⟩⟩

/-- With a known frame boundary and the complete count history, ambiguity
    occurs at just two cumulative header lengths, for every partition of them. -/
theorem boundary_ambiguity {a : Nat} (input : 0 < a) (positive : ∀ n ∈ cuts, 0 < n) :
    (HeaderAt cuts a false ∧ HeaderAt cuts a true) ↔ cuts.sum+a = 1 ∨ cuts.sum+a = 3 := by
  have pos : ∀ w, WireWidth w → 0 < w := by rintro w (h|h|h) <;> omega
  refine (ambiguity_spectrum pos input positive).trans ?_
  constructor
  · rintro ⟨(h|h|h),w,(hw|hw|hw),lt⟩ <;> omega
  · rintro (one|three)
    · exact ⟨Or.inl one,8,Or.inr (Or.inr rfl),by omega⟩
    · exact ⟨Or.inr (Or.inl three),8,Or.inr (Or.inr rfl),by omega⟩

end Urex.Decoder
