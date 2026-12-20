package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"

	m "github.com/WillBeebe/fari/wire/fari4/media"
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

func (b baseline) feature(u m.Update) (int64, error) {
	if u.Abstain || u.Uncertain || u.Gaps != 0 {
		return 0, errors.New("incomplete baseline")
	}
	for _, x := range u.Evidence {
		if x.Source.Kind != b.kind {
			return 0, errors.New("unexpected baseline track")
		}
	}
	e := u.Evidence
	switch b.kind {
	case m.Audio, m.Video:
		if len(e) == 2 {
			return int64(e[1].Value) - int64(e[0].Value), nil
		}
	case m.Image:
		if len(e) == 1 {
			return int64(e[0].Value), nil
		}
	case m.Text:
		if len(e) == 1 {
			switch e[0].Text.UTF8 {
			case "apart":
				return 0, nil
			case "together":
				return 1, nil
			}
		}
	}
	return 0, errors.New("invalid baseline input")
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
				for mask := range 16 {
					r.epoch++
					example, err := run(train.clip, pair, mask, "clean", r.epoch, &b)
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
		for _, v := range test.voices {
			for _, pair := range v.samples {
				for mask := range 16 {
					r.epoch++
					trial, err := run(test.clip, pair, mask, "clean", r.epoch, &b)
					if err != nil {
						return err
					}
					r.Singles[modality.name].add(trial, label(mask))
				}
			}
		}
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
