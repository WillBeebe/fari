package frontend_test

import (
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

func TestJSONForms(t *testing.T) {
	const head = "fari 5\nexport application forms\n\n"
	plain := head + "export choice A\n  json\n  string\nend\n\nexport record B\n  json: Bool json \"b\"\n  a: A\nend\n"
	formed := strings.NewReplacer("choice A", `choice A json "string"`, "record B", `record B json "closed"`).Replace(plain)
	digests := map[string]bool{}
	for _, src := range []string{plain, formed, strings.Replace(plain, "choice A", `choice A json "string"`, 1)} {
		res, diags := frontend.Compile("forms.fari", []byte(src))
		if diags.HasErrors() {
			t.Fatalf("%s\n%s", diags.Error(), src)
		}
		digests[res.Verify.InterfaceDigest] = true
		a, b := res.Program.LookupType("A").Body, res.Program.LookupType("B").Body
		if len(a.Variants) != 2 || a.JSONString != strings.Contains(src, `"string"`) || b.JSONClosed != strings.Contains(src, `"closed"`) {
			t.Errorf("A %+v, B %+v from\n%s", a, b, src)
		}
		text, diags := frontend.Format([]byte(src))
		if diags.HasErrors() {
			t.Fatal(diags.Error())
		}
		again, _ := frontend.Compile("forms.fari", text)
		if again == nil || again.Verify.InterfaceDigest != res.Verify.InterfaceDigest {
			t.Errorf("formatting changed the program:\n%s", text)
		}
	}
	if len(digests) != 3 {
		t.Error("the interface digest does not show the JSON form")
	}
	for _, c := range []struct{ decl, want string }{
		{"export choice A json \"string\"\n  a\n  b(x: Bool)\nend\n", "cannot be a JSON string"},
		{"export choice A json \"closed\"\n  a\nend\n", "only \"string\""},
		{"export record A json \"string\"\n  a: Bool\nend\n", "only \"closed\""},
	} {
		if _, diags := frontend.Compile("forms.fari", []byte(head+c.decl)); !strings.Contains(diags.Error(), c.want) {
			t.Errorf("%s: got %s", c.decl, diags.Error())
		}
	}
}
