package modules

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/bits"
	"reflect"

	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari5"
	"github.com/WillBeebe/fari/wire/fari5/plan"
	"github.com/WillBeebe/fari/wire/million8cat"
)

const (
	ConversationABIV1 = "fari.conversation/1"
	ConversationABIV2 = "fari.conversation/2"
)

// A conversation is a closed provider with a distinct ABI. It cannot be
// substituted for an imported pure function, even if its module name agrees.
type ConversationInterface struct {
	ABI string `json:"abi"`
	Pin
	SourceDigest string        `json:"source_digest"`
	Contract     plan.Contract `json:"contract"`
}

func DescribeConversation(id string, p *fari5.Program) (ConversationInterface, error) {
	if !validPath(id) || p == nil {
		return ConversationInterface{}, fmt.Errorf("invalid conversation module %q", id)
	}
	contract := p.Contract()
	abi := contract.ABI()
	if abi != ConversationABIV1 && abi != ConversationABIV2 {
		return ConversationInterface{}, fmt.Errorf("incompatible conversation ABI %q for %q", abi, id)
	}
	report := p.Explain()
	return ConversationInterface{
		ABI:          abi,
		Pin:          Pin{Module: id, Digest: report.InterfaceDigest},
		SourceDigest: report.SourceDigest,
		Contract:     contract,
	}, nil
}

// LoadConversation checks the caller's pin even when the declaration cache
// hits, dispatching verification by ABI and always recomputing and validating
// the checked descriptor. A compatible provider may change implementation, so
// its current source digest can differ from the descriptor's original provenance.
func LoadConversation(root fs.FS, importer string, pin Pin, cache *core.DeclInterfaceCache) (*fari5.Program, error) {
	if root == nil {
		return nil, fmt.Errorf("conversation module root is nil")
	}
	if !validPath(importer) {
		return nil, fmt.Errorf("invalid importer %q", importer)
	}
	if err := validateEdge(importer, pin); err != nil {
		return nil, err
	}
	l := loader{Options: Options{Root: root}}
	var iface ConversationInterface
	if err := l.readDescriptor(pin.Module, &iface); err != nil {
		return nil, err
	}
	if err := verifyConversationDescriptor(pin.Module, iface, pin); err != nil {
		return nil, err
	}
	path := pin.Module + ".fari"
	src, err := l.read(path, fari5.MaxSource)
	if err != nil {
		return nil, err
	}
	p, err := fari5.CompileCached(src, path, cache)
	if err != nil {
		return nil, err
	}
	// Always recompute and verify the checked contract/descriptor even on warm
	// DeclInterfaceCache hits so timing, lane, bound, or schema drift cannot pass.
	checked, err := DescribeConversation(pin.Module, p)
	if err != nil {
		return nil, err
	}
	if checked.ABI != iface.ABI || checked.Pin != pin || !reflect.DeepEqual(checked.Contract, iface.Contract) {
		return nil, fmt.Errorf("provider %q has changed conversation interface", pin.Module)
	}
	if err := verifyConversationDescriptor(pin.Module, checked, pin); err != nil {
		return nil, fmt.Errorf("provider %q has changed conversation interface: %w", pin.Module, err)
	}
	return p, nil
}

func verifyConversationDescriptor(module string, iface ConversationInterface, pin Pin) error {
	if iface.Pin != pin || !hexDigest.MatchString(iface.SourceDigest) {
		return fmt.Errorf("conversation interface mismatch for %q", module)
	}
	var prefix string
	switch iface.ABI {
	case ConversationABIV1:
		prefix = "fari/conversation/v1\x00"
		if iface.Contract.IsMillion8() {
			return fmt.Errorf("conversation %q declares %s with Million8 observation plan", module, iface.ABI)
		}
		if iface.Contract.Events == 0 || iface.Contract.Bytes == 0 || iface.Contract.DeadlineMS == 0 ||
			len(iface.Contract.Tracks) < 2 || len(iface.Contract.Measures) == 0 {
			return fmt.Errorf("conversation %q has incomplete %s contract", module, iface.ABI)
		}
	case ConversationABIV2:
		prefix = "fari/conversation/v2\x00"
		if err := verifyMillion8Contract(module, iface.Contract); err != nil {
			return err
		}
	default:
		return fmt.Errorf("incompatible conversation ABI %q for %q", iface.ABI, module)
	}
	if iface.Contract.ABI() != iface.ABI {
		return fmt.Errorf("conversation %q ABI %q disagrees with contract ABI %q", module, iface.ABI, iface.Contract.ABI())
	}
	data, err := json.Marshal(iface.Contract)
	if err != nil {
		return fmt.Errorf("marshal conversation contract for %q: %w", module, err)
	}
	sum := sha256.Sum256(append([]byte(prefix), data...))
	if hex.EncodeToString(sum[:]) != pin.Digest {
		return fmt.Errorf("conversation interface digest mismatch for %q", module)
	}
	return nil
}

func verifyMillion8Contract(module string, c plan.Contract) error {
	if !c.IsMillion8() || c.Observations == nil {
		return fmt.Errorf("conversation %q declares %s without Million8 observation plan", module, ConversationABIV2)
	}
	if len(c.Tracks) != 0 || len(c.Joins) != 0 || len(c.Measures) != 0 {
		return fmt.Errorf("conversation %q mixes v1 contract fields into %s", module, ConversationABIV2)
	}
	if c.Events == 0 || c.Bytes == 0 || c.DeadlineMS == 0 {
		return fmt.Errorf("conversation %q has invalid %s window bounds", module, ConversationABIV2)
	}
	obs := c.Observations
	cat, ok := million8cat.LookupCatalog(obs.Catalog)
	if !ok {
		return fmt.Errorf("conversation %q references unknown Million8 catalog %q", module, obs.Catalog)
	}
	if len(obs.Tracks) < 2 || len(obs.Tracks) > 64 || len(obs.Measures) == 0 || len(obs.Measures) > 64 {
		return fmt.Errorf("conversation %q has invalid %s track or measure count", module, ConversationABIV2)
	}

	tracks := make(map[string]plan.ObsTrack, len(obs.Tracks))
	sources := make(map[string]bool, len(obs.Tracks))
	clocks := map[string]bool{c.Clock: true}
	var totalEvents, totalPackedBytes uint64
	for _, t := range obs.Tracks {
		if t.ID == "" || t.Source == "" || t.Clock == "" || t.Count == 0 || t.Count > 4096 {
			return fmt.Errorf("conversation %q track %q has invalid identity or count", module, t.ID)
		}
		if _, dup := tracks[t.ID]; dup || sources[t.Source] {
			return fmt.Errorf("conversation %q has duplicate track %q or source %q", module, t.ID, t.Source)
		}
		s, sok := cat.Schemas[t.Schema]
		if !sok {
			return fmt.Errorf("conversation %q track %q references unknown schema %q", module, t.ID, t.Schema)
		}
		if t.SchemaDigest != s.SchemaDigest || t.Domain != s.Domain || t.Timing != string(s.Timing) || t.LookaheadFrames != s.LookaheadFrames {
			return fmt.Errorf("conversation %q track %q drifts from schema %q metadata", module, t.ID, t.Schema)
		}
		if s.TextSchema {
			if t.MaxBytes == 0 || t.MaxBytes > uint64(million8cat.MaxTextWindowTokens) {
				return fmt.Errorf("conversation %q track %q text max_bytes %d out of range", module, t.ID, t.MaxBytes)
			}
			wantWords, err := million8cat.PaddedWindowWords(int(t.MaxBytes))
			if err != nil || t.MinWords != 1 || t.MaxWords != wantWords {
				return fmt.Errorf("conversation %q track %q text word bounds %d..%d invalid for max_bytes %d", module, t.ID, t.MinWords, t.MaxWords, t.MaxBytes)
			}
		} else if t.MaxBytes != 0 || t.MinWords != s.MinWords || t.MaxWords != s.MaxWords {
			return fmt.Errorf("conversation %q track %q word bounds %d..%d invalid for schema %q", module, t.ID, t.MinWords, t.MaxWords, t.Schema)
		}

		nextEvents, c1 := bits.Add64(totalEvents, t.Count, 0)
		hi1, perObs := bits.Mul64(uint64(million8cat.WordBytes), uint64(t.MaxWords))
		hi2, trackBytes := bits.Mul64(perObs, t.Count)
		nextBytes, c2 := bits.Add64(totalPackedBytes, trackBytes, 0)
		if c1 != 0 || hi1 != 0 || hi2 != 0 || c2 != 0 {
			return fmt.Errorf("conversation %q track %q budget overflow", module, t.ID)
		}
		totalEvents = nextEvents
		totalPackedBytes = nextBytes
		tracks[t.ID] = t
		sources[t.Source] = true
		clocks[t.Clock] = true
	}
	if totalEvents > c.Events || totalPackedBytes > c.Bytes {
		return fmt.Errorf("conversation %q observation tracks exceed window budget (%d events, %d packed bytes)", module, totalEvents, totalPackedBytes)
	}

	mapped := make(map[string]bool, len(c.Mappings))
	for _, mp := range c.Mappings {
		if mp.Clock == "" || mp.Clock == c.Clock || !clocks[mp.Clock] || mapped[mp.Clock] || mp.MaxErrorMS > c.DeadlineMS {
			return fmt.Errorf("conversation %q has invalid clock mapping for %q", module, mp.Clock)
		}
		mapped[mp.Clock] = true
	}
	for _, t := range obs.Tracks {
		if t.Clock != c.Clock && !mapped[t.Clock] {
			return fmt.Errorf("conversation %q track %q missing mapping from %q to %q", module, t.ID, t.Clock, c.Clock)
		}
	}

	joined := make(map[string]bool, len(obs.Joins)*2)
	for _, j := range obs.Joins {
		if j.Left == "" || j.Right == "" || j.Left == j.Right || joined[j.Left] || joined[j.Right] {
			return fmt.Errorf("conversation %q has invalid or overlapping join (%q, %q)", module, j.Left, j.Right)
		}
		left, lok := tracks[j.Left]
		right, rok := tracks[j.Right]
		if !lok || !rok || left.Count == 0 || left.Count != right.Count || left.Count > 64 {
			return fmt.Errorf("conversation %q join (%q, %q) count mismatch", module, j.Left, j.Right)
		}
		switch j.Kind {
		case "unique":
		case "parent":
			if !million8cat.ValidParentJoin(left.Schema, right.Schema) {
				return fmt.Errorf("conversation %q invalid parent join %s -> %s", module, left.Schema, right.Schema)
			}
		default:
			return fmt.Errorf("conversation %q invalid join kind %q", module, j.Kind)
		}
		joined[j.Left] = true
		joined[j.Right] = true
	}

	seenMeasures := make(map[string]bool, len(obs.Measures))
	usedTracks := make(map[string]bool, len(obs.Measures))
	for _, m := range obs.Measures {
		if m.Name == "" || seenMeasures[m.Name] {
			return fmt.Errorf("conversation %q has invalid or duplicate measure %q", module, m.Name)
		}
		seenMeasures[m.Name] = true
		t, tok := tracks[m.Track]
		if !tok {
			return fmt.Errorf("conversation %q measure %q references unknown track %q", module, m.Name, m.Track)
		}
		s := cat.Schemas[t.Schema]
		if m.Index >= t.Count {
			return fmt.Errorf("conversation %q measure %q index %d outside track count %d", module, m.Name, m.Index, t.Count)
		}
		usedTracks[t.ID] = true
		switch m.Op {
		case "text":
			if (t.Schema != million8cat.SchemaDialogueBytes1 && t.Schema != million8cat.SchemaCaptionsBytes1) ||
				m.ResultKind != string(million8cat.ResultText) || m.Unit != "utf8" || m.MaxBytes != t.MaxBytes ||
				m.WordIndex != 0 || m.Lane != 0 || m.FlatID != 0 || m.Component != 0 || m.Band != 0 ||
				m.TileX != 0 || m.TileY != 0 || m.Lower != 0 || m.Upper != 0 || m.Field != "" {
				return fmt.Errorf("conversation %q text measure %q mismatches schema %q", module, m.Name, t.Schema)
			}
		case "route_text":
			if t.Schema != million8cat.SchemaRoutingBytes1 ||
				m.ResultKind != string(million8cat.ResultText) || m.Unit != "utf8" || m.MaxBytes != t.MaxBytes ||
				m.WordIndex != 0 || m.Lane != 0 || m.FlatID != 0 || m.Component != 0 || m.Band != 0 ||
				m.TileX != 0 || m.TileY != 0 || m.Lower != 0 || m.Upper != 0 || m.Field != "" {
				return fmt.Errorf("conversation %q route_text measure %q mismatches schema %q", module, m.Name, t.Schema)
			}
		case "band_bin":
			if s.Family != "spectral" || s.BandCount != 24 || s.MinWords != 1 || s.MaxWords != 1 {
				return fmt.Errorf("conversation %q band_bin measure %q invalid schema %q", module, m.Name, t.Schema)
			}
			wantLane, _, err := million8cat.ResolveBandBin(s, m.Band)
			if err != nil || m.Lane != wantLane || m.Component != int(m.Band%3) ||
				m.WordIndex != 0 || m.FlatID != 0 || m.TileX != 0 || m.TileY != 0 || m.Field != "" ||
				m.ResultKind != string(million8cat.ResultBandBin) || m.Unit != string(million8cat.ResultBandBin) ||
				m.Lower != 0 || m.Upper != 99 || m.MaxBytes != 0 {
				return fmt.Errorf("conversation %q band_bin measure %q has drifted lane/bounds", module, m.Name)
			}
		case "feature":
			if !s.FixedWords || s.MinWords != 1 || s.MaxWords != 1 {
				return fmt.Errorf("conversation %q feature measure %q invalid schema %q", module, m.Name, t.Schema)
			}
			wantLane, fspec, err := million8cat.ResolveFeature(s, m.Field)
			if err != nil || m.Lane != wantLane || m.WordIndex != 0 || m.FlatID != 0 || m.Component != 0 ||
				m.Band != 0 || m.TileX != 0 || m.TileY != 0 ||
				m.ResultKind != string(million8cat.ResultLevelCode) || m.Unit != fspec.Unit ||
				m.Lower != fspec.Lower || m.Upper != fspec.Upper || m.MaxBytes != 0 {
				return fmt.Errorf("conversation %q feature measure %q has drifted lane/unit/bounds", module, m.Name)
			}
		case "tile":
			if s.Family != "tiles" || s.GridCols != 16 || s.GridRows != 9 {
				return fmt.Errorf("conversation %q tile measure %q invalid schema %q", module, m.Name, t.Schema)
			}
			wantWord, wantLane, wantFlat, fspec, err := million8cat.ResolveTile(s, m.TileX, m.TileY, m.Field)
			if err != nil || m.WordIndex != wantWord || m.Lane != wantLane || m.FlatID != wantFlat ||
				m.Component != 0 || m.Band != 0 ||
				m.ResultKind != string(million8cat.ResultLevelCode) || m.Unit != fspec.Unit ||
				m.Lower != fspec.Lower || m.Upper != fspec.Upper || m.MaxBytes != 0 {
				return fmt.Errorf("conversation %q tile measure %q has drifted offset/lane/bounds", module, m.Name)
			}
		default:
			return fmt.Errorf("conversation %q has unsupported measure op %q", module, m.Op)
		}
	}
	for _, t := range obs.Tracks {
		if !usedTracks[t.ID] && !joined[t.ID] {
			return fmt.Errorf("conversation %q track %q has no measurement or join", module, t.ID)
		}
	}
	return nil
}
