package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestSwiftCLIAndValidation(t *testing.T) {
	if spec.TargetSwift != "swift" {
		t.Fatalf("spec.TargetSwift = %q, want %q", spec.TargetSwift, "swift")
	}

	// Usage text advertises `faric swift [-namespace Name] [-o file.swift] file.fari`.
	if err := command([]string{"swift"}); err == nil || !strings.Contains(err.Error(), "faric swift [-namespace Name] [-o file.swift] file.fari") {
		t.Fatalf("missing faric swift usage in error: %v", err)
	}
	helpOut, err := captureCommandStdout(t, []string{"help"})
	if err != nil || !strings.Contains(helpOut, "faric swift [-namespace Name] [-o file.swift] file.fari") {
		t.Fatalf("help output missing faric swift usage: err=%v out=%q", err, helpOut)
	}

	dir := t.TempDir()
	t.Setenv("FARI_WIRE", dir) // Source emission must stay offline without a wire checkout.

	guidePath := filepath.Join(dir, "guide.fari")
	if err := os.WriteFile(guidePath, []byte(faricFari4Guide), 0600); err != nil {
		t.Fatal(err)
	}

	// Flag and extension validation.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"swift", "-namespace=", guidePath}, "-namespace"},
		{[]string{"swift", "-namespace", "   ", guidePath}, "-namespace"},
		{[]string{"swift", "-namespace", "123Bad", guidePath}, "invalid Swift namespace"},
		{[]string{"swift", "-namespace", "Foundation", guidePath}, "invalid Swift namespace"},
		{[]string{"swift", "-package", "foo", guidePath}, "flag provided but not defined"},
		{[]string{"swift", "-o", filepath.Join(dir, "bad.go"), guidePath}, ".swift"},
	} {
		if err := command(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: expected %q, got %v", tc.args, tc.want, err)
		}
	}

	// Stdout, `-o -`, `-o file.swift`, determinism, and overwrite protection.
	stdoutOut, err := captureCommandStdout(t, []string{"swift", "-namespace", "GuidePolicy", guidePath})
	if err != nil {
		t.Fatalf("faric swift stdout failed: %v", err)
	}
	dashOut, err := captureCommandStdout(t, []string{"swift", "-namespace", "GuidePolicy", "-o", "-", guidePath})
	if err != nil || dashOut != stdoutOut {
		t.Fatalf("faric swift -o - mismatch: err=%v", err)
	}
	apiOut, err := compiler.CompileSwift([]byte(faricFari4Guide), "GuidePolicy")
	if err != nil || string(apiOut) != stdoutOut {
		t.Fatalf("compiler.CompileSwift mismatch: err=%v", err)
	}
	fari4Out, err := fari4.CompileSwift([]byte(faricFari4Guide), codegen.SwiftOptions{Namespace: "GuidePolicy"})
	if err != nil || string(fari4Out) != stdoutOut {
		t.Fatalf("fari4.CompileSwift mismatch: err=%v", err)
	}

	swiftOut := filepath.Join(dir, "GuidePolicy.swift")
	if err := command([]string{"swift", "-namespace", "GuidePolicy", "-o", swiftOut, guidePath}); err != nil {
		t.Fatalf("faric swift -o failed: %v", err)
	}
	if err := command([]string{"swift", "-namespace", "GuidePolicy", "-o", swiftOut, guidePath}); err == nil || !os.IsExist(err) {
		t.Fatalf("expected existing file refusal, got %v", err)
	}
	diskBytes, err := os.ReadFile(swiftOut)
	if err != nil || string(diskBytes) != stdoutOut {
		t.Fatalf("disk swift output mismatch: err=%v", err)
	}

	// Non-Fari-4, stream send effect, motion target, and web target are rejected cleanly with F4-TARGET.
	legacyPath := filepath.Join(dir, "legacy.fari")
	if err := os.WriteFile(legacyPath, []byte("fari 1\nx = a <say><00>\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"swift", legacyPath}); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
		t.Fatalf("expected F4-TARGET for legacy fari 1, got %v", err)
	}

	streamPath := filepath.Join(dir, "stream.fari")
	if err := os.WriteFile(streamPath, []byte(faricFari4Stream), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"swift", streamPath}); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
		t.Fatalf("expected F4-TARGET for stream module, got %v", err)
	}

	gamePath := filepath.Join(dir, "demo.fari")
	if err := os.WriteFile(gamePath, []byte("fari 4\nexport game demo\nfn start()\nend\nend\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"swift", gamePath}); err == nil || !strings.Contains(err.Error(), "faric game") {
		t.Fatalf("expected faric game error for motion module, got %v", err)
	}
	if _, err := compiler.CompileSwift([]byte("fari 4\nexport game demo\nfn start()\nend\nend\n"), ""); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
		t.Fatalf("expected F4-TARGET from compiler.CompileSwift on motion module, got %v", err)
	}

	webPath := filepath.Join(dir, "app.fari")
	webSrc := "fari 4\nexport web hello\n  title \"Hi\"\n  page /\n    p \"ok\"\n  end\nend\n"
	if err := os.WriteFile(webPath, []byte(webSrc), 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"swift", webPath}); err == nil || !strings.Contains(err.Error(), "faric web") {
		t.Fatalf("expected faric web error for web module, got %v", err)
	}
	if _, err := fari4.CompileSwift([]byte(webSrc), codegen.SwiftOptions{}); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
		t.Fatalf("expected F4-TARGET from fari4.CompileSwift on web module, got %v", err)
	}
}

func TestSwiftEndToEndLibrarySurfaceMenuAndStylesheet(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FARI_WIRE", dir)

	// 1. Pure Fari 4 library (both default top-level and -namespace).
	guidePath := filepath.Join(dir, "guide.fari")
	if err := os.WriteFile(guidePath, []byte(faricFari4Guide), 0600); err != nil {
		t.Fatal(err)
	}
	guideTopSwift := filepath.Join(dir, "GuideTop.swift")
	guideNSSwift := filepath.Join(dir, "GuidePolicy.swift")
	if err := command([]string{"swift", "-o", guideTopSwift, guidePath}); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"swift", "-namespace", "GuidePolicy", "-o", guideNSSwift, guidePath}); err != nil {
		t.Fatal(err)
	}

	// 2. Surface + state machine (selection.fari), verifying FariContractSHA256 parity with faric go -html.
	selPath := filepath.Join("..", "..", "fari4", "surface", "testdata", "selection.fari")
	selHTMLGo := filepath.Join(dir, "selection_view.go")
	if err := command([]string{"go", "-html", "-package", "selview", "-o", selHTMLGo, selPath}); err != nil {
		t.Fatal(err)
	}
	selSwift := filepath.Join(dir, "TaskSelector.swift")
	if err := command([]string{"swift", "-namespace", "TaskSelector", "-o", selSwift, selPath}); err != nil {
		t.Fatal(err)
	}
	goContract := extractRegexGroup(t, selHTMLGo, `const FariContractSHA256 = "([^"]*)"`)
	swiftContract := extractRegexGroup(t, selSwift, `public static let fariContractSHA256: Swift\.String = "([^"]*)"`)
	if goContract == "" || goContract != swiftContract {
		t.Fatalf("surface contract SHA mismatch: go=%q swift=%q", goContract, swiftContract)
	}

	// 3. Menu surface + state machine (AppKit NSMenu + SwiftUI MenuContentView + Combine MachineStore).
	menuSrc := `fari 4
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
	menuPath := filepath.Join(dir, "status_menu.fari")
	if err := os.WriteFile(menuPath, []byte(menuSrc), 0600); err != nil {
		t.Fatal(err)
	}
	menuSwift := filepath.Join(dir, "StatusMenu.swift")
	if err := command([]string{"swift", "-o", menuSwift, menuPath}); err != nil {
		t.Fatal(err)
	}

	// 4. Stylesheet with keyframes, container, media, and :root tokens.
	styleSrc := `fari 4
export stylesheet aurora_ui
keyframes "pulse"
  stop "0%"
    opacity = "0.5"
  end
  stop "100%"
    opacity = "1"
  end
end
container "(width < 480px)"
  rule ":root"
    token space_md = "8px"
    token compact_gap = "4px"
  end
end
rule ":root"
  token bg_panel = "#171925"
  token accent = "rgb(16, 185, 129)"
  token space_md = "16px"
  token radius_sm = "0.5rem"
  token font_sans = "Avenir Next, system-ui, sans-serif"
  background_color = "var(--bg-panel)"
end
end
`
	stylePath := filepath.Join(dir, "aurora_ui.fari")
	if err := os.WriteFile(stylePath, []byte(styleSrc), 0600); err != nil {
		t.Fatal(err)
	}
	styleSwift := filepath.Join(dir, "AuroraUITokens.swift")
	if err := command([]string{"swift", "-o", styleSwift, stylePath}); err != nil {
		t.Fatal(err)
	}
	styleSum := sha256.Sum256([]byte(styleSrc))
	wantStyleSHA := hex.EncodeToString(styleSum[:])
	if gotStyle, err := os.ReadFile(styleSwift); err != nil || !strings.Contains(string(gotStyle), wantStyleSHA) {
		t.Fatalf("stylesheet swift missing source SHA %s: err=%v", wantStyleSHA, err)
	}

	if runtime.GOOS != "darwin" {
		t.Skipf("real swiftc + AppKit/SwiftUI compilation requires darwin (current OS: %s)", runtime.GOOS)
	}
	swiftc := findSwiftc(t)

	// Compile and execute every emitted .swift file via real macOS swiftc.
	topDriver := `import Foundation
let w = try Work(role: .design, tier: .standard, readOnly: true)
let adv = try assignment(w: w)
guard case .recommend(let score, let brief) = adv, score == 90, brief.rawValue == "Define the constraint and its test." else {
    fatalError("unexpected top-level guide result: \(adv)")
}
precondition(sourceSHA256.count == 64)
print("TOP_OK")
`
	if out := compileAndRunSwift(t, swiftc, dir, "guide_top_bin", []string{guideTopSwift}, topDriver, nil); strings.TrimSpace(out) != "TOP_OK" {
		t.Fatalf("top-level guide Swift output = %q", out)
	}
	nsDriver := `import Foundation
let w = try GuidePolicy.Work(role: .implement, tier: .trivial, readOnly: false)
let adv = try GuidePolicy.assignment(w: w)
guard case .recommend(let score, let brief) = adv, score == 25, brief.rawValue == "Keep the edit local." else {
    fatalError("unexpected namespaced guide result: \(adv)")
}
let decoded = try JSONDecoder().decode(GuidePolicy.Advice.self, from: try JSONEncoder().encode(adv))
precondition(decoded == adv)
precondition(GuidePolicy.sourceSHA256.count == 64)
print("NS_OK")
`
	if out := compileAndRunSwift(t, swiftc, dir, "guide_ns_bin", []string{guideNSSwift}, nsDriver, nil); strings.TrimSpace(out) != "NS_OK" {
		t.Fatalf("namespaced guide Swift output = %q", out)
	}

	selDriver := `import Foundation
import Combine
import AppKit
import SwiftUI

@MainActor
func run() throws {
    precondition(TaskSelector.fariTarget == "swift")
    precondition(TaskSelector.fariABI == "fari.html/2")
    let model = try TaskSelector.decodeModel(#"{"id":"t-1","generation":"1","label":"Review PR"}"#)
    let frame = try TaskSelector.render(model)
    precondition(frame.bindings.count == 1)
    let store = TaskSelector.MachineStore()
    precondition(store.state == .empty)
    precondition(store.send(frame.bindings[0].intent))
    precondition(store.state == .selected(id: "t-1"))
    precondition(store.send(frame.bindings[0].intent))
    precondition(store.state == .empty)
    _ = TaskSelector.SurfaceView(frame: frame) { _ in }.body
    print("SEL_OK")
}
try MainActor.assumeIsolated { try run() }
`
	frameworks := []string{"-warnings-as-errors", "-framework", "Foundation", "-framework", "Combine", "-framework", "AppKit", "-framework", "SwiftUI"}
	if out := compileAndRunSwift(t, swiftc, dir, "sel_bin", []string{selSwift}, selDriver, frameworks); strings.TrimSpace(out) != "SEL_OK" {
		t.Fatalf("selection Swift output = %q", out)
	}

	menuDriver := `import Foundation
import Combine
import AppKit
import SwiftUI

@MainActor
func run() throws {
    _ = NSApplication.shared
    let model = StatusMenu.MenuModel(
        heading: "NectereBar",
        progress: 80,
        entries: [
            StatusMenu.SwarmEntry(id: "swm-1", title: "Alpha", checked: true, locked: false),
            StatusMenu.SwarmEntry(id: "swm-2", title: "Locked", checked: false, locked: true),
        ],
        nextTab: .fleet
    )
    let frame = try StatusMenu.render(model)
    precondition(frame.bindings.count == 3)
    let store = StatusMenu.MachineStore()
    var got: [StatusMenu.MenuIntent] = []
    let menu = StatusMenu.buildNSMenu(from: frame, title: "NectereBar") { intent in
        got.append(intent)
        store.send(intent)
    }
    precondition(menu.items.count == 7)
    precondition(menu.items[3].title == "Alpha" && menu.items[3].state == .on && menu.items[3].isEnabled)
    precondition(menu.items[4].title == "Locked" && !menu.items[4].isEnabled && menu.items[4].action == nil)
    precondition(menu.items[5].isSeparatorItem)
    precondition(menu.items[6].hasSubmenu)
    menu.performActionForItem(at: 3)
    precondition(store.state == .active(selected: "swm-1"))
    menu.items[6].submenu?.performActionForItem(at: 1)
    precondition(store.state == .idle)
    precondition(got == [.selectSwarm(id: "swm-1"), .refresh])
    _ = StatusMenu.MenuContentView(frame: frame) { _ in }.body
    print("MENU_OK")
}
try MainActor.assumeIsolated { try run() }
`
	if out := compileAndRunSwift(t, swiftc, dir, "menu_bin", []string{menuSwift}, menuDriver, frameworks); strings.TrimSpace(out) != "MENU_OK" {
		t.Fatalf("menu Swift output = %q", out)
	}

	styleDriver := `import CoreGraphics
import SwiftUI

precondition(AuroraUiTokens.entry == "aurora_ui")
precondition(AuroraUiTokens.sourceSHA256 == "` + wantStyleSHA + `")
precondition(AuroraUiTokens.Raw.bgPanel == "#171925")
precondition(AuroraUiTokens.Raw.spaceMd == "16px")
precondition(AuroraUiTokens.Raw.compactGap == "4px")
precondition(AuroraUiTokens.spaceMd == CGFloat(16))
precondition(AuroraUiTokens.Metrics.radiusSm == CGFloat(8))
precondition(AuroraUiTokens.Metrics.compactGap == CGFloat(4))
precondition(AuroraUiTokens.fontSans == "Avenir Next, system-ui, sans-serif")

struct Preview: View {
    var body: some View {
        Text(AuroraUiTokens.fontSans)
            .padding(AuroraUiTokens.spaceMd)
            .foregroundColor(AuroraUiTokens.Colors.accent)
            .background(AuroraUiTokens.bgPanel)
    }
}
_ = Preview.self
print("STYLE_OK")
`
	if out := compileAndRunSwift(t, swiftc, dir, "style_bin", []string{styleSwift}, styleDriver, []string{"-warnings-as-errors", "-framework", "CoreGraphics", "-framework", "SwiftUI"}); strings.TrimSpace(out) != "STYLE_OK" {
		t.Fatalf("stylesheet Swift output = %q", out)
	}
}

func extractRegexGroup(t *testing.T, path, pattern string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(pattern).FindSubmatch(b)
	if m == nil {
		t.Fatalf("pattern %q not found in %s", pattern, path)
	}
	return string(m[1])
}

func findSwiftc(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("swiftc"); err == nil {
		return p
	}
	if out, err := exec.Command("xcrun", "--find", "swiftc").Output(); err == nil {
		if p := strings.TrimSpace(string(out)); p != "" {
			return p
		}
	}
	t.Fatal("swiftc not found on darwin host")
	return ""
}

func compileAndRunSwift(t *testing.T, swiftc, dir, binName string, swiftFiles []string, mainSwift string, extraFlags []string) string {
	t.Helper()
	workDir := filepath.Join(dir, binName+"_work")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(workDir, "main.swift")
	binPath := filepath.Join(workDir, binName)
	if err := os.WriteFile(mainPath, []byte(mainSwift), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"-swift-version", "6"}
	if sdkOut, sdkErr := exec.Command("xcrun", "--show-sdk-path").Output(); sdkErr == nil {
		if sdk := strings.TrimSpace(string(sdkOut)); sdk != "" {
			args = append(args, "-sdk", sdk)
		}
	}
	args = append(args, extraFlags...)
	args = append(args, "-o", binPath)
	args = append(args, swiftFiles...)
	args = append(args, mainPath)
	if out, err := exec.Command(swiftc, args...).CombinedOutput(); err != nil {
		t.Fatalf("swiftc (%s) failed: %v\n%s", binName, err, out)
	}
	out, err := exec.Command(binPath).CombinedOutput()
	if err != nil {
		t.Fatalf("running %s failed: %v\n%s", binName, err, out)
	}
	return string(out)
}
