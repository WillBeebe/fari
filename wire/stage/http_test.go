package stage

import (
	"bytes"
	"errors"
	"io"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestServeRegistration(t *testing.T) {
	var s Session
	for _, tc := range []struct {
		path   string
		tokens []uint16
	}{
		{"", []uint16{4, 8}},
		{"hello", []uint16{4, 8}},
		{"/%61", []uint16{4, 8}},
		{"/", nil},
		{"/", []uint16{4}},
		{"/", []uint16{1, 1}},
		{"/", []uint16{4, 16}},
		{"/", make([]uint16, 4098)},
	} {
		if err := s.Serve(7, tc.path, tc.tokens); err == nil || !strings.Contains(err.Error(), "line 7") || len(s.routes) != 0 {
			t.Fatal("invalid registration", err)
		}
	}
	v := []uint16{4, 8, 6, 9}
	if err := s.Serve(2, "/Hello-1_test", v); err != nil {
		t.Fatal(err)
	}
	v[0] = 5
	if s.Serve(3, "/Hello-1_test", v) == nil || s.routes["/Hello-1_test"] != "Hi\n" {
		t.Fatal("response changed")
	}
	boundary := make([]uint16, 4096)
	for i := range boundary {
		boundary[i] = 4
	}
	if err := s.Serve(4, "/", boundary); err != nil || len(s.routes["/"]) != 2049 {
		t.Fatal("4096 symbol boundary", err)
	}
}

func TestRoutesHTTP(t *testing.T) {
	routes := Routes{"/": "root\n", "/hello": "Hi\n", "//hello": "double\n"}
	for _, tc := range []struct {
		method, path string
		code         int
		body         string
	}{
		{"GET", "/hello", 200, "Hi\n"},
		{"GET", "/hello?name=ignored", 200, "Hi\n"},
		{"HEAD", "/hello", 200, ""},
		{"GET", "//hello", 200, "double\n"},
		{"GET", "/hello/", 404, "Not Found\n"},
		{"GET", "/%68ello", 404, "Not Found\n"},
		{"GET", "/a/../hello", 404, "Not Found\n"},
		{"HEAD", "/missing", 404, ""},
		{"POST", "/", 405, "Method Not Allowed\n"},
	} {
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.code || w.Body.String() != tc.body || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("%s %s got %d %q", tc.method, tc.path, w.Code, w.Body)
		}
		if tc.code == 405 && w.Header().Get("Allow") != "GET, HEAD" {
			t.Error("missing Allow")
		}
		if tc.code == 200 && tc.method == "HEAD" && w.Header().Get("Content-Length") != "3" {
			t.Error("wrong length")
		}
	}
}

type rejectAnnouncement struct{ bytes.Buffer }

func (b *rejectAnnouncement) Write(p []byte) (int, error) {
	b.Buffer.Write(p)
	return 0, io.ErrClosedPipe
}

func TestListenLoopback(t *testing.T) {
	routes := Routes{"/": "hello\n"}
	for _, port := range []int{-1, 65536} {
		if Listen(routes, port, io.Discard) == nil {
			t.Fatalf("accepted %d", port)
		}
	}
	var b rejectAnnouncement
	if err := Listen(routes, 0, &b); !errors.Is(err, io.ErrClosedPipe) || !regexp.MustCompile("^http://127[.]0[.]0[.]1:[1-9][0-9]*/\n$").MatchString(b.String()) {
		t.Fatalf("announcement %q, %v", b.String(), err)
	}
}
