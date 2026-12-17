// Package compare verifies independent Go and Rust performances before publication.
package compare

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/WillBeebe/fari/wire/internal/output"
	"github.com/WillBeebe/fari/wire/link"
	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/stage"
)

type traceFrame struct {
	Line int
	Name string
	link.Receipt
	StreamVersion stage.StreamVersion `json:",omitempty"`
	parent        int
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < 64; i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// Each execution has fresh signing keys. Compare edges by frame number,
// retaining the original IDs and roots for the primary transcript.
func decodeTrace(data []byte) ([]traceFrame, error) {
	var frames []traceFrame
	seen := map[string]int{}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	for {
		var f traceFrame
		err := dec.Decode(&f)
		if err == io.EOF {
			return frames, nil
		}
		if err != nil {
			return nil, err
		}
		if f.StreamVersion > stage.StreamV1 || len(frames) > 0 && f.StreamVersion != frames[0].StreamVersion {
			return nil, fmt.Errorf("invalid or mixed stream version at frame %d", len(frames)+1)
		}
		if f.Seq != len(frames)+1 || f.Line < 1 || f.Name == "" || f.Kind == "" || (f.From != "a" && f.From != "b") ||
			!isHex64(f.ID) || !isHex64(f.Root) || seen[f.ID] != 0 {
			return nil, fmt.Errorf("invalid receipt at frame %d", len(frames)+1)
		}
		f.parent = seen[f.ReplyTo]
		if f.ReplyTo != "" && f.parent == 0 {
			return nil, fmt.Errorf("unknown reply at frame %d", f.Seq)
		}
		seen[f.ID] = f.Seq
		frames = append(frames, f)
	}
}

func matchTraces(a, b []traceFrame) error {
	if len(a) != len(b) {
		return fmt.Errorf("different frame counts (Go %d, Rust %d)", len(a), len(b))
	}
	for i, x := range a {
		y := b[i]
		if x.StreamVersion != y.StreamVersion || x.Seq != y.Seq || x.Line != y.Line || x.Name != y.Name || x.From != y.From || x.Kind != y.Kind ||
			x.parent != y.parent || !slices.Equal(x.Tokens, y.Tokens) {
			return fmt.Errorf("Go and Rust disagree at frame %d (Go line %d, Rust line %d)", i+1, x.Line, y.Line)
		}
	}
	return nil
}

func wavDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return string(h.Sum(nil)), nil
}

// Streams compares receipts, timeline proposals and optional audio before
// serving a common set of routes through listen.
func Streams(goPath, rustPath string, args []string, stdout, stderr io.Writer, listen func(stage.Routes, int, io.Writer) error) (result error) {
	fs := flag.NewFlagSet("fari", flag.ContinueOnError)
	fs.SetOutput(stderr)
	store := stage.MemoryFlags(fs)
	common := []string{"-json"}
	fs.Func("input", "override default glyphs", func(v string) error {
		common = []string{"-json", "-input", v}
		return nil
	})
	port := fs.Int("port", 8080, "HTTP port on 127.0.0.1 (0 chooses an available port)")
	plan := fs.Bool("plan", false, "preview routes and memory writes on stderr without listening or committing")
	wav := fs.String("wav", "", "record source, inputs and results in a new stereo WAV file")
	stream := fs.Bool("json", false, "emit one verified receipt per line")
	text := fs.Bool("text", false, "read printable ASCII from symbol pairs")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *port < 0 || *port > 65535 {
		return errors.New("port must be in 0..65535")
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected argument")
	}

	if *stream && *text {
		return errors.New("-json and -text are mutually exclusive")
	}

	var paths [2]string
	if *wav != "" {
		dir, err := os.MkdirTemp(filepath.Dir(*wav), ".faric-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		paths = [2]string{filepath.Join(dir, "go.wav"), filepath.Join(dir, "rust.wav")}
	}

	// Prepare both routing tables without competing for a listening port.
	common = append(common, "-plan")
	var plans [2]stage.Plan
	if store.Dir != "" || store.Seat != "" {
		common = append(common, "-memory", store.Dir, "-seat", store.Seat)
	}
	var primary []byte
	var traces [2][]traceFrame
	var failures [2]error
	var wg sync.WaitGroup
	for i, path := range [2]string{goPath, rustPath} {
		wg.Add(1)
		go func(i int, path string) {
			defer wg.Done()
			cmdArgs := make([]string, len(common), len(common)+2)
			copy(cmdArgs, common)
			if *wav != "" {
				cmdArgs = append(cmdArgs, "-wav", paths[i])
			}
			cmd := exec.Command(path, cmdArgs...)
			var diag bytes.Buffer
			cmd.Stderr = &diag
			data, err := cmd.Output()
			if err == nil {
				traces[i], err = decodeTrace(data)
				if err == nil && diag.Len() != 0 {
					if store.Dir != "" {
						err = json.Unmarshal(diag.Bytes(), &plans[i])
					} else {
						err = json.Unmarshal(diag.Bytes(), &plans[i].Routes)
					}
				}
			}
			if err != nil {
				failures[i] = fmt.Errorf("%s: %w %s", [2]string{"Go", "Rust"}[i], err, strings.TrimSpace(diag.String()))
			}
			if i == 0 {
				primary = data
			}
		}(i, path)
	}
	wg.Wait()
	if err := errors.Join(failures[:]...); err != nil {
		return err
	}
	if err := matchTraces(traces[0], traces[1]); err != nil {
		return err
	}
	if plans[0].StreamVersion != plans[1].StreamVersion ||
		(store.Dir != "" && len(traces[0]) > 0 && traces[0][0].StreamVersion != plans[0].StreamVersion) {
		return errors.New("Go and Rust stream versions disagree with the timeline proposals")
	}
	if plans[0].Memory != plans[1].Memory || plans[0].Head != plans[1].Head || !slices.Equal(plans[0].Writes, plans[1].Writes) {
		return errors.New("Go and Rust timeline proposals disagree")
	}
	if !maps.Equal(plans[0].Routes, plans[1].Routes) {
		return errors.New("Go and Rust produced different HTTP routes")
	}
	if !*stream {
		var rendered bytes.Buffer
		root := ""
		for _, f := range traces[0] {
			if *text {
				if err := stage.WriteText(&rendered, f.Kind, f.Tokens); err != nil {
					return err
				}
			} else {
				fmt.Fprintf(&rendered, "%2d  %s  %-10s <%s>%s\n", f.Seq, f.From, f.Name, f.Kind, notation.Spell(f.Tokens))
			}
			root = f.Root
		}
		if !*text {
			_ = stage.WriteSummary(&rendered, len(traces[0]), root)
		}
		primary = rendered.Bytes()
	}
	if *wav != "" {
		var digests [2]string
		var wavErrs [2]error
		var wavWG sync.WaitGroup
		for i := range 2 {
			wavWG.Add(1)
			go func(i int) {
				defer wavWG.Done()
				digests[i], wavErrs[i] = wavDigest(paths[i])
			}(i)
		}
		wavWG.Wait()
		if wavErrs[0] != nil {
			return wavErrs[0]
		}
		if wavErrs[1] != nil {
			return wavErrs[1]
		}
		if digests[0] != digests[1] {
			return errors.New("Go and Rust produced different WAV audio")
		}
		// Match the temporary file's identity before publishing its link.
		info, err := os.Lstat(paths[0])
		if err != nil {
			return err
		}
		if err := os.Link(paths[0], *wav); err != nil {
			return err
		}
		defer output.RemoveOnError(*wav, info, &result)
	}
	if _, err := stdout.Write(primary); err != nil {
		return err
	}
	if err := plans[0].Publish(*store, *plan, stderr); err != nil {
		return err
	}
	if *plan || len(plans[0].Routes) == 0 {
		return nil
	}

	if *wav != "" {
		if err := os.RemoveAll(filepath.Dir(paths[0])); err != nil {
			return err
		}
	}
	if listen == nil {
		return errors.New("listener unavailable")
	}
	return listen(plans[0].Routes, *port, stderr)
}
