package modules

import (
	"fmt"
	"io/fs"
	"reflect"

	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari5"
	"github.com/WillBeebe/fari/wire/fari5/plan"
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
	report := p.Explain()
	return ConversationInterface{ABI: "fari.conversation/1", Pin: Pin{Module: id, Digest: report.InterfaceDigest}, SourceDigest: report.SourceDigest, Contract: p.Contract()}, nil
}

// LoadConversation checks the caller's pin even when the declaration cache
// hits. Recompile the host contract each time. A compatible provider may
// change implementation, so its current source digest can differ from the
// descriptor's original provenance.
func LoadConversation(root fs.FS, importer string, pin Pin, cache *core.DeclInterfaceCache) (*fari5.Program, error) {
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
	if iface.Pin != pin || !hexDigest.MatchString(iface.SourceDigest) {
		return nil, fmt.Errorf("conversation interface mismatch for %q", pin.Module)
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
	checked, err := DescribeConversation(pin.Module, p)
	if err != nil {
		return nil, err
	}
	if checked.ABI != iface.ABI || checked.Pin != pin || !reflect.DeepEqual(checked.Contract, iface.Contract) {
		return nil, fmt.Errorf("provider %q has changed conversation interface", pin.Module)
	}
	return p, nil
}
