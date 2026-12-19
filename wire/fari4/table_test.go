package fari4

import (
	"encoding/json"
	"strings"
	"testing"
)

const tableSource = `fari 4
choice Status
    Active
    Blocked
    Accepted
    Other
end

choice Bucket
    Running
    Stuck
    Ok
    Pending
end

refrain base(s: Status) -> Bucket ! {}
    return match s
        Active   -> Running
        Blocked  -> Stuck
        Accepted -> Ok
        Other    -> Pending
    end
end

export decision bucket(s: Status, attention: Bool) -> Bucket ! {}
    return match s | attention
        Accepted | _     -> Ok
        _        | true  -> Stuck
        _        | false -> base(s)
    end
end

export refrain tone(b: Bucket) -> Ascii<1,16> ! {}
    return match b
        Running -> "tone-info"
        Stuck   -> "tone-warn"
        Ok      -> "tone-ok"
        Pending -> "tone-muted"
    end
end

export refrain hot(b: Bucket) -> Bool ! {}
    return match b
        Running -> true
        Stuck   -> true
        Ok      -> false
        Pending -> false
    end
end
`

func TestCompileTables(t *testing.T) {
	out, err := CompileTables([]byte(tableSource))
	if err != nil {
		t.Fatal(err)
	}
	var got tableFile
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got.ABI != TableABI || len(got.SourceSHA256) != 64 || len(got.Tables) != 3 {
		t.Fatalf("unexpected header: %+v", got)
	}
	bucket := got.Tables[0]
	if bucket.Name != "bucket" || bucket.Result != "Bucket" || len(bucket.Inputs) != 2 {
		t.Fatalf("unexpected table: %+v", bucket)
	}
	if strings.Join(bucket.Inputs[0].Values, ",") != "Active,Blocked,Accepted,Other" || bucket.Inputs[0].Type != "Status" {
		t.Fatalf("unexpected first input: %+v", bucket.Inputs[0])
	}
	if strings.Join(bucket.Inputs[1].Values, ",") != "false,true" || bucket.Inputs[1].Type != "Bool" {
		t.Fatalf("unexpected second input: %+v", bucket.Inputs[1])
	}
	// Row-major: status varies slowest, attention fastest, false before true.
	if rows := strings.Join(bucket.Rows, ","); rows != "Running,Stuck,Stuck,Stuck,Ok,Ok,Pending,Stuck" {
		t.Fatalf("bucket rows = %s", rows)
	}
	if rows := strings.Join(got.Tables[1].Rows, ","); got.Tables[1].Name != "tone" || rows != "tone-info,tone-warn,tone-ok,tone-muted" {
		t.Fatalf("tone rows = %s", rows)
	}
	if rows := strings.Join(got.Tables[2].Rows, ","); got.Tables[2].Name != "hot" || got.Tables[2].Result != "Bool" || rows != "true,true,false,false" {
		t.Fatalf("hot rows = %s", rows)
	}
	again, err := CompileTables([]byte(tableSource))
	if err != nil || string(again) != string(out) {
		t.Fatal("nondeterministic table output", err)
	}
	if !strings.HasSuffix(string(out), "}\n") || strings.Contains(string(out), "\\u003c") {
		t.Fatalf("unexpected JSON spelling:\n%s", out)
	}
}

func TestCompileTablesRejects(t *testing.T) {
	head := "fari 4\nchoice Bit\n    Zero\n    One\nend\n"
	for name, src := range map[string]string{
		"no export": head + "refrain flip(b: Bit) -> Bit ! {}\n    return match b\n        Zero -> One\n        One -> Zero\n    end\nend\n",
		"payload input": "fari 4\nchoice Status\n    Ready\n    Blocked(reason: Ascii<1,8>)\nend\n" +
			"export refrain ok(s: Status) -> Bool ! {}\n    return match s\n        Ready -> true\n        Blocked(_) -> false\n    end\nend\n",
		"number input":  "fari 4\nexport refrain same(n: Range<0,9>) -> Range<0,9> ! {}\n    return n\nend\n",
		"generic":       head + "export refrain keep<T: Data>(x: T, b: Bit) -> T ! {}\n    return x\nend\n",
		"option result": head + "export refrain maybe(b: Bit) -> Option<Bit> ! {}\n    return match b\n        Zero -> None\n        One -> Some(One)\n    end\nend\n",
		"not fari 4":    "fari 2\n",
		"stylesheet":    "fari 4\nexport stylesheet x\nrule \".x\"\n color = \"red\"\nend\nend\n",
	} {
		if out, err := CompileTables([]byte(src)); err == nil {
			t.Errorf("%s: accepted\n%s", name, out)
		}
	}
	// Thirteen Boolean inputs would need 8192 rows; nine exceed the input limit.
	var args []string
	for i := 0; i < 9; i++ {
		args = append(args, string(rune('a'+i))+": Bool")
	}
	wide := "fari 4\nexport refrain wide(" + strings.Join(args, ", ") + ") -> Bool ! {}\n    return a\nend\n"
	if _, err := CompileTables([]byte(wide)); err == nil || !strings.Contains(err.Error(), "inputs") {
		t.Errorf("accepted nine inputs: %v", err)
	}
}
