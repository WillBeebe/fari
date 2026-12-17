package compare

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/link"
)

func TestCompareActorsParallelAndGoFirstError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	dir := t.TempDir()
	stub := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	boxes := filepath.Join(dir, "mailboxes")
	goSlowErr := stub("go-slow-err", "sleep 0.08\necho 'go failure' >&2\nexit 1")
	rustFastErr := stub("rust-fast-err", "echo 'rust failure' >&2\nexit 1")
	err := Actors(goSlowErr, rustFastErr, []string{"-mailbox", boxes, "-peer", "local=loopback"}, io.Discard, io.Discard)
	if err == nil || !strings.HasPrefix(err.Error(), "Go actors:") {
		t.Fatalf("expected Go-first error precedence, got %v", err)
	}

	// Both succeed sleeping 80ms in parallel -> well below 500ms.
	mkRow := func(seed string) string {
		id := func(n int) string { return strings.Repeat(seed[n:n+1], 64) }
		row := actor.Result{
			From: "ada", To: "luna", Ticket: "knock", ReplyLine: 8,
			Request:  link.Receipt{ID: id(0), Root: id(1), From: "a", Seq: 1, Kind: "say", Tokens: []uint16{4, 1}},
			Response: link.Receipt{ID: id(2), Root: id(3), From: "b", Seq: 2, Kind: "echo", Tokens: []uint16{4, 2}, ReplyTo: id(0)},
		}
		var b bytes.Buffer
		_ = json.NewEncoder(&b).Encode(row)
		return b.String()
	}
	okGo := stub("go-sleep", "sleep 0.08\nprintf '%s' '"+mkRow("1234")+"'")
	okRust := stub("rust-sleep", "sleep 0.08\nprintf '%s' '"+mkRow("abcd")+"'")
	start := time.Now()
	if err := Actors(okGo, okRust, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("parallel Actors failed: %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("parallel Actors took too long: %v", time.Since(start))
	}

	// Remote SSH peer keeps serial execution: if Go fails, Rust must not run.
	sentinel := filepath.Join(dir, "rust-ran")
	rustSentinel := stub("rust-sentinel", "touch "+sentinel+"\nprintf ''")
	if err := Actors(goSlowErr, rustSentinel, []string{"-mailbox", boxes, "-peer", "node=/usr/bin/false"}, io.Discard, io.Discard); err == nil || !strings.HasPrefix(err.Error(), "Go actors:") {
		t.Fatalf("expected Go error on remote peer, got %v", err)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("remote peer unexpectedly ran Rust after Go failure")
	}
}

func TestIsHex64AndCompareBinariesParallel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX shell")
	}
	goodLower := strings.Repeat("0123456789abcdef", 4)
	goodUpper := strings.Repeat("0123456789ABCDEF", 4)
	if !isHex64(goodLower) || !isHex64(goodUpper) {
		t.Fatal("rejected valid 64-hex string")
	}
	for _, bad := range []string{"", goodLower[:63], goodLower + "0", "g" + goodLower[1:], goodLower[:63] + "z"} {
		if isHex64(bad) {
			t.Fatalf("accepted invalid 64-hex %q", bad)
		}
	}

	dir := t.TempDir()
	stub := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := stub("a", "sleep 0.08\nprintf '%s' '"+string(sampleTrace("123"))+"'")
	b := stub("b", "sleep 0.08\nprintf '%s' '"+string(sampleTrace("abc"))+"'")
	start := time.Now()
	var out bytes.Buffer
	if err := Streams(a, b, nil, &out, io.Discard, nil); err != nil {
		t.Fatalf("parallel Streams failed: %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("parallel Streams took too long: %v", time.Since(start))
	}
}
