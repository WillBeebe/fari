package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/surface"
)

func swiftSurfReadFixture(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("read fixture %s: %v", rel, err)
	}
	return b
}

func swiftSurfExtractGoConst(t *testing.T, goSrc []byte, name string) string {
	t.Helper()
	re := regexp.MustCompile(`const ` + regexp.QuoteMeta(name) + ` = "([^"]*)"`)
	m := re.FindSubmatch(goSrc)
	if m == nil {
		t.Fatalf("missing Go const %s", name)
	}
	return string(m[1])
}

func swiftSurfExtractSwiftConst(t *testing.T, swiftSrc []byte, name string) string {
	t.Helper()
	re := regexp.MustCompile(`public static let ` + regexp.QuoteMeta(name) + `: Swift\.String = "([^"]*)"`)
	m := re.FindSubmatch(swiftSrc)
	if m == nil {
		t.Fatalf("missing Swift const %s", name)
	}
	return string(m[1])
}

func swiftSurfRunSwift(t *testing.T, generatedSwift []byte, harnessSwift string) string {
	t.Helper()
	if _, err := exec.LookPath("swiftc"); err != nil {
		t.Fatalf("Swift 6 is required for native surface tests: %v", err)
	}
	dir := t.TempDir()
	genFile := filepath.Join(dir, "Surface.swift")
	mainFile := filepath.Join(dir, "main.swift")
	binFile := filepath.Join(dir, "surface_test_bin")
	if err := os.WriteFile(genFile, generatedSwift, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainFile, []byte(harnessSwift), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{
		"-swift-version", "6",
		"-module-cache-path", filepath.Join(dir, "modules"),
		"-warnings-as-errors",
	}
	if runtime.GOOS == "darwin" {
		args = append(args, "-framework", "Foundation", "-framework", "Combine", "-framework", "AppKit", "-framework", "SwiftUI")
	}
	args = append(args, "-o", binFile, genFile, mainFile)
	cmd := exec.Command("swiftc", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("swiftc failed: %v\n--- swiftc output ---\n%s\n--- generated swift (head) ---\n%s", err, out, swiftSurfSnippet(generatedSwift))
	}
	runCmd := exec.Command(binFile)
	out, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("compiled Swift binary failed: %v\n--- output ---\n%s", err, out)
	}
	return string(out)
}

func swiftSurfSnippet(b []byte) string {
	lines := strings.Split(string(b), "\n")
	if len(lines) <= 120 {
		return string(b)
	}
	return strings.Join(lines[:120], "\n") + "\n... (truncated)"
}

func TestSwiftSurfaceContractParityAndDeterminism(t *testing.T) {
	fixtures := []struct {
		name      string
		path      string
		defaultNS string
	}{
		{"notice", "../../cmd/faric/testdata/notice.fari", "Notice"},
		{"mark", "../../cmd/faric/testdata/mark.fari", "Item"},
		{"toggle", "../../cmd/faric/testdata/toggle.fari", "Toggle"},
		{"selection", "../surface/testdata/selection.fari", "Task"},
		{"task_steps", "../surface/testdata/task_steps.fari", "TaskSteps"},
	}

	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			src := swiftSurfReadFixture(t, fx.path)
			goCode, err := EmitGoHTML(src, "view")
			if err != nil {
				t.Fatalf("EmitGoHTML(%s): %v", fx.name, err)
			}
			sw1, err := EmitSwiftSurface(src, "")
			if err != nil {
				t.Fatalf("EmitSwiftSurface(%s, default): %v", fx.name, err)
			}
			sw2, err := EmitSwiftSurface(src, "")
			if err != nil {
				t.Fatalf("EmitSwiftSurface(%s, repeat): %v", fx.name, err)
			}
			if !bytes.Equal(sw1, sw2) {
				t.Fatalf("EmitSwiftSurface(%s) is non-deterministic", fx.name)
			}
			wantHeader := fmt.Sprintf("public enum %s: Sendable {", fx.defaultNS)
			if !strings.Contains(string(sw1), wantHeader) {
				t.Fatalf("expected namespace header %q in %s", wantHeader, fx.name)
			}
			if got := swiftSurfExtractSwiftConst(t, sw1, "fariTarget"); got != "swift" {
				t.Fatalf("fariTarget = %q, want swift", got)
			}
			if got, want := swiftSurfExtractSwiftConst(t, sw1, "fariABI"), swiftSurfExtractGoConst(t, goCode, "FariABI"); got != want {
				t.Fatalf("fariABI = %q, want %q", got, want)
			}
			if got, want := swiftSurfExtractSwiftConst(t, sw1, "fariProfile"), swiftSurfExtractGoConst(t, goCode, "FariProfile"); got != want {
				t.Fatalf("fariProfile = %q, want %q", got, want)
			}
			if got, want := swiftSurfExtractSwiftConst(t, sw1, "fariContractSHA256"), swiftSurfExtractGoConst(t, goCode, "FariContractSHA256"); got != want {
				t.Fatalf("fariContractSHA256 = %q, Go FariContractSHA256 = %q", got, want)
			}
			if got, want := swiftSurfExtractSwiftConst(t, sw1, "sourceSHA256"), swiftSurfExtractGoConst(t, goCode, "SourceSHA256"); got != want {
				t.Fatalf("sourceSHA256 = %q, Go SourceSHA256 = %q", got, want)
			}
			// Explicit custom namespace also compiles and preserves identical contract digest.
			swCustom, err := EmitSwiftSurface(src, "CustomNS")
			if err != nil {
				t.Fatalf("EmitSwiftSurface(%s, CustomNS): %v", fx.name, err)
			}
			if !strings.Contains(string(swCustom), "public enum CustomNS: Sendable {") {
				t.Fatalf("missing CustomNS header")
			}
			if got, want := swiftSurfExtractSwiftConst(t, swCustom, "fariContractSHA256"), swiftSurfExtractGoConst(t, goCode, "FariContractSHA256"); got != want {
				t.Fatalf("CustomNS contract SHA mismatch: %q vs %q", got, want)
			}
		})
	}
}

func TestSwiftSurfaceNoticeCompileAndRun(t *testing.T) {
	src := swiftSurfReadFixture(t, "../../cmd/faric/testdata/notice.fari")
	goCode, err := EmitGoHTML(src, "view")
	if err != nil {
		t.Fatal(err)
	}
	wantSHA := swiftSurfExtractGoConst(t, goCode, "FariContractSHA256")
	sw, err := EmitSwiftSurface(src, "")
	if err != nil {
		t.Fatal(err)
	}
	harness := fmt.Sprintf(`
import Foundation
#if canImport(AppKit)
import AppKit
#endif
#if canImport(SwiftUI)
import SwiftUI
#endif

@MainActor
func run() throws {
    precondition(Notice.fariTarget == "swift")
    precondition(Notice.fariABI == "fari.html/1")
    precondition(Notice.fariProfile == "dashboard-v1")
    precondition(Notice.fariContractSHA256 == %q)

    let activeModel = try Notice.decodeModel(#"{"message":"Ready","busy":false}"#)
    let activeFrame = try Notice.render(activeModel)
    precondition(activeFrame.nodes.count == 1)
    precondition(activeFrame.nodes[0].kind == .button)
    precondition(activeFrame.nodes[0].disabled == false)
    precondition(activeFrame.nodes[0].bindingSlot == 0)
    precondition(activeFrame.bindings.count == 1)
    precondition(activeFrame.bindings[0].key == "@1")
    precondition(activeFrame.bindings[0].intent == .acknowledge)

    let busyModel = Notice.Notice(message: "Working", busy: true)
    let busyFrame = try Notice.render(busyModel)
    precondition(busyFrame.nodes.count == 2)
    precondition(busyFrame.nodes[0].kind == .text)
    precondition(busyFrame.nodes[0].text == "Please wait")
    precondition(busyFrame.nodes[1].kind == .button)
    precondition(busyFrame.nodes[1].disabled == true)
    precondition(busyFrame.nodes[1].bindingSlot == nil)
    // Disabled buttons must emit zero bindings.
    precondition(busyFrame.bindings.isEmpty)

    #if canImport(AppKit)
    _ = NSApplication.shared
    var fired: [Notice.Command] = []
    let menu = Notice.buildNSMenu(from: activeFrame, title: "NoticeMenu") { intent in
        fired.append(intent)
    }
    precondition(menu.items.count == 1)
    precondition(menu.items[0].isEnabled == true)
    menu.performActionForItem(at: 0)
    precondition(fired == [.acknowledge])

    var busyFired: [Notice.Command] = []
    let busyMenu = Notice.buildNSMenu(from: busyFrame) { intent in
        busyFired.append(intent)
    }
    precondition(busyMenu.items.count == 2)
    precondition(busyMenu.items[0].isEnabled == false)
    precondition(busyMenu.items[1].isEnabled == false)
    precondition(busyMenu.items[1].action == nil)
    precondition(busyFired.isEmpty)
    #endif

    #if canImport(SwiftUI)
    let mv = Notice.MenuContentView(frame: activeFrame) { _ in }
    let sv = Notice.SurfaceView(frame: activeFrame) { _ in }
    _ = (mv.body, sv.body)
    #endif

    print("NOTICE_OK")
}

try MainActor.assumeIsolated {
    try run()
}
`, wantSHA)
	out := swiftSurfRunSwift(t, sw, harness)
	if !strings.Contains(out, "NOTICE_OK") {
		t.Fatalf("unexpected output: %s", out)
	}
}

func TestSwiftSurfaceMarkAndToggleMachines(t *testing.T) {
	t.Run("mark", func(t *testing.T) {
		src := swiftSurfReadFixture(t, "../../cmd/faric/testdata/mark.fari")
		sw, err := EmitSwiftSurface(src, "")
		if err != nil {
			t.Fatal(err)
		}
		harness := `
import Foundation
#if canImport(Combine)
import Combine
#endif
#if canImport(AppKit)
import AppKit
#endif
#if canImport(SwiftUI)
import SwiftUI
#endif

@MainActor
func run() throws {
    precondition(Item.fariABI == "fari.html/2")
    precondition(Item.initialState() == .unset)

    let m = try Item.decodeModel(#"{"tone":"Amber","label":"Check"}"#)
    let frame = try Item.render(m)
    precondition(frame.bindings.count == 1)
    precondition(frame.bindings[0].intent == .mark(tone: .amber))

    let s0 = Item.initialState()
    let s1 = try Item.update(s0, .skip)
    precondition(s1 == .unset)
    let s2 = try Item.update(s1, .mark(tone: .green))
    precondition(s2 == .marked(tone: .green))
    let s3 = try Item.update(s2, .mark(tone: .amber))
    precondition(s3 == .marked(tone: .amber))
    let s4 = try Item.update(s3, .skip)
    precondition(s4 == .marked(tone: .amber))

    let enc = try Item.encodeState(s4)
    let dec = try Item.decodeState(enc)
    precondition(dec == s4)

    #if canImport(Combine)
    let store = Item.MachineStore()
    precondition(store.state == .unset)
    precondition(store.send(.mark(tone: .green)))
    precondition(store.state == .marked(tone: .green))
    precondition(store.lastError == nil)
    store.reset()
    precondition(store.state == .unset)
    #endif

    #if canImport(AppKit)
    _ = NSApplication.shared
    let store2 = Item.MachineStore()
    let menu = Item.buildNSMenu(from: frame) { intent in
        store2.send(intent)
    }
    menu.performActionForItem(at: 0)
    precondition(store2.state == .marked(tone: .amber))
    #endif

    #if canImport(SwiftUI)
    _ = Item.MenuContentView(frame: frame) { _ in }.body
    _ = Item.SurfaceView(frame: frame) { _ in }.body
    #endif

    print("MARK_OK")
}

try MainActor.assumeIsolated { try run() }
`
		out := swiftSurfRunSwift(t, sw, harness)
		if !strings.Contains(out, "MARK_OK") {
			t.Fatalf("unexpected output: %s", out)
		}
	})

	t.Run("toggle", func(t *testing.T) {
		src := swiftSurfReadFixture(t, "../../cmd/faric/testdata/toggle.fari")
		sw, err := EmitSwiftSurface(src, "")
		if err != nil {
			t.Fatal(err)
		}
		harness := `
import Foundation
#if canImport(Combine)
import Combine
#endif
#if canImport(AppKit)
import AppKit
#endif
#if canImport(SwiftUI)
import SwiftUI
#endif

@MainActor
func run() throws {
    precondition(Toggle.fariABI == "fari.html/2")
    precondition(Toggle.initialState() == .off)
    let t1 = try Toggle.update(.off, .switch)
    precondition(t1 == .on)
    let t2 = try Toggle.update(.on, .switch)
    precondition(t2 == .off)
    let t3 = try Toggle.update(.on, .reset)
    precondition(t3 == .off)
    let t4 = try Toggle.update(.off, .reset)
    precondition(t4 == .off)

    let intentData = try Toggle.encodeIntent(.switch)
    let decIntent = try Toggle.decodeIntent(intentData)
    precondition(decIntent == .switch)

    let frame = try Toggle.render(Toggle.Control(label: "Power"))
    precondition(frame.bindings.count == 1)
    precondition(frame.bindings[0].intent == .switch)

    #if canImport(Combine)
    let store = Toggle.MachineStore()
    precondition(store.state == .off)
    precondition(store.send(.switch))
    precondition(store.state == .on)
    precondition(store.send(.switch))
    precondition(store.state == .off)
    #endif

    #if canImport(AppKit)
    _ = NSApplication.shared
    let store2 = Toggle.MachineStore()
    let menu = Toggle.buildNSMenu(from: frame) { intent in
        store2.send(intent)
    }
    menu.performActionForItem(at: 0)
    precondition(store2.state == .on)
    menu.performActionForItem(at: 0)
    precondition(store2.state == .off)
    #endif

    #if canImport(SwiftUI)
    _ = Toggle.MenuContentView(frame: frame) { _ in }.body
    _ = Toggle.SurfaceView(frame: frame) { _ in }.body
    #endif

    print("TOGGLE_OK")
}

try MainActor.assumeIsolated { try run() }
`
		out := swiftSurfRunSwift(t, sw, harness)
		if !strings.Contains(out, "TOGGLE_OK") {
			t.Fatalf("unexpected output: %s", out)
		}
	})
}

func TestSwiftSurfaceSelectionParityAndBoundaryRejections(t *testing.T) {
	src := swiftSurfReadFixture(t, "../surface/testdata/selection.fari")
	goCode, err := EmitGoHTML(src, "view")
	if err != nil {
		t.Fatal(err)
	}
	wantSHA := swiftSurfExtractGoConst(t, goCode, "FariContractSHA256")
	sw, err := EmitSwiftSurface(src, "")
	if err != nil {
		t.Fatal(err)
	}
	harness := fmt.Sprintf(`
import Foundation
#if canImport(Combine)
import Combine
#endif

func assertThrows(_ body: () throws -> Void, _ msg: String) {
    do {
        try body()
        fatalError("expected throw: \(msg)")
    } catch {}
}

@MainActor
func run() throws {
    precondition(Task.fariABI == "fari.html/2")
    precondition(Task.fariContractSHA256 == %q)

    func makeToggle(_ id: String, _ gen: String) throws -> Task.Intent {
        let model = Task.Task(id: id, generation: gen, label: "Review")
        let frame = try Task.render(model)
        precondition(frame.bindings.count == 1)
        let intent = frame.bindings[0].intent
        let raw = try Task.encodeIntent(intent)
        let decodedIntent = try Task.decodeIntent(raw)
        precondition(decodedIntent == intent)
        return intent
    }

    // Exact transition sequence parity with Go selection_test.go.
    let steps: [(Task.Intent, Task.Selection)] = [
        (.clearSelection, .empty),
        (try makeToggle("task-1", "1"), .selected(id: "task-1")),
        (try makeToggle("task-2", "2"), .selected(id: "task-2")),
        (try makeToggle("task-2", "3"), .empty),
        (try makeToggle("task-1", "2"), .selected(id: "task-1")),
        (.clearSelection, .empty),
    ]
    var cur = Task.initialState()
    for (ev, want) in steps {
        let next = try Task.update(cur, ev)
        precondition(next == want, "got \(next), want \(want)")
        let raw = try Task.encodeState(next)
        let decodedState = try Task.decodeState(raw)
        precondition(decodedState == next)
        cur = next
    }

    // Strict boundary rejections on decodeState.
    let badStates = [
        #"{"tag":"Unknown"}"#,
        #"{"tag":"Empty","id":"x"}"#,
        #"{"tag":"Empty","tag":"Selected"}"#,
        #"{"tag":"Selected","id":""}"#,
        #"{"tag":"Selected","id":"\u0000"}"#,
        #"{"tag":"Selected","id":"a\rb"}"#,
        #"{"tag":"Selected","id":"\u000d"}"#,
        #"{"tag":"Selected","id":null}"#,
        #"{"tag":"Selected"}"#,
        "{\"tag\":\"Selected\",\"id\":\"" + String(repeating: "a", count: 97) + "\"}",
        String(repeating: " ", count: 32768) + #"{"tag":"Empty"}"#,
    ]
    for bad in badStates {
        assertThrows({ _ = try Task.decodeState(bad) }, "bad state: \(bad.prefix(64))")
    }

    // Strict boundary rejections on decodeIntent (including unpaired surrogates).
    let badIntents = [
        #"{"tag":"ToggleTask","id":"x"}"#,
        #"{"tag":"ClearSelection","id":"x"}"#,
        #"{"tag":"ToggleTask","id":"x","generation":"\ud800"}"#,
        #"{"tag":"ToggleTask","id":"x","generation":"\udc00"}"#,
        #"{"tag":"ToggleTask","id":"x","generation":"\ud800\u0041"}"#,
        #"{"tag":"ToggleTask","id":"x","generation":1}"#,
        #"{"tag":"ToggleTask","id":"x","id":"y","generation":"1"}"#,
    ]
    for bad in badIntents {
        assertThrows({ _ = try Task.decodeIntent(bad) }, "bad intent: \(bad)")
    }

    // Update must validate payloads even when a wildcard arm would match.
    assertThrows({ _ = try Task.update(.selected(id: ""), .clearSelection) }, "empty id in wildcard state")
    assertThrows({ _ = try Task.update(.empty, .toggleTask(id: "x", generation: "\r")) }, "CR in wildcard event")
    assertThrows({ _ = try Task.update(.empty, .toggleTask(id: "x", generation: "\u{0}")) }, "NUL in wildcard event")

    #if canImport(Combine)
    let store = Task.MachineStore()
    let tokA = try makeToggle("a", "1")
    precondition(store.send(tokA))
    precondition(store.state == .selected(id: "a"))
    precondition(!store.send(.toggleTask(id: "a", generation: "\r")))
    precondition(store.lastError != nil)
    precondition(store.state == .selected(id: "a"))
    #endif

    print("SELECTION_OK")
}

try MainActor.assumeIsolated { try run() }
`, wantSHA)
	out := swiftSurfRunSwift(t, sw, harness)
	if !strings.Contains(out, "SELECTION_OK") {
		t.Fatalf("unexpected output: %s", out)
	}
}

func TestSwiftSurfaceTaskStepsFullContract(t *testing.T) {
	src := swiftSurfReadFixture(t, "../surface/testdata/task_steps.fari")
	goldenRaw := swiftSurfReadFixture(t, "../../cmd/faric/testdata/task_steps.golden")
	var golden struct {
		Input json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(goldenRaw, &golden); err != nil {
		t.Fatal(err)
	}
	goCode, err := EmitGoHTML(src, "view")
	if err != nil {
		t.Fatal(err)
	}
	wantSHA := swiftSurfExtractGoConst(t, goCode, "FariContractSHA256")
	sw, err := EmitSwiftSurface(src, "")
	if err != nil {
		t.Fatal(err)
	}

	harness := fmt.Sprintf(`
import Foundation
#if canImport(AppKit)
import AppKit
#endif
#if canImport(SwiftUI)
import SwiftUI
#endif

func assertThrows(_ body: () throws -> Void, _ msg: String) {
    do {
        try body()
        fatalError("expected throw: \(msg)")
    } catch {}
}

@MainActor
func run() throws {
    precondition(TaskSteps.fariContractSHA256 == %q)

    // Decode exact golden contract model from Go HTML testdata.
    let goldenJSON = %q
    let model = try TaskSteps.decodeModel(goldenJSON)
    let frame = try TaskSteps.render(model)
    precondition(frame.nodes.count == 2)
    precondition(frame.nodes[0].kind == .progress)
    precondition(frame.nodes[0].classes == ["sr-only"])
    precondition(frame.nodes[0].max == 100)
    precondition(frame.nodes[1].kind == .group)
    precondition(frame.nodes[1].label == "Plan steps")
    precondition(frame.nodes[1].classes.contains("board-step-bar"))
    precondition(frame.bindings.count == 4)
    precondition(frame.bindings[0].intent == .toggleTask(id: "build", generation: "1"))
    precondition(frame.bindings[1].intent == .toggleTask(id: "test", generation: "2"))
    precondition(frame.bindings[2].intent == .toggleTask(id: "review", generation: "1"))
    precondition(frame.bindings[3].intent == .toggleTask(id: "publish", generation: "1"))

    // Empty window renders empty frame.
    let emptyFrame = try TaskSteps.render(TaskSteps.Steps(percent: 0, style: .hatch, segments: []))
    precondition(emptyFrame.nodes.isEmpty && emptyFrame.bindings.isEmpty)

    // 64-item max window renders cleanly; 65 items fails validation.
    var segs: [TaskSteps.Segment] = []
    let buckets: [TaskSteps.Bucket] = [.done, .running, .waiting, .blocked, .failed, .pending, .skipped]
    for i in 0..<64 {
        segs.append(TaskSteps.Segment(
            key: "\(i)",
            bucket: buckets[i %% buckets.count],
            label: "Step \(i)",
            selected: i == 0,
            target: .task(id: "t-\(i)", generation: "1")
        ))
    }
    let maxFrame = try TaskSteps.render(TaskSteps.Steps(percent: 100, style: .pulse, segments: segs))
    precondition(maxFrame.bindings.count == 64)
    precondition(maxFrame.nodes[1].classes == ["board-step-bar", "style-pulse"])
    precondition(maxFrame.nodes[1].children[0].classes.contains("is-selected"))

    var tooMany = segs
    tooMany.append(segs[0])
    assertThrows({ _ = try TaskSteps.render(TaskSteps.Steps(percent: 100, style: .hatch, segments: tooMany)) }, "65 items")

    // Invalid boundary inputs rejected.
    let badModels = [
        #"{"percent":0,"style":"Hatch","segments":null}"#,
        #"{"percent":0,"style":"Hatch","segments":[],"extra":1}"#,
        #"{"percent":0,"style":"Hatch","segments":[],"style":"Hatch"}"#,
        #"{"percent":0,"style":"Hatch","segments":[null]}"#,
        #"{"percent":0,"style":"Bogus","segments":[]}"#,
        #"{"percent":0,"style":"Hatch"}"#,
        #"{"percent":101,"style":"Hatch","segments":[]}"#,
        #"{"percent":0,"style":"Hatch","segments":[{"key":"x","bucket":"Done","label":"\ud800","selected":false,"target":{"tag":"Passive"}}]}"#,
        #"{"percent":0,"style":"Hatch","segments":[{"key":"x","bucket":"Done","label":"\udc00","selected":false,"target":{"tag":"Passive"}}]}"#,
        #"{"percent":0,"style":"Hatch","segments":[{"key":"x","bucket":"Done","label":"\u0000","selected":false,"target":{"tag":"Passive"}}]}"#,
        #"{"percent":0,"style":"Hatch","segments":[{"key":"x","bucket":"Done","label":"a\rb","selected":false,"target":{"tag":"Passive"}}]}"#,
    ]
    for bad in badModels {
        assertThrows({ _ = try TaskSteps.decodeModel(bad) }, "bad model: \(bad)")
    }
    // Invalid UTF-8 byte 0xFF rejected.
    var badUTF8 = Data(#"{"percent":0,"style":"Hatch","segments":[{"key":"x","bucket":"Done","label":""#.utf8)
    badUTF8.append(0xFF)
    badUTF8.append(contentsOf: #"","selected":false,"target":{"tag":"Passive"}}]}"#.utf8)
    assertThrows({ _ = try TaskSteps.decodeModel(badUTF8) }, "invalid UTF-8")

    // Render rejects duplicate keys, reserved @ key, blank accessible label, CR/NUL.
    for (k, lbl) in [("0", "dup"), ("@0", "reserved"), ("z", "   "), ("z", "x\ry"), ("z", "x\u{0}y")] {
        let badSeg = TaskSteps.Segment(key: k, bucket: .done, label: lbl, selected: false, target: .passive)
        assertThrows({ _ = try TaskSteps.render(TaskSteps.Steps(percent: 0, style: .hatch, segments: [segs[0], badSeg])) }, "bad seg \(k)")
    }

    #if canImport(AppKit)
    let menu = TaskSteps.buildNSMenu(from: frame) { _ in }
    precondition(menu.items.count == 2)
    precondition(menu.items[1].hasSubmenu)
    #endif

    #if canImport(SwiftUI)
    _ = TaskSteps.MenuContentView(frame: frame) { _ in }.body
    _ = TaskSteps.SurfaceView(frame: frame) { _ in }.body
    #endif

    print("TASK_STEPS_OK")
}

try MainActor.assumeIsolated { try run() }
`, wantSHA, string(golden.Input))
	out := swiftSurfRunSwift(t, sw, harness)
	if !strings.Contains(out, "TASK_STEPS_OK") {
		t.Fatalf("unexpected output: %s", out)
	}
}

func TestSwiftSurfaceMenuAppKitAndSwiftUI(t *testing.T) {
	const menuFari = `fari 4
type ItemID = Ascii<1,64>

choice Tab
    Swarms
    Fleet
end

choice MenuState
    Idle
    Active(selected: ItemID)
end

choice MenuIntent
    SelectSwarm(id: ItemID)
    SwitchTab(tab: Tab)
    Refresh
end

record SwarmEntry
    id : ItemID
    title : Utf8<1,80>
    checked : Bool
    locked : Bool
end

record MenuModel
    heading : Utf8<1,64>
    progress : Range<0,100>
    entries : Window<SwarmEntry,16>
    nextTab : Tab
end

decision reduce(st: MenuState, ev: MenuIntent) -> MenuState ! {}
    return match st | ev
        _ | SelectSwarm(id) -> Active(id)
        _ | Refresh -> Idle
        _ | SwitchTab(_) -> st
    end
end

export surface status_menu(m: MenuModel) emits MenuIntent using reduce from Idle
    group(class="menu-root", label="Root")
        text(class="section-header", value=m.heading)
        progress(label="Completion", value=m.progress, max=100)
        group(class="section", label="Swarms")
            each e in m.entries key e.id
                button(label=e.title, text=e.title, title=e.title, pressed=e.checked, disabled=e.locked, activate=SelectSwarm(e.id))
            end
        end
        text(class="divider", value="---")
        group(class="submenu", label="More Actions")
            button(label="Switch Tab", text="Switch Tab", activate=SwitchTab(m.nextTab))
            button(label="Refresh Now", text="Refresh Now", activate=Refresh)
        end
    end
end
`
	goCode, err := EmitGoHTML([]byte(menuFari), "menuview")
	if err != nil {
		t.Fatalf("EmitGoHTML(menu): %v", err)
	}
	wantSHA := swiftSurfExtractGoConst(t, goCode, "FariContractSHA256")
	sw, err := EmitSwiftSurface([]byte(menuFari), "")
	if err != nil {
		t.Fatalf("EmitSwiftSurface(menu): %v", err)
	}
	if got := swiftSurfExtractSwiftConst(t, sw, "fariContractSHA256"); got != wantSHA {
		t.Fatalf("menu contract SHA mismatch: %q vs %q", got, wantSHA)
	}

	harness := `
import Foundation
#if canImport(Combine)
import Combine
#endif
#if canImport(AppKit)
import AppKit
#endif
#if canImport(SwiftUI)
import SwiftUI
#endif

@MainActor
func run() throws {
    let model = StatusMenu.MenuModel(
        heading: "NectereBar",
        progress: 75,
        entries: [
            StatusMenu.SwarmEntry(id: "swm-1", title: "Alpha Swarm", checked: true, locked: false),
            StatusMenu.SwarmEntry(id: "swm-2", title: "Locked Swarm", checked: false, locked: true),
            StatusMenu.SwarmEntry(id: "swm-3", title: "Beta Swarm", checked: false, locked: false),
        ],
        nextTab: .fleet
    )
    let frame = try StatusMenu.render(model)
    // 2 enabled swarm buttons + 2 submenu buttons = 4 bindings (locked button emits zero bindings!).
    precondition(frame.bindings.count == 4, "expected 4 bindings, got \(frame.bindings.count)")
    precondition(frame.bindings[0].intent == .selectSwarm(id: "swm-1"))
    precondition(frame.bindings[1].intent == .selectSwarm(id: "swm-3"))
    precondition(frame.bindings[2].intent == .switchTab(tab: .fleet))
    precondition(frame.bindings[3].intent == .refresh)

    #if canImport(Combine) && canImport(AppKit)
    _ = NSApplication.shared
    let store = StatusMenu.MachineStore()
    var received: [StatusMenu.MenuIntent] = []
    let menu = StatusMenu.buildNSMenu(from: frame, title: "NectereBar") { intent in
        received.append(intent)
        store.send(intent)
    }

    // Expected flattened top-level menu items inside menu-root:
    // 0: section header "NectereBar"
    // 1: progress "Completion: 75/100"
    // 2: section header "Swarms"
    // 3: Alpha Swarm (enabled, checked .on)
    // 4: Locked Swarm (disabled, action == nil)
    // 5: Beta Swarm (enabled, unchecked .off)
    // 6: separator
    // 7: submenu "More Actions" -> [Switch Tab, Refresh Now]
    precondition(menu.items.count == 8, "expected 8 menu items, got \(menu.items.count)")
    precondition(menu.items[3].title == "Alpha Swarm")
    precondition(menu.items[3].state == .on)
    precondition(menu.items[3].isEnabled == true)
    precondition(menu.items[4].title == "Locked Swarm")
    precondition(menu.items[4].isEnabled == false)
    precondition(menu.items[4].action == nil)
    precondition(menu.items[5].title == "Beta Swarm")
    precondition(menu.items[5].state == .off)
    precondition(menu.items[5].isEnabled == true)
    precondition(menu.items[6].isSeparatorItem == true)
    precondition(menu.items[7].title == "More Actions")
    precondition(menu.items[7].hasSubmenu)
    guard let sub = menu.items[7].submenu else { fatalError("missing submenu") }
    precondition(sub.items.count == 2)
    precondition(sub.items[0].title == "Switch Tab")
    precondition(sub.items[1].title == "Refresh Now")

    // Dispatch actions through the real AppKit NSMenu trampoline.
    menu.performActionForItem(at: 3)
    precondition(store.state == .active(selected: "swm-1"))
    menu.performActionForItem(at: 5)
    precondition(store.state == .active(selected: "swm-3"))
    sub.performActionForItem(at: 0)
    precondition(store.state == .active(selected: "swm-3"))
    sub.performActionForItem(at: 1)
    precondition(store.state == .idle)

    precondition(received == [
        .selectSwarm(id: "swm-1"),
        .selectSwarm(id: "swm-3"),
        .switchTab(tab: .fleet),
        .refresh,
    ])
    #endif

    #if canImport(SwiftUI)
    let menuView = StatusMenu.MenuContentView(frame: frame) { _ in }
    let surfView = StatusMenu.SurfaceView(frame: frame) { _ in }
    _ = (menuView.body, surfView.body)
    #endif

    print("MENU_APPKIT_SWIFTUI_OK")
}

try MainActor.assumeIsolated { try run() }
`
	out := swiftSurfRunSwift(t, sw, harness)
	if !strings.Contains(out, "MENU_APPKIT_SWIFTUI_OK") {
		t.Fatalf("unexpected output: %s", out)
	}
}

func TestSwiftSurfaceRejectsInvalidNamesAndComponents(t *testing.T) {
	notice := swiftSurfReadFixture(t, "../../cmd/faric/testdata/notice.fari")

	for _, badNS := range []string{"_", "struct", "Foundation", "SwiftUI", "123Bad", "Frame", "Node", "MachineStore"} {
		if _, err := EmitSwiftSurface(notice, badNS); err == nil || !strings.Contains(err.Error(), "F4-TARGET") {
			t.Fatalf("expected F4-TARGET for namespace %q, got %v", badNS, err)
		}
	}
	for _, badType := range []string{"Frame", "Node", "Binding", "MachineStore", "SurfaceError"} {
		mut := bytes.ReplaceAll(notice, []byte("Notice"), []byte(badType))
		if _, err := EmitSwiftSurface(mut, "MySurface"); err == nil || !strings.Contains(err.Error(), "F4-TARGET") {
			t.Fatalf("expected F4-TARGET for colliding type %q, got %v", badType, err)
		}
	}
	for _, badField := range []string{"validate", "fariTag"} {
		mut := bytes.ReplaceAll(notice, []byte("busy"), []byte(badField))
		if _, err := EmitSwiftSurface(mut, "MySurface"); err == nil || !strings.Contains(err.Error(), "F4-TARGET") {
			t.Fatalf("expected F4-TARGET for colliding field %q, got %v", badField, err)
		}
	}
	// Pure non-surface module must be rejected.
	pure := []byte("fari 4\nrecord Foo\n    x : Bool\nend\n")
	if _, err := EmitSwiftSurface(pure, "FooSurface"); err == nil {
		t.Fatal("expected error for non-surface module")
	}

	// Component expansion produces identical Swift modulo sourceSHA256.
	selRaw := swiftSurfReadFixture(t, "../surface/testdata/selection.fari")
	selStr := string(selRaw)
	line := "    button(label=t.label, text=t.label, activate=ToggleTask(t.id, t.generation))"
	expanded := strings.Replace(selStr, line, "    use taskView(t)", 1)
	expanded = strings.Replace(expanded, "export surface", "component taskView(t: Task)\n"+line+"\nend\nexport surface", 1)

	a, err := EmitSwiftSurface(selRaw, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := EmitSwiftSurface([]byte(expanded), "")
	if err != nil {
		t.Fatal(err)
	}
	shaA := fmt.Sprintf("%x", sha256.Sum256(selRaw))
	shaB := fmt.Sprintf("%x", sha256.Sum256([]byte(expanded)))
	if !bytes.Equal(bytes.ReplaceAll(a, []byte(shaA), []byte("SRC")), bytes.ReplaceAll(b, []byte(shaB), []byte("SRC"))) {
		t.Fatal("component expansion changed generated Swift beyond sourceSHA256")
	}
	// Verify surface.Program plan matches.
	if _, err := surface.Compile([]byte(expanded)); err != nil {
		t.Fatal(err)
	}
}

func TestSwiftSurfaceV3ReturnsErrUnsupportedProfile(t *testing.T) {
	_, err := EmitSwiftSurface([]byte(testSurfaceV3Fixture), "")
	if err == nil {
		t.Fatal("expected error for surface-v3 on Swift target")
	}
	if !errors.Is(err, ErrUnsupportedProfile) {
		t.Fatalf("expected errors.Is(err, ErrUnsupportedProfile), got %v", err)
	}
	var up *UnsupportedProfileError
	if !errors.As(err, &up) || up.Profile != surface.ProfileV3 || up.ABI != surface.SurfaceV3ABI {
		t.Fatalf("unexpected UnsupportedProfileError: %#v", up)
	}
}
