package motion

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func TestGameChecks(t *testing.T) {
	const fn = "fn step()\nreturn 1\nend\n"
	for _, body := range []string{
		"state cells[65537]\n" + fn,
		"state cells[65536]\nstate other[1]\n" + fn,
		"state v = 0\nstate v = 1\n" + fn,
		"fn step()\ncall step()\nend\n",
		fn + "fn other()\ncall step(1)\nend\n",
		"fn step()\nlet x = 2\nset x = 4\nend\n",
		"fn step()\nwhen 1\nlet x = 2\nend\nreturn x\nend\n",
		"fn start(x)\nend\n",
		"fn step()\nrepeat i 4097\nend\nend\n",
		"fn step()\ncall document.body()\nend\n",
		fn + "scene\nnode script\nend\nend\n",
		fn + "scene\nnode div bad.class\nend\nend\n",
		fn + "scene\nnode span\ntext \"{missing}\"\nend\nend\n",
		fn + "scene\nrepeat i 100\nrepeat j 100\nend\nend\nend\n",
		fn + "scene\nafter 1 step() 1\nend\n",
		fn + "scene\nafter 20 step() 1\nafter 30 step() 1\nend\n",
		fn + "scene\nend\n" + fn,
	} {
		if _, err := Compile([]byte("fari 4\nexport game test\n"+body+"end\n"), "game"); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
}
func TestGameHeadless(t *testing.T) {
	src := []byte(`fari 4
export game test
state cells[2]
fn start()
 set cells(0) = 1
end
fn add(i)
 set cells(i) = cells(i) + 1
 return cells(i)
end
fn cost()
 repeat i 4096
  repeat j 4096
  end
 end
end
scene
 node button piece
  click add(0)
  text "</script>{cells(0)}"
 end
end
end`)
	p, err := Compile(src, "game")
	if err != nil {
		t.Fatal(err)
	}
	other, err := Compile(src, "game")
	if err != nil || !bytes.Equal(p.JS, other.JS) || strings.Contains(string(p.JS), "</script>") {
		t.Fatal("unsafe or unstable output")
	}
	if _, err := Compile(src, "canvas"); err == nil {
		t.Fatal("cross-target compilation")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node unavailable")
	}
	js := string(p.JS) + `
 const a=require("node:assert/strict"),g=module.exports();
 a.equal(g.add(0),2); a.equal(g.add(0),3); a.equal(module.exports().add(0),2);
 a.throws(()=>g.add(2), RangeError); a.throws(()=>g.add(.5), RangeError);
 a.throws(()=>g.add(NaN), RangeError); a.throws(()=>g.add(), TypeError);
 a.throws(()=>g.cost(), /step limit/); a.equal(g.add(0),4);
 `
	if out, err := exec.Command("node", "-e", js).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
}
