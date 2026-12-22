// Command media-eval runs a controlled, fully crossed timing experiment on
// decoded video and speech. Reports contain no raw recordings or captions.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"slices"
	"time"
)

type stats struct {
	Windows, Correct, Abstained, Revised, WithPreview, WithGaps, WithDrops int
	MedianPreviewUS, MedianFinalUS                                         int64
	PeakReferencedBytes                                                    uint64
	preview, final                                                         []time.Duration
}

func (a *stats) add(r result, want string) {
	a.Windows++
	if r.guess == want {
		a.Correct++
	}
	if r.guess == "abstain" {
		a.Abstained++
	}
	if r.first > 0 {
		a.WithPreview++
		a.preview = append(a.preview, r.first)
		if r.preview != r.guess {
			a.Revised++
		}
	}
	if r.gaps > 0 {
		a.WithGaps++
	}
	if r.dropped > 0 {
		a.WithDrops++
	}
	a.final = append(a.final, r.final)
	a.PeakReferencedBytes = max(a.PeakReferencedBytes, r.bytes)
}

func (a *stats) summarize() {
	median := func(times []time.Duration) int64 {
		if len(times) == 0 {
			return 0
		}
		slices.Sort(times)
		lo, hi := times[(len(times)-1)/2], times[len(times)/2]
		return (lo + (hi-lo)/2).Microseconds()
	}
	a.MedianPreviewUS = median(a.preview)
	a.MedianFinalUS = median(a.final)
}

type comparison struct {
	Pairs, BothCorrect, DecisionFlips int
	SingleModalityOracleCorrect       int
}

type payloadChecks struct {
	Windows, SilenceAbstentions, AudioReversals, RenamedUnchanged int
}

type report struct {
	Provenance                                            provenance
	Failures                                              []failure `json:",omitempty"`
	OrderSeed, ReferenceSeed                              uint64
	Folds, HeldOutScenes, HeldOutSpeakers, SpeechExcerpts int
	Clean, Skew, Uncertainty, Loss, Overload              stats
	PayloadChecks                                         payloadChecks
	Controls                                              map[string]*comparison
	Singles                                               map[string]*stats
	epoch                                                 uint64
	orders, references                                    *rand.Rand
}

// Use separate generators so changing the number of buffer references never
// changes the evaluation schedule. Record both seeds for replay.
func (r *report) placements() []int {
	if r.orders == nil {
		r.orders = rand.New(rand.NewPCG(603, r.OrderSeed))
	}
	return r.orders.Perm(16)
}

func (r *report) nextTrial() trialID {
	if r.references == nil {
		r.references = rand.New(rand.NewPCG(9109, r.ReferenceSeed))
	}
	r.epoch++
	return trialID{r.epoch, r.references.Uint64()}
}

func (r *report) control(name string) *comparison {
	if r.Controls == nil {
		r.Controls = make(map[string]*comparison)
	}
	if r.Controls[name] == nil {
		r.Controls[name] = new(comparison)
	}
	return r.Controls[name]
}

// Replay exactly the same placement and epoch. Only the PCM payloads
// change in the first two trials, only the buffer names in the third.
func (r *report) checkPayloads(id trialID, s scene, source speech, mask int, clean result) error {
	silent := speech{make([]byte, blockBytes), make([]byte, blockBytes)}
	mute, err := id.run(s, silent, mask, "clean", nil)
	if err != nil {
		return err
	}
	swapped, err := id.run(s, speech{source[1], source[0]}, mask, "clean", nil)
	if err != nil {
		return err
	}
	r.compare(id, mask, "silence", mute, "", "abstain")
	r.compare(id, mask, "swapped audio", swapped, label(mask^sound^text), label(mask^sound))
	id.referenceSeed = r.references.Uint64()
	renamed, err := id.run(s, source, mask, "clean", nil)
	if err != nil {
		return err
	}
	r.compare(id, mask, "renamed buffers", renamed, clean.preview, clean.guess)
	c := &r.PayloadChecks
	c.Windows++
	if mute.guess == "abstain" {
		c.SilenceAbstentions++
	}
	if swapped.guess != clean.guess && swapped.guess != "abstain" && clean.guess != "abstain" {
		c.AudioReversals++
	}
	if renamed.guess == clean.guess && renamed.preview == clean.preview {
		c.RenamedUnchanged++
	}
	return nil
}

func (r *report) evaluate(s scene, source speech) error {
	var guesses [16]string
	for _, mask := range r.placements() {
		for _, f := range []struct {
			name   string
			totals *stats
		}{{"clean", &r.Clean}, {"skew", &r.Skew}, {"uncertainty", &r.Uncertainty}, {"loss", &r.Loss}, {"overload", &r.Overload}} {
			id := r.nextTrial()
			trial, err := id.run(s, source, mask, f.name, nil)
			if err != nil {
				return fmt.Errorf("excerpt %d, epoch %d, reference seed %d, mask %d, %s: %w", r.SpeechExcerpts+1, id.epoch, id.referenceSeed, mask, f.name, err)
			}
			if f.name == "clean" {
				r.compare(id, mask, f.name, trial, label(mask^text), label(mask))
				guesses[mask] = trial.guess
				if err := r.checkPayloads(id, s, source, mask, trial); err != nil {
					return fmt.Errorf("mask %d, payload checks: %w", mask, err)
				}
			} else {
				r.compare(id, mask, f.name, trial, "", "abstain")
			}
			f.totals.add(trial, label(mask))
		}
	}
	for i, modality := range modalities {
		c := r.control(modality.name)
		for a, pred := range guesses {
			b := a ^ (1 << i)
			if b < a {
				continue
			}
			c.Pairs++
			if pred == label(a) && guesses[b] == label(b) {
				c.BothCorrect++
			}
			if pred != "abstain" && guesses[b] != "abstain" && pred != guesses[b] {
				c.DecisionFlips++
			}
		}
	}
	r.SpeechExcerpts++
	return nil
}

func main() {
	var summary report
	flag.Uint64Var(&summary.OrderSeed, "order-seed", 20261221, "seed for independent placement permutations")
	flag.Uint64Var(&summary.ReferenceSeed, "reference-seed", 2048, "seed for opaque buffer identifiers")
	check := flag.Bool("check", false, "require the pinned recorded split and every timing control")
	fsdd := flag.String("recordings", "", "pinned Free Spoken Digit Dataset recordings directory")
	a := flag.String("scene-a", "../site/listen/cathedral.mp4", "first scene")
	b := flag.String("scene-b", "../site/listen/one-throat.mp4", "second scene")
	flag.Parse()
	if *fsdd == "" {
		log.Fatal("supply -recordings (see docs/fari4/media-eval.md)")
	}
	summary.Provenance = identify(*fsdd)
	ctx := context.Background()
	var folds [2]fold
	speakers := [2][]string{{"george", "jackson", "lucas"}, {"nicolas", "theo", "yweweler"}}
	for i, path := range []string{*a, *b} {
		f, err := loadFold(ctx, path, *fsdd, speakers[i])
		if err != nil {
			log.Fatal(err)
		}
		folds[i] = f
	}
	for i := range folds {
		if err := summary.score(folds[1-i], folds[i]); err != nil {
			log.Fatal(err)
		}
	}
	for _, s := range []*stats{&summary.Clean, &summary.Skew, &summary.Uncertainty, &summary.Loss, &summary.Overload} {
		s.summarize()
	}
	for _, s := range summary.Singles {
		s.summarize()
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(summary); err != nil {
		log.Fatal(err)
	}
	if *check {
		if err := summary.checkRecorded(); err != nil {
			log.Fatal(err)
		}
	}
}
