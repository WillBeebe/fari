package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the real output of go test. The parent TestPartial passes.
func TestNativeGate(t *testing.T) {
	dir := t.TempDir()
	for name, src := range map[string]string{
		"go.mod": "module example.org/probe\n\ngo 1.26.0\n",
		"probe_test.go": `package probe
import "testing"
func TestPresent(t *testing.T) { t.Run("ok", func(t *testing.T) {}) }
func TestPartial(t *testing.T) { t.Run("absent", func(t *testing.T) { t.Skip() }) }
func TestBroken(t *testing.T)  { t.Fail() }
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, problem string }{
		{"TestPresent/ok", ""},
		{"TestMissing", "missing passes [TestMissing]"},
		{"TestPresent/missing", "missing passes [TestPresent/missing]"},
		{"TestPartial", "skipped [TestPartial/absent]"},
		{"TestBroken", "failed [TestBroken"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log bytes.Buffer
			err := (suite{pkg: ".", required: []string{tc.name}}).run(dir, &log)
			if tc.problem == "" {
				if err != nil || !strings.Contains(log.String(), "--- PASS: "+tc.name) {
					t.Fatalf("err=%v, log=%s", err, log.String())
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.problem) {
				t.Fatalf("want %q, got %v\n%s", tc.problem, err, log.String())
			}
		})
	}
}

func TestInvalidStream(t *testing.T) {
	const passed = `{"Action":"pass","Test":"TestX"}`
	const done = `{"Action":"pass","Package":"example.org/probe"}`
	for _, input := range []string{"", passed, passed + `{"Action":`, passed + done + "{}", passed + done + "null", done} {
		if err := checkEvents(strings.NewReader(input), io.Discard, []string{"TestX"}); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

func TestDifferentialOptions(t *testing.T) {
	defaults, err := parseOptions(func(string) string { return "" })
	if err != nil || defaults != (options{"v2", "1", "16"}) {
		t.Fatal(defaults, err)
	}
	for _, tc := range []struct {
		key, value string
		valid      bool
	}{
		{"GENERATOR", "v1", true}, {"GENERATOR", "latest", false},
		{"SEED", "0", true}, {"SEED", "01", false}, {"SEED", "-1", false}, {"SEED", "18446744073709551615", true}, {"SEED", "18446744073709551616", false},
		{"BUDGET", "2147483647", true}, {"BUDGET", "2147483648", false}, {"BUDGET", "0", false}, {"BUDGET", "01", false}, {"BUDGET", "+1", false},
	} {
		_, err := parseOptions(func(k string) string {
			if k == "FARI_DIFF_"+tc.key {
				return tc.value
			}
			return ""
		})
		if (err == nil) != tc.valid {
			t.Errorf("%s=%s err=%v", tc.key, tc.value, err)
		}
	}
}

func TestFreshWitnessDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "run")
	if _, err := freshDir(path + string(filepath.Separator)); err != nil {
		t.Fatal(err)
	}
	if _, err := freshDir(path); err == nil {
		t.Fatal("reused a previous run directory")
	}
}
