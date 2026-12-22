package fari5

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	comlink "github.com/WillBeebe/comlink/media"
	"github.com/WillBeebe/fari/wire/fari4/media"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
	"github.com/WillBeebe/nexum/v3/nex"
)

func (p *Program) Open(b rt.Binding) (*rt.Session, error) {
	c, step, err := p.Reference(b.Epoch)
	if err != nil {
		return nil, err
	}
	return rt.Bind(c, b, step)
}

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Exercise the actual packet and listener boundary. Only the measurement
// derived from the verified PCM payload can enter the conversation.
func signedLevel(t *testing.T) uint64 {
	t.Helper()
	key, err := nex.NewIdentity()
	requireOK(t, err)
	pub, err := key.Public()
	requireOK(t, err)
	track := nex.AudioTrack{Room: "demo", Track: "speech", Rate: 16000}
	mux, err := comlink.New(track.Room, 2)
	requireOK(t, err)
	requireOK(t, mux.Subscribe("listener"))
	requireOK(t, mux.Register("speaker", pub, track))
	payload := bytes.Repeat([]byte{0, 1, 0, 255}, 160)
	packet, err := nex.SignAudioFrame(key, track, 0, payload, time.Now())
	requireOK(t, err)
	requireOK(t, mux.Publish("speaker", packet))
	got, ok := mux.Read("listener", "speaker")
	if !ok || len(got.PayloadBytes) != 640 {
		t.Fatal("missing signed block")
	}
	requireOK(t, nex.VerifyPacket(pub, got))
	var sum uint64
	for i := 0; i < 640; i += 2 {
		sample := int32(int16(binary.LittleEndian.Uint16(got.PayloadBytes[i:])))
		sum += uint64(max(sample, -sample))
	}
	return sum / 320
}

func binding(name string) rt.Binding {
	b := rt.Binding{Scope: "demo", Epoch: 7, Audience: "reader", Clock: media.Clock{ID: "pts", Num: 1, Den: 1000}, Interval: media.Interval{End: 20},
		Sources: map[string]media.Track{
			"comlink": {Kind: media.Audio, Clock: media.Clock{ID: "pcm", Num: 1, Den: 16000}, Mapping: &media.Mapping{}},
			"prompt":  {Kind: media.Text},
		}}
	if name == "timing" {
		b.Sources["reference"] = media.Track{Kind: media.Image}
		b.Sources["clip"] = media.Track{Kind: media.Video}
		b.Interval.End = 40
	}
	return b
}

type trace struct {
	Name, Program string
	Events, Want  []string
}
type host struct {
	b      rt.Binding
	level  uint64
	frames uint64
}

func (h *host) event(name string) rt.ReplayEvent {
	e := rt.ReplayEvent{Op: "observe"}
	m := &media.Measurement{Epoch: h.b.Epoch, Seq: 1, Ref: "opaque", Interval: h.b.Interval}
	layout := media.ImageInfo{Width: 64, Height: 36, Orientation: 1, ColorSpace: "gray8"}
	switch {
	case name == "cancel":
		return rt.ReplayEvent{Op: "cancel"}
	case strings.HasPrefix(name, "close "):
		id := strings.TrimPrefix(name, "close ")
		through := h.b.Interval.End
		if id == "speech" {
			through = through*16 + 320
		}
		return rt.ReplayEvent{Op: "advance", Track: id, Epoch: h.b.Epoch, Through: through}
	case name == "still":
		e.Track = "still"
		m.Image, m.Bytes, m.Value = &layout, 64*36, 64*36*255
	case name == "dark" || name == "bright":
		e.Track = "frames"
		h.frames++
		m.Seq = h.frames
		m.Video, m.Bytes = &media.VideoInfo{Frame: layout, DecodeOrder: h.frames}, 64*36
		m.Interval = media.Interval{End: 20}
		if name == "bright" {
			m.Interval = media.Interval{Start: 20, End: 40}
			m.Value = 64 * 36 * 255
		}
	case strings.HasPrefix(name, "partial ") || strings.HasPrefix(name, "correct "):
		e.Track = "caption"
		kind, cue, _ := strings.Cut(name, " ")
		if kind == "correct" {
			m.Seq = 2
		}
		m.Text = &media.TextInfo{UTF8: cue, Revision: m.Seq, Partial: kind == "partial"}
	case strings.HasPrefix(name, "loud ") || strings.HasPrefix(name, "quiet "):
		e.Track = "speech"
		if strings.HasSuffix(name, "second") {
			m.Seq = 2
		}
		if strings.HasPrefix(name, "loud") {
			m.Value = h.level
		}
		at := int64(m.Seq-1) * 320
		m.Interval = media.Interval{Start: at, End: at + 320}
		m.Audio, m.Bytes = &media.AudioInfo{Rate: 16000, Channels: 1, Frames: 320, Layout: "mono", Origin: uint64(at)}, 640
	default:
		panic("unknown fixture " + name)
	}
	e.Measurement = m
	return e
}

func deliver(s *rt.Session, e rt.ReplayEvent) (rt.Reply, error) {
	switch e.Op {
	case "observe":
		return s.Observe(e.Track, *e.Measurement)
	case "advance":
		return s.Advance(e.Track, e.Epoch, e.Through)
	case "cancel":
		return s.Cancel()
	default:
		panic("unexpected event")
	}
}

func TestTraces(t *testing.T) {
	level := signedLevel(t)
	if level != 256 {
		t.Fatal(level)
	}
	var cases []trace
	fixture(t, "traces", &cases)
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			p, err := Compile(example(t, tc.Program), tc.Program)
			requireOK(t, err)
			h := host{b: binding(tc.Program), level: level}
			s, err := p.Open(h.b)
			requireOK(t, err)
			defer s.Cancel()
			var revision uint64
			for i, name := range tc.Events {
				got, err := deliver(s, h.event(name))
				label := got.Status
				if errors.Is(err, media.ErrClosed) {
					label = "closed"
				} else {
					requireOK(t, err)
					if label == "preview" || label == "final" {
						label += "/" + got.Verdict
					}
					if !strings.HasPrefix(name, "close ") || got.Status != "waiting" {
						revision++
					}
					if got.Revision != revision {
						t.Fatalf("%s revision %d, want %d", name, got.Revision, revision)
					}
				}
				if label != tc.Want[i] {
					t.Fatalf("%s = %s, want %s", name, label, tc.Want[i])
				}
			}
			if _, err := s.Cancel(); !errors.Is(err, media.ErrClosed) {
				t.Fatalf("second terminal: %v", err)
			}
		})
	}
}

func TestBindingRefusesInvalidGrants(t *testing.T) {
	p, err := Compile(example(t, "caption"), "caption")
	requireOK(t, err)
	for i, bad := range []func(*rt.Binding){
		func(b *rt.Binding) { b.Audience = "public" },
		func(b *rt.Binding) { delete(b.Sources, "prompt") },
		func(b *rt.Binding) { b.Sources["prompt"] = media.Track{Kind: media.Text, Source: "other"} },
		func(b *rt.Binding) { b.Sources["comlink"].Mapping.Error = 1 },
		func(b *rt.Binding) { b.Sources["comlink"] = media.Track{Kind: media.Audio} },
	} {
		b := binding("caption")
		bad(&b)
		if _, err := p.Open(b); err == nil {
			t.Errorf("invalid grant %d accepted", i)
		}
	}
	h := host{b: binding("caption"), level: 256}
	s, err := p.Open(h.b)
	requireOK(t, err)
	defer s.Cancel()
	m := *h.event("loud block").Measurement
	m.Epoch--
	if _, err := s.Observe("speech", m); !errors.Is(err, media.ErrEpoch) {
		t.Fatal(err)
	}
	m.Epoch++
	m.Audio.Rate = 8000
	if _, err := s.Observe("speech", m); !errors.Is(err, media.ErrInvalid) {
		t.Fatal(err)
	}
}

func TestReplay(t *testing.T) {
	src := example(t, "caption")
	input, err := os.ReadFile("../../examples/fari5/caption.json")
	requireOK(t, err)
	for _, threshold := range []int{128, 257} {
		changed := bytes.Replace(src, []byte("128"), []byte(fmt.Sprint(threshold)), 1)
		p, err := Compile(changed, "caption")
		requireOK(t, err)
		var out bytes.Buffer
		requireOK(t, rt.Replay(bytes.NewReader(input), &out, p.Open))
		want := "yes"
		if threshold == 257 {
			want = "no"
		}
		if !strings.Contains(out.String(), `"Status":"final","Verdict":"`+want+`"`) {
			t.Error(out.String())
		}
		for _, bad := range [][]byte{nil, append(bytes.Clone(input), input...), bytes.Replace(input, []byte("observe"), []byte("perceive"), 1), bytes.Replace(input, []byte("320},"), []byte("319},"), 1)} {
			if rt.Replay(bytes.NewReader(bad), &out, p.Open) == nil {
				t.Error("accepted invalid trace")
			}
		}
	}
}
