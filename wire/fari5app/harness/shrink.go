package harness

import (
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
// returning the minimized ScenarioSpec, shrink step count, and resulting ScenarioResult.
func ShrinkScenarioSpec(sc ir.ScenarioSpec, maxSteps int, evalScenario func(ir.ScenarioSpec) (*ScenarioResult, error)) (ir.ScenarioSpec, int, *ScenarioResult, error) {
	if maxSteps <= 0 {
		maxSteps = 50
	}
	origLen := len(sc.Events)
	var latestRes *ScenarioResult
	var latestErr error

	minEvents, steps := ShrinkSequence(sc.Events, maxSteps, func(candEvents []ir.ScenarioEventSpec) bool {
		cand := sc
		cand.Events = candEvents
		// Remap fault AtStep bounds to valid indices when shrinking events.
		var keptFaults []ir.FaultInjectionSpec
		for _, f := range sc.Faults {
			if f.AtStep < len(candEvents) {
				keptFaults = append(keptFaults, f)
			}
		}
		cand.Faults = keptFaults
		res, err := evalScenario(cand)
		if err != nil {
			latestErr = err
			return true
		}
		if res != nil && !res.Passed {
			latestRes = res
			latestErr = nil
			return true
		}
		return false
	})

	minSC := sc
	minSC.Events = minEvents
	if len(minSC.Faults) > 0 && len(minEvents) < origLen {
		var keptFaults []ir.FaultInjectionSpec
		for _, f := range minSC.Faults {
			if f.AtStep < len(minEvents) {
				keptFaults = append(keptFaults, f)
			}
		}
		minSC.Faults = keptFaults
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
	_ = latestErr
	return minSC, steps, res, nil
}
