package hedge

import (
	"fmt"
	"math"
	"slices"
)

// JudgeScores holds the normalized [0, 1] probabilities returned by a Judge for
// one round's N replied takes (N >= 1): per-take yes/no probabilities Sound and
// Done, plus Choice probabilities over the N takes and NoneOfAbove.
type JudgeScores struct {
	Sound       []float64 `json:"sound"`
	Done        []float64 `json:"done"`
	Choice      []float64 `json:"choice"`
	NoneOfAbove float64   `json:"none_of_above"`
}

// Marks holds the whole-percent round metrics passed into the compiled Triage
// decision policy.
type Marks struct {
	Survivors int    `json:"survivors"`
	Nobody    uint64 `json:"nobody"`
	Done      uint64 `json:"done"`
	Lead      uint64 `json:"lead"`
}

// TakeScreen records the compiled Screen evaluation for one replied take.
type TakeScreen struct {
	Index      int          `json:"index"`
	SoundPct   uint64       `json:"sound_pct"`
	DonePct    uint64       `json:"done_pct"`
	ChoiceProb float64      `json:"choice_prob"`
	Result     ScreenResult `json:"result"`
	Denied     bool         `json:"denied"`
}

// MarksResult bundles the validated per-take Screen rulings, deterministic
// survivor ranking, and aggregate round Marks.
type MarksResult struct {
	Marks     Marks
	Takes     []TakeScreen
	Ranked    []int  // indices into Takes, ordered best-first among survivors
	TopIndex  int    // Ranked[0], or -1 when Survivors == 0
	BestSound uint64 // maximum SoundPct across all replied takes (including denied)
}

const choiceSumTolerance = 1e-3

// MarksFromScores validates JudgeScores fail-closed (rejecting NaN, Inf,
// out-of-range probabilities, length mismatches, and unnormalized Choice +
// NoneOfAbove distributions), runs compiled Screen on every take, and computes
// deterministic Marks and survivor ranking.
func MarksFromScores(scores JudgeScores, floor uint64, numTakes int) (MarksResult, error) {
	if numTakes < 1 {
		return MarksResult{}, fmt.Errorf("expected at least 1 take, got %d", numTakes)
	}
	if floor > 100 {
		return MarksResult{}, fmt.Errorf("floor %d out of 0..100 range", floor)
	}
	if len(scores.Sound) != numTakes || len(scores.Done) != numTakes || len(scores.Choice) != numTakes {
		return MarksResult{}, fmt.Errorf("judge score length mismatch: sound=%d done=%d choice=%d want=%d",
			len(scores.Sound), len(scores.Done), len(scores.Choice), numTakes)
	}
	if err := validateUnitFloat("none_of_above", scores.NoneOfAbove); err != nil {
		return MarksResult{}, err
	}

	choiceSum := scores.NoneOfAbove
	for i := range numTakes {
		if err := validateUnitFloat("sound", scores.Sound[i]); err != nil {
			return MarksResult{}, fmt.Errorf("take %d: %w", i, err)
		}
		if err := validateUnitFloat("done", scores.Done[i]); err != nil {
			return MarksResult{}, fmt.Errorf("take %d: %w", i, err)
		}
		if err := validateUnitFloat("choice", scores.Choice[i]); err != nil {
			return MarksResult{}, fmt.Errorf("take %d: %w", i, err)
		}
		choiceSum += scores.Choice[i]
	}
	if math.IsNaN(choiceSum) || math.IsInf(choiceSum, 0) || math.Abs(choiceSum-1.0) > choiceSumTolerance {
		return MarksResult{}, fmt.Errorf("choice + none_of_above sum %.6f must be within %.4f of 1.0", choiceSum, choiceSumTolerance)
	}

	screened := make([]TakeScreen, numTakes)
	alive := make([]int, 0, numTakes)
	var aliveChoiceSum float64
	var bestSound uint64

	for i := range numTakes {
		soundPct := pctFromUnit(scores.Sound[i])
		donePct := pctFromUnit(scores.Done[i])
		if soundPct > bestSound {
			bestSound = soundPct
		}
		sr, err := Screen(ScreenInput{Sound: soundPct, Floor: floor})
		if err != nil {
			return MarksResult{}, fmt.Errorf("screen take %d: %w", i, err)
		}
		denied := sr.Ruling != "defer"
		screened[i] = TakeScreen{
			Index:      i,
			SoundPct:   soundPct,
			DonePct:    donePct,
			ChoiceProb: scores.Choice[i],
			Result:     sr,
			Denied:     denied,
		}
		if !denied {
			alive = append(alive, i)
			aliveChoiceSum += scores.Choice[i]
		}
	}

	if len(alive) == 0 {
		return MarksResult{
			Marks:     Marks{Survivors: 0, Nobody: 100, Done: 0, Lead: 0},
			Takes:     screened,
			Ranked:    nil,
			TopIndex:  -1,
			BestSound: bestSound,
		}, nil
	}

	slices.SortFunc(alive, func(a, b int) int {
		if screened[a].SoundPct != screened[b].SoundPct {
			if screened[a].SoundPct > screened[b].SoundPct {
				return -1
			}
			return 1
		}
		if scores.Choice[a] != scores.Choice[b] {
			if scores.Choice[a] > scores.Choice[b] {
				return -1
			}
			return 1
		}
		if screened[a].DonePct != screened[b].DonePct {
			if screened[a].DonePct > screened[b].DonePct {
				return -1
			}
			return 1
		}
		return a - b
	})

	topIdx := alive[0]
	totalAlive := scores.NoneOfAbove + aliveChoiceSum
	nobodyPct := uint64(100)
	leadPct := uint64(0)
	if totalAlive > 0 {
		nobodyPct = pctFromRatio(scores.NoneOfAbove, totalAlive)
		runnerUpChoice := 0.0
		for _, idx := range alive[1:] {
			if scores.Choice[idx] > runnerUpChoice {
				runnerUpChoice = scores.Choice[idx]
			}
		}
		leadDiff := max(0.0, scores.Choice[topIdx]-runnerUpChoice)
		leadPct = pctFromRatio(leadDiff, totalAlive)
	}

	return MarksResult{
		Marks: Marks{
			Survivors: len(alive),
			Nobody:    nobodyPct,
			Done:      screened[topIdx].DonePct,
			Lead:      leadPct,
		},
		Takes:     screened,
		Ranked:    alive,
		TopIndex:  topIdx,
		BestSound: bestSound,
	}, nil
}

func validateUnitFloat(name string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("%s is non-finite", name)
	}
	if v < 0 || v > 1 {
		return fmt.Errorf("%s=%g out of [0, 1] range", name, v)
	}
	return nil
}

func pctFromUnit(v float64) uint64 {
	return uint64(math.Round(min(1.0, max(0.0, v)) * 100))
}

func pctFromRatio(num, den float64) uint64 {
	if den <= 0 {
		return 0
	}
	return pctFromUnit(num / den)
}
