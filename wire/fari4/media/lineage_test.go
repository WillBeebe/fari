package media

import (
	"context"
	"slices"
	"testing"
)

func TestDerivationPreservesScopeRegionAndRights(t *testing.T) {
	w, p := open(t, config(Track{ID: "original", Source: "camera", Kind: Image}))
	m := sample(Image)
	m.Image.Crop = &Rect{X: 12, Y: 8, Width: 64, Height: 32}
	preview := mustUpdate(w.Observe(p["original"], m))
	crop := Track{ID: "crop", Source: "thumbnail", Kind: Image}
	preview.Final = true
	if _, err := preview.Derive(crop, "crop-v1"); err != ErrPermit {
		t.Fatal("derived from a mutable preview", err)
	}
	final := mustUpdate(w.Advance(p["original"], 1, 100))
	original := final.Evidence[0].Source
	final.Recordable = true
	final.Evidence[0].Source.Recordable = true
	final.Evidence[0].Source.Region.Width = 128
	final.Evidence[0].Image.Crop.X = 0
	crop.Recordable = true
	if _, err := final.Derive(crop, "crop-v1"); err != ErrPermit {
		t.Fatal("trusted a mutated authority", err)
	}
	crop.Recordable = false
	derived, err := final.Derive(crop, "crop-v1")
	if err != nil {
		t.Fatal(err)
	}
	for _, widen := range []func(*Config){
		func(c *Config) { c.Scope = "different" },
		func(c *Config) { c.Audience = "elsewhere" },
		func(c *Config) { c.Tracks[0].Recordable = true },
		func(c *Config) { c.Recording = true },
	} {
		cfg := config(derived)
		widen(&cfg)
		if _, err := NewWindow(cfg); err != ErrPermit {
			t.Fatal("widened rights", err)
		}
	}
	w, p = open(t, config(derived))
	if _, err := w.Observe(p["crop"], sample(Image)); err != ErrPermit {
		t.Fatal("expanded an admitted region", err)
	}
	m.Image.Crop = &Rect{X: 13, Y: 8, Width: 16, Height: 16}
	u := mustUpdate(w.Observe(p["crop"], m))
	source := u.Evidence[0].Source
	if source.Transform != "crop-v1" || source.Recordable || !slices.Equal(source.Parents(), []SourceRef{original}) {
		t.Fatal(source)
	}
	source.Parents()[0].Recordable = true
	u = mustUpdate(w.Perceive(t.Context(), p["crop"], request(OCR), func(_ context.Context, task Task) (Result, error) {
		if !slices.Equal(task.Source.Parents(), []SourceRef{original}) {
			t.Fatal("lost or mutated worker lineage", task.Source)
		}
		return Result{ModelRevision: task.ModelRevision, Cost: 1}, nil
	}))
	if u.Evidence[0].Results[0].Source != source {
		t.Fatal("lost effect lineage")
	}
	final = mustUpdate(w.Advance(p["crop"], 1, 100))
	caption, err := final.Derive(Track{ID: "caption", Source: "ocr", Kind: Text}, "ocr-v1")
	if err != nil {
		t.Fatal(err)
	}
	w, p = open(t, config(caption, Track{ID: "mic", Source: "microphone", Kind: Audio, Recordable: true}))
	mustUpdate(w.Observe(p["caption"], sample(Text)))
	mustUpdate(w.Observe(p["mic"], sample(Audio)))
	mustUpdate(w.Advance(p["caption"], 1, 100))
	final = mustUpdate(w.Advance(p["mic"], 1, 100))
	summary := Track{ID: "notes", Source: "assistant", Kind: Text, Recordable: true}
	if _, err := final.Derive(summary, "summarizer-v1"); err != ErrPermit {
		t.Fatal("summary widened recording rights", err)
	}
	summary.Recordable = false
	summary, err = final.Derive(summary, "summarizer-v1")
	if err != nil {
		t.Fatal(err)
	}
	w, p = open(t, config(summary))
	u = mustUpdate(w.Observe(p["notes"], sample(Text)))
	parents := u.Evidence[0].Source.Parents()
	if len(parents) != 2 || parents[0].Transform != "ocr-v1" || parents[1].Track != "mic" ||
		!slices.Equal(parents[0].Parents(), []SourceRef{source}) || u.Recordable {
		t.Fatal(parents)
	}
}

func TestRequestMoreAndAbstention(t *testing.T) {
	w, p := open(t, config(Track{ID: "caption", Kind: Text, Source: "text"}, Track{ID: "audio", Kind: Audio, Source: "speech"}))
	m := sample(Text)
	m.Text.Partial = true
	if u := mustUpdate(w.Observe(p["caption"], m)); !slices.Equal(u.RequestMore, []string{"audio", "caption"}) {
		t.Fatal(u)
	}
	if u := mustUpdate(w.Observe(p["audio"], sample(Audio))); !u.Preview || !slices.Equal(u.RequestMore, []string{"caption"}) {
		t.Fatal(u)
	}
	mustUpdate(w.Advance(p["audio"], 1, 100))
	final := mustUpdate(w.Advance(p["caption"], 1, 100))
	if len(final.RequestMore) != 0 || !final.Final || !final.Abstain {
		t.Fatal(final)
	}
	if _, err := final.Derive(Track{ID: "summary", Source: "summary", Kind: Text}, "summary-v1"); err != ErrPermit {
		t.Fatal("derived from abstained window", err)
	}
}
