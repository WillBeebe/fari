package main

import (
	"fmt"
	"io"
	"os"
)

var mediaSuites = []suite{
	{
		// Keep the CLI suite first so gate tests can validate missing/renamed/skipped
		// CLI coverage without duplicating every downstream media package.
		pkg:      "./cmd/faric",
		required: []string{"TestMediaOffline", "TestMediaRejected", "TestOfflineDecisionCompiler"},
	},
	{
		pkg:  "./million",
		race: true,
		required: []string{
			"TestAllBandIDs",
			"TestBandVectors",
			"TestVectors",
			"TestAllIDsInEachLane",
			"TestReject",
			"TestSignedV1",
		},
	},
	{
		pkg:  "./spectral",
		race: true,
		required: []string{
			"TestSchemaPin",
			"TestSegmentBoundary",
			"TestSegmentInvalidSetup",
			"TestSegmentSenderErrorsAreTerminal",
			"TestSegmentRejectsAndRetires",
			"TestSegmentCopiesAndClose",
			"TestSegmentConcurrentDuplicate",
		},
	},
	{
		pkg:  "./picture",
		race: true,
		required: []string{
			"TestSchemaPin",
			"TestFrameRotation",
			"TestIncompleteFrameCannotEscape",
			"TestRejectSignedFrame",
			"TestInvalidTileRetiresSender",
			"TestConcurrentFrameDelivery",
		},
	},
}

func media(out io.Writer) error {
	return runMediaSuites(".", out, mediaSuites, []string{
		"./million",
		"./internal/mediasegment",
		"./spectral",
		"./picture",
	})
}

func runMediaSuites(dir string, out io.Writer, suites []suite, vetPkgs []string) error {
	for _, s := range suites {
		if err := s.run(dir, out); err != nil {
			return err
		}
	}
	if len(vetPkgs) > 0 {
		args := append([]string{"vet", "-mod=readonly"}, vetPkgs...)
		cmd := goCommand(args...)
		cmd.Dir = dir
		cmd.Stdout = out
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("go vet %v: %w", vetPkgs, err)
		}
	}
	return nil
}
