package modules

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari5"
)

func TestConversationPinsAndCache(t *testing.T) {
	const id = "example.org/media/caption"
	src, err := os.ReadFile("../../../examples/fari5/caption.fari")
	if err != nil {
		t.Fatal(err)
	}
	p, err := fari5.Compile(src, id+".fari")
	if err != nil {
		t.Fatal(err)
	}
	iface, err := DescribeConversation(id, p)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(iface)
	if err != nil {
		t.Fatal(err)
	}
	root := fstest.MapFS{id + ".json": {Data: data}, id + ".fari": {Data: src}}
	cache := core.NewDeclInterfaceCache()
	load := func() (*fari5.Program, error) { return LoadConversation(root, "example.org/client", iface.Pin, cache) }
	for range 2 {
		got, err := load()
		if err != nil || !reflect.DeepEqual(got.Explain(), p.Explain()) {
			t.Fatal("cold/warm mismatch", err)
		}
	}
	if cache.Stats().Hits == 0 {
		t.Fatal("missed warm cache")
	}
	for _, edit := range []struct {
		from, to string
		stable   bool
	}{
		{"One signed", "One verified", true}, {"128", "129", true},
		{"bytes 1024", "bytes 2048", false}, {"preview answer", "record reader\n    preview answer", false}, {"error 0", "error 1", false},
	} {
		code := bytes.Replace(src, []byte(edit.from), []byte(edit.to), 1)
		root[id+".fari"].Data = code
		got, err := load()
		if edit.stable {
			if err != nil || got.Explain().SourceDigest == iface.SourceDigest {
				t.Fatal(edit, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "changed conversation interface") {
			t.Fatal(edit, err)
		}
	}
	for _, bad := range []string{"missing", "cue"} {
		code := bytes.Replace(src, []byte("level >="), []byte(bad+" >="), 1)
		root[id+".fari"].Data = code
		_, cold := fari5.Compile(code, id+".fari")
		_, warm := load()
		if cold == nil || warm == nil || warm.Error() != cold.Error() {
			t.Fatal(cold, warm)
		}
	}
	root[id+".fari"].Data = src
	root[id+".json"].Data = bytes.Replace(data, []byte("reader"), []byte("public"), 1)
	if _, err := load(); err == nil {
		t.Fatal("accepted modified descriptor")
	}
}
