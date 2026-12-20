"""Run the platform's native release checks and reject missing or skipped tests."""

import argparse
import json
import os
import subprocess
from pathlib import Path


WIRE = Path(__file__).resolve().parents[1] / "wire"


def check(package, *required, pattern=None, **env):
    # Go exits successfully for an empty selection or a skipped test. A parent
    # can also pass when one of its native compile-and-run subtests skips.
    if pattern is None:
        parents = sorted({name.split("/")[0] for name in required})
        pattern = "^(" + "|".join(parents) + ")$"
    cmd = ["go", "test", "-mod=readonly", "-count=1", "-json", "-run", pattern, package]
    missing = set(required)
    skipped = []
    with subprocess.Popen(
        cmd, cwd=WIRE, env={**os.environ, "GOWORK": "off", **env},
        stdout=subprocess.PIPE, text=True,
    ) as proc:
        for line in proc.stdout:
            event = json.loads(line)
            if "Output" in event:
                print(event["Output"], end="", flush=True)
            if event["Action"] == "pass":
                missing.discard(event.get("Test"))
            elif event["Action"] == "skip":
                skipped.append(event.get("Test", package))
    if proc.returncode:
        raise SystemExit(proc.returncode)
    if missing or skipped:
        raise SystemExit(f"{package} missing passes {sorted(missing)}, skipped {skipped}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("platform", choices=["linux", "macos"])
    platform = parser.parse_args().platform
    if platform == "linux":
        check("./cmd/faric", "TestDualFari3FromAudio")
        js = "TestEmitJSSurfaceV3AllElementsEventsAndGoHTMLParity"
        check("./fari4/codegen", "TestGuideBundleParity3700", js, js + "/gjs", js + "/node")
        check("./fari4/conformance", "TestNectereGuideBundleParity")
        gofmt = "TestFari2GofmtCanonicality"
        check("./compiler", gofmt, gofmt + "/example_lib_hedge_host.fari",
              gofmt + "/example_lib_hedge_scripted.fari")
        # Run the timed round in isolation, without race instrumentation.
        check(
            "./actor", "TestMeshV1TenThousandActorBar",
            "TestExecuteV1TenThousandMemberChoirWAV", FARI_SCALE_TEST="1",
        )
    else:
        check("./cmd/faric", "TestSwiftEndToEndLibrarySurfaceMenuAndStylesheet")
        check("./fari4/stylesheet", "TestCompileSwiftCompilesWithSwiftUI")
        guide = "TestSwiftLibraryGuideCompileRunAndInterpParity"
        check(
            "./fari4/codegen", guide, guide + "/top_level", guide + "/namespaced",
            "TestSwiftLibraryPureExpressionsAndInterpParity",
            "TestSwiftLibraryGenericsVerdictAndKeywordEscaping",
            "TestSwiftSurfaceNoticeCompileAndRun",
            "TestSwiftSurfaceMarkAndToggleMachines",
            "TestSwiftSurfaceSelectionParityAndBoundaryRejections",
            "TestSwiftSurfaceTaskStepsFullContract",
            "TestSwiftSurfaceMenuAppKitAndSwiftUI",
            pattern="^TestSwift(Library|Surface)",
        )


if __name__ == "__main__":
    main()
