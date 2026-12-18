package motion

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestRejectedPrograms(t *testing.T) {
	const rect = "rect(1,2,3,4,5)\n"
	const grid = "grid x y (0,0,10,10,1,1) limit 4096\n"
	for name, body := range map[string]string{
		"duplicate":  "input x\ninput x\n" + rect,
		"late":       "let n = 1\ninput x\n" + rect,
		"scope":      "when 1\nlet x = 3\nelse\ncircle(x,0,1,2)\nend\n",
		"grid scope": grid + rect + "end\ncircle(x,y,1,2)\n",
		"nest":       grid + grid + rect + "end\nend\n",
		"second":     grid + rect + "end\n" + grid + rect + "end\n",
		"limit":      strings.Replace(grid, "4096", "4097", 1) + rect + "end\n",
		"ops":        grid + strings.Repeat(rect, 17) + "end\n",
		"depth":      strings.Repeat("when 1\n", 9) + rect + strings.Repeat("end\n", 9),
		"arity":      "line(1,2,3,4)\n",
		"injection":  "rect(1,2,3,4,5); foo()\n",
		"empty":      "input x\n",
		"output":     "output y = 2\n" + rect,
		"trailing":   rect + "end\n" + rect,
		"prototype":  "input constructor\n" + rect,
		"bad clause": "else\n" + rect,
		"large":      strings.Repeat(rect, 513),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Compile([]byte("fari 4\nexport canvas scene\n"+body+"end\n"), "canvas"); err == nil {
				t.Fatal("invalid canvas accepted")
			}
		})
	}
	for _, body := range []string{"input t\n", "output z = 1\noutput z = 2\n", rect, "output x = unknown\n"} {
		if _, err := Compile([]byte("fari 4\nexport animation scene\n"+body+"end\n"), "animation"); err == nil {
			t.Errorf("invalid animation accepted %q", body)
		}
	}
}

func TestBoundedExecutionAndInPlaceUpdates(t *testing.T) {
	var script strings.Builder
	script.WriteString("'use strict'; const assert=require('node:assert/strict');\n")
	for _, source := range []string{
		"fari 4\nexport animation swap\ninput a\ninput b\ninput divisor\noutput a = b\noutput b = a / divisor\nend",
		"fari 4\nexport canvas dots\ninput w\ninput step\ngrid x y (0,0,w,1e90,step,step) limit 3\nwhen x > 0\ncircle(x,y,max(1,step),1)\nelse\nrect(x,y,step,step,0)\nend\nend\nend",
	} {
		src := []byte(source)
		p, err := Compile(src, Detect(src))
		if err != nil {
			t.Fatal(err)
		}
		script.Write(p.JS)
	}
	script.WriteString(`
 const s={a:1,b:3,divisor:0};
 assert.throws(()=>fari_swap(s,s),RangeError);
 assert.deepEqual(s,{a:1,b:3,divisor:0});
 s.divisor=1;
 assert.equal(fari_swap(s,s),s);
 assert.deepEqual(s,{a:3,b:1,divisor:1});
 const calls=[], pen={circle:(...x)=>calls.push(x),rect:(...x)=>calls.push(x)};
 assert.equal(fari_dots({w:0,step:1},pen),0);
 assert.equal(fari_dots({w:2,step:0},pen),0);
 assert.equal(fari_dots({w:2,step:-1},pen),0);
 assert.throws(()=>fari_dots({w:Infinity,step:1},pen),RangeError);
 assert.equal(fari_dots({w:2,step:1},pen),3);
 assert.deepEqual(calls,[[0,0,1,1,0],[1,0,1,1],[0,1,1,1,0]]);
 `)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if b, err := exec.CommandContext(ctx, node, "-e", script.String()).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
}
