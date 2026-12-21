package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	m "github.com/WillBeebe/fari/wire/fari4/media"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
)

type voice struct {
	name    string
	samples []speech
}

type fold struct {
	clip   scene
	voices []voice
}

func loadFold(ctx context.Context, path, recordings string, speakers []string) (fold, error) {
	s, err := footage(ctx, path)
	if err != nil {
		return fold{}, err
	}
	f := fold{clip: s}
	for _, name := range speakers {
		v := voice{name: name}
		for _, digit := range []int{1, 3, 5, 7, 9} {
			audio, err := excerpt(ctx, filepath.Join(recordings, fmt.Sprintf("%d_%s_0.wav", digit, name)))
			if err != nil {
				return fold{}, err
			}
			v.samples = append(v.samples, audio)
		}
		f.voices = append(f.voices, v)
	}
	return f, nil
}

// Reject reused samples even if a recording or clip has been renamed.
func disjoint(train, test fold) error {
	for _, a := range train.clip.frames {
		for _, b := range test.clip.frames {
			if bytes.Equal(a.gray, b.gray) {
				return errors.New("shared video frame between folds")
			}
		}
	}
	for _, a := range train.voices {
		for _, b := range test.voices {
			if a.name == b.name {
				return errors.New("shared speaker between folds")
			}
			for _, x := range a.samples {
				for _, y := range b.samples {
					if bytes.Equal(x[0], y[0]) && bytes.Equal(x[1], y[1]) {
						return errors.New("shared speech excerpt between folds")
					}
				}
			}
		}
	}
	return nil
}

var modalities = []struct {
	name string
	kind m.Kind
}{
	{"audio", m.Audio}, {"frames", m.Video}, {"image", m.Image}, {"text", m.Text},
}

// Each classifier sees one track in its own window. Predict the majority
// label at the nearest training feature. Resolve equal distances toward the
// smaller feature, and equal vote counts toward "no".
type baseline struct {
	kind  m.Kind
	votes map[int64]int
}

// A classifier sees only its measured content, never the window epoch,
// identifiers, packet positions, trial placement or other track metadata.
type observation struct {
	value uint64
	cue   string
}

func (b baseline) feature(e []observation) (int64, error) {
	switch b.kind {
	case m.Audio, m.Video:
		if len(e) == 2 {
			return int64(e[1].value) - int64(e[0].value), nil
		}
	case m.Image:
		if len(e) == 1 {
			return int64(e[0].value), nil
		}
	case m.Text:
		if len(e) == 1 {
			switch e[0].cue {
			case "apart":
				return 0, nil
			case "together":
				return 1, nil
			}
		}
	}
	return 0, errors.New("invalid baseline input")
}

// The oracle is fitted only for reporting. Within one held-out fold it
// chooses the more frequent label at each actual predictor input.
type oracle map[int64][2]int

func (o oracle) add(feature int64, label string) {
	counts := o[feature]
	if label == "yes" {
		counts[1]++
	} else {
		counts[0]++
	}
	o[feature] = counts
}

func (o oracle) correct() int {
	n := 0
	for _, counts := range o {
		n += max(counts[0], counts[1])
	}
	return n
}

func (b baseline) predict(key int64) string {
	if len(b.votes) == 0 {
		return "abstain"
	}
	var best int64
	distance := int64(-1)
	for feature := range b.votes {
		d := max(feature, key) - min(feature, key)
		if distance < 0 || d < distance || (d == distance && feature < best) {
			distance, best = d, feature
		}
	}
	if b.votes[best] > 0 {
		return "yes"
	}
	return "no"
}

func (r *report) score(train, test fold) error {
	if err := disjoint(train, test); err != nil {
		return err
	}
	if r.Singles == nil {
		r.Singles = make(map[string]*stats)
	}
	for _, modality := range modalities {
		b := baseline{modality.kind, make(map[int64]int)}
		for _, v := range train.voices {
			for _, pair := range v.samples {
				for _, mask := range r.placements() {
					example, err := r.nextTrial().run(train.clip, pair, mask, "clean", &b)
					if err != nil {
						return err
					}
					if label(mask) == "yes" {
						b.votes[example.feature]++
					} else {
						b.votes[example.feature]--
					}
				}
			}
		}
		if len(b.votes) == 0 {
			return errors.New("empty training fold")
		}
		if r.Singles[modality.name] == nil {
			r.Singles[modality.name] = new(stats)
		}
		ceiling := make(oracle)
		for _, v := range test.voices {
			for _, pair := range v.samples {
				for _, mask := range r.placements() {
					trial, err := r.nextTrial().run(test.clip, pair, mask, "clean", &b)
					if err != nil {
						return err
					}
					r.Singles[modality.name].add(trial, label(mask))
					ceiling.add(trial.feature, label(mask))
				}
			}
		}
		r.control(modality.name).SingleModalityOracleCorrect += ceiling.correct()
	}
	for _, v := range test.voices {
		for _, pair := range v.samples {
			if err := r.evaluate(test.clip, pair); err != nil {
				return err
			}
		}
		r.HeldOutSpeakers++
	}
	r.HeldOutScenes++
	r.Folds++
	return nil
}

func content(kind m.Kind, u m.Update) ([]observation, error) {
	if u.Abstain || u.Uncertain || u.Gaps != 0 {
		return nil, errors.New("incomplete baseline")
	}
	e := make([]observation, len(u.Evidence))
	for i, x := range u.Evidence {
		if x.Source.Kind != kind {
			return nil, errors.New("unexpected baseline track")
		}
		if kind == m.Text {
			e[i].cue = x.Text.UTF8
		} else {
			e[i].value = x.Value
		}
	}
	return e, nil
}

// Give the baseline a separate window with exactly one permitted track.
func (single baseline) run(started time.Time, c rt.Contract, b rt.Binding, trial trialID, s scene, pair speech, mask int) (r result, err error) {
	var t rt.Track
	for _, candidate := range c.Tracks {
		if candidate.Kind == single.kind {
			t = candidate
			break
		}
	}
	grant := b.Sources[t.Source]
	grant.ID, grant.Source = t.ID, t.Source
	w, err := m.NewWindow(m.Config{
		Scope: b.Scope, Audience: b.Audience, Epoch: b.Epoch, Clock: b.Clock, Interval: b.Interval,
		Tracks: []m.Track{grant}, MaxEvents: c.Events, MaxBytes: c.Bytes,
	})
	if err != nil {
		return r, err
	}
	defer w.Cancel()
	permit, err := w.Permit(t.ID, b.Audience)
	if err != nil {
		return r, err
	}
	predict := func(u m.Update) (string, error) {
		if u.Preview && uint64(len(u.Evidence)) < t.Count {
			return "abstain", nil
		}
		values, err := content(single.kind, u)
		if err != nil {
			return "", err
		}
		key, err := single.feature(values)
		if err != nil {
			return "", err
		}
		r.feature = key
		return single.predict(key), nil
	}
	observe := func(_ m.Kind, x m.Measurement) error {
		u, err := w.Observe(permit, x)
		if err == nil && u.Preview && r.first == 0 {
			r.preview, err = predict(u)
			r.first = time.Since(started)
		}
		return err
	}
	if err := trial.produce(s, pair, mask, b.Interval, map[m.Kind]string{single.kind: t.ID}, observe); err != nil {
		return r, err
	}
	u, err := w.Advance(permit, b.Epoch, watermark(b, t))
	if err != nil {
		return r, err
	}
	if !u.Final {
		return r, errors.New("baseline watermark failed to settle")
	}
	r.guess, err = predict(u)
	r.final = time.Since(started)
	r.bytes, r.gaps, r.dropped = u.PeakBytes, u.Gaps, u.Dropped
	return r, err
}
