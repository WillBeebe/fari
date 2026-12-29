package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/internal/player"
)

func TestLocalTrace(t *testing.T) {
	cases := []struct {
		source   string
		decision string
		output   string
		token    bool
	}{
		{
			source: "fari 3\ninput <01><03>\ncall = a <say> $input",
			token:  true,
		},
		{
			source:   "fari 5\nexport application answer\nexport pure fn result() -> Bool\n  true\nend",
			decision: "result",
			output:   "result returned true",
		},
	}
	for _, tc := range cases {
		body, err := json.Marshal(map[string]string{"source": tc.source, "decision": tc.decision})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/player/trace", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		localTrace(resp, req)
		if resp.Code != http.StatusOK || resp.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("trace returned %d: %s", resp.Code, resp.Body.String())
		}
		var trace player.Result
		if err := json.Unmarshal(resp.Body.Bytes(), &trace); err != nil {
			t.Fatal(err)
		}
		if trace.Error != "" || len(trace.Events) == 0 {
			t.Fatalf("trace did not execute: %+v", trace)
		}
		event := trace.Events[len(trace.Events)-1]
		if tc.token && (len(event.Tokens) != 2 || event.Tokens[0] != 1 || event.Tokens[1] != 3) {
			t.Fatalf("missing message tokens: %+v", event)
		}
		if tc.output != "" && !strings.Contains(event.Output, tc.output) {
			t.Fatalf("unexpected application result: %+v", event)
		}
	}
}
