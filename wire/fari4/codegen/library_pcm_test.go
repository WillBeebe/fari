package codegen

import (
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestGoPCMChunkABI(t *testing.T) {
	mod := checkTestModule(t, `fari 4
type Clip = PCM<16000,1,320>
type Faster = PCM<48000,1,320>
type Stereo = PCM<16000,2,160>
type Largest = PCM<48000,2,16384>

export refrain samples(p: PCM<16000,1,320>) -> PCM<16000,1,320> ! {}
    return p
end

export refrain relay(p: { clip: Clip }) -> Clip ! {}
    return p.clip
end
`, spec.TargetGoLibrary)
	goSrc, diag := EmitGoLibrary(mod, LibraryOptions{Package: "audio"})
	if diag != nil {
		t.Fatal(diag)
	}
	runGeneratedLibTest(t, "audio", goSrc, `package audio

import (
	"reflect"
	"testing"
)

func TestSamples(t *testing.T) {
	var identity func(Clip) (Clip, error) = Samples
	var input Clip
	var frames *[320][1]int16 = &input.Frames
	frames[0][0], frames[319][0] = -32768, 32767
	if rate := reflect.TypeOf(input).Field(0).Tag.Get("fari"); rate != "pcm,16000" {
		t.Fatalf("lost PCM rate: %q", rate)
	}
	got, err := identity(input)
	if err != nil || got != input {
		t.Fatalf("chunk changed in transit: %v", err)
	}
	got.Frames[0][0]++
	if input.Frames[0][0] != -32768 {
		t.Fatal("write to output changed input")
	}
	if got, err := Relay(map[string]any{"clip": input}); err != nil || got != input {
		t.Fatalf("valid row failed: %v", err)
	}
	for _, invalid := range []any{Faster{}, Stereo{}, Largest{}, [320][1]int16{}, nil} {
		if _, err := Relay(map[string]any{"clip": invalid}); err == nil {
			t.Errorf("accepted %T at wrong PCM boundary", invalid)
		}
	}
}
`)
}

func TestGoPCMUnsupportedShape(t *testing.T) {
	for _, tc := range []struct {
		name, declaration, want string
	}{
		{"zero rate", "type Clip = PCM<0,1,320>", "positive"},
		{"zero channels", "type Clip = PCM<16000,0,320>", "positive"},
		{"zero frames", "type Clip = PCM<16000,1,0>", "positive"},
		{"symbolic", `export refrain relay<N: Nat>(p: PCM<16000,1,N>) -> PCM<16000,1,N> ! {}
    return p
end`, "constant"},
		{"nested overflow", "type Clip = Option<PCM<48000,2,16385>>", "32768"},
		{"type argument", `refrain tagged<T: Type>(x: Bool) -> Bool ! {}
    return x
end
export refrain checked() -> Bool ! {}
    return tagged::<PCM<16000,2,2000000>>(true)
end`, "32768"},
		{"uint64 overflow", "type Clip = PCM<48000,2,9223372036854775808>", "32768"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := checkTestModule(t, "fari 4\n"+tc.declaration+"\n", spec.TargetCheck)
			check := func(d *spec.Diag) {
				t.Helper()
				if d == nil || d.Code != spec.ErrTarget || !strings.Contains(d.Message, tc.want) {
					t.Fatalf("expected F4-TARGET containing %q, got %v", tc.want, d)
				}
			}
			_, diag := CheckTargetAdmission(mod, spec.TargetGoLibrary)
			check(diag)
			_, diag = EmitGoLibrary(mod, LibraryOptions{Package: "audio"})
			check(diag)
			_, diag = EmitGoExec(mod, nil, "")
			check(diag)
		})
	}
}
