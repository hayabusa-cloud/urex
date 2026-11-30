/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Close

namespace Urex.RouteTable
open Receipt.Close

/-- Coordinates are measured from the start of a cluster, after a vacancy. -/
structure Entry where
  token : Nat
  home : Nat
  value : Receipt.Close.Entry
  backing : Option Nat := none
  deriving DecidableEq

/-- Every live entry can be reached from its home without crossing a vacancy.
    The floor is the first coordinate after the most recent vacancy. -/
def Searchable (floor pos : Nat) : List (Option Entry) → Prop
  | [] => True
  | none :: xs => Searchable (pos+1) (pos+1) xs
  | some e :: xs => floor ≤ e.home ∧ e.home ≤ pos ∧ Searchable floor (pos+1) xs

private theorem prefix_iff (xs : List Entry) (tail : List (Option Entry)) (lo pos : Nat) :
    Searchable lo pos (xs.map some ++ tail) ↔
      Searchable lo pos (xs.map some) ∧ Searchable lo (pos+xs.length) tail := by
  induction xs generalizing pos with
  | nil => simp [Searchable]
  | cons e xs ih => simp [Searchable,ih, Nat.add_comm, Nat.add_left_comm, and_assoc]

private theorem weaken (xs : List Entry) {a b pos : Nat} (h : a ≤ b)
    (ok : Searchable b pos (xs.map some)) : Searchable a pos (xs.map some) := by
  induction xs generalizing pos with
  | nil => trivial
  | cons e xs ih => exact ⟨Nat.le_trans h ok.1,ok.2.1,ih ok.2.2⟩

/-- A final hole has to be behind the home of every entry it leaves to
    its right. Moving the current entry instead puts it at that hole. -/
theorem placement_iff (hole current : Nat) (e : Entry)
    (homeBound : e.home ≤ current) (move : Bool) :
    (if move then e.home ≤ hole else hole+1 ≤ e.home ∧ e.home ≤ current) ↔
      move = decide (e.home ≤ hole) := by cases move <;> simp_all <;> omega

/-- Subtracting circular addresses and masking their low bits recovers
    distance, including when the physical cluster straddles array end. -/
theorem rotated_distance {m : Int} (base : Int) {h j : Int}
    (order : h ≤ j) (span : j-h < m) :
    (((base+j)%m - (base+h)%m)%m) = j-h := by
  rw [Int.emod_sub_emod,Int.sub_emod_emod]
  have eq : base+j-(base+h) = j-h := by omega
  rw [eq,Int.emod_eq_of_lt (by omega) span]

/-- This is the low-bit operation on a Go machine word, including negative
    signed differences. The table power fits in that word. -/
theorem masked_distance (delta : Int) (k width : Nat) (fits : k ≤ width) :
    ((BitVec.ofInt width delta).toNat &&& (2^k-1)) =
      (delta % ((2:Nat)^k : Nat)).toNat := by
  rw [Nat.and_two_pow_sub_one_eq_mod,BitVec.toNat_ofInt]
  have divs : ((2^k : Nat) : Int) ∣ ((2^width : Nat) : Int) :=
    Int.ofNat_dvd.mpr (Nat.pow_dvd_pow 2 fits)
  have pos : 0 < (2:Nat)^width := Nat.pow_pos (by decide)
  have nonneg := Int.emod_nonneg delta (show ((2^width : Nat) : Int) ≠ 0 by omega)
  have modLaw := Int.toNat_emod nonneg (Int.natCast_nonneg (2^k))
  rw [Int.emod_emod_of_dvd delta divs] at modLaw
  have castPow : (((2^k : Nat) : Int)).toNat = 2^k := rfl
  rw [castPow] at modLaw
  exact modLaw.symm

def masked (width k : Nat) (j h : Int) :=
  (BitVec.ofInt width (j-h)).toNat &&& (2^k-1)

def address (base : Int) (k pos : Nat) := (base+pos) % ((2^k : Nat) : Int)

/-- The exact Go comparison on physical, possibly wrapped addresses is the
    unique placement decision in unwrapped coordinates. -/
theorem crossing (base : Int) (width k h i j : Nat) (word : k ≤ width)
    (home : h ≤ j) (hole : i < j) (room : j < 2^k) :
    masked width k (address base k j) (address base k h) ≥
      masked width k (address base k j) (address base k i) ↔ h ≤ i := by
  simp only [masked,masked_distance _ _ _ word,address]
  rw [rotated_distance base (by omega : (h:Int) ≤ j) (by omega),
      rotated_distance base (by omega : (i:Int) ≤ j) (by omega)]
  omega

/-- `kept` are the live entries already passed since the hole. Copying a
    later entry into it commits that prefix and makes its old slot the hole. -/
def compact (move : Nat → Nat → Nat → Bool) (hole : Nat) (kept : List Entry) :
    List Entry → List (Option Entry)
  | [] => none :: kept.map some
  | x :: xs =>
    if move x.home hole (hole+1+kept.length) then
      some x :: (kept.map some ++ compact move (hole+1+kept.length) [] xs)
    else compact move hole (kept ++ [x]) xs

theorem compact_searchable (move : Nat → Nat → Nat → Bool)
    (capacity : Nat)
    (correct : ∀ h i j, h ≤ j → i < j → j < capacity → move h i j = decide (h ≤ i))
    (xs kept : List Entry) (floor hole : Nat) (lo : floor ≤ hole)
    (passed : Searchable (hole+1) (hole+1) (kept.map some))
    (original : Searchable floor (hole+1+kept.length) (xs.map some))
    (room : hole+1+kept.length+xs.length ≤ capacity) :
    Searchable floor hole (compact move hole kept xs) := by
  induction xs generalizing hole kept with
  | nil => exact passed
  | cons x xs ih =>
    obtain ⟨low,bound,tail⟩ := original
    simp only [List.length_cons] at room
    have decision := correct x.home hole (hole+1+kept.length) bound (by omega) (by omega)
    simp only [compact,decision,decide_eq_true_eq]
    split
    · rename_i cross
      refine ⟨low,cross,(prefix_iff ..).mpr ⟨weaken _ (by omega) passed,?_⟩⟩
      exact ih [] _ (by omega) trivial (by simpa using tail) (by simp; omega)
    · rename_i beyond
      have safe : Searchable (hole+1) (hole+1) ((kept++[x]).map some) := by
        rw [List.map_append,prefix_iff]
        exact ⟨passed,by exact ⟨by omega,bound,trivial⟩⟩
      exact ih (kept++[x]) hole lo safe (by simpa [Nat.add_assoc] using tail) (by simp; omega)

/-- The count applies to any predicate on the complete entry, including
    an exact token, fd, role and cancellation peer encoded in its payload. -/
theorem compact_count (p : Entry → Bool) (move : Nat → Nat → Nat → Bool)
    (xs kept : List Entry) (hole : Nat) :
    ((compact move hole kept xs).filterMap id).countP p = kept.countP p + xs.countP p := by
  induction xs generalizing hole kept with
  | nil => simp [compact,List.filterMap_map,Function.comp_def]
  | cons x xs ih =>
    simp only [compact]
    split <;> simp [ih,List.filterMap_map,Function.comp_def,List.countP_cons] <;> omega

/-- Delete a selected live entry inside a cluster cut immediately after a vacancy. -/
def eraseAt (move : Nat → Nat → Nat → Bool) (left right : List Entry) :=
  left.map some ++ compact move left.length [] right

theorem erase_searchable (move) (cap : Nat)
    (decision : ∀ h i j, h ≤ j → i < j → j < cap → move h i j = decide (h ≤ i))
    (left right : List Entry) (old : Entry)
    (before : Searchable 0 0 (left.map some ++ some old :: right.map some))
    (room : left.length+1+right.length ≤ cap) :
    Searchable 0 0 (eraseAt move left right) := by
  obtain ⟨pre,post⟩ := (prefix_iff ..).mp before
  apply (prefix_iff ..).mpr
  refine ⟨pre,?_⟩
  simpa using compact_searchable move cap decision right [] 0 left.length (by omega)
    trivial (by simpa using post.2.2) (by simpa using room)

theorem erase_count (p : Entry → Bool) (move) (left right : List Entry) :
    ((eraseAt move left right).filterMap id).countP p = (left++right).countP p := by
  simp [eraseAt,List.filterMap_map,Function.comp_def,compact_count]

theorem erase_mem (e : Entry) (move) (left right : List Entry) :
    some e ∈ eraseAt move left right ↔ e ∈ left++right := by
  have counts : ((eraseAt move left right).filterMap id).count e = (left++right).count e :=
    erase_count (· == e) move left right
  simpa using (List.count_pos_iff (a := e) (l := (eraseAt move left right).filterMap id)).symm.trans
    ((by rw [counts] : (0 < ((eraseAt move left right).filterMap id).count e) ↔
          0 < (left++right).count e).trans List.count_pos_iff)

/-- Probe in physical order from the selected home. A vacant cell ends it. -/
def probe (t : Nat) : List (Option Entry) → Option Entry
  | [] | none :: _ => none
  | some x :: rest => if x.token = t then some x else probe t rest

private theorem probe_member {e : Entry} (rest : List (Option Entry))
    (present : some e ∈ rest) (same : ∀ f, some f ∈ rest → f.token = e.token → f = e)
    (lo pos : Nat) (start : pos = e.home) (ok : Searchable lo pos rest) :
    probe e.token rest = some e := by
  -- Before the matching entry there can be no vacancy past its home.
  have walk (cells : List (Option Entry)) (i l : Nat) (past : e.home ≤ i)
      (valid : Searchable l i cells) (has : some e ∈ cells)
      (one : ∀ f, some f ∈ cells → f.token = e.token → f = e) :
      probe e.token cells = some e := by
    induction cells generalizing i l with
    | nil => simp at has
    | cons x xs ih =>
      cases x with
      | none =>
        have h : some e ∈ xs := by simpa using has
        have floor_home (ys : List (Option Entry)) (floor j : Nat)
            (v : Searchable floor j ys) (w : floor ≤ j) (m : some e ∈ ys) : floor ≤ e.home := by
          induction ys generalizing floor j with
          | nil => simp at m
          | cons y ys step =>
            cases y with
            | none => exact Nat.le_trans (by omega) (step _ _ v (Nat.le_refl _) (by simpa using m))
            | some z =>
              rcases List.mem_cons.mp m with head | tail
              · cases head; exact v.1
              · exact step _ _ v.2.2 (by omega) tail
        have impossible := floor_home xs (i+1) (i+1) valid (Nat.le_refl _) h
        omega
      | some x =>
        by_cases hit : x.token = e.token
        · simp [probe,one x (by simp) hit]
        · have tail : some e ∈ xs := by
            rcases List.mem_cons.mp has with eq | h
            · cases eq; contradiction
            · exact h
          simp only [probe,hit,↓reduceIte]
          exact ih _ _ (by omega) valid.2.2 tail (fun f mem => one f (List.mem_cons_of_mem _ mem))
  exact walk rest pos lo (by omega) ok present same

theorem searchable_drop (cells : List (Option Entry)) (lo pos k : Nat)
    (ok : Searchable lo pos cells) : ∃ floor, Searchable floor (pos+k) (cells.drop k) := by
  induction k generalizing cells lo pos with
  | zero => exact ⟨lo,by simpa using ok⟩
  | succ k ih =>
    cases cells with
    | nil => exact ⟨lo,trivial⟩
    | cons x xs =>
      cases x with
      | none => simpa [Nat.add_assoc,Nat.add_comm,Nat.add_left_comm] using ih xs (pos+1) (pos+1) ok
      | some x => simpa [Nat.add_assoc,Nat.add_comm,Nat.add_left_comm] using ih xs lo (pos+1) ok.2.2

private theorem after_home {e : Entry} (cells : List (Option Entry)) (lo pos : Nat)
    (ok : Searchable lo pos cells) (present : some e ∈ cells) :
    some e ∈ cells.drop (e.home-pos) := by
  induction cells generalizing lo pos with
  | nil => simp at present
  | cons x xs ih =>
    by_cases before : e.home ≤ pos
    · simpa [Nat.sub_eq_zero_of_le before] using present
    · have next : e.home-pos = e.home-(pos+1)+1 := by omega
      rw [next,List.drop_succ_cons]
      cases x with
      | none => exact ih _ _ ok (by simpa using present)
      | some x =>
        rcases List.mem_cons.mp present with eq | tail
        · cases eq; exact False.elim (before ok.2.1)
        · exact ih _ _ ok.2.2 tail

theorem lookup_at_home (cells : List (Option Entry)) (e : Entry)
    (ok : Searchable 0 0 cells) (present : some e ∈ cells)
    (unique : ∀ f, some f ∈ cells → f.token = e.token → f = e) :
    probe e.token (cells.drop e.home) = some e := by
  obtain ⟨floor,tail⟩ := searchable_drop cells 0 0 e.home ok
  exact probe_member _ (by simpa using after_home cells 0 0 ok present) (fun f mem => unique f (List.mem_of_mem_drop mem)) floor e.home rfl (by simpa using tail)

/-- The source lookup continues while a live token differs from the query. -/
def probeWith (skip : Nat → Nat → Bool) (t : Nat) : List (Option Entry) → Option Entry
  | [] | none :: _ => none
  | some x :: rest => if skip x.token t then probeWith skip t rest else some x

theorem probe_agrees (skip : Nat → Nat → Bool) (test : ∀ a b, skip a b = (a != b))
    (tok : Nat) (cells : List (Option Entry)) : probeWith skip tok cells = probe tok cells := by
  induction cells with
  | nil => rfl
  | cons x xs ih =>
    cases x with
    | none => rfl
    | some e => by_cases hit : e.token = tok <;> simp [probeWith,probe,test,hit,ih]

/-- Exact lookup after a deletion returns the surviving token's whole payload. -/
theorem erase_lookup (move) (cap : Nat)
    (decision : ∀ h i j, h ≤ j → i < j → j < cap → move h i j = decide (h ≤ i))
    (left right : List Entry) (old e : Entry)
    (before : Searchable 0 0 (left.map some ++ some old :: right.map some))
    (room : left.length+1+right.length ≤ cap) (survives : e ∈ left++right)
    (identity : ∀ f ∈ left++right, f.token = e.token → f = e) :
    probe e.token ((eraseAt move left right).drop e.home) = some e :=
  lookup_at_home _ e (erase_searchable move cap decision left right old before room)
    ((erase_mem ..).mpr survives) (fun f present => identity f ((erase_mem ..).mp present))

/-- Before encountering a matching route, the close visitor neither submits
    a cancel nor changes the table. After encountering one it may alter the
    unread suffix. Go's range keeps its initial bound. -/
structure Walk where
  includeSlot : Nat → Bool
  halt : Bool → Bool

def full : Walk := ⟨fun _ => true, Bool.not⟩
@[simp] private theorem full_slot (i : Nat) : full.includeSlot i = true := rfl
@[simp] private theorem full_continue : full.halt true = false := rfl

def holdsCell (fd : Int) (cell : Option Entry) := cell.any (fun e => holds fd e.value.route)

def sweep (p : Scan) (walk : Walk) (fd : Int)
    (changed : Entry → List (Option Entry) → List (Option Entry)) :
    Nat → Nat → Bool → List (Option Entry) → Bool
  | 0, _, seen, _ | _+1, _, seen, [] => seen
  | n+1, i, seen, none::rest => sweep p walk fd changed n (i+1) seen rest
  | n+1, i, seen, (some e)::rest =>
    if !walk.includeSlot i then sweep p walk fd changed n (i+1) seen rest else
      let mark := visit p fd seen e.value.route
      if walk.halt true then mark else
        sweep p walk fd changed n (i+1) mark
          (if holds fd e.value.route then changed e rest else rest)

theorem sweep_exact (fd : Int) (changed) (fuel i : Nat) (seen : Bool) (cells) :
    sweep checked full fd changed fuel i seen cells =
      (seen || (cells.take fuel).any (holdsCell fd)) := by
  induction fuel generalizing i cells seen with
  | zero => simp [sweep]
  | succ n ih =>
    cases cells with
    | nil => simp [sweep]
    | cons cell rest =>
      cases cell with
      | none => simp [sweep,holdsCell,ih]
      | some e =>
        cases hit : holds fd e.value.route <;>
          simp [sweep,holdsCell,visit_refines,hit,ih]

theorem sweep_all (fd : Int) (changed) (cells : List (Option Entry)) :
    sweep checked full fd changed cells.length 0 false cells = cells.any (holdsCell fd) := by
  simp [sweep_exact]

/-- Deletion preserves every surviving payload's contribution to the gate. -/
theorem compact_holds (fd : Int) (move) (xs kept : List Entry) (hole : Nat) :
    ((compact move hole kept xs).filterMap id).countP (fun e => holds fd e.value.route) =
      (kept++xs).countP (fun e => holds fd e.value.route) := by
  rw [compact_count,List.countP_append]

/-- A closed batch fixes the globally admitted tokens. A common delivery
    may name a sibling's token. Each token in the word is delivered at most
    once in both schedules. `mine` selects the fd's remaining obligations. -/
def cleared (mine : α → Bool) (batch delivered : List α) [DecidableEq α] : Bool :=
  batch.all fun t => !mine t || delivered.contains t

/-- Removing a terminal token consumes one live identity. All observations
    of surviving payloads may be made after the table has moved its slots. -/
structure Discharge (before : List (Option Entry)) (t : Nat) (after : List (Option Entry)) : Prop where
  present : ∃ e, some e ∈ before ∧ e.token = t
  members : ∀ e, some e ∈ after ↔ some e ∈ before ∧ e.token ≠ t

theorem erase_discharges (move) (left right : List Entry) (old : Entry)
    (distinct : ∀ e ∈ left++right, e.token ≠ old.token) :
    Discharge (left.map some ++ some old :: right.map some) old.token (eraseAt move left right) := by
  refine ⟨⟨old,by simp,rfl⟩,?_⟩
  intro e
  rw [erase_mem]
  constructor
  · intro mem
    have diff := distinct e mem
    have ne : e ≠ old := fun eq => diff (eq ▸ rfl)
    exact ⟨by simpa [ne] using mem,diff⟩
  · rintro ⟨mem,ne⟩
    have diff : e ≠ old := fun eq => ne (eq ▸ rfl)
    simpa [diff] using mem

/-- A physical deletion can be surrounded by other clusters and rotated
    away from address zero. Their unique tokens remain available. -/
theorem discharge_frame {a b : List (Option Entry)} {t : Nat} (step : Discharge a t b)
    (other : List (Option Entry)) (outside : ∀ e, some e ∈ other → e.token ≠ t)
    {before after} (layout : before.Perm (a++other)) (next : after.Perm (b++other)) :
    Discharge before t after := by
  obtain ⟨e,here,match'⟩ := step.present
  refine ⟨⟨e,layout.mem_iff.mpr (List.mem_append_left _ here),match'⟩,?_⟩
  intro x
  rw [next.mem_iff,layout.mem_iff,List.mem_append,List.mem_append,step.members]
  by_cases ext : some x ∈ other
  · simp [ext,outside x ext]
  · simp [ext]

def marked (fd : Int) (cells : List (Option Entry)) (t : Nat) : Bool :=
  cells.any fun cell => cell.any fun e => e.token == t && holds fd e.value.route

private theorem marked_iff (fd : Int) (cells : List (Option Entry)) (t : Nat) :
    marked fd cells t = true ↔ ∃ e, some e ∈ cells ∧ e.token = t ∧ holds fd e.value.route = true := by
  simp [marked,List.any_eq_true,Option.any_eq_true]
  constructor
  · rintro ⟨_,mem,e,rfl,token,hit⟩; exact ⟨e,mem,token,hit⟩
  · rintro ⟨e,mem,token,hit⟩; exact ⟨some e,mem,e,rfl,token,hit⟩

private theorem holds_iff (fd : Int) (cells : List (Option Entry)) :
    cells.any (holdsCell fd) = true ↔ ∃ e, some e ∈ cells ∧ holds fd e.value.route = true := by
  simp [holdsCell,List.any_eq_true,Option.any_eq_true]
  constructor
  · rintro ⟨_,mem,e,rfl,hit⟩; exact ⟨e,mem,hit⟩
  · rintro ⟨e,mem,hit⟩; exact ⟨some e,mem,e,rfl,hit⟩

def Named (cells : List (Option Entry)) (t : Nat) : Prop :=
  ∃ e, some e ∈ cells ∧ e.token = t

/-- Close observes the descriptor and named obligation. The target's retained
    extension may be attached to its cancellation between observations. -/
structure Settlement (before : List (Option Entry)) (t : Nat) (after : List (Option Entry)) : Prop where
  present : Named before t
  names : ∀ u, Named after u ↔ Named before u ∧ u ≠ t
  supports : ∀ fd u, marked fd after u = (marked fd before u && u != t)

theorem settlement_of_erase {a b : List (Option Entry)} {t : Nat} (step : Discharge a t b) :
    Settlement a t b := by
  refine ⟨step.present,?_,?_⟩
  · intro u
    constructor
    · rintro ⟨e,live,rfl⟩
      obtain ⟨was,ne⟩ := (step.members e).mp live
      exact ⟨⟨e,was,rfl⟩,ne⟩
    · rintro ⟨⟨e,was,rfl⟩,ne⟩
      exact ⟨e,(step.members e).mpr ⟨was,ne⟩,rfl⟩
  intro fd u
  apply Bool.eq_iff_iff.mpr
  simp only [Bool.and_eq_true, bne_iff_ne, marked_iff]
  constructor
  · rintro ⟨e,live,rfl,hit⟩
    obtain ⟨was,ne⟩ := (step.members e).mp live
    exact ⟨⟨e,was,rfl,hit⟩,ne⟩
  · rintro ⟨⟨e,was,rfl,hit⟩,ne⟩
    exact ⟨e,(step.members e).mpr ⟨was,ne⟩,rfl,hit⟩

/-- Peer links and held extensions can change independently of close support. -/
def annotate (metadata : Entry → Nat × Option Nat) (e : Entry) : Entry :=
  {e with value := {e.value with peer := (metadata e).1, retired := (metadata e).2}}

theorem marked_annotate (metadata) (fd : Int) (cells : List (Option Entry)) (t : Nat) :
    marked fd (cells.map (Option.map (annotate metadata))) t = marked fd cells t := by
  induction cells with
  | nil => rfl
  | cons e cells ih => cases e <;> simp_all [marked,annotate]

private theorem named_annotate (metadata) (cells : List (Option Entry)) (t : Nat) :
    Named (cells.map (Option.map (annotate metadata))) t ↔ Named cells t := by
  constructor
  · rintro ⟨e,mem,key⟩
    obtain ⟨cell,live,eq⟩ := List.mem_map.mp mem
    cases cell with
    | none => contradiction
    | some f => cases eq; exact ⟨f,live,key⟩
  · rintro ⟨e,mem,key⟩
    exact ⟨annotate metadata e,List.mem_map.mpr ⟨some e,mem,rfl⟩,key⟩

theorem settlement_annotate {a b : List (Option Entry)} {t : Nat} (step : Settlement a t b)
    (metadata) : Settlement a t (b.map (Option.map (annotate metadata))) := by
  exact ⟨step.present,fun u => (named_annotate metadata b u).trans (step.names u),
    fun fd u => (marked_annotate metadata fd b u).trans (step.supports fd u)⟩

inductive Delivery : List (Option Entry) → List Nat → List (Option Entry) → Prop where
  | nil (cells) : Delivery cells [] cells
  | cons (first : Settlement a t b) (tail : Delivery b ts c) : Delivery a (t::ts) c

theorem delivery_once (run : Delivery a word b) :
    word.Nodup ∧ ∀ t ∈ word, Named a t := by
  induction run with
  | nil => simp
  | cons first _ ih =>
    obtain ⟨unique,known⟩ := ih
    refine ⟨List.nodup_cons.mpr ⟨fun h => ((first.names _).mp (known _ h)).2 rfl,unique⟩,?_⟩
    intro u mem
    rcases List.mem_cons.mp mem with eq | tail
    · subst u; exact first.present
    · exact ((first.names _).mp (known _ tail)).1

theorem delivery_support (run : Delivery a word b) (fd : Int) (t : Nat) :
    marked fd b t = (marked fd a t && !word.contains t) := by
  induction run with
  | nil => simp
  | @cons _ head _ rest _ step _ ih =>
    rw [ih,step.supports]
    by_cases eq : t = head
    · subst t; simp
    · have skip : (t != head) = true := bne_iff_ne.mpr eq
      simp [eq,skip]

/-- After any actual sequence of named deletions, the initial named support
    predicts the verdict of the physical scan, including its side effects. -/
theorem delivery_gate {a b : List (Option Entry)} {word : List Nat} (run : Delivery a word b)
    (fd : Int) (batch : List Nat) (covers : ∀ e, some e ∈ a → e.token ∈ batch) (changed) :
    (!(sweep checked full fd changed b.length 0 false b)) = cleared (marked fd a) batch word := by
  rw [sweep_all]
  apply Bool.eq_iff_iff.mpr
  simp only [Bool.not_eq_true',cleared,List.all_eq_true,Bool.or_eq_true,
    Bool.not_eq_true',List.contains_iff_mem]
  constructor
  · intro empty t ht
    cases h : marked fd a t with
    | false => exact Or.inl rfl
    | true =>
      obtain ⟨e,mem,rfl,holds⟩ := (marked_iff ..).mp h
      right
      apply Classical.byContradiction
      intro missing
      have still : marked fd b e.token = true := by simp [delivery_support run,h,missing]
      obtain ⟨f,live,_,obstructs⟩ := (marked_iff ..).mp still
      have found := (holds_iff ..).mpr ⟨f,live,obstructs⟩
      simp [empty] at found
  · intro all
    apply Bool.eq_false_iff.mpr
    intro found
    obtain ⟨e,mem,holds⟩ := (holds_iff ..).mp found
    have seen := (marked_iff fd b e.token).mpr ⟨e,mem,rfl,holds⟩
    rw [delivery_support run] at seen
    simp only [Bool.and_eq_true] at seen
    obtain ⟨mark,missing⟩ := seen
    obtain ⟨f,was,key,_⟩ := (marked_iff ..).mp mark
    rcases all e.token (key ▸ covers f was) with no | done
    · simp [mark] at no
    · simp [done] at missing

theorem leave_one [DecidableEq α] (mine : α → Bool) (batch : List α) (t : α) (live : t ∈ batch) :
    cleared mine batch (batch.filter (· != t)) = !mine t := by
  cases mark : mine t with
  | false =>
    simp only [cleared,Bool.not_false]
    apply List.all_eq_true.mpr
    intro x hx
    by_cases eq : x = t
    · subst x; simp [mark]
    · simp [hx,eq]
  | true =>
    simp only [cleared,Bool.not_true]
    apply Bool.eq_false_iff.mpr
    intro all
    have h := List.all_eq_true.mp all t live
    simp [mark] at h

/-- Two assignments are indistinguishable under all common, nonrepeating
    completion batches precisely when they agree on every admitted token. -/
theorem same_futures [DecidableEq α] (a b : α → Bool) (batch : List α) (distinct : batch.Nodup) :
    (∀ done, done.Sublist batch → done.Nodup → cleared a batch done = cleared b batch done) ↔
      ∀ t ∈ batch, a t = b t := by
  constructor
  · intro all t ht
    have sub := List.filter_sublist (p := (· != t)) (l := batch)
    have obs := all _ sub (sub.nodup distinct)
    simpa [leave_one a batch t ht,leave_one b batch t ht] using obs
  · intro agree done _ _
    apply Bool.eq_iff_iff.mpr
    simp only [cleared,List.all_eq_true]
    constructor <;> intro h t ht
    · rw [← agree t ht]; exact h t ht
    · rw [agree t ht]; exact h t ht

end Urex.RouteTable
