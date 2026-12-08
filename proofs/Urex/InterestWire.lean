/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Interest

namespace Urex.Interest.Wire

private def put : Nat → Nat → List UInt8
  | 0, _ => []
  | n + 1, v => put n (v / 256) ++ [UInt8.ofNat v]

private def word (xs : List UInt8) : Nat :=
  xs.foldl (fun acc b => acc * 256 + b.toNat) 0

@[simp] private theorem length_put (n v : Nat) : (put n v).length = n := by
  induction n generalizing v <;> simp [put, *]

private theorem word_put (n v : Nat) (fits : v < 256 ^ n) : word (put n v) = v := by
  induction n generalizing v with
  | zero => simp [put, word]; symm; simpa using fits
  | succ n ih =>
    have small : v / 256 < 256 ^ n := (Nat.div_lt_iff_lt_mul (by decide)).2
      (by simpa only [Nat.pow_succ] using fits)
    change word (put n (v / 256) ++ [UInt8.ofNat v]) = v
    simp only [word, List.foldl_append, List.foldl_cons, List.foldl_nil, UInt8.toNat_ofNat']
    change word (put n (v / 256)) * 256 + v % 256 = v
    rw [ih _ small]
    omega

private def readWord (n : Nat) (xs : List UInt8) : Option (Nat × List UInt8) :=
  if n ≤ xs.length then some (word (xs.take n), xs.drop n) else none

private theorem read_put (n v : Nat) (tail : List UInt8) (fits : v < 256 ^ n) :
    readWord n (put n v ++ tail) = some (v, tail) := by
  have take := List.take_left (l₁ := put n v) (l₂ := tail)
  have drop := List.drop_left (l₁ := put n v) (l₂ := tail)
  rw [length_put] at take drop
  simp [readWord, take, drop, word_put n v fits]

private theorem read64 (v : UInt64) (tail : List UInt8) :
    readWord 8 (put 8 v.toNat ++ tail) = some (v.toNat, tail) :=
  read_put _ _ _ v.toNat_lt

private theorem read32 (v : UInt32) (tail : List UInt8) :
    readWord 4 (put 4 v.toNat ++ tail) = some (v.toNat, tail) :=
  read_put _ _ _ v.toNat_lt

structure Header where
  kind : UInt8
  generation : UInt64
  revision : UInt64
  key : UInt64
  observation : UInt64
  total : UInt32
  offset : UInt32
  deriving DecidableEq

private def fields (h : Header) : List UInt8 :=
  h.kind :: (put 8 h.generation.toNat ++ put 8 h.revision.toNat ++
    put 8 h.key.toNat ++ put 8 h.observation.toNat ++ put 4 h.total.toNat)

def encode (h : Header) : List UInt8 := fields h ++ put 4 h.offset.toNat

@[simp] theorem header_length (h : Header) : (encode h).length = 41 := by
  simp [encode, fields]

/-- Read the leading header, preserving the exact payload suffix. -/
def decode : List UInt8 → Option (Header × List UInt8)
  | [] => none
  | k :: xs => do
    let (g, xs) ← readWord 8 xs
    let (r, xs) ← readWord 8 xs
    let (i, xs) ← readWord 8 xs
    let (o, xs) ← readWord 8 xs
    let (t, xs) ← readWord 4 xs
    let (p, xs) ← readWord 4 xs
    return (⟨k, .ofNat g, .ofNat r, .ofNat i, .ofNat o, .ofNat t, .ofNat p⟩, xs)

theorem decode_encode (h : Header) (payload : List UInt8) :
    decode (encode h ++ payload) = some (h, payload) := by
  cases h
  simp [encode, fields, decode, List.append_assoc, read64, read32]

-- A peer byte vector fixes the field order independently of the encoder.
example : decode
    [2, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16,
      17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32,
      37, 38, 39, 40, 33, 34, 35, 36, 0xfa, 0xfb, 0xfc] =
    some (⟨2, 0x0102030405060708, 0x090a0b0c0d0e0f10, 0x1112131415161718,
      0x191a1b1c1d1e1f20, 0x25262728, 0x21222324⟩, [0xfa, 0xfb, 0xfc]) := by decide

private def splitSpan (width : Nat) (s : List UInt8 × List UInt8) (xs : List UInt8) :=
  let room := width - s.1.length
  (s.1 ++ xs.take room, s.2 ++ xs.drop room)

/-- Fill the fixed header scratch first and carry every later byte into the
    payload, independently of where an ordered native callback ends. -/
theorem split_exact (width : Nat) (before : List UInt8) (spans : List (List UInt8)) :
    spans.foldl (splitSpan width) (before.take width, before.drop width) =
      ((before ++ spans.flatten).take width, (before ++ spans.flatten).drop width) := by
  induction spans generalizing before with
  | nil => simp
  | cons s ss ih =>
    have room : width - min width before.length = width - before.length := by omega
    have step : splitSpan width (before.take width, before.drop width) s =
        ((before ++ s).take width, (before ++ s).drop width) := by
      simp [splitSpan, List.length_take, room, List.take_append, List.drop_append]
    simp only [List.foldl_cons, step, ih, List.flatten_cons, List.append_assoc]

/-- One ordered Begin/End envelope with a common advertised native length. -/
def packet (size : Nat) (spans : List (List UInt8)) : Option (Header × List UInt8) := do
  let (scratch, data) := spans.foldl (splitSpan 41) ([], [])
  if size < 41 || 16384 < size || scratch.length + data.length != size then none
  else
    let (h, tail) ← decode scratch
    if tail.isEmpty then some (h, data) else none

theorem packet_exact (h : Header) (payload : List UInt8) (spans : List (List UInt8))
    (bytes : spans.flatten = encode h ++ payload) (fits : 41 + payload.length ≤ 16384) :
    packet (41 + payload.length) spans = some (h, payload) := by
  have cut := split_exact 41 [] spans
  simp only [List.take_nil, List.drop_nil, List.nil_append, bytes] at cut
  have take : (encode h ++ payload).take 41 = encode h := header_length h ▸ List.take_left
  have drop : (encode h ++ payload).drop 41 = payload := header_length h ▸ List.drop_left
  have parsed := decode_encode h []
  simp only [List.append_nil] at parsed
  simp [packet, cut, take, drop, parsed, show ¬ (41 + payload.length < 41) by omega,
    Nat.not_lt_of_ge fits]

/-- Every string of n octets has one n-octet big-endian representation,
    including values with leading zeroes. -/
private theorem put_word (xs : List UInt8) :
    word xs < 256 ^ xs.length ∧ put xs.length (word xs) = xs := by
  suffices rev : ∀ ys : List UInt8, word ys.reverse < 256 ^ ys.reverse.length ∧
      put ys.reverse.length (word ys.reverse) = ys.reverse by simpa using rev xs.reverse
  intro ys
  induction ys with
  | nil => decide
  | cons b ys ih =>
    have byte : b.toNat < 256 := b.toNat_lt
    have step : word (ys.reverse ++ [b]) = word ys.reverse * 256 + b.toNat := by
      simp [word, List.foldl_append]
    have low : UInt8.ofNat (word ys.reverse * 256 + b.toNat) = b := by
      apply UInt8.toNat_inj.mp
      rw [UInt8.toNat_ofNat']
      change (word ys.reverse * 256 + b.toNat) % 256 = b.toNat
      omega
    have high : (word ys.reverse * 256 + b.toNat) / 256 = word ys.reverse := by omega
    rw [List.reverse_cons, step]
    simp only [List.length_append, List.length_cons, List.length_nil, Nat.zero_add]
    exact ⟨by rw [Nat.pow_succ]; omega, by rw [put, high, ih.2, low]⟩

private theorem peel (n : Nat) (xs : List UInt8) (fits : n ≤ xs.length) :
    ∃ v tail, v < 256 ^ n ∧ xs = put n v ++ tail ∧ tail.length = xs.length - n := by
  have image := put_word (xs.take n)
  rw [List.length_take, Nat.min_eq_left fits] at image
  exact ⟨_, xs.drop n, image.1, by rw [image.2, List.take_append_drop], List.length_drop⟩

private theorem peel64 (xs : List UInt8) (fits : 8 ≤ xs.length) :
    ∃ (v : UInt64) (tail : List UInt8), xs = put 8 v.toNat ++ tail ∧ tail.length = xs.length - 8 := by
  obtain ⟨v, tail, limit, bytes, len⟩ := peel 8 xs fits
  exact ⟨.ofNat v, tail, by rwa [UInt64.toNat_ofNat_of_lt' limit], len⟩

private theorem peel32 (xs : List UInt8) (fits : 4 ≤ xs.length) :
    ∃ (v : UInt32) (tail : List UInt8), xs = put 4 v.toNat ++ tail ∧ tail.length = xs.length - 4 := by
  obtain ⟨v, tail, limit, bytes, len⟩ := peel 4 xs fits
  exact ⟨.ofNat v, tail, by rwa [UInt32.toNat_ofNat_of_lt' limit], len⟩

private theorem decompose (xs : List UInt8) (fits : 41 ≤ xs.length) :
    ∃ h data, xs = encode h ++ data := by
  cases xs with
  | nil => contradiction
  | cons k xs =>
    change 41 ≤ xs.length + 1 at fits
    obtain ⟨g, a, hg, la⟩ := peel64 xs (by omega)
    obtain ⟨r, b, hr, lb⟩ := peel64 a (by omega)
    obtain ⟨id, c, hi, lc⟩ := peel64 b (by omega)
    obtain ⟨o, d, ho, ld⟩ := peel64 c (by omega)
    obtain ⟨t, e, ht, le⟩ := peel32 d (by omega)
    obtain ⟨p, tail, hp, _⟩ := peel32 e (by omega)
    exact ⟨⟨k, g, r, id, o, t, p⟩, tail, by
      simp only [hg, hr, hi, ho, ht, hp, encode, fields, List.cons_append, List.append_assoc]⟩

/-- An arbitrary native message has a unique header and suffix exactly when
    the whole advertised byte count is present within the profile bound. -/
theorem packet_iff (size : Nat) (spans : List (List UInt8)) (h : Header) (data : List UInt8) :
    packet size spans = some (h, data) ↔
      spans.flatten = encode h ++ data ∧ size = 41 + data.length ∧ size ≤ 16384 := by
  constructor
  · intro got
    have cut := split_exact 41 [] spans
    simp only [List.take_nil, List.drop_nil, List.nil_append] at cut
    have counts := congrArg List.length (List.take_append_drop 41 spans.flatten)
    rw [List.length_append] at counts
    have bounds : 41 ≤ size ∧ size ≤ 16384 ∧ size = spans.flatten.length := by
      simp only [packet, cut] at got
      split at got
      · contradiction
      · rename_i present
        simp only [Bool.or_eq_true, decide_eq_true_eq, bne_iff_ne, not_or, Nat.not_lt] at present
        omega
    obtain ⟨actual, body, bytes⟩ := decompose spans.flatten (by omega)
    have len := congrArg List.length bytes
    rw [List.length_append, header_length] at len
    have sizeEq : size = 41 + body.length := by omega
    rw [sizeEq, packet_exact actual body spans bytes (by omega), Option.some.injEq] at got
    cases got
    exact ⟨bytes, sizeEq, bounds.2.1⟩
  · rintro ⟨bytes, rfl, fits⟩
    exact packet_exact h data spans bytes fits

/-- End of the next fragment of a well-formed event. The limit includes the
    header. An empty event has one final header at offset zero. -/
def nextOffset (total offset limit : Nat) : Option Nat :=
  if total < 2^32 ∧ 41 ≤ limit ∧ limit ≤ 16384 ∧
      ((offset < total ∧ 41 < limit) ∨ (total = 0 ∧ offset = 0)) then
    some (offset + min (total - offset) (limit - 41))
  else none

/-- Accepting the offered bytes extends the exact prefix. Each nonfinal
    fragment fills the available room, and only an empty event can finish
    without advancing the byte offset. -/
theorem split_prefix (value : List UInt8) {offset limit stop : Nat}
    (step : nextOffset value.length offset limit = some stop) :
    let part := (value.drop offset).take (stop - offset)
    value.take offset ++ part = value.take stop ∧
      offset + part.length = stop ∧ stop ≤ value.length ∧
      41 + part.length ≤ limit ∧ (stop < value.length → 41 + part.length = limit) ∧
      (stop = offset ↔ value.length = 0) := by
  unfold nextOffset at step
  split at step
  · rename_i valid
    have bound := Option.some.inj step
    dsimp only
    constructor
    · rw [← List.take_add, show offset + (stop - offset) = stop by omega]
    · simp only [List.length_take, List.length_drop]
      omega
  · contradiction

/-- Exactly the body extents a sender can offer at this offset. The receiver
    can use the message's own size as a witness for the sender's limit. -/
theorem fragment_extent_iff {total offset body : Nat} (fitsWire : total < 2^32) :
    (∃ limit, nextOffset total offset limit = some (offset + body)) ↔
      41 + body ≤ 16384 ∧ offset + body ≤ total ∧ (body ≠ 0 ∨ total = 0) := by
  constructor
  · rintro ⟨limit, step⟩
    unfold nextOffset at step
    split at step
    · have stop := Option.some.inj step
      omega
    · contradiction
  · rintro ⟨fits, room, progress⟩
    refine ⟨41 + body, ?_⟩
    unfold nextOffset
    rw [ite_eq_left (by omega), show 41 + body - 41 = body by omega,
      Nat.min_eq_right (by omega)]

inductive Marker where
  | checkpoint (generation revision : UInt64)
  | reset (generation : UInt64)

def Marker.header : Marker → Header
  | .checkpoint g r => ⟨4, g, r, 0, 0, 0, 0⟩
  | .reset g => ⟨5, g, 0, 0, 0, 0, 0⟩

-- Peer bytes pin the two control tags and their permitted fields.
example : encode (Marker.checkpoint 1 7).header =
    [4, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 7] ++ List.replicate 24 0 := by decide
example : encode (Marker.reset 2).header =
    [5, 0, 0, 0, 0, 0, 0, 0, 2] ++ List.replicate 32 0 := by decide

private def parseMarker (h : Header) : Option Marker :=
  let checkpoint := Marker.checkpoint h.generation h.revision
  let reset := Marker.reset h.generation
  if h = checkpoint.header then some checkpoint
  else if h = reset.header then some reset else none

private theorem parseMarker_iff (h : Header) (m : Marker) :
    parseMarker h = some m ↔ h = m.header := by
  constructor
  · intro ok
    dsimp only [parseMarker] at ok
    split at ok
    · cases ok; assumption
    · split at ok
      · cases ok; assumption
      · contradiction
  · rintro rfl
    cases m <;> simp [parseMarker, Marker.header]

/-- A checkpoint publishes through the core receiver. A successor reset is
    admissible during an unfinished replacement. Compare generations without wrapping. -/
def Marker.advance (m : Marker) (r : Receiver K V) (assembling : Bool) : Option (Receiver K V) :=
  match m with
  | .checkpoint g v =>
    if g ≠ 0 ∧ assembling = false then receive r g.toNat v.toNat .checkpoint else none
  | .reset g => if g.toNat = r.epoch + 1 then some (gap r) else none

/-- Return the successful core transition for one ordered native message.
    Incomplete input and rejection both yield `none`. End may arrive in an empty callback. -/
def applyMarker (r : Receiver K V) (assembling ended : Bool) (size : Nat)
    (spans : List (List UInt8)) : Option (Receiver K V) :=
  if ended = true ∧ size = 41 then do
    let (h, _) ← packet 41 spans
    let m ← parseMarker h
    m.advance r assembling
  else none

theorem marker_at_end (r : Receiver K V) (assembling : Bool) (m : Marker)
    (spans : List (List UInt8)) (bytes : spans.flatten = encode m.header) :
    applyMarker r assembling true 41 spans = m.advance r assembling := by
  have parsed : packet 41 spans = some (m.header, []) :=
    packet_exact m.header [] spans (by simpa using bytes) (by decide)
  have recognized := (parseMarker_iff m.header m).mpr rfl
  simp [applyMarker, parsed, recognized]

/-- For a live receiver, a marker takes effect exactly at End with its
    canonical bytes and an admissible transition, across any callback split. -/
theorem marker_iff (r next : Receiver K V) (assembling ended : Bool) (size : Nat)
    (spans : List (List UInt8)) :
    applyMarker r assembling ended size spans = some next ↔
      ended = true ∧ size = 41 ∧ ∃ m : Marker,
        spans.flatten = encode m.header ∧ m.advance r assembling = some next := by
  constructor
  · intro applied
    by_cases boundary : ended = true ∧ size = 41
    · refine ⟨boundary.1, boundary.2, ?_⟩
      have run : ((packet 41 spans).bind fun p =>
          (parseMarker p.1).bind fun m => m.advance r assembling) = some next := by
        simpa [applyMarker, boundary] using applied
      obtain ⟨⟨h, data⟩, parsed, rest⟩ := Option.bind_eq_some_iff.mp run
      obtain ⟨m, marker, nextStep⟩ := Option.bind_eq_some_iff.mp rest
      obtain ⟨bytes, sizeEq, _⟩ := (packet_iff ..).mp parsed
      have empty : data = [] := List.length_eq_zero_iff.mp (by omega)
      have header : h = m.header := (parseMarker_iff h m).mp marker
      exact ⟨m, by simpa [empty, header] using bytes, nextStep⟩
    · simp [applyMarker, boundary] at applied
  · rintro ⟨rfl, rfl, m, bytes, nextStep⟩
    exact (marker_at_end r assembling m spans bytes).trans nextStep

/-- A successor reset interrupts even a partial replacement and discards
    both views while retaining the last published revision. -/
theorem reset_at_end_iff (r next : Receiver K V) (assembling : Bool) (g : UInt64)
    (spans : List (List UInt8)) (bytes : spans.flatten = encode (Marker.reset g).header) :
    applyMarker r assembling true 41 spans = some next ↔
      g.toNat = r.epoch + 1 ∧ next = gap r := by
  rw [marker_at_end r assembling (.reset g) spans bytes]
  by_cases successor : g.toNat = r.epoch + 1 <;> simp [Marker.advance, successor, eq_comm]

/-- After a reset, the first wire checkpoint may repeat or exceed the last
    published revision, including when the old generation had unfinished edits. -/
theorem recovery_checkpoint_iff (r : Receiver K V) (g v : UInt64)
    (successor : g.toNat = r.epoch + 1) (spans : List (List UInt8))
    (bytes : spans.flatten = encode (Marker.checkpoint g v).header) :
    (applyMarker (gap r) false true 41 spans).isSome = true ↔
      0 < v.toNat ∧ r.lastRevision ≤ v.toNat := by
  rw [marker_at_end (gap r) false (.checkpoint g v) spans bytes]
  have nonzero : g ≠ 0 := by rintro rfl; simp at successor
  simpa [Marker.advance, nonzero, successor] using
    (recovery_baseline_iff r v.toNat (.checkpoint))

private theorem offset_prefix (h : Header) (zero : h.offset = 0) (n : Nat) (short : n < 41) :
    (encode h).take n = (encode {h with offset := 1}).take n := by
  let stem := fields h ++ [0, 0, 0]
  have length : stem.length = 40 := by simp [stem, fields]
  have good : encode h = stem ++ [0] := by
    rw [encode, zero]
    simp only [stem, List.append_assoc]
    rfl
  have bad : encode {h with offset := 1} = stem ++ [1] := by
    simp only [encode, stem, List.append_assoc]; rfl
  rw [good, bad, List.take_append_of_le_length (by omega : n ≤ stem.length),
    List.take_append_of_le_length (by omega : n ≤ stem.length)]

/-- Fix the advertised body length to the value's total. Offset zero fits and
    offset one never fits, yet every proper header prefix agrees. This covers
    every body length that fits a single message, including an empty value. -/
theorem extent_prefix_ambiguous (h : Header) (zero : h.offset = 0)
    (fits : 41 + h.total.toNat ≤ 16384) (n : Nat) (short : n < 41) :
    (encode h).take n = (encode {h with offset := 1}).take n ∧
      (∃ limit, nextOffset h.total.toNat 0 limit = some h.total.toNat) ∧
      ¬ ∃ limit, nextOffset h.total.toNat 1 limit = some (1 + h.total.toNat) := by
  refine ⟨offset_prefix h zero n short, ?_, ?_⟩
  · simpa using (fragment_extent_iff (offset := 0) (body := h.total.toNat) h.total.toNat_lt).mpr
      ⟨fits, by omega, by omega⟩
  · intro possible
    have := (fragment_extent_iff h.total.toNat_lt).mp possible
    omega

/-- A marker and a header with an invalid offset have the same first 40 bytes.
    A classifier that accepts this marker from a proper prefix also accepts
    the same prefix of the malformed header. -/
theorem no_prefix_marker (m : Marker) (n : Nat) (short : n < 41) :
    ¬ ∃ accept : List UInt8 → Bool, accept ((encode m.header).take n) = true ∧
      ∀ h : Header, accept ((encode h).take n) = true → ∃ other : Marker, h = other.header := by
  let h := m.header
  have zero : h.offset = 0 := by cases m <;> rfl
  rintro ⟨accept, yes, sound⟩
  change accept ((encode h).take n) = true at yes
  rw [offset_prefix h zero n short] at yes
  obtain ⟨other, equal⟩ := sound _ yes
  have clash : (1 : UInt32) = other.header.offset := congrArg Header.offset equal
  have offset : other.header.offset = 0 := by cases other <;> rfl
  exact (by decide : (1 : UInt32) ≠ 0) (clash.trans offset)

end Urex.Interest.Wire
