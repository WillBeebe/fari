package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/cmd/faricheck/internal/editionw5"
	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

func TestEditionPolicyLiveRepo(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := checkEditions(repoRoot, &out); err != nil {
		t.Fatalf("live repo edition policy failed: %v", err)
	}
	got := out.String()
	for _, want := range []string{"faricheck editions: OK", "fari5=", "exceptions=", "editionw5@" + editionw5.FariSourceDigest[:12]} {
		if !strings.Contains(got, want) {
			t.Fatalf("unexpected summary %q (missing %q)", got, want)
		}
	}
}

func TestEditionW5SourceToGeneratedProvenance(t *testing.T) {
	srcPath := filepath.Join("internal", "editionw5", "editionw5.fari")
	genPath := filepath.Join("internal", "editionw5", "editionw5_gen.go")

	src, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read %s: %v", srcPath, err)
	}
	sum := sha256.Sum256(src)
	gotDigest := hex.EncodeToString(sum[:])
	if gotDigest != editionw5.FariSourceDigest {
		t.Fatalf("editionw5.FariSourceDigest = %s, want %s", editionw5.FariSourceDigest, gotDigest)
	}

	comp, diags := frontend.Compile(srcPath, src)
	if diags.HasErrors() || comp == nil || comp.Program == nil {
		t.Fatalf("compile %s: %s", srcPath, diags.Error())
	}
	emitted, err := emitgo.Emit(comp.Program, emitgo.Options{
		Package: "editionw5",
		Target:  caps.TargetGoLib,
	})
	if err != nil {
		t.Fatalf("emitgo %s: %v", srcPath, err)
	}
	checkedIn, err := os.ReadFile(genPath)
	if err != nil {
		t.Fatalf("read %s: %v", genPath, err)
	}
	if !bytes.Equal(emitted.Code, checkedIn) {
		t.Fatalf("checked-in %s drifted from %s (re-run faric app -experimental-app -profile go -target go_lib -package editionw5)", genPath, srcPath)
	}
}

func TestEditionW5ModuleTagMatrix(t *testing.T) {
	cases := []struct {
		name       string
		hasSuffix  bool
		suffixMaj  int32
		tagMaj     int32
		historical bool
		want       string
	}{
		{"wire_v0_valid", false, 0, 0, false, "TagValid"},
		{"wire_v1_valid", false, 0, 1, false, "TagValid"},
		{"wire_v5_historical_archived", false, 0, 5, true, "TagHistoricalNonSIV"},
		{"wire_v5_new_rejected", false, 0, 5, false, "TagInvalidSIV"},
		{"wire_v2_new_rejected", false, 0, 2, false, "TagInvalidSIV"},
		{"suffixed_v5_matching_valid", true, 5, 5, false, "TagValid"},
		{"suffixed_v5_mismatch_rejected", true, 5, 4, false, "TagInvalidSIV"},
		{"negative_major_rejected", false, 0, -1, false, "TagInvalidSIV"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := editionw5.TryEvaluateModuleTag(tc.hasSuffix, tc.suffixMaj, tc.tagMaj, tc.historical)
			if err != nil {
				t.Fatalf("unexpected trap: %v", err)
			}
			if got.Tag != tc.want {
				t.Fatalf("got %s, want %s", got.Tag, tc.want)
			}
		})
	}
}

func writeSyntheticEditionRepo(t *testing.T, inv editionInventory, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	invPath := filepath.Join(root, filepath.FromSlash(editionInventoryRelPath))
	if err := os.MkdirAll(filepath.Dir(invPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(invPath, raw, 0644); err != nil {
		t.Fatal(err)
	}
	return root
}

func baseSyntheticInventory() editionInventory {
	return editionInventory{
		Schema:         "fari.edition-inventory/1",
		DefaultEdition: 5,
		PolicySummary:  "test policy",
		ModuleVersioning: moduleVersioning{
			ProductReleaseLine: "v5.x",
			PublishedProducts:  []string{"v5.2.0"},
			Modules: []moduleSpec{
				{
					Path:           "github.com/WillBeebe/fari/wire",
					Dir:            "wire",
					Status:         "active",
					MajorSuffix:    "",
					ReleaseLine:    "wire/v0.x.y",
					NextUnusedTag:  "wire/v0.1.0",
					ProductMapping: "v5.x -> wire/v0.x.y",
					HistoricalNonSIVTags: []historicalTag{
						{Tag: "wire/v5.2.0", Commit: "598c5406e254139014807bfbed39c14a1b48dea0", Note: "archived"},
					},
				},
			},
			WireSchemas: []string{"fari/stream/v0", "fari/stream/v1", "fari/file/v1"},
		},
		Exceptions: []editionException{
			{
				Path:         "site/theme.fari",
				Edition:      4,
				Category:     "fari4_stylesheet",
				Owner:        "fari-site-and-css",
				Reason:       "Fari 4 CSS stylesheet",
				ExitCriteria: "Fari 5 CSS parity",
			},
		},
	}
}

func TestEditionPolicyRejectsViolations(t *testing.T) {
	baseFiles := map[string]string{
		"wire/go.mod":         "module github.com/WillBeebe/fari/wire\n\ngo 1.26.0\n",
		"wire/policy/ok.fari": "fari 5\nexport application ok\n",
		"site/theme.fari":     "fari 4\nexport stylesheet theme\n",
	}

	t.Run("baseline_valid", func(t *testing.T) {
		root := writeSyntheticEditionRepo(t, baseSyntheticInventory(), baseFiles)
		var out bytes.Buffer
		if err := checkEditions(root, &out); err != nil {
			t.Fatalf("expected valid synthetic repo, got %v", err)
		}
	})

	cases := []struct {
		name      string
		mutateInv func(*editionInventory)
		extraFile map[string]string
		wantErr   string
	}{
		{
			name:      "new_undocumented_fari4_policy",
			extraFile: map[string]string{"wire/internal/newpol/policy.fari": "fari 4\nexport refrain ok() -> Int ! {}\n"},
			wantErr:   "MissingException",
		},
		{
			name:      "new_undocumented_fari2_file",
			extraFile: map[string]string{"examples/new.fari": "fari 2\ninput x 1\n"},
			wantErr:   "MissingException",
		},
		{
			name: "missing_owner",
			mutateInv: func(inv *editionInventory) {
				inv.Exceptions[0].Owner = ""
			},
			wantErr: "InvalidExceptionMetadata",
		},
		{
			name: "missing_reason",
			mutateInv: func(inv *editionInventory) {
				inv.Exceptions[0].Reason = "   "
			},
			wantErr: "InvalidExceptionMetadata",
		},
		{
			name: "missing_exit_criteria",
			mutateInv: func(inv *editionInventory) {
				inv.Exceptions[0].ExitCriteria = ""
			},
			wantErr: "missing exit_criteria",
		},
		{
			name: "edition_mismatch",
			mutateInv: func(inv *editionInventory) {
				inv.Exceptions[0].Edition = 2
			},
			wantErr: "ExceptionEditionMismatch",
		},
		{
			name: "stylesheet_category_without_export_stylesheet",
			extraFile: map[string]string{
				"site/theme.fari": "fari 4\nexport refrain not_css() -> Int ! {}\n",
			},
			wantErr: "StylesheetDeclarationMismatch",
		},
		{
			name: "stale_exception_on_fari5_file",
			mutateInv: func(inv *editionInventory) {
				inv.Exceptions = append(inv.Exceptions, editionException{
					Path:         "wire/policy/ok.fari",
					Edition:      5,
					Category:     "pinned_selfhost_policy",
					Owner:        "owner",
					Reason:       "old",
					ExitCriteria: "done",
				})
			},
			wantErr: "StaleException",
		},
		{
			name: "orphan_exception_missing_file",
			mutateInv: func(inv *editionInventory) {
				inv.Exceptions = append(inv.Exceptions, editionException{
					Path:         "site/deleted.fari",
					Edition:      4,
					Category:     "fari4_stylesheet",
					Owner:        "fari-site-and-css",
					Reason:       "deleted",
					ExitCriteria: "remove",
				})
			},
			wantErr: "orphan exception",
		},
		{
			name: "invalid_siv_next_tag_wire_v5",
			mutateInv: func(inv *editionInventory) {
				inv.ModuleVersioning.Modules[0].NextUnusedTag = "wire/v5.3.0"
			},
			wantErr: "TagInvalidSIV",
		},
		{
			name: "unexpected_go_mod_v5_suffix_drift",
			extraFile: map[string]string{
				"wire/go.mod": "module github.com/WillBeebe/fari/wire/v5\n\ngo 1.26.0\n",
			},
			wantErr: `wire/go.mod declares "github.com/WillBeebe/fari/wire/v5"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inv := baseSyntheticInventory()
			if tc.mutateInv != nil {
				tc.mutateInv(&inv)
			}
			files := make(map[string]string, len(baseFiles)+len(tc.extraFile))
			for k, v := range baseFiles {
				files[k] = v
			}
			for k, v := range tc.extraFile {
				files[k] = v
			}
			root := writeSyntheticEditionRepo(t, inv, files)
			var out bytes.Buffer
			err := checkEditions(root, &out)
			if err == nil {
				t.Fatalf("expected failure containing %q, got nil (out=%s)", tc.wantErr, out.String())
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got error %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}
