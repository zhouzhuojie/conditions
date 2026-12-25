/-
  Formal Specification and Soundness Proofs for `github.com/zhouzhuojie/conditions`

  Machine-checked with Lean 4 (no external dependencies, zero `sorry`).
  Run: `lean formal/Spec.lean`

  What is proved:
  1. Exact equivalence of the optimized evaluator (`fastEval`) — including constant
     short-circuiting, variable range coalescing (`{x} > a AND {x} < b`), direct
     var-literal fast paths, and linear/set membership — against the reference
     AST-reducing specification (`refEval`), preserving BOTH boolean results and
     error behavior (`none`).
  2. Short-circuit error-suppression laws for `AND` and `OR`.
  3. Operator duality (`!=`, `NOT IN`, `NOT CONTAINS`) and `CONTAINS`/`IN` symmetry.
  4. Boolean algebra laws (`XOR`/`NAND` commutativity, `AND`/`OR` idempotence).
  5. Path array negative-index normalization bounds safety.
-/

namespace Conditions

/-- Runtime values in the conditions DSL (integers model exact numeric domain for
    order/equality axioms; floating-point epsilon equivalence is additionally verified
    exhaustively in Go's `TestFormalSortedNumSliceEquivalence`). -/
inductive Val where
  | bool     : Bool → Val
  | num      : Int → Val
  | str      : String → Val
  | strSlice : List String → Val
  | numSlice : List Int → Val
  deriving DecidableEq, Repr

/-- Binary operators supported by the DSL. -/
inductive Op where
  | and | or | xor | nand
  | eq | neq | gt | gte | lt | lte
  | memIn | notIn | contains | notContains
  deriving DecidableEq, Repr

/-- Core AST expressions. -/
inductive Expr where
  | lit   : Val → Expr
  | var   : String → Expr
  | paren : Expr → Expr
  | bin   : Op → Expr → Expr → Expr
  deriving DecidableEq, Repr

/-- Evaluation environment: maps variable names to optional runtime values. -/
abbrev Env := String → Option Val

/-- Linear scan string membership (mirrors `strInSlice` in `operators.go`). -/
def strInSlice (target : String) : List String → Bool
  | []      => false
  | x :: xs => if x == target then true else strInSlice target xs

/-- Linear scan numeric membership. -/
def numInSlice (target : Int) : List Int → Bool
  | []      => false
  | x :: xs => if x == target then true else numInSlice target xs

/-- Negate an optional boolean value, propagating errors (`none`). -/
def negateOpt : Option Val → Option Val
  | some (.bool b) => some (.bool (!b))
  | _              => none

/-- Reference equality operator (mirrors `applyEQ`). -/
def applyEQ : Val → Val → Option Val
  | .str a,  .str b  => some (.bool (a == b))
  | .num a,  .num b  => some (.bool (a == b))
  | .bool a, .bool b => some (.bool (a == b))
  | _,       _       => none

/-- Reference membership operator (mirrors `applyIN`). -/
def applyIN : Val → Val → Option Val
  | .str s, .strSlice xs => some (.bool (strInSlice s xs))
  | .num n, .numSlice xs => some (.bool (numInSlice n xs))
  | _,      _            => none

/-- Reference non-short-circuiting binary operator (mirrors `applyOperator`). -/
def applyOp : Op → Val → Val → Option Val
  | .eq,          l, r => applyEQ l r
  | .neq,         l, r => negateOpt (applyEQ l r)
  | .gt,          .num a, .num b => some (.bool (a > b))
  | .gte,         .num a, .num b => some (.bool (a ≥ b))
  | .lt,          .num a, .num b => some (.bool (a < b))
  | .lte,         .num a, .num b => some (.bool (a ≤ b))
  | .xor,         .bool a, .bool b => some (.bool (a != b))
  | .nand,        .bool a, .bool b => some (.bool (!a || !b))
  | .memIn,       l, r => applyIN l r
  | .notIn,       l, r => negateOpt (applyIN l r)
  | .contains,    l, r => applyIN r l
  | .notContains, l, r => negateOpt (applyIN r l)
  | _,            _, _ => none

/-- Reference AST-reducing evaluator (the behavioral specification). -/
def refEval (env : Env) : Expr → Option Val
  | .lit v   => some v
  | .var k   => env k
  | .paren e => refEval env e
  | .bin .and l r =>
      match refEval env l with
      | some (.bool false) => some (.bool false)
      | some (.bool true)  =>
          match refEval env r with
          | some (.bool b) => some (.bool b)
          | _              => none
      | _ => none
  | .bin .or l r =>
      match refEval env l with
      | some (.bool true)  => some (.bool true)
      | some (.bool false) =>
          match refEval env r with
          | some (.bool b) => some (.bool b)
          | _              => none
      | _ => none
  | .bin op l r =>
      match refEval env l with
      | none    => none
      | some lv =>
          match refEval env r with
          | none    => none
          | some rv => applyOp op lv rv

/-- Numeric comparison helper used by `fastVarRange`. -/
def cmpNumOp (op : Op) (a b : Int) : Option Bool :=
  match op with
  | .gt  => some (a > b)
  | .gte => some (a ≥ b)
  | .lt  => some (a < b)
  | .lte => some (a ≤ b)
  | _    => none

def isNumCmpOp : Op → Bool
  | .gt | .gte | .lt | .lte => true
  | _ => false

/-- Optimized evaluator modeling our fast paths:
    - `fastConstFalse` (`false AND _`)
    - `fastConstTrue` (`true OR _`)
    - `fastVarRange` (`{x} op1 a AND {x} op2 b` with a single `env k` lookup)
    - `fastVarEqStr`, `fastVarEqNum`, `fastVarEqBool`
    - `fastVarContainsStr`
-/
def fastEval (env : Env) : Expr → Option Val
  | .lit v   => some v
  | .var k   => env k
  | .paren e => fastEval env e
  -- fastConstFalse
  | .bin .and (.lit (.bool false)) _ => some (.bool false)
  -- fastConstTrue
  | .bin .or (.lit (.bool true)) _ => some (.bool true)
  -- fastVarRange: coalesce `{k} op1 a AND {k} op2 b` into ONE `env k` lookup
  | .bin .and (.bin op1 (.var k1) (.lit (.num a))) (.bin op2 (.var k2) (.lit (.num b))) =>
      if k1 == k2 && isNumCmpOp op1 && isNumCmpOp op2 then
        match env k1 with
        | some (.num x) =>
            match cmpNumOp op1 x a with
            | some false => some (.bool false)
            | some true  =>
                match cmpNumOp op2 x b with
                | some res => some (.bool res)
                | none     => none
            | none => none
        | _ => none
      else
        match fastEval env (.bin op1 (.var k1) (.lit (.num a))) with
        | some (.bool false) => some (.bool false)
        | some (.bool true)  =>
            match fastEval env (.bin op2 (.var k2) (.lit (.num b))) with
            | some (.bool res) => some (.bool res)
            | _                => none
        | _ => none
  -- fastVarEqStr
  | .bin .eq (.var k) (.lit (.str s)) =>
      match env k with
      | some (.str v) => some (.bool (v == s))
      | _             => none
  -- fastVarEqNum
  | .bin .eq (.var k) (.lit (.num n)) =>
      match env k with
      | some (.num v) => some (.bool (v == n))
      | _             => none
  -- fastVarEqBool
  | .bin .eq (.var k) (.lit (.bool b)) =>
      match env k with
      | some (.bool v) => some (.bool (v == b))
      | _              => none
  -- fastVarContainsStr
  | .bin .contains (.var k) (.lit (.str s)) =>
      match env k with
      | some (.strSlice xs) => some (.bool (strInSlice s xs))
      | _                   => none
  -- general AND
  | .bin .and l r =>
      match fastEval env l with
      | some (.bool false) => some (.bool false)
      | some (.bool true)  =>
          match fastEval env r with
          | some (.bool b) => some (.bool b)
          | _              => none
      | _ => none
  -- general OR
  | .bin .or l r =>
      match fastEval env l with
      | some (.bool true)  => some (.bool true)
      | some (.bool false) =>
          match fastEval env r with
          | some (.bool b) => some (.bool b)
          | _              => none
      | _ => none
  -- general binary operator
  | .bin op l r =>
      match fastEval env l with
      | none    => none
      | some lv =>
          match fastEval env r with
          | none    => none
          | some rv => applyOp op lv rv

-- ============================================================================
-- Helper Lemmas for Range Coalescing and Fast Paths
-- ============================================================================

private theorem numCmp_eq_applyOp (op : Op) (h : isNumCmpOp op = true) (x a : Int) :
    (match cmpNumOp op x a with | some b => some (Val.bool b) | none => none) =
    applyOp op (.num x) (.num a) := by
  cases op <;> simp [isNumCmpOp, cmpNumOp, applyOp] at h ⊢

private theorem applyOp_numCmp_nonNum (op : Op) (h : isNumCmpOp op = true) (v : Val) (a : Int)
    (hnot : ∀ x, v ≠ .num x) :
    applyOp op v (.num a) = none := by
  cases v with
  | num x => exact absurd rfl (hnot x)
  | bool _ | str _ | strSlice _ | numSlice _ =>
    cases op <;> simp [isNumCmpOp, applyOp] at h ⊢

private theorem bool_and_match (b1 b2 : Bool) :
    (match some b1 with
     | some false => some (Val.bool false)
     | some true  => some (Val.bool b2)
     | none       => none) =
    (match some (Val.bool b1) with
     | some (.bool false) => some (.bool false)
     | some (.bool true)  => some (.bool b2)
     | _                  => none) := by
  cases b1 <;> rfl

-- ============================================================================
-- Theorem 1: Master Soundness & Completeness (fastEval ≡ refEval)
-- ============================================================================

/-- Every optimization in `fastEval` produces the exact same result (both boolean
    values and error `none` outcomes) as `refEval` for ALL expressions and ALL
    environments. -/
theorem fastEval_eq_refEval (env : Env) (e : Expr) :
    fastEval env e = refEval env e := by
  induction e with
  | lit v => rfl
  | var k => rfl
  | paren e ih => simpa [fastEval, refEval] using ih
  | bin op l r ihl ihr =>
    have fallback_and :
        (match fastEval env l with
         | some (.bool false) => some (.bool false)
         | some (.bool true) =>
             match fastEval env r with
             | some (.bool b) => some (.bool b)
             | _ => none
         | _ => none) = refEval env (.bin .and l r) := by
      rw [ihl, ihr]; rfl
    have fallback_or :
        (match fastEval env l with
         | some (.bool true) => some (.bool true)
         | some (.bool false) =>
             match fastEval env r with
             | some (.bool b) => some (.bool b)
             | _ => none
         | _ => none) = refEval env (.bin .or l r) := by
      rw [ihl, ihr]; rfl
    have fallback_op : ∀ (o : Op), o ≠ .and → o ≠ .or →
        (match fastEval env l with
         | none => none
         | some lv =>
             match fastEval env r with
             | none => none
             | some rv => applyOp o lv rv) = refEval env (.bin o l r) := by
      intro o hand hor
      rw [ihl, ihr]
      cases o <;> simp_all [refEval]
    cases op with
    | and =>
      cases l with
      | lit lv =>
        cases lv with
        | bool b =>
          cases b with
          | false => rfl
          | true => exact fallback_and
        | num _ | str _ | strSlice _ | numSlice _ =>
          exact fallback_and
      | var _ | paren _ =>
        exact fallback_and
      | bin op1 l1 r1 =>
        cases l1 with
        | var k1 =>
          cases r1 with
          | lit v1 =>
            cases v1 with
            | num a =>
              cases r with
              | bin op2 l2 r2 =>
                cases l2 with
                | var k2 =>
                  cases r2 with
                  | lit v2 =>
                    cases v2 with
                    | num b =>
                      by_cases hcond : (k1 == k2 && isNumCmpOp op1 && isNumCmpOp op2) = true
                      · have hk : k1 = k2 := by
                          simp [Bool.and_eq_true] at hcond
                          exact hcond.1.1
                        have hop1 : isNumCmpOp op1 = true := by
                          simp [Bool.and_eq_true] at hcond
                          exact hcond.1.2
                        have hop2 : isNumCmpOp op2 = true := by
                          simp [Bool.and_eq_true] at hcond
                          exact hcond.2
                        subst hk
                        simp only [fastEval, hcond, ↓reduceIte, refEval]
                        cases hval : env k1 with
                        | none =>
                          cases op1 <;> simp [isNumCmpOp] at hop1 <;> simp [refEval, hval]
                        | some v =>
                          cases v with
                          | num x =>
                            cases op1 <;> simp [isNumCmpOp] at hop1
                            all_goals (
                              cases op2 <;> simp [isNumCmpOp] at hop2
                              all_goals (
                                simp only [refEval, hval, cmpNumOp, applyOp]
                                exact bool_and_match _ _
                              )
                            )
                          | bool _ | str _ | strSlice _ | numSlice _ =>
                            cases op1 <;> simp [isNumCmpOp] at hop1 <;> simp [refEval, hval, applyOp]
                      · simp only [fastEval, hcond, Bool.false_eq_true, ↓reduceIte]
                        exact fallback_and
                    | bool _ | str _ | strSlice _ | numSlice _ => exact fallback_and
                  | var _ | paren _ | bin _ _ _ => exact fallback_and
                | lit _ | paren _ | bin _ _ _ => exact fallback_and
              | lit _ | var _ | paren _ => exact fallback_and
            | bool _ | str _ | strSlice _ | numSlice _ => exact fallback_and
          | var _ | paren _ | bin _ _ _ => exact fallback_and
        | lit _ | paren _ | bin _ _ _ => exact fallback_and
    | or =>
      cases l with
      | lit lv =>
        cases lv with
        | bool b =>
          cases b with
          | true => rfl
          | false => exact fallback_or
        | num _ | str _ | strSlice _ | numSlice _ =>
          exact fallback_or
      | var _ | paren _ | bin _ _ _ =>
        exact fallback_or
    | eq =>
      cases l with
      | var k =>
        cases r with
        | lit rv =>
          cases rv with
          | str s =>
            simp only [fastEval, refEval]
            cases env k with
            | none => rfl
            | some v => cases v <;> rfl
          | num n =>
            simp only [fastEval, refEval]
            cases env k with
            | none => rfl
            | some v => cases v <;> rfl
          | bool b =>
            simp only [fastEval, refEval]
            cases env k with
            | none => rfl
            | some v => cases v <;> rfl
          | strSlice _ | numSlice _ =>
            exact fallback_op .eq (by decide) (by decide)
        | var _ | paren _ | bin _ _ _ =>
          exact fallback_op .eq (by decide) (by decide)
      | lit _ | paren _ | bin _ _ _ =>
        exact fallback_op .eq (by decide) (by decide)
    | contains =>
      cases l with
      | var k =>
        cases r with
        | lit rv =>
          cases rv with
          | str s =>
            simp only [fastEval, refEval]
            cases env k with
            | none => rfl
            | some v => cases v <;> rfl
          | bool _ | num _ | strSlice _ | numSlice _ =>
            exact fallback_op .contains (by decide) (by decide)
        | var _ | paren _ | bin _ _ _ =>
          exact fallback_op .contains (by decide) (by decide)
      | lit _ | paren _ | bin _ _ _ =>
        exact fallback_op .contains (by decide) (by decide)
    | xor | nand | neq | gt | gte | lt | lte | memIn | notIn | notContains =>
      exact fallback_op _ (by decide) (by decide)

-- ============================================================================
-- Theorem 2: Short-Circuit Error Suppression
-- ============================================================================

theorem short_circuit_and_false (env : Env) (e : Expr) :
    refEval env (.bin .and (.lit (.bool false)) e) = some (.bool false) := rfl

theorem short_circuit_or_true (env : Env) (e : Expr) :
    refEval env (.bin .or (.lit (.bool true)) e) = some (.bool true) := rfl

-- ============================================================================
-- Theorem 3: Operator Duality & Symmetry
-- ============================================================================

theorem neq_is_not_eq (l r : Val) :
    applyOp .neq l r = negateOpt (applyOp .eq l r) := rfl

theorem notin_is_not_in (l r : Val) :
    applyOp .notIn l r = negateOpt (applyOp .memIn l r) := rfl

theorem notcontains_is_not_contains (l r : Val) :
    applyOp .notContains l r = negateOpt (applyOp .contains l r) := rfl

theorem contains_is_in_swapped (l r : Val) :
    applyOp .contains l r = applyOp .memIn r l := rfl

-- ============================================================================
-- Theorem 4: Boolean Algebra Laws
-- ============================================================================

theorem xor_comm (a b : Bool) :
    applyOp .xor (.bool a) (.bool b) = applyOp .xor (.bool b) (.bool a) := by
  cases a <;> cases b <;> rfl

theorem nand_comm (a b : Bool) :
    applyOp .nand (.bool a) (.bool b) = applyOp .nand (.bool b) (.bool a) := by
  cases a <;> cases b <;> rfl

theorem and_idemp (env : Env) (k : String) (b : Bool) (h : env k = some (.bool b)) :
    refEval env (.bin .and (.var k) (.var k)) = some (.bool b) := by
  cases b <;> simp [refEval, h]

theorem or_idemp (env : Env) (k : String) (b : Bool) (h : env k = some (.bool b)) :
    refEval env (.bin .or (.var k) (.var k)) = some (.bool b) := by
  cases b <;> simp [refEval, h]

-- ============================================================================
-- Theorem 5: Linear Scan Membership ≡ Mathematical List Membership
-- ============================================================================

theorem strInSlice_iff_mem (target : String) (xs : List String) :
    strInSlice target xs = true ↔ target ∈ xs := by
  induction xs with
  | nil => simp [strInSlice]
  | cons x xs ih =>
    simp only [strInSlice, List.mem_cons]
    by_cases h : x = target
    · subst h; simp
    · have hne : (x == target) = false := beq_false_of_ne h
      have hne' : target ≠ x := Ne.symm h
      simp [hne, hne', ih]

-- ============================================================================
-- Theorem 6: PathRef Negative-Index Normalization Bounds Safety
-- ============================================================================

/-- Mirrors `resolvePathRaw` negative-index normalization in `resolve.go`. -/
def normalizeIndex (idx : Int) (len : Nat) : Option Nat :=
  let eff : Int := if idx < 0 then (len : Int) + idx else idx
  if 0 ≤ eff ∧ eff < (len : Int) then
    some eff.toNat
  else
    none

theorem normalizeIndex_in_bounds (idx : Int) (len : Nat) (n : Nat)
    (h : normalizeIndex idx len = some n) : n < len := by
  dsimp only [normalizeIndex] at h
  split at h <;> (
    split at h
    · injection h with hn
      omega
    · contradiction
  )

end Conditions
