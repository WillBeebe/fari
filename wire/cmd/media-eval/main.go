// Command media-eval runs a controlled, fully crossed timing experiment on
// decoded video and speech. Only aggregate measurements leave the process.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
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
type report struct {
	Folds, HeldOutScenes, HeldOutSpeakers, SpeechExcerpts int
	Clean, Skew, Uncertainty, Loss, Overload              stats
	Controls                                              map[string]*comparison
	Singles                                               map[string]*stats
	epoch                                                 uint64
}

func (r *report) evaluate(s scene, source speech) error {
	if r.Controls == nil {
		r.Controls = map[string]*comparison{}
	}
	var guesses [16]string
	for mask := range guesses {
		for _, f := range []struct {
			name   string
			totals *stats
		}{{"clean", &r.Clean}, {"skew", &r.Skew}, {"uncertainty", &r.Uncertainty}, {"loss", &r.Loss}, {"overload", &r.Overload}} {
			r.epoch++
			trial, err := run(s, source, mask, f.name, r.epoch, nil)
			if err != nil {
				return fmt.Errorf("mask %d, %s: %w", mask, f.name, err)
			}
			if f.name == "clean" {
				guesses[mask] = trial.guess
			}
			f.totals.add(trial, label(mask))
		}
	}
	for i, modality := range modalities {
		name := modality.name
		if r.Controls[name] == nil {
			r.Controls[name] = &comparison{}
		}
		c := r.Controls[name]
		// An oracle restricted to one input may choose its best label separately
		// for each distinct input value, even on the held-out set.
		var counts [2][2]int
		for a, pred := range guesses {
			class := 0
			if label(a) == "yes" {
				class = 1
			}
			counts[(a>>i)&1][class]++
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
		for _, bin := range counts {
			c.SingleModalityOracleCorrect += max(bin[0], bin[1])
		}
	}
	r.SpeechExcerpts++
	return nil
}

func main() {
	fsdd := flag.String("recordings", "", "pinned Free Spoken Digit Dataset recordings directory")
	a := flag.String("scene-a", "../site/listen/cathedral.mp4", "first scene")
	b := flag.String("scene-b", "../site/listen/one-throat.mp4", "second scene")
	flag.Parse()
	if *fsdd == "" {
		log.Fatal("supply -recordings (see docs/fari4/media-eval.md)")
	}
	ctx := context.Background()
	var summary report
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
}
