package file

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func TestModuleNoForbiddenImportsOrSubprocesses(t *testing.T) {
	forbiddenPrefixes := []string{
		"os/exec",
		"github.com/WillBeebe/fari/wire",
		"github.com/WillBeebe/comlink",
		"github.com/WillBeebe/nectere",
		"github.com/WillBeebe/speculum",
		"github.com/WillBeebe/cogitamus",
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		af, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range af.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbiddenPrefixes {
				if path == bad || strings.HasPrefix(path, bad+"/") {
					t.Errorf("%s imports forbidden package %q", p, path)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk module imports: %v", err)
	}
}
