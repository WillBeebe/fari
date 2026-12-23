package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMillion8SuitesPolicy(t *testing.T) {
	if len(million8Suites) == 0 || len(million8VetPkgs) == 0 {
		t.Fatalf("million8Suites / million8VetPkgs must not be empty")
	}
	// Item H media gate must remain populated cleanly.
	if len(mediaSuites) == 0 {
		t.Fatalf("mediaSuites must remain preserved")
	}

	for _, pkg := range million8VetPkgs {
		if strings.Contains(pkg, "selfhost") {
			t.Fatalf("forbidden selfhost package in million8VetPkgs: %q", pkg)
		}
	}

	byPkg := make(map[string]suite, len(million8Suites))
	for _, s := range million8Suites {
		if strings.Contains(s.pkg, "selfhost") {
			t.Fatalf("forbidden selfhost package in million8Suites: %q", s.pkg)
		}
		if len(s.required) == 0 {
			t.Fatalf("suite %q must require at least one concrete test", s.pkg)
		}
		byPkg[s.pkg] = s
	}

	for _, pkg := range []string{
		"./million8cat",
		"./fari5",
		"./fari5/runtime",
		"./fari4/modules",
		"./fari5app/ir",
		"./fari5app/frontend",
		"./fari5app/caps",
		"./fari5app/eval",
		"./fari5app/emitgo",
		"./fari5app/emitjs",
		"./fari5app/emitpy",
		"./fari5app/emitotp",
		"./cmd/faric",
	} {
		if _, ok := byPkg[pkg]; !ok {
			t.Fatalf("missing Million8 suite %q", pkg)
		}
	}

	for _, racePkg := range []string{"./million8cat", "./fari5/runtime", "./fari4/modules"} {
		if !byPkg[racePkg].race {
			t.Fatalf("suite %q must run with -race", racePkg)
		}
	}

	faricSuite := byPkg["./cmd/faric"]
	for _, req := range []string{"TestMillion8ConversationCLI", "TestMillion8WordToolsAppCLI", "TestOfflineDecisionCompiler"} {
		if !slices.Contains(faricSuite.required, req) {
			t.Fatalf("./cmd/faric suite missing required test %q", req)
		}
	}
}

func TestMillion8SuiteRunnerAndFailClosed(t *testing.T) {
	wireDir := filepath.Join("..", "..")
	var out bytes.Buffer
	if err := runMediaSuites(wireDir, &out, []suite{million8Suites[0]}, []string{"./million8cat"}); err != nil {
		t.Fatalf("million8cat suite failed: %v\n%s", err, out.String())
	}

	// Missing required test must fail closed even if test command exits 0.
	bad := suite{
		pkg:      "./million8cat",
		pattern:  "TestConstantsAndByteCodecPin",
		required: []string{"TestConstantsAndByteCodecPin", "TestMissingMillion8Sentinel"},
	}
	var failOut bytes.Buffer
	if err := runMediaSuites(wireDir, &failOut, []suite{bad}, nil); err == nil {
		t.Fatalf("expected runMediaSuites to fail closed when required test did not pass")
	}
}
