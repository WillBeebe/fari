package examples

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari5app/harness"
)

// The properties are kept in properties/ and added to the source here, because
// no shipping target accepts a program that contains them.
//
// TestExampleProperties runs every property on the evaluator and on each
// backend that accepts the whole program. Tools that are not installed are
// skipped; a backend that stops accepting an example is a failure. With -short
// only the evaluator runs.
func TestExampleProperties(t *testing.T) {
	const eval, golang, python, js, otp = harness.TargetEval, harness.TargetGo, harness.TargetPython, harness.TargetJS, harness.TargetOTP
	examples := map[string][]harness.TargetKind{
		"dispatch_recovery":        {eval, golang},
		"health_fold":              {eval, golang, python, js, otp},
		"job_service":              {eval, golang},
		"mater_graph_declarations": {eval, golang, python, js, otp},
		"mater_reducers":           {eval, golang, python, js, otp},
		"quorum_orch":              {eval, golang, otp},
		"retry_budget":             {eval, golang, python, js, otp},
		"word_tools":               {eval, golang},
	}
	tools := map[harness.TargetKind]string{python: "python3", js: "gjs", otp: "erlc"}
	files, err := filepath.Glob("*.fari")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(file, ".fari")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			targets, listed := examples[name]
			if !listed {
				t.Fatal("list this example's backends above")
			}
			if testing.Short() {
				targets = targets[:1]
			}
			targets = slices.DeleteFunc(slices.Clone(targets), func(target harness.TargetKind) bool {
				tool, needed := tools[target]
				if !needed {
					return false
				}
				_, err := exec.LookPath(tool)
				if err != nil {
					t.Logf("%s is not installed, so %s was not checked", tool, target)
				}
				return err != nil
			})
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			added, err := os.ReadFile(filepath.Join("properties", name+".properties"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			source = append(append(source, '\n'), added...)
			program, _, _, err := harness.CompileFariSource(file, source)
			if err != nil {
				t.Fatal(err)
			}
			if len(program.Properties) == 0 {
				t.Fatal("no properties")
			}
			for _, property := range program.Properties {
				result, err := harness.RunProperty(program, property, 1, &harness.RunOptions{Targets: targets, ToolTimeout: 2 * time.Minute})
				if err != nil {
					t.Fatalf("%s: %v", property.Name, err)
				}
				if !result.Passed || result.CasesRun == 0 {
					t.Errorf("%s: %d cases, %s", property.Name, result.CasesRun, result.Error)
				}
			}
		})
	}
}
