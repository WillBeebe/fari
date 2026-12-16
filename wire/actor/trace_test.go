package actor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/link"
)

func TestActorTraceOptions(t *testing.T) {
	o, err := ParseOptions(nil, io.Discard)
	if err != nil || o != (Options{Timeout: 30 * time.Second}) {
		t.Fatal(o, err)
	}
	o, err = ParseOptions([]string{"-memory", "my store", "-json", "-wav", "take.wav", "-timeout=3s"}, io.Discard)
	if err != nil || o != (Options{Memory: "my store", JSON: true, WAV: "take.wav", Timeout: 3 * time.Second}) {
		t.Fatal(o, err)
	}
	if _, err = ParseOptions([]string{"-help"}, io.Discard); !errors.Is(err, flag.ErrHelp) {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-timeout", "0"}, {"-timeout=-1s"}, {"-text", "-json"}, {"other"}, {"-seat", "test"}} {
		if _, err := ParseOptions(args, io.Discard); err == nil {
			t.Fatal("accepted", args)
		}
	}
}

func TestActorTraceAwaitOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	m, err := NewMesh(ctx, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for _, name := range []string{"ada", "luna", "lyra"} {
		if err := m.Spawn(name, func(_ context.Context, msg Message) (Reply, error) {
			if msg.Receipt.Kind == "teach" {
				return Reply{Kind: "which", Line: 7}, nil
			}
			return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 8}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := m.Send("ada", "luna", "one", "teach", []uint16{4, 1})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Send("luna", "lyra", "two", "say", []uint16{4, 2})
	if err != nil {
		t.Fatal(err)
	}
	var results []Result
	for _, future := range []*Future{b, a} {
		r, err := future.Await(ctx)
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, r)
	}
	var out bytes.Buffer
	if err := Render(results, Options{}, &out); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"1  two  luna → lyra  <say><04><02>", "2  one  ada → luna  <teach><04><01>", "luna → ada  <which>  (line 7)", "3 actors  2 exchanges  4 verified frames"} {
		if !strings.Contains(out.String(), part) {
			t.Fatal(out.String())
		}
	}
	out.Reset()
	if err := Render(results, Options{JSON: true}, &out); err != nil {
		t.Fatal(err)
	}
	got, err := DecodeResults(out.Bytes())
	if err != nil || !reflect.DeepEqual(got, results) {
		t.Fatal(got, err)
	}
	out.Reset()
	wav := filepath.Join(t.TempDir(), "take.wav")
	if err := Render(results, Options{Text: true, WAV: wav}, &out); err != nil || out.String() != "B\nB\nA\n" {
		t.Fatal(out.String(), err)
	}
	data, err := os.ReadFile(wav)
	if err != nil || len(data) <= 44 || string(data[:4]) != "RIFF" {
		t.Fatal("invalid WAV", err)
	}
	out.Reset()
	if err := Render(results[:1], Options{WAV: wav}, &out); !os.IsExist(err) || out.Len() != 0 {
		t.Fatal("overwrote recording or leaked output", err)
	}
	if after, err := os.ReadFile(wav); err != nil || !bytes.Equal(data, after) {
		t.Fatal("WAV changed")
	}
	if entries, err := os.ReadDir(filepath.Dir(wav)); err != nil || len(entries) != 1 {
		t.Fatal("left temporary files")
	}
}

func TestActorTraceInvalid(t *testing.T) {
	q := link.Receipt{ID: strings.Repeat("a", 64), Root: strings.Repeat("b", 64), From: "a", Kind: "say", Seq: 1, Tokens: []uint16{4, 0}}
	a := link.Receipt{ID: strings.Repeat("c", 64), Root: strings.Repeat("d", 64), From: "b", Kind: "refer", Seq: 2, ReplyTo: q.ID, Tokens: []uint16{}}
	r := Result{From: "left", To: "right", Ticket: "invite", Request: q, Response: a, ReplyLine: 4}
	line, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = DecodeResults(line); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{nil, {}, line[:10], append(bytes.Clone(line), '!'),
		bytes.Replace(line, []byte("[4,0]"), []byte("[4,null]"), 1),
		bytes.Replace(line, []byte("{"), []byte("{\"From\":\"fake\","), 1),
		bytes.Join([][]byte{line, line}, []byte("\n")),
	} {
		if _, err := DecodeResults(data); err == nil {
			t.Fatal("accepted malformed trace")
		}
	}
	for _, mutate := range []func(*Result){
		func(r *Result) { r.To = r.From },
		func(r *Result) { r.Ticket = "invalid name" },
		func(r *Result) { r.ReplyLine = 0 },
		func(r *Result) { r.Request.ReplyTo = r.Response.ID },
		func(r *Result) { r.Request.From = "b" },
		func(r *Result) { r.Request.Kind = "echo" },
		func(r *Result) { r.Request.Tokens = []uint16{} },
		func(r *Result) { r.Response.From = "a" },
		func(r *Result) { r.Response.Seq = 1 },
		func(r *Result) { r.Response.ReplyTo = r.Response.ID },
		func(r *Result) { r.Response.Kind = "say" },
		func(r *Result) { r.Response.Tokens = []uint16{16} },
		func(r *Result) { r.Response.Tokens = make([]uint16, 257) },
		func(r *Result) { r.Response.ID = r.Request.ID },
		func(r *Result) { r.Response.Root = r.Request.Root },
		func(r *Result) { r.Response.Root = strings.Repeat("x", 64) },
	} {
		bad := r
		mutate(&bad)
		if err := Render([]Result{bad}, Options{}, io.Discard); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	r.Response.Tokens = []uint16{3}
	path := filepath.Join(t.TempDir(), "bad.wav")
	var out bytes.Buffer
	if err := Render([]Result{r}, Options{Text: true, WAV: path}, &out); err == nil || out.Len() != 0 {
		t.Fatal("partial text", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("published invalid score")
	}
}
