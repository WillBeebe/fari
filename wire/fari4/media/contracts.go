package media

import (
	"errors"
	"math/big"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/media/modality"

	"github.com/rivo/uniseg"
	"golang.org/x/text/unicode/norm"
)

type Kind = modality.Kind

const (
	Text  = modality.Text
	Image = modality.Image
	Audio = modality.Audio
	Video = modality.Video
)

// Track is a producer's immutable source contract within one window.
// An omitted clock inherits the window clock.
type Track struct {
	ID, Source string
	Kind       Kind
	Recordable bool
	Clock      Clock
	Mapping    *Mapping
	parents    *lineage
	transform  string
}

// SourceRef names host data. Scope, track, epoch and sequence are part of
// identity even when the host reuses a display name or a local buffer label.
type SourceRef struct {
	Scope, Audience, Track, Source, Ref string
	Kind                                Kind
	Recordable                          bool
	Epoch, Seq                          uint64
	Clock                               Clock
	Interval                            Interval
	Region                              Rect // admitted original coordinates for image or video
	Transform                           string
	parents                             *lineage
}

// Span is a half-open byte range in the original UTF-8 caption.
type Span struct{ Start, End int }

type TextInfo struct {
	UTF8          string
	Revision      uint64
	Partial       bool
	Normalization string // raw (default), NFC, NFD, NFKC, NFKD
	Spans         []Span
	Graphemes     []int // derived byte boundaries, including 0 and len(UTF8)
}

type Rect struct{ X, Y, Width, Height uint64 }

type ImageInfo struct {
	Width, Height, Orientation uint64 // original dimensions and EXIF orientation 1..8
	ColorSpace                 string
	Crop                       *Rect // original frame coordinates, nil for full frame
}

type VideoInfo struct {
	Frame       ImageInfo
	DecodeOrder uint64 // presentation time and duration come from Interval
}

type AudioInfo struct {
	Rate, Channels, Frames, Origin uint64
	Layout                         string
}

// Measurement has exactly one modality. Bytes charges the host's referenced
// payload to this window. Value is a bounded measurement supplied by the host.
type Measurement struct {
	Track, Ref               string
	Epoch, Seq, Bytes, Value uint64
	Interval                 Interval
	Text                     *TextInfo
	Image                    *ImageInfo
	Video                    *VideoInfo
	Audio                    *AudioInfo

	// The window supplies these fields from its contract and effect history.
	Source      SourceRef
	Mapped      Interval
	Offset      int64
	Uncertainty uint64
	Results     []Result
}

var ErrInvalid = errors.New("media: invalid contract or measurement")

func label(s string) bool {
	return len(s) > 0 && len(s) <= 128 && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func (r Rect) contains(c Rect) bool {
	return c.Width > 0 && c.Height > 0 && c.X >= r.X && c.Y >= r.Y && c.Width <= r.Width && c.Height <= r.Height &&
		c.X-r.X <= r.Width-c.Width && c.Y-r.Y <= r.Height-c.Height
}

func (i ImageInfo) region() Rect {
	if i.Crop != nil {
		return *i.Crop
	}
	return Rect{Width: i.Width, Height: i.Height}
}

func (i ImageInfo) valid() bool {
	full := Rect{Width: i.Width, Height: i.Height}
	return i.Orientation >= 1 && i.Orientation <= 8 && label(i.ColorSpace) && full.contains(i.region())
}

func (a AudioInfo) valid(c Clock, span Interval) bool {
	if a.Rate == 0 || a.Channels == 0 || a.Frames == 0 || !label(a.Layout) || a.Origin+a.Frames < a.Origin ||
		(a.Layout == "mono" && a.Channels != 1) || (a.Layout == "stereo" && a.Channels != 2) {
		return false
	}
	// The rational duration must describe exactly this many audio frames.
	n := new(big.Int).Sub(big.NewInt(span.End), big.NewInt(span.Start))
	n.Mul(n, bigUint(c.Num)).Mul(n, bigUint(a.Rate))
	return n.Cmp(new(big.Int).Mul(bigUint(a.Frames), bigUint(c.Den))) == 0
}

func (v *TextInfo) validate() bool {
	if len(v.UTF8) > 4096 || !utf8.ValidString(v.UTF8) || v.Revision == 0 || len(v.Spans) > 128 {
		return false
	}
	if v.Normalization == "" {
		v.Normalization = "raw"
	}
	if v.Normalization != "raw" {
		f, ok := map[string]norm.Form{"NFC": norm.NFC, "NFD": norm.NFD, "NFKC": norm.NFKC, "NFKD": norm.NFKD}[v.Normalization]
		if !ok || !f.IsNormalString(v.UTF8) {
			return false
		}
	}
	v.Graphemes = []int{0}
	g := uniseg.NewGraphemes(v.UTF8)
	for g.Next() {
		_, end := g.Positions()
		v.Graphemes = append(v.Graphemes, end)
	}
	for _, s := range v.Spans {
		_, start := slices.BinarySearch(v.Graphemes, s.Start)
		_, end := slices.BinarySearch(v.Graphemes, s.End)
		if !start || !end || s.Start >= s.End {
			return false
		}
	}
	return true
}

func clonePtr[T any](v *T) *T {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func (m Measurement) clone() Measurement {
	if m.Text != nil {
		m.Text = clonePtr(m.Text)
		m.Text.UTF8 = strings.Clone(m.Text.UTF8)
		m.Text.Normalization = strings.Clone(m.Text.Normalization)
		m.Text.Spans = slices.Clone(m.Text.Spans)
		m.Text.Graphemes = slices.Clone(m.Text.Graphemes)
	}
	m.Image = clonePtr(m.Image)
	m.Video = clonePtr(m.Video)
	if img := m.frame(); img != nil {
		img.ColorSpace = strings.Clone(img.ColorSpace)
		img.Crop = clonePtr(img.Crop)
	}
	if m.Audio != nil {
		m.Audio = clonePtr(m.Audio)
		m.Audio.Layout = strings.Clone(m.Audio.Layout)
	}
	m.Results = slices.Clone(m.Results)
	for i := range m.Results {
		m.Results[i].Region = clonePtr(m.Results[i].Region)
	}
	return m
}

func (m Measurement) frame() *ImageInfo {
	if m.Video != nil {
		return &m.Video.Frame
	}
	return m.Image
}

func (m *Measurement) validate(track Track) bool {
	if !label(m.Ref) || (m.Track != "" && m.Track != track.ID) || m.Interval.Start >= m.Interval.End ||
		m.Source != (SourceRef{}) || m.Mapped != (Interval{}) || m.Offset != 0 || m.Uncertainty != 0 || len(m.Results) > 0 ||
		(track.Kind == Text) != (m.Text != nil) || (track.Kind == Image) != (m.Image != nil) ||
		(track.Kind == Audio) != (m.Audio != nil) || (track.Kind == Video) != (m.Video != nil) {
		return false
	}
	if m.Text != nil {
		// Never mutate the caller's caption or trust its supplied boundaries.
		m.Text = clonePtr(m.Text)
		if !m.Text.validate() {
			return false
		}
		m.Bytes = max(m.Bytes, uint64(len(m.Text.UTF8)))
	} else if m.Bytes == 0 {
		return false
	}
	if m.Audio != nil && !m.Audio.valid(track.Clock, m.Interval) {
		return false
	}
	if frame := m.frame(); frame != nil && !frame.valid() {
		return false
	}
	m.Ref = strings.Clone(m.Ref)
	return true
}
