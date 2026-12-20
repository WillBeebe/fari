package codegen

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestGoLibraryUIntDivision(t *testing.T) {
	mod := checkTestModule(t, `fari 4
export decision capacity(channels: UInt) -> UInt ! {}
    let limit = 18446744073709551615
    if channels == 0
        return 0
    end
    return limit / channels
end
export decision split(frames: UInt) -> UInt ! {}
    return frames / 2
end
`, spec.TargetGoLibrary)
	src, diag := EmitGoLibrary(mod, LibraryOptions{Package: "sizes"})
	if diag != nil {
		t.Fatal(diag)
	}
	runGeneratedLibTest(t, "sizes", src, `package sizes
import "testing"

func TestQuotients(t *testing.T) {
	const max = ^uint64(0)
	for _, n := range []uint64{0, 1, 2, 3, 16000, max-1, max} {
		var want uint64
		if n > 0 {
			want = max/n
		}
		if got, err := Capacity(n); err != nil || got != want {
			t.Fatalf("capacity(%d) = %d, %v, want %d", n, got, err, want)
		}
		if got, err := Split(n); err != nil || got != n/2 {
			t.Fatalf("split(%d) = %d, %v", n, got, err)
		}
	}
}
`)
}
