package codegen

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	jsSurfGoContractRe    = regexp.MustCompile(`const FariContractSHA256 = "([0-9a-f]{64})"`)
	jsSurfGoSourceRe      = regexp.MustCompile(`const SourceSHA256 = "([0-9a-f]{64})"`)
	jsSurfSwiftContractRe = regexp.MustCompile(`public static let fariContractSHA256: Swift\.String = "([0-9a-f]{64})"`)
	jsSurfSwiftSourceRe   = regexp.MustCompile(`public static let sourceSHA256: Swift\.String = "([0-9a-f]{64})"`)
)

func jsSurfExtractDigest(t *testing.T, re *regexp.Regexp, src []byte, label string) string {
	t.Helper()
	m := re.FindSubmatch(src)
	if len(m) != 2 {
		t.Fatalf("could not extract %s from emitted source", label)
	}
	return string(m[1])
}

func TestEmitJSSurfaceSelectionAndTaskStepsParity(t *testing.T) {
	fixtures := []struct {
		file       string
		hasMachine bool
	}{
		{file: "selection.fari", hasMachine: true},
		{file: "task_steps.fari", hasMachine: false},
	}

	for _, fx := range fixtures {
		t.Run(fx.file, func(t *testing.T) {
			path := filepath.Join("..", "surface", "testdata", fx.file)
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}

			// Emit Go HTML, Swift Surface, and JS Surface on the exact same input.
			goOut, err := EmitGoHTML(src, "surf")
			if err != nil {
				t.Fatalf("EmitGoHTML(%s): %v", fx.file, err)
			}
			swiftOut, err := EmitSwiftSurface(src, "Surf")
			if err != nil {
				t.Fatalf("EmitSwiftSurface(%s): %v", fx.file, err)
			}

			goContract := jsSurfExtractDigest(t, jsSurfGoContractRe, goOut, "Go FariContractSHA256")
			goSource := jsSurfExtractDigest(t, jsSurfGoSourceRe, goOut, "Go SourceSHA256")
			swiftContract := jsSurfExtractDigest(t, jsSurfSwiftContractRe, swiftOut, "Swift fariContractSHA256")
			swiftSource := jsSurfExtractDigest(t, jsSurfSwiftSourceRe, swiftOut, "Swift sourceSHA256")

			for _, format := range []JSFormat{JSFormatESM, JSFormatCJS, JSFormatIIFE} {
				opt := JSOptions{
					Format:    format,
					Global:    "TestSurface",
					EmitDTS:   true,
					JSDoc:     true,
					SourceMap: true,
				}
				js1, err := EmitJSSurface(src, opt)
				if err != nil {
					t.Fatalf("EmitJSSurface(%s, %s) #1: %v", fx.file, format, err)
				}
				js2, err := EmitJSSurface(src, opt)
				if err != nil {
					t.Fatalf("EmitJSSurface(%s, %s) #2: %v", fx.file, format, err)
				}
				if !bytes.Equal(js1.Code, js2.Code) {
					t.Fatalf("%s format=%s non-deterministic code", fx.file, format)
				}
				if !bytes.Equal(js1.DTS, js2.DTS) {
					t.Fatalf("%s format=%s non-deterministic .d.ts", fx.file, format)
				}
				assertSafeJSOutput(t, js1.Code)

				// Byte-identical FARI_CONTRACT_SHA256 & SOURCE_SHA256 against Go HTML & Swift Surface.
				if js1.FARIContractSHA256 != goContract {
					t.Fatalf("%s contract SHA-256 mismatch: JS=%s vs Go=%s", fx.file, js1.FARIContractSHA256, goContract)
				}
				if js1.FARIContractSHA256 != swiftContract {
					t.Fatalf("%s contract SHA-256 mismatch: JS=%s vs Swift=%s", fx.file, js1.FARIContractSHA256, swiftContract)
				}
				if js1.SourceSHA256 != goSource || js1.SourceSHA256 != swiftSource {
					t.Fatalf("%s source SHA-256 mismatch: JS=%s Go=%s Swift=%s", fx.file, js1.SourceSHA256, goSource, swiftSource)
				}

				code := string(js1.Code)
				dts := string(js1.DTS)
				for _, want := range []string{
					`FARI_CONTRACT_SHA256 = "` + goContract + `"`,
					`SOURCE_SHA256 = "` + goSource + `"`,
					"function decodeModel(",
					"function encodeModel(",
					"function decodeIntent(",
					"function encodeIntent(",
					"function render(",
					"bindingFor(slot)",
				} {
					if !strings.Contains(code, want) {
						t.Errorf("%s format=%s missing %q", fx.file, format, want)
					}
				}

				if fx.hasMachine {
					for _, want := range []string{
						"function decodeState(",
						"function encodeState(",
						"function initialState(",
						"function update(",
						"class MachineStore {",
						"getSnapshot()",
						"subscribe(listener)",
						"send(event)",
						"dispatch(event)",
						"dispatchWithSignal(event, signal)",
						"reset()",
						"get lastError()",
					} {
						if !strings.Contains(code, want) {
							t.Errorf("%s format=%s missing machine symbol %q", fx.file, format, want)
						}
					}
					if !strings.Contains(dts, "export declare class MachineStore {") {
						t.Errorf("%s format=%s .d.ts missing MachineStore declaration", fx.file, format)
					}
				} else {
					if strings.Contains(code, "class MachineStore") {
						t.Errorf("%s should not emit MachineStore for stateless surface", fx.file)
					}
					if !strings.Contains(code, "typeof _mv === 'string'") {
						t.Errorf("%s expected safe enum/tagged match dispatch in render()", fx.file)
					}
				}
			}
		})
	}
}
