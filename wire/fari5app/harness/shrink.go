package harness

import (
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// ShrinkSequence runs bounded delta debugging (ddmin) over items, returning the
// minimal subsequence that still satisfies stillFails within maxSteps.
func ShrinkSequence[T any](items []T, maxSteps int, stillFails func([]T) bool) ([]T, int) {
	if maxSteps <= 0 {
		maxSteps = 50
	}
	cur := append([]T(nil), items...)
	steps := 0

	tryCandidate := func(cand []T) bool {
		if steps >= maxSteps {
			return false
		}
		steps++
		return stillFails(cand)
	}

	if len(cur) == 0 {
		return cur, 0
	}
	// Quick empty check first.
	if tryCandidate([]T{}) {
		return []T{}, steps
	}

	n := 2
	for len(cur) >= 2 && steps < maxSteps {
		if n > len(cur) {
			n = len(cur)
		}
		chunkSize := (len(cur) + n - 1) / n
		reduced := false

		// 1. Try individual chunks first (fast isolation when a single event/subslice triggers the bug).
		for start := 0; start < len(cur) && steps < maxSteps; start += chunkSize {
			end := start + chunkSize
			if end > len(cur) {
				end = len(cur)
			}
			chunk := make([]T, end-start)
			copy(chunk, cur[start:end])
			if tryCandidate(chunk) {
				cur = chunk
				n = 2
				reduced = true
				break
			}
		}
		if reduced {
			continue
		}

		// 2. Try complements (remove one chunk at a time).
		if n > 2 || len(cur) > 2 {
			for start := 0; start < len(cur) && steps < maxSteps; start += chunkSize {
				end := start + chunkSize
				if end > len(cur) {
					end = len(cur)
				}
				if start == 0 && end == len(cur) {
					continue
				}
				comp := make([]T, 0, len(cur)-(end-start))
				comp = append(comp, cur[:start]...)
				comp = append(comp, cur[end:]...)
				if tryCandidate(comp) {
					cur = comp
					if n > 2 {
						n--
					}
					reduced = true
					break
				}
			}
		}
		if reduced {
			continue
		}

		if n >= len(cur) {
			break
		}
		n *= 2
	}

	return cur, steps
}

// ShrinkValue performs bounded type-aware shrinking on a failing eval.Value
// toward simpler structural values (0 integers, shorter slices/strings, None options).
func ShrinkValue(v eval.Value, maxSteps int, stillFails func(eval.Value) bool) (eval.Value, int) {
	if maxSteps <= 0 {
		maxSteps = 50
	}
	steps := 0
	cur := v.Clone()

	tryVal := func(cand eval.Value) bool {
		if steps >= maxSteps {
			return false
		}
		steps++
		if stillFails(cand) {
			cur = cand
			return true
		}
		return false
	}

	switch cur.Kind {
	case eval.ValInt:
		if tryVal(eval.IntValWithKind(0, cur.Width)) && cur.IntVal == 0 {
			return cur, steps
		}
		// Binary search toward 0 from cur.IntVal.
		lo := int64(0)
		hi := cur.IntVal
		for steps < maxSteps {
			mid := lo + (hi-lo)/2
			if mid == hi || mid == lo {
				break
			}
			if tryVal(eval.IntValWithKind(mid, cur.Width)) {
				hi = mid
			} else {
				lo = mid
			}
		}
		// Step one closer to zero if needed.
		for steps < maxSteps && cur.IntVal != 0 {
			next := cur.IntVal - 1
			if cur.IntVal < 0 {
				next = cur.IntVal + 1
			}
			if !tryVal(eval.IntValWithKind(next, cur.Width)) {
				break
			}
		}

	case eval.ValUInt:
		if tryVal(eval.UIntValWithKind(0, cur.Width)) && cur.UintVal == 0 {
			return cur, steps
		}
		lo := uint64(0)
		hi := cur.UintVal
		for steps < maxSteps {
			mid := lo + (hi-lo)/2
			if mid == hi || mid == lo {
				break
			}
			if tryVal(eval.UIntValWithKind(mid, cur.Width)) {
				hi = mid
			} else {
				lo = mid
			}
		}

	case eval.ValBool:
		if cur.BoolVal {
			tryVal(eval.BoolVal(false))
		}

	case eval.ValString:
		runes := []rune(cur.StrVal)
		minRunes, ddSteps := ShrinkSequence(runes, maxSteps-steps, func(cand []rune) bool {
			return stillFails(eval.StringVal(string(cand)))
		})
		steps += ddSteps
		cur = eval.StringVal(string(minRunes))

	case eval.ValBytes:
		minB, ddSteps := ShrinkSequence(cur.BytesVal, maxSteps-steps, func(cand []byte) bool {
			return stillFails(eval.BytesVal(cand))
		})
		steps += ddSteps
		cur = eval.BytesVal(minB)

	case eval.ValSeq:
		capBound := cur.Cap
		minElems, ddSteps := ShrinkSequence(cur.Elems, maxSteps-steps, func(cand []eval.Value) bool {
			return stillFails(eval.SeqVal(capBound, cand...))
		})
		steps += ddSteps
		cur = eval.SeqVal(capBound, minElems...)
		// Recursively shrink surviving elements while budget remains.
		for i := range cur.Elems {
			if steps >= maxSteps {
				break
			}
			budgetLeft := maxSteps - steps
			if budgetLeft > 12 {
				budgetLeft = 12
			}
			idx := i
			shrunkElem, subSteps := ShrinkValue(cur.Elems[idx], budgetLeft, func(el eval.Value) bool {
				next := cur.Clone()
				next.Elems[idx] = el
				return stillFails(next)
			})
			steps += subSteps
			cur.Elems[idx] = shrunkElem
		}

	case eval.ValTuple:
		for i := range cur.Elems {
			if steps >= maxSteps {
				break
			}
			idx := i
			shrunkElem, subSteps := ShrinkValue(cur.Elems[idx], (maxSteps-steps)/max(1, len(cur.Elems)-i), func(el eval.Value) bool {
				next := cur.Clone()
				next.Elems[idx] = el
				return stillFails(next)
			})
			steps += subSteps
			cur.Elems[idx] = shrunkElem
		}

	case eval.ValRecord:
		for i := range cur.Fields {
			if steps >= maxSteps {
				break
			}
			idx := i
			shrunkField, subSteps := ShrinkValue(cur.Fields[idx].Value, (maxSteps-steps)/max(1, len(cur.Fields)-i), func(fv eval.Value) bool {
				next := cur.Clone()
				next.Fields[idx].Value = fv
				return stillFails(next)
			})
			steps += subSteps
			cur.Fields[idx].Value = shrunkField
		}

	case eval.ValChoice:
		for i := range cur.Fields {
			if steps >= maxSteps {
				break
			}
			idx := i
			shrunkField, subSteps := ShrinkValue(cur.Fields[idx].Value, (maxSteps-steps)/max(1, len(cur.Fields)-i), func(fv eval.Value) bool {
				next := cur.Clone()
				next.Fields[idx].Value = fv
				return stillFails(next)
			})
			steps += subSteps
			cur.Fields[idx].Value = shrunkField
		}

	case eval.ValOption:
		if cur.IsSome && cur.Inner != nil {
			if !tryVal(eval.OptionNone()) {
				shrunkInner, subSteps := ShrinkValue(*cur.Inner, maxSteps-steps, func(iv eval.Value) bool {
					return stillFails(eval.OptionSome(iv))
				})
				steps += subSteps
				cur = eval.OptionSome(shrunkInner)
			}
		}

	case eval.ValResult:
		if cur.Inner != nil {
			isOk := cur.IsOk
			shrunkInner, subSteps := ShrinkValue(*cur.Inner, maxSteps-steps, func(iv eval.Value) bool {
				if isOk {
					return stillFails(eval.ResultOk(iv))
				}
				return stillFails(eval.ResultErr(iv))
			})
			steps += subSteps
			if isOk {
				cur = eval.ResultOk(shrunkInner)
			} else {
				cur = eval.ResultErr(shrunkInner)
			}
		}
	}

	return cur, steps
}

// ShrinkNamedInputs shrinks each quantifier input inside a failing property test case
// while preserving Precondition / stillFails within maxSteps.
func ShrinkNamedInputs(inputs []NamedInput, maxSteps int, stillFails func([]NamedInput) bool) ([]NamedInput, int) {
	if maxSteps <= 0 {
		maxSteps = 50
	}
	cur := make([]NamedInput, len(inputs))
	for i, in := range inputs {
		cur[i] = NamedInput{Name: in.Name, Value: in.Value.Clone()}
	}
	totalSteps := 0
	for i := range cur {
		if totalSteps >= maxSteps {
			break
		}
		perInput := maxSteps - totalSteps
		idx := i
		shrunk, s := ShrinkValue(cur[idx].Value, perInput, func(cand eval.Value) bool {
			next := make([]NamedInput, len(cur))
			for j, it := range cur {
				next[j] = NamedInput{Name: it.Name, Value: it.Value.Clone()}
			}
			next[idx].Value = cand
			return stillFails(next)
		})
		totalSteps += s
		cur[idx].Value = shrunk
	}
	return cur, totalSteps
}

// ShrinkScenarioSpec shrinks sc's event slice via ddmin using evalScenario(cand),
// remapping fault AtStep indices to their surviving events, preserving the original
// failure mode (never converting a logic/assertion failure into a setup or unbound-var
// evaluation error), and returning the minimized ScenarioSpec, shrink step count, and
// resulting ScenarioResult.
func ShrinkScenarioSpec(sc ir.ScenarioSpec, maxSteps int, evalScenario func(ir.ScenarioSpec) (*ScenarioResult, error)) (ir.ScenarioSpec, int, *ScenarioResult, error) {
	baseRes, baseErr := evalScenario(sc)
	if baseErr != nil {
		return sc, 0, baseRes, baseErr
	}
	if baseRes == nil || baseRes.Passed {
		return sc, 0, baseRes, nil
	}
	return shrinkScenarioSpecWithBaseline(sc, baseRes, maxSteps, evalScenario)
}

func sameScenarioFailureMode(base, cand *ScenarioResult) bool {
	if cand == nil || cand.Passed {
		return false
	}
	if base == nil || base.Repro == nil {
		// Without a baseline repro, still reject obvious setup/unbound-var/static errors.
		if cand.Repro != nil && isScenarioSetupOrStaticField(cand.Repro.DivergentField) {
			return false
		}
		return true
	}
	if cand.Repro == nil {
		return false
	}
	baseField := base.Repro.DivergentField
	candField := cand.Repro.DivergentField
	if baseField != "" && candField != baseField {
		return false
	}
	if base.Repro.Kind != "" && cand.Repro.Kind != "" && cand.Repro.Kind != base.Repro.Kind {
		return false
	}
	if !isScenarioSetupOrStaticField(baseField) && isScenarioSetupOrStaticField(candField) {
		return false
	}
	return true
}

func isScenarioSetupOrStaticField(field string) bool {
	if field == "" {
		return false
	}
	return strings.HasPrefix(field, "assertion_eval:") ||
		field == "event_eval" ||
		field == "call_args" ||
		field == "target_unsupported" ||
		field == "target_infra_error"
}

func shrinkScenarioSpecWithBaseline(
	sc ir.ScenarioSpec,
	baseRes *ScenarioResult,
	maxSteps int,
	evalScenario func(ir.ScenarioSpec) (*ScenarioResult, error),
) (ir.ScenarioSpec, int, *ScenarioResult, error) {
	if maxSteps <= 0 {
		maxSteps = 50
	}

	type indexedEvent struct {
		origIdx int
		ev      ir.ScenarioEventSpec
	}
	indexed := make([]indexedEvent, len(sc.Events))
	for i, ev := range sc.Events {
		indexed[i] = indexedEvent{origIdx: i, ev: ev}
	}

	buildCand := func(pairs []indexedEvent) ir.ScenarioSpec {
		cand := sc
		cand.Events = make([]ir.ScenarioEventSpec, len(pairs))
		origToNew := make(map[int]int, len(pairs))
		for newIdx, p := range pairs {
			cand.Events[newIdx] = p.ev
			origToNew[p.origIdx] = newIdx
		}
		if len(sc.Faults) > 0 {
			var keptFaults []ir.FaultInjectionSpec
			for _, f := range sc.Faults {
				if newIdx, ok := origToNew[f.AtStep]; ok {
					remapped := f
					remapped.AtStep = newIdx
					keptFaults = append(keptFaults, remapped)
				}
			}
			cand.Faults = keptFaults
		}
		return cand
	}

	latestRes := baseRes
	minPairs, steps := ShrinkSequence(indexed, maxSteps, func(candPairs []indexedEvent) bool {
		cand := buildCand(candPairs)
		res, err := evalScenario(cand)
		if err != nil {
			// Do not shrink a real scenario failure into an unrelated harness setup error.
			return false
		}
		if sameScenarioFailureMode(baseRes, res) {
			latestRes = res
			return true
		}
		return false
	})

	minSC := buildCand(minPairs)
	if len(minPairs) == len(indexed) && baseRes != nil {
		return minSC, steps, baseRes, nil
	}
	res, err := evalScenario(minSC)
	if err != nil && latestRes != nil {
		return minSC, steps, latestRes, nil
	}
	if res == nil && latestRes != nil {
		res = latestRes
	}
	if err != nil {
		return minSC, steps, res, err
	}
	return minSC, steps, res, nil
}
