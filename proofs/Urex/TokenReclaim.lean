/- ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
   Use of this source code is governed by a MIT-style license in LICENSE. -/
import Urex.Close

namespace Urex.Receipt.Reclaim
open Close

/-- A live row obstructs reuse of its own name and, for a cancel, its target. -/
def Claims (k : Nat) (e : Entry) (x : Nat) := k = x ∨ e.route.kind = .cancel ∧ e.peer = x

def Blocks (a : Table) (x k : Nat) := ∃ e, a k = some e ∧ Claims k e x

def Free (a : Table) (x : Nat) := ∀ k, ¬ Blocks a x k

theorem at_row {a : Table} {k e} (atK : a k = some e) (x : Nat) :
    Blocks a x k ↔ Claims k e x := by simp [Blocks,atK]

theorem vacant {a : Table} {k} (atK : a k = none) (x : Nat) : ¬ Blocks a x k := by simp [Blocks,atK]

/-- Moving the extension into a surviving control preserves every outgoing reference. -/
theorem release_frame (p : PeerTest) (a : Table) (e : Entry) (t ext x k : Nat) :
    Blocks (releaseExt p a e t ext).table x k ↔ Blocks a x k := by
  unfold releaseExt
  split
  · cases hp : a e.peer with
    | none => rfl
    | some ctl =>
      simp only
      split
      · by_cases eq : k = e.peer
        · subst k; simp [Blocks,Claims,Ledger.change,hp]
        · simp [Blocks,Ledger.change,eq]
      · rfl
  · rfl

theorem terminal_row (p : PeerTest) {a : Table} {t e} (hit : a t = some e) (ext x k : Nat) :
    Blocks (dispatch p a t ext).table x k ↔ Blocks a x k ∧ k ≠ t := by
  simp only [dispatch,hit,release_frame]
  by_cases eq : k = t <;> simp [Blocks,Ledger.change,eq]

/-- Admission adds the new target's own terminal event to its obligations. -/
theorem issue_row {a : Table} {t} (empty : a t = none) {e : Entry} (target : e.route.kind ≠ .cancel) (x k : Nat) :
    Blocks (Ledger.change a t (some e)) x k ↔ Blocks a x k ∨ k = t ∧ x = t := by
  by_cases eq : k = t
  · subst k; simp [Blocks,Claims,Ledger.change,empty,target]; exact eq_comm
  · simp [Blocks,Ledger.change,eq]

theorem cancel_row {a : Table} {t c} {e : Entry} (hit : a t = some e) (target : e.route.kind ≠ .cancel)
    (unpaired : e.peer = 0) (fresh : a c = none) (distinct : t ≠ c) (x k : Nat) :
    Blocks (request a t c e) x k ↔ Blocks a x k ∨ k = c ∧ (x = c ∨ x = t) := by
  by_cases atControl : k = c
  · subst k; simp [request,unpaired,Ledger.change,Blocks,Claims,fresh,eq_comm]
  · by_cases atTarget : k = t
    · subst k; simp [request,unpaired,Ledger.change,Blocks,Claims,hit,target,distinct]
    · simp [request,unpaired,Ledger.change,Blocks,atTarget,atControl]

/-- The command label is reused only after the preceding obligations for that raw name clear. -/
inductive Edit where | issue (t : Nat) | cancel (t c : Nat) | terminal (k : Nat) | more deriving DecidableEq

def edit (d : Nat → Nat → Prop) : Edit → Nat → Nat → Prop
  | .issue t, x, k => d x k ∨ k = t ∧ x = t
  | .cancel t c, x, k => d x k ∨ k = c ∧ (x = c ∨ x = t)
  | .terminal t, x, k => d x k ∧ k ≠ t
  | .more, x, k => d x k

inductive Step (p : PeerTest) : Table → Edit → Table → Prop where
  | issue {a : Table} {t e} (fresh : Free a t) (positive : t ≠ 0) (target : e.route.kind ≠ .cancel) (initialPeer : e.peer = 0) (initialExt : e.retired = none) :
      Step p a (.issue t) (Ledger.change a t (some e))
  | cancel {a : Table} {t c e} (hit : a t = some e) (target : e.route.kind ≠ .cancel)
      (newPeer : e.peer = 0) (fresh : Free a c) (positive : c ≠ 0) : Step p a (.cancel t c) (request a t c e)
  | terminal {a : Table} {t e} (hit : a t = some e) : Step p a (.terminal t) (dispatch p a t t).table
  | more (a : Table) : Step p a .more a

theorem free_vacancy {a : Table} {t} (fresh : Free a t) : a t = none := by
  cases hit : a t with
  | none => rfl
  | some e => exact False.elim (fresh t ⟨e,hit,Or.inl rfl⟩)

theorem step_blocks {p a ev b} (s : Step p a ev b) : Blocks b = edit (Blocks a) ev := by
  funext x k; apply propext
  cases s with
  | issue fresh _ target _ _ => exact issue_row (free_vacancy fresh) target x k
  | cancel hit target newPeer fresh _ =>
    have empty := free_vacancy fresh
    exact cancel_row hit target newPeer empty (by intro eq; subst_vars; simp_all) x k
  | terminal hit => exact terminal_row p hit _ x k
  | more => rfl

inductive Run (p : PeerTest) : Table → List Edit → Table → Prop where
  | nil (a) : Run p a [] a
  | cons {a b c ev rest} : Step p a ev b → Run p b rest c → Run p a (ev::rest) c

theorem mixed_history {p a b events} (h : Run p a events b) :
    Blocks b = events.foldl edit (Blocks a) := by
  induction h with
  | nil => rfl
  | cons s _ ih => simpa [step_blocks s] using ih

inductive Deliveries (p : PeerTest) : Table → List Nat → Table → Prop where
  | nil (a) : Deliveries p a [] a
  | cons {a b : Table} {t e rest} : a t = some e → Deliveries p (dispatch p a t t).table rest b → Deliveries p a (t::rest) b

theorem outstanding_after {p a d b} (done : Deliveries p a d b) (x k : Nat) :
    Blocks b x k ↔ Blocks a x k ∧ k ∉ d := by
  induction done with
  | nil => simp
  | @cons a _ t e tail hit _ ih => rw [ih,terminal_row p hit]; simp [and_assoc]

theorem free_after {p a d b} (done : Deliveries p a d b) (x : Nat) :
    Free b x ↔ ∀ k, Blocks a x k → k ∈ d := by
  constructor
  · intro f k hk; by_cases m : k ∈ d
    · exact m
    · exact False.elim (f k ((outstanding_after done x k).mpr ⟨hk,m⟩))
  · intro incl k hk; obtain ⟨before,remaining⟩ := (outstanding_after done x k).mp hk; exact remaining (incl k before)

/-- For independent, distinctly named deliveries, characterize exactly which experiment budgets can tell two possible blocker sets apart. -/
theorem distinction_budget {α : Type} {s t : List α} (hs : s.Nodup) (ht : t.Nodup) (fuel : Nat) :
    (∃ w : List α, w.Nodup ∧ w.length ≤ fuel ∧ w ⊆ s ++ t ∧
      ((s ⊆ w ∧ ¬ t ⊆ w) ∨ (t ⊆ w ∧ ¬ s ⊆ w))) ↔
    ((s.length ≤ fuel ∧ ¬ t ⊆ s) ∨ (t.length ≤ fuel ∧ ¬ s ⊆ t)) := by
  constructor
  · rintro ⟨w,_,bound,_,h | h⟩
    · exact Or.inl ⟨Nat.le_trans (hs.length_le_of_subset h.1) bound,fun ts => h.2 (List.Subset.trans ts h.1)⟩
    · exact Or.inr ⟨Nat.le_trans (ht.length_le_of_subset h.1) bound,fun st => h.2 (List.Subset.trans st h.1)⟩
  · rintro (h | h)
    · exact ⟨s,hs,h.1,fun _ m => List.mem_append_left _ m,Or.inl ⟨fun _ a => a,h.2⟩⟩
    · exact ⟨t,ht,h.1,fun _ m => List.mem_append_right _ m,Or.inr ⟨fun _ a => a,h.2⟩⟩

/-- A slot retains exactly its named target after that target has left the table. Every still-live target points back to its one accepted control. A cached peer on a target may refer to a later, unrelated operation. -/
structure Coherent (a : Table) : Prop where
  positive : ∀ {k e}, a k = some e → k ≠ 0
  ordinary : ∀ {k e}, a k = some e → e.route.kind ≠ .cancel → e.retired = none
  paired : ∀ {c e target}, a c = some e → e.route.kind = .cancel → a e.peer = some target →
    target.route.kind ≠ .cancel ∧ target.peer = c ∧ e.retired = none
  held : ∀ {c e}, a c = some e → e.route.kind = .cancel → a e.peer = none → e.retired = some e.peer
  exclusive : ∀ {c d e f}, a c = some e → a d = some f → e.route.kind = .cancel → f.route.kind = .cancel → e.peer = f.peer → c = d

theorem initial : Coherent (fun _ => none) := by constructor <;> simp

private theorem no_target {a : Table} {t} (h : Free a t) {c e} (look : a c = some e) (ctl : e.route.kind = .cancel) :
    e.peer ≠ t := fun eq => h c ⟨e,look,Or.inr ⟨ctl,eq⟩⟩

private theorem change_hit {a : Table} {k r q e} : Ledger.change a k (some r) q = some e ↔
    (q = k ∧ e = r) ∨ (q ≠ k ∧ a q = some e) := by
  by_cases h : q = k <;> simp [Ledger.change,h,eq_comm]

private theorem change_none {a : Table} {k r q} : Ledger.change a k (some r) q = none ↔ q ≠ k ∧ a q = none := by
  by_cases h : q = k <;> simp [Ledger.change,h]

private theorem erase_hit {a : Table} {k q e} : Ledger.change a k none q = some e ↔ q ≠ k ∧ a q = some e := by
  by_cases h : q = k <;> simp [Ledger.change,h]

private theorem erase_none {a : Table} {k q} : Ledger.change a k none q = none ↔ q = k ∨ a q = none := by
  by_cases h : q = k <;> simp [Ledger.change,h]

private theorem after_issue {a : Table} (wf : Coherent a) {t e} (fresh : Free a t) (pos : t ≠ 0)
    (ord : e.route.kind ≠ .cancel) (clean : e.retired = none) : Coherent (Ledger.change a t (some e)) := by
  obtain ⟨positive,ordinary,paired,held,exclusive⟩ := wf
  have never : ∀ {j f}, a j = some f → f.route.kind = .cancel → f.peer ≠ t := fun hj hc => no_target fresh hj hc
  constructor <;> simp only [change_hit,change_none] <;> grind

private theorem after_cancel {a : Table} (wf : Coherent a) {t c e} (old : a t = some e) (ord : e.route.kind ≠ .cancel)
    (unpaired : e.peer = 0) (fresh : Free a c) (pos : c ≠ 0) : Coherent (request a t c e) := by
  obtain ⟨positive,ordinary,paired,held,exclusive⟩ := wf
  have empty := free_vacancy fresh
  have tc : t ≠ c := by intro eq; subst_vars; simp_all
  have unused : ∀ {k f}, a k = some f → f.route.kind = .cancel → f.peer ≠ t := by
    intro k f h ctl eqa
    have back := paired h ctl (eqa ▸ old)
    exact positive h (back.2.1.symm.trans unpaired)
  simp [request,unpaired]
  have never : ∀ {j f}, a j = some f → f.route.kind = .cancel → f.peer ≠ c := fun hj hc => no_target fresh hj hc
  constructor <;> simp only [change_hit,change_none] <;> grind


def NamesTarget (a : Table) (c t : Nat) := ∃ e, a c = some e ∧ e.route.kind = .cancel ∧ e.peer = t

private theorem erase_unreferenced {a : Table} (wf : Coherent a) {t} (unreferenced : ∀ c, ¬ NamesTarget a c t) :
    Coherent (Ledger.change a t none) := by
  obtain ⟨positive,ordinary,paired,held,exclusive⟩ := wf
  have noneNames : ∀ {c f}, a c = some f → f.route.kind = .cancel → f.peer ≠ t :=
    fun h ctl eq => unreferenced _ ⟨_,h,ctl,eq⟩
  constructor <;> simp only [erase_hit,erase_none] <;> grind

private theorem finish_control {a : Table} {t e} (hit : a t = some e) (ctl : e.route.kind = .cancel) :
    dispatch exactPeer a t t = ⟨Ledger.change a t none,e.retired.toList ++ [t]⟩ := by
  simp [dispatch,hit,releaseExt,ctl]

private theorem finish_alone {a : Table} (wf : Coherent a) {t e} (hit : a t = some e) (ord : e.route.kind ≠ .cancel)
    (alone : ∀ c, ¬ NamesTarget a c t) : dispatch exactPeer a t t = ⟨Ledger.change a t none,[t]⟩ := by
  have clean := wf.ordinary hit ord
  simp only [dispatch,hit,releaseExt,clean,Option.toList_none,List.nil_append]
  split
  · cases h : Ledger.change a t none e.peer with
    | none => rfl
    | some f =>
      have atPeer := (erase_hit.mp h).2
      have nope : f.route.kind ≠ .cancel ∨ f.peer ≠ t := by
        by_cases hc : f.route.kind = .cancel
        · exact Or.inr (fun eq => alone _ ⟨f,atPeer,hc,eq⟩)
        · exact Or.inl hc
      rcases nope with kind | peer
      · simp [checkPeer,exactPeer,kind]
      · simp [checkPeer,exactPeer,peer]
  · rfl

private theorem finish_paired {a : Table} (wf : Coherent a) {t e c f} (hit : a t = some e)
    (control : a c = some f) (ctl : f.route.kind = .cancel) (names : f.peer = t) :
    dispatch exactPeer a t t = ⟨Ledger.change (Ledger.change a t none) c (some {f with retired := some t}),[]⟩ := by
  have linked := wf.paired control ctl (names ▸ hit)
  have diff : c ≠ t := by intro h; subst c; rw [hit] at control; cases control; exact linked.1 ctl
  have cpos := wf.positive control
  simp [dispatch,hit,releaseExt,linked.1,linked.2.1,cpos,Ledger.change,diff,control,checkPeer,exactPeer,ctl,names,wf.ordinary hit linked.1]

private theorem after_pin {a : Table} (wf : Coherent a) {t e c f} (hit : a t = some e) (control : a c = some f)
    (ctl : f.route.kind = .cancel) (names : f.peer = t) :
    Coherent (Ledger.change (Ledger.change a t none) c (some {f with retired := some t})) := by
  obtain ⟨positive,ordinary,paired,held,exclusive⟩ := wf
  have linked := paired control ctl (names ▸ hit)
  have diff : c ≠ t := by intro h; subst c; rw [hit] at control; cases control; exact linked.1 ctl
  have noC : ∀ {k g}, a k = some g → g.route.kind = .cancel → g.peer ≠ c := by
    intro k g hg cg eq; exact (paired hg cg (eq ▸ control)).1 ctl
  constructor <;> simp only [change_hit,change_none,erase_hit,erase_none] <;> grind

private theorem control_unnamed {a : Table} (wf : Coherent a) {t e} (hit : a t = some e) (ctl : e.route.kind = .cancel) :
    ∀ c, ¬ NamesTarget a c t := by
  rintro c ⟨f,h,fc,eq⟩; exact (wf.paired h fc (eq ▸ hit)).1 ctl

theorem step_coherent {a ev b} (s : Step exactPeer a ev b) (wf : Coherent a) : Coherent b := by
  cases s with
  | issue fresh pos ord _ clean => exact after_issue wf fresh pos ord clean
  | cancel hit ord unpaired fresh pos => exact after_cancel wf hit ord unpaired fresh pos
  | @terminal t e hit =>
    by_cases ctl : e.route.kind = .cancel
    · rw [finish_control hit ctl]; exact erase_unreferenced wf (control_unnamed wf hit ctl)
    · by_cases somePeer : ∃ c, NamesTarget a c t
      · obtain ⟨c,f,h,kind,peer⟩ := somePeer
        rw [finish_paired wf hit h kind peer]; exact after_pin wf hit h kind peer
      · have alone : ∀ c, ¬ NamesTarget a c t := fun c h => somePeer ⟨c,h⟩
        rw [finish_alone wf hit ctl alone]; exact erase_unreferenced wf alone
  | more => exact wf

theorem reachable_coherent {a b es} (run : Run exactPeer a es b) (wf : Coherent a) : Coherent b := by
  induction run with
  | nil => exact wf
  | cons s _ ih => exact ih (step_coherent s wf)



private theorem only_self {a : Table} {t} (alone : ∀ c, ¬ NamesTarget a c t) :
    ∀ k, Blocks a t k → k = t := by
  rintro k ⟨f,h,eq | ⟨ctl,peer⟩⟩
  · exact eq
  · exact False.elim (alone k ⟨f,h,ctl,peer⟩)

private theorem only_control {a : Table} (wf : Coherent a) {t e} (hit : a t = some e)
    (ctl : e.route.kind = .cancel) (gone : a e.peer = none) : ∀ k, Blocks a e.peer k → k = t := by
  rintro k ⟨f,h,eq | ⟨other,peer⟩⟩
  · subst k; rw [gone] at h; contradiction
  · exact wf.exclusive h hit other ctl peer

/-- The list of actual context returns is precisely the names on which this
    delivered command was the last outstanding obligation. -/
theorem last_blocker {a : Table} (wf : Coherent a) {t e} (hit : a t = some e) (x : Nat) :
    x ∈ (dispatch exactPeer a t t).recycle ↔ Blocks a x t ∧ ∀ k, Blocks a x k → k = t := by
  rw [at_row hit]
  by_cases ctl : e.route.kind = .cancel
  · rw [finish_control hit ctl]
    have alone := only_self (control_unnamed wf hit ctl)
    cases h : a e.peer with
    | none =>
      have unique := only_control wf hit ctl h
      simp only [wf.held hit ctl h,Option.toList_some,List.cons_append,List.nil_append,List.mem_cons,List.not_mem_nil,or_false,Claims,ctl,true_and]
      constructor
      · rintro (rfl | rfl)
        · exact ⟨Or.inr rfl,unique⟩
        · exact ⟨Or.inl rfl,alone⟩
      · rintro ⟨own | ref,_⟩
        · exact Or.inr own.symm
        · exact Or.inl ref.symm
    | some f =>
      have link := wf.paired hit ctl h
      have different : e.peer ≠ t := by intro eq; rw [eq,hit] at h; cases h; exact link.1 ctl
      simp only [link.2.2,Option.toList_none,List.nil_append,List.mem_cons,List.not_mem_nil,or_false]
      constructor
      · rintro rfl; exact ⟨Or.inl rfl,alone⟩
      · rintro ⟨own | ⟨_,ref⟩,unique⟩
        · exact own.symm
        · subst x; exact False.elim (different (unique _ ⟨f,h,Or.inl rfl⟩))
  · by_cases held : ∃ c, NamesTarget a c t
    · obtain ⟨c,f,control,kind,ref⟩ := held
      have diff : c ≠ t := by intro eq; subst c; rw [hit] at control; cases control; exact ctl kind
      rw [finish_paired wf hit control kind ref]
      simp only [List.not_mem_nil,false_iff,not_and]
      intro own unique
      have eq : t = x := own.resolve_right (fun h => ctl h.1)
      subst x; exact diff (unique c ⟨f,control,Or.inr ⟨kind,ref⟩⟩)
    · have alone : ∀ c, ¬ NamesTarget a c t := fun c h => held ⟨c,h⟩
      rw [finish_alone wf hit ctl alone]
      simp only [List.mem_cons,List.not_mem_nil,or_false]
      constructor
      · rintro rfl; exact ⟨Or.inl rfl,only_self alone⟩
      · intro h; exact (h.1.resolve_right (fun q => ctl q.1)).symm

theorem return_iff {a : Table} (wf : Coherent a) {t e} (hit : a t = some e) (x : Nat) :
    x ∈ (dispatch exactPeer a t t).recycle ↔ ¬ Free a x ∧ Free (dispatch exactPeer a t t).table x := by
  rw [last_blocker wf hit]
  constructor
  · rintro ⟨before,only⟩
    refine ⟨fun f => f t before,?_⟩
    intro k hk; obtain ⟨old,ne⟩ := (terminal_row exactPeer hit t x k).mp hk; exact ne (only k old)
  · rintro ⟨before,after⟩
    have only : ∀ k, Blocks a x k → k = t := by
      intro k old; by_cases eq : k = t
      · exact eq
      · exact False.elim (after k ((terminal_row exactPeer hit t x k).mpr ⟨old,eq⟩))
    refine ⟨?_,only⟩
    by_cases hk : Blocks a x t
    · exact hk
    · exact False.elim (before (fun k b => hk (only k b ▸ b)))

/-- A single terminal delivery returns at most two distinct names. -/
theorem return_shape {a : Table} (wf : Coherent a) {t e} (hit : a t = some e) :
    let names := (dispatch exactPeer a t t).recycle
    names.Nodup ∧ names.length ≤ 2 := by
  by_cases ctl : e.route.kind = .cancel
  · rw [finish_control hit ctl]
    cases h : a e.peer with
    | some target => simp [(wf.paired hit ctl h).2.2]
    | none =>
      have different : e.peer ≠ t := by intro eq; rw [eq,hit] at h; contradiction
      simp [wf.held hit ctl h,different]
  · by_cases paired : ∃ c, NamesTarget a c t
    · obtain ⟨c,f,row,kind,ref⟩ := paired
      rw [finish_paired wf hit row kind ref]
      exact ⟨List.nodup_nil,Nat.zero_le _⟩
    · rw [finish_alone wf hit ctl (fun c hc => paired ⟨c,hc⟩)]
      simp

/-- Enumerate the free identities in the owner's finite pool. The order of
    the domain need not agree with the allocator's queue. -/
noncomputable def freeNames (domain : List Nat) (a : Table) : List Nat := by
  classical
  exact domain.filter (fun x => decide (Free a x))

theorem terminal_available {a : Table} (wf : Coherent a) {t e} (hit : a t = some e)
    (domain available : List Nat) (offers : ∀ x, x ∈ available ↔ x ∈ domain ∧ Free a x)
    (managed : ∀ x k, Blocks a x k → x ∈ domain) (x : Nat) :
    let done := dispatch exactPeer a t t
    x ∈ available ++ done.recycle ↔ x ∈ domain ∧ Free done.table x := by
  simp only [List.mem_append,offers,return_iff wf hit]
  have stays (old : Free a x) : Free (dispatch exactPeer a t t).table x :=
    fun k block => old k ((terminal_row exactPeer hit t x k).mp block).1
  have belongs (old : ¬ Free a x) : x ∈ domain :=
    Classical.byContradiction (fun outside => old (fun k block => outside (managed x k block)))
  constructor
  · rintro (⟨hd,old⟩ | ⟨old,now⟩)
    · exact ⟨hd,stays old⟩
    · exact ⟨belongs old,now⟩
  · rintro ⟨hd,now⟩
    by_cases old : Free a x
    · exact Or.inl ⟨hd,old⟩
    · exact Or.inr ⟨old,now⟩

/-- Each physical identity supplies exactly one credit. Terminal delivery
    appends only distinct names whose final claim has just ended. -/
theorem terminal_inventory {a : Table} (wf : Coherent a) {t e} (hit : a t = some e)
    (domain available : List Nat) (distinctDomain : domain.Nodup) (distinctOffer : available.Nodup)
    (offers : ∀ x, x ∈ available ↔ x ∈ domain ∧ Free a x)
    (managed : ∀ x k, Blocks a x k → x ∈ domain) :
    let done := dispatch exactPeer a t t
    (available ++ done.recycle).Perm (freeNames domain done.table) := by
  classical
  let done := dispatch exactPeer a t t
  have disjoint (x : Nat) (hx : x ∈ available) (y : Nat) (hy : y ∈ done.recycle) : x ≠ y := by
    rintro rfl
    exact ((return_iff wf hit x).mp hy).1 ((offers x).mp hx).2
  have unique : (available ++ done.recycle).Nodup :=
    List.pairwise_append.mpr ⟨distinctOffer,(return_shape wf hit).1,disjoint⟩
  have freeUnique : (freeNames domain done.table).Nodup := List.Pairwise.filter _ distinctDomain
  apply (List.perm_ext_iff_of_nodup unique freeUnique).mpr
  intro x
  apply Iff.trans (terminal_available wf hit domain available offers managed x)
  simp [freeNames,done]

/-- Update an independent pool account from actual borrows and the returned
    list of extensions. Ready is relative to this owner and supported ring. -/
def pool (a : Table) (ready : Nat → Prop) : Edit → Nat → Prop
  | .issue t,x | .cancel _ t,x => ready x ∧ x ≠ t
  | .terminal t,x => ready x ∨ x ∈ (dispatch exactPeer a t t).recycle
  | .more,x => ready x

theorem pool_step {a b ev ready} (wf : Coherent a) (agree : ∀ x, ready x ↔ Free a x) (s : Step exactPeer a ev b) (x : Nat) :
    pool a ready ev x ↔ Free b x := by
  have cut := step_blocks s
  unfold Free
  rw [cut]
  cases s with
  | issue _ _ _ _ _ => simp only [pool,edit,agree,Free]; grind
  | @cancel t c e hit _ _ _ _ =>
    have self : Blocks a t t := ⟨e,hit,Or.inl rfl⟩
    simp only [pool,edit,agree,Free]; grind
  | @terminal t e hit =>
    simp only [pool,agree,return_iff wf hit,Free,edit]
    have frame := terminal_row exactPeer hit t x
    classical
    constructor
    · rintro (old | ⟨_,new⟩) k ⟨b,ne⟩
      · exact old k b
      · exact new k ((frame k).mpr ⟨b,ne⟩)
    · intro f; by_cases old : Free a x
      · exact Or.inl old
      · exact Or.inr ⟨old,fun k b => f k ((frame k).mp b)⟩
  | more => exact agree x

inductive PoolRun : Table → (Nat → Prop) → List Edit → Table → (Nat → Prop) → Prop where
  | nil (a ready) : PoolRun a ready [] a ready
  | cons {a ready b ev rest last final} : Step exactPeer a ev b →
      PoolRun b (pool a ready ev) rest last final → PoolRun a ready (ev::rest) last final

theorem pool_history {a ready es last final} (run : PoolRun a ready es last final) (wf : Coherent a)
    (agree : ∀ x, ready x ↔ Free a x) : Coherent last ∧ ∀ x, final x ↔ Free last x := by
  induction run with
  | nil => exact ⟨wf,agree⟩
  | cons s _ ih => exact ih (step_coherent s wf) (pool_step wf agree s)

theorem from_empty {es last final} (run : PoolRun (fun _ => none) (fun _ => True) es last final) :
    Coherent last ∧ ∀ x, final x ↔ ∀ k, ¬ Blocks last x k :=
  pool_history run initial (by simp [Free,Blocks])

/-- At a cut without new admissions any order of distinct currently live
    command labels can be selected from already available terminal events. -/
theorem delivery_order {a : Table} {w : List Nat} (distinct : w.Nodup)
    (present : ∀ k ∈ w, ∃ e, a k = some e) : ∃ b, Deliveries exactPeer a w b := by
  induction w generalizing a with
  | nil => exact ⟨a,.nil a⟩
  | cons k ks ih =>
    have nd := List.nodup_cons.mp distinct
    obtain ⟨e,hit⟩ := present k (by simp)
    obtain ⟨b,run⟩ := ih (a := (dispatch exactPeer a k k).table) nd.2 (by
      intro x mem
      obtain ⟨f,hf⟩ := present x (by simp [mem])
      have ne : x ≠ k := by intro eq; subst x; exact nd.1 mem
      obtain ⟨f,h,_⟩ := (terminal_row exactPeer hit k x x).mpr ⟨⟨f,hf,Or.inl rfl⟩,ne⟩
      exact ⟨f,h⟩)
    exact ⟨b,.cons hit run⟩


theorem blocks_iff (a : Table) (x k : Nat) :
    Blocks a x k ↔ (k = x ∧ ∃ e, a x = some e) ∨ NamesTarget a k x := by
  unfold Blocks Claims NamesTarget; grind

private theorem same_reference {a : Table} (wf : Coherent a) {c x} (named : NamesTarget a c x) (k : Nat) :
    NamesTarget a k x ↔ k = c := by
  obtain ⟨f,h,kind,peer⟩ := named
  constructor
  · rintro ⟨g,hg,kg,pg⟩; exact wf.exclusive hg h kg kind (pg.trans peer.symm)
  · rintro rfl; exact ⟨f,h,kind,peer⟩

theorem pair_support {a : Table} (wf : Coherent a) {t c e} (live : a t = some e) (named : NamesTarget a c t) (k : Nat) :
    Blocks a t k ↔ k = t ∨ k = c := by rw [blocks_iff,same_reference wf named]; simp [live]

theorem two_suffice {a : Table} (wf : Coherent a) (x : Nat) :
    ∃ s : List Nat, s.Nodup ∧ s.length ≤ 2 ∧ ∀ k, k ∈ s ↔ Blocks a x k := by
  cases hx : a x with
  | none =>
    by_cases ctl : ∃ c, NamesTarget a c x
    · obtain ⟨c,ref⟩ := ctl
      exact ⟨[c],by simp,by simp,fun k => by simp [blocks_iff,hx,same_reference wf ref]⟩
    · exact ⟨[],by simp,by decide,fun k => by simp [blocks_iff,hx,show ¬ NamesTarget a k x from fun h => ctl ⟨k,h⟩]⟩
  | some e =>
    by_cases ctl : ∃ c, NamesTarget a c x
    · obtain ⟨c,ref⟩ := ctl
      obtain ⟨f,h,kind,peer⟩ := ref
      have diff : x ≠ c := by
        rintro rfl; rw [hx] at h; cases h; exact (wf.paired hx kind (peer ▸ hx)).1 kind
      exact ⟨[x,c],by simp [diff],by simp,fun k => by simp [pair_support wf hx ⟨f,h,kind,peer⟩]⟩
    · exact ⟨[x],by simp,by simp,fun k => by simp [blocks_iff,hx,show ¬ NamesTarget a k x from fun h => ctl ⟨k,h⟩]⟩

def Answer (a : Table) (x : Nat) (w : List Nat) := ∀ k, Blocks a x k → k ∈ w

/-- On a common set of deliverable labels, current state plus all experiments
    of length at most two determine all future reuse answers for every name. -/
theorem finite_observations {a b : Table} (wa : Coherent a) (wb : Coherent b)
    (sameKeys : ∀ k, (∃ e, a k = some e) ↔ ∃ e, b k = some e) (x : Nat) :
    (∀ w : List Nat, w.Nodup → w.length ≤ 2 → (∀ k ∈ w, ∃ e, a k = some e) →
      (Answer a x w ↔ Answer b x w)) ↔ ∀ k, Blocks a x k ↔ Blocks b x k := by
  constructor
  · intro same
    obtain ⟨s,hs,ls,sa⟩ := two_suffice wa x
    obtain ⟨t,ht,lt,tb⟩ := two_suffice wb x
    have pa : Answer a x s := fun k h => (sa k).mpr h
    have pb : Answer b x t := fun k h => (tb k).mpr h
    have fromS := (same s hs ls (by intro k m; obtain ⟨e,h,_⟩ := (sa k).mp m; exact ⟨e,h⟩)).mp pa
    have fromT := (same t ht lt (by intro k m; obtain ⟨e,h,_⟩ := (tb k).mp m; exact (sameKeys k).mpr ⟨e,h⟩)).mpr pb
    exact fun k => ⟨fun h => (tb k).mp (fromT k h),fun h => (sa k).mp (fromS k h)⟩
  · intro same w _ _ _; unfold Answer; simp only [same]

/-- Result and flags from a CQE supplied to the actual pool-return helper. -/
structure Completion where
  extension : Option Nat
  more : Bool
  result : Int

inductive Stop where | absent | noExtension | more | noRing | success | failure deriving DecidableEq

def Stop.read (ring : Bool) (q : Option Completion) : Stop → Option Bool
  | .absent => some q.isNone
  | .noRing => some (!ring)
  | .noExtension => q.map fun e => e.extension.isNone
  | .more => q.map Completion.more
  | .success => q.map fun e => decide (0 ≤ e.result)
  | .failure => q.map fun e => decide (e.result < 0)

def recycles (ring : Bool) (q : Option Completion) : List Stop → Option (List Nat)
  | [] => do let e ← q; let x ← e.extension; return [x]
  | f::fs => do if ← f.read ring q then return [] else recycles ring q fs

def stops : List Stop := [.absent,.noExtension,.more,.noRing]

theorem recycled (ring : Bool) (q : Option Completion) : recycles ring q stops = some (match q with
    | none => [] | some e => if ring && !e.more then e.extension.toList else []) := by
  cases q with
  | none => rfl
  | some e => rcases e with ⟨o,m,v⟩; cases o <;> cases m <;> cases ring <;> rfl

/-- The held target has a synthetic zero-result terminal CQE. The current
    completion retains its own result. Their contexts return in Go call order. -/
def puts (g : List Stop) (save : Bool) (r : Entry) (own : Completion) (keep : Bool) : Option (List Nat) := do
  let retired ← match r.retired with
    | none => some []
    | some t => recycles true (some ⟨if save then some t else none,false,0⟩) g
  let current ← if keep then some [] else recycles true (some own) g
  return retired ++ current

def attach (p : PeerTest) (a : Table) (e : Entry) (t : Nat) : Bool :=
  e.peer != 0 && e.route.kind != .cancel && ((a e.peer).any (fun c => checkPeer p c t))

theorem call_order (p : PeerTest) (a : Table) (e : Entry) (t ext : Nat) (res : Int) :
    puts stops true e ⟨some ext,false,res⟩ (attach p a e t) = some (releaseExt p a e t ext).recycle := by
  unfold releaseExt attach
  cases z : (e.peer != 0 && e.route.kind != .cancel) <;> cases ctl : a e.peer with
  | none => cases held : e.retired <;> simp [puts,recycled,held]
  | some c => cases guard : checkPeer p c t <;> cases held : e.retired <;> simp [puts,recycled,held,guard]


def observedPool (guards : List Stop) (save : Bool) (p : PeerTest) (a : Table) (ready : Nat → Prop)
    (res : Int) : Edit → Option (Nat → Prop)
  | .issue t | .cancel _ t => some (fun x => ready x ∧ x ≠ t)
  | .more => some ready
  | .terminal t => do
    let e ← a t
    let names ← puts guards save e ⟨some t,false,res⟩ (attach p (Ledger.change a t none) e t)
    return fun x => ready x ∨ x ∈ names

theorem observed_step {a b ev} (s : Step exactPeer a ev b) (ready : Nat → Prop) (res : Int) :
    observedPool stops true exactPeer a ready res ev = some (pool a ready ev) := by
  cases s with
  | issue | cancel | more => rfl
  | @terminal t e hit =>
    simp [observedPool,hit,call_order]
    funext x; simp [pool,dispatch,hit]

inductive ObservedRun (guards : List Stop) (save : Bool) (p : PeerTest) :
    Table → (Nat → Prop) → List Edit → Table → (Nat → Prop) → Prop where
  | nil (a ready) : ObservedRun guards save p a ready [] a ready
  | cons {a b last ready next final ev rest} (res : Int) : Step p a ev b →
      observedPool guards save p a ready res ev = some next →
      ObservedRun guards save p b next rest last final → ObservedRun guards save p a ready (ev::rest) last final

theorem observed_run {a b r s events} (h : ObservedRun stops true exactPeer a r events b s) : PoolRun a r events b s := by
  induction h with
  | nil => exact .nil _ _
  | cons result step effect _ ih => rw [observed_step step _ result] at effect; cases effect; exact .cons step ih

end Urex.Receipt.Reclaim
