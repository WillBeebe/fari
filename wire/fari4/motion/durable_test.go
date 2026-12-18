package motion

import (
	"bytes"
	"os/exec"
	"testing"
)

func TestDurableDeclarations(t *testing.T) {
	const fn = "fn step()\nreturn 1\nend\n"
	for _, body := range []string{
		"durable v = 0\n",
		"durable v[0]\n",
		"durable v[65536]\nstate extra[1]\n",
		"state v[1]\ndurable v[1]\n",
		"state vSave = 2\ndurable v[1]\n",
		"durable v[1]\nfn vClear()\nend\n",
		"durable v[1]\nstate vStatus[2]\n",
		"durable v[1]\nfn bad()\ncall vSave(1)\nend\n",
		"state v[1]\nfn bad()\ncall vSave()\nend\n",
	} {
		if _, err := Compile([]byte("fari 4\nexport game test\n"+body+fn+"end\n"), "game"); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
	p, err := Compile([]byte("fari 4\nexport game test\nstate v[3]\n"+fn+"end\n"), "game")
	if err != nil || bytes.Contains(p.JS, []byte("localStorage")) {
		t.Fatalf("ordinary game received storage code: %v", err)
	}
}

func TestDurableStorage(t *testing.T) {
	src := []byte(`fari 4
export game forecast
durable ledger[2]
durable other[2]
state initial = 0
fn start()
    set initial = ledger(0)
end
fn first()
    return initial
end
fn change(n)
    set ledger(0) = n
    set ledger(1) = n + 1
end
fn value(i)
    return ledger(i)
end
fn save()
    return ledgerSave()
end
fn status()
    return ledgerStatus()
end
fn forget()
    return ledgerClear()
end
fn another()
    set other(0) = 17
    call otherSave()
end
end`)
	p, err := Compile(src, "game")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node unavailable")
	}
	js := string(p.JS) + `
 const a = require('node:assert/strict'), create = module.exports;
 const db = new Map(), key = 'fari:game:v1:forecast:ledger:2';
 const store = {
   getItem: k => db.get(k) ?? null,
   setItem: (k,v) => db.set(k,v),
   removeItem: k => db.delete(k)
 };
 Object.defineProperty(globalThis, 'localStorage', {configurable:true, value:store});
 const first = create();
 a.equal(first.status(),1);
 first.change(4.5);
 a.equal(create().first(),0); // save must be explicit
 a.equal(first.save(),1);
 first.another();
 a.equal(db.size,2);
 const next = create();
 a.equal(next.first(),4.5); // restored before start
 a.equal(next.value(1),5.5);
 a.equal(next.forget(),1);
 a.equal(next.value(1),0);
 a.equal(create().first(),0);
 a.equal(db.size,1);
 for (const raw of ['{','[5]','[5,6,7]','[5,"6"]','[5,null]','[5,1e999]','{}']) {
   db.set(key,raw);
   const invalid = create();
   a.equal(invalid.status(),0);
   a.equal(invalid.first(),0);
   a.equal(invalid.value(1),0);
 }
 a.equal(first.save(),1);
 store.setItem = () => {throw Error("quota")};
 next.change(91);
 a.equal(next.save(),0);
 a.equal(next.status(),0);
 a.equal(next.value(0),91);
 a.equal(create().first(),4.5);
 Object.defineProperty(globalThis,'localStorage',{get(){throw Error("blocked")}});
 const local = create();
 a.equal(local.status(),0);
 local.change(10);
 a.equal(local.save(),0);
 a.equal(local.value(0),10);
 a.equal(local.forget(),0);
 a.equal(local.value(0),0);
 `
	if out, err := exec.Command("node", "-e", js).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
}
