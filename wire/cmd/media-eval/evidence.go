package main

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime/debug"
	"strings"

	"github.com/WillBeebe/fari/wire/cmd/media-eval/internal/evalpolicy"
)

const fsddRevision = "26eb9aaf76e81b692f806f9140c2d2777410d7a1"

type provenance struct {
	DatasetRevision               string
	CompilerRevision              string
	GoVersion                     string
	SourceSHA256, InterfaceSHA256 string
	Dependencies                  map[string]string
}

func identify(recordings string) provenance {
	p := provenance{SourceSHA256: evalpolicy.SourceSHA256, InterfaceSHA256: evalpolicy.InterfaceSHA256,
		Dependencies: make(map[string]string)}
	if rev, err := exec.Command("git", "-C", recordings, "rev-parse", "HEAD").Output(); err == nil {
		p.DatasetRevision = strings.TrimSpace(string(rev))
		if dirty, err := exec.Command("git", "-C", recordings, "status", "--porcelain", "--", ".").Output(); err != nil || len(dirty) != 0 {
			p.DatasetRevision += "+dirty"
		}
	}
	// Self-host verification checks the generated policy against the compiler
	// in this checkout. Record modifications explicitly during development.
	if build, ok := debug.ReadBuildInfo(); ok {
		p.GoVersion = build.GoVersion
		var dirty bool
		for _, entry := range build.Settings {
			switch entry.Key {
			case "vcs.revision":
				p.CompilerRevision = entry.Value
			case "vcs.modified":
				dirty = entry.Value == "true"
			}
		}
		if dirty {
			p.CompilerRevision += "+dirty"
		}
		for _, d := range build.Deps {
			if d.Replace != nil {
				p.Dependencies[d.Path] = "replaced"
			} else {
				p.Dependencies[d.Path] = d.Version
			}
		}
	}
	return p
}

// A replay key plus the first and last verdicts locates a failed observation
// without storing a recording, transcript, source reference or signed packet.
type failure struct {
	Excerpt, Placement             int
	Epoch, ReferenceSeed           uint64
	Condition, Preview, Final      string
	ExpectedPreview, ExpectedFinal string
}

func (r *report) compare(id trialID, mask int, condition string, got result, preview, final string) {
	if got.guess != final || (preview != "" && got.preview != preview) {
		r.Failures = append(r.Failures, failure{
			Excerpt: r.SpeechExcerpts + 1, Placement: mask, Epoch: id.epoch, ReferenceSeed: id.referenceSeed,
			Condition: condition, Preview: got.preview, Final: got.guess,
			ExpectedPreview: preview, ExpectedFinal: final,
		})
	}
}

func (r *report) checkRecorded() error {
	const n = 480
	if r.Provenance.DatasetRevision != fsddRevision || r.Provenance.CompilerRevision == "" {
		return errors.New("expected the pinned FSDD checkout and compiler revision")
	}
	if r.Folds != 2 || r.HeldOutScenes != 2 || r.HeldOutSpeakers != 6 || r.SpeechExcerpts != 30 {
		return errors.New("incomplete recorded split")
	}
	if len(r.Failures) > 0 || r.Clean.Windows != n || r.Clean.Correct != n || r.Clean.Revised != n ||
		r.PayloadChecks != (payloadChecks{n, n, n, n}) {
		return errors.New("timing or payload controls failed")
	}
	for _, modality := range modalities {
		c, single := r.Controls[modality.name], r.Singles[modality.name]
		if c == nil || *c != (comparison{n / 2, n / 2, n / 2, n / 2}) || single == nil ||
			single.Windows != n || single.Correct != n/2 || single.Abstained != 0 {
			return fmt.Errorf("%s paired or single-input control failed", modality.name)
		}
	}
	for _, fault := range []*stats{&r.Skew, &r.Uncertainty, &r.Loss, &r.Overload} {
		if fault.Windows != n || fault.Abstained != n {
			return errors.New("fault did not force abstention")
		}
	}
	if r.Loss.WithGaps != n || r.Overload.WithDrops != n || r.Overload.PeakReferencedBytes > pixels*3 {
		return errors.New("fault accounting failed")
	}
	return nil
}
