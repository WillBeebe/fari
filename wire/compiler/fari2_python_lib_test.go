package compiler

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func py2RunScript(t *testing.T, code, stubs []byte, script string) string {
	t.Helper()
	py3, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 not found: %v", err)
	}
	dir := t.TempDir()
	modPath := filepath.Join(dir, "fari_legacy.py")
	if err := os.WriteFile(modPath, code, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(py3, "-m", "py_compile", modPath).CombinedOutput(); err != nil {
		t.Fatalf("py_compile failed: %v\n%s\n--- fari_legacy.py ---\n%s", err, out, code)
	}
	if len(stubs) > 0 {
		stubPath := filepath.Join(dir, "fari_legacy.pyi")
		if err := os.WriteFile(stubPath, stubs, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(py3, "-c", fmt.Sprintf("import ast, pathlib; ast.parse(pathlib.Path(%q).read_text('utf-8'))", stubPath)).CombinedOutput(); err != nil {
			t.Fatalf("stub ast.parse failed: %v\n%s\n--- fari_legacy.pyi ---\n%s", err, out, stubs)
		}
	}
	if script == "" {
		return ""
	}
	runPath := filepath.Join(dir, "test_run.py")
	if err := os.WriteFile(runPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py3, runPath)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python3 test failed: %v\n%s\n--- fari_legacy.py ---\n%s\n--- test_run.py ---\n%s", err, out, code, script)
	}
	return string(out)
}

func TestCompilePythonLibraryFari1AndFari3(t *testing.T) {
	// Fari 1 basic stream & route
	f1Src := []byte(`fari 1
m = a <say> "hello"
serve /greet $m
`)
	res1, err := CompilePythonLibrary(f1Src, PythonLibraryOptions{Package: "legacy.f1", Stubs: true, Async: true})
	if err != nil {
		t.Fatalf("CompilePythonLibrary(fari 1): %v", err)
	}
	out1 := py2RunScript(t, res1.Code, res1.Stubs, `
import asyncio
import fari_legacy as m

r = m.run()
assert r.greet == "hello"
assert r.routes["/greet"] == "hello"
assert r.source_sha256 == m.SOURCE_SHA256
r2 = asyncio.run(m.async_run((1, 2)))
assert r2 == r
print("F1_OK")
`)
	if !strings.Contains(out1, "F1_OK") {
		t.Fatalf("unexpected f1 output: %s", out1)
	}

	// Fari 3 with 0..63 glyphs and multi-decision blocks
	f3Src := []byte(`fari 3
decision route_sound
    input tone <63>
    class = match tone
        <63> -> "highest"
        <16> -> "middle"
        _    -> "other"
    end
    note = a <say> $tone
    grant class
end
decision passthrough
    input <63><60>
    raw = a <say> $input
end
`)
	res3, err := CompilePythonLibrary(f3Src, PythonLibraryOptions{Stubs: true})
	if err != nil {
		t.Fatalf("CompilePythonLibrary(fari 3): %v", err)
	}
	out3 := py2RunScript(t, res3.Code, res3.Stubs, `
import fari_legacy as m

r = m.route_sound()
assert r.ruling == "grant" and r.value == "highest" and r.last == (63,)
r_mid = m.route_sound(m.RouteSoundInput(tone=(16,)))
assert r_mid.value == "middle"
p = m.passthrough()
assert p.last == (63, 60)
p2 = m.passthrough((42, 63))
assert p2.last == (42, 63)
try:
    m.passthrough((64,))
    raise AssertionError("expected FariValidationError for glyph 64")
except m.FariValidationError:
    pass
print("F3_OK")
`)
	if !strings.Contains(out3, "F3_OK") {
		t.Fatalf("unexpected f3 output: %s", out3)
	}

	// Reject actor and stateful memory programs cleanly
	if _, err := CompilePythonLibrary([]byte("fari 1\nspawn ada\n"), PythonLibraryOptions{}); err == nil {
		t.Fatalf("expected actor rejection")
	}
	if _, err := CompilePythonLibrary([]byte("fari 1\nx = a <say> \"ok\"\nremember $x $x 0.9\n"), PythonLibraryOptions{}); err == nil {
		t.Fatalf("expected remember rejection")
	}
}

func TestCompilePythonLibraryFari2Features(t *testing.T) {
	src := []byte(`fari 2
input score 50
input tag "clean"
input urgent false
set blocked "spam phish"

doubled = score plus score
msg = a <say> "ok"
if tag in blocked
  deny because "blocked tag"
  recourse "remove tag", "appeal"
else
  if doubled >= 100
    grant "pass" because "threshold met"
  else
    defer "review" because "needs review"
  end
end
serve /status $msg
`)
	res, err := CompilePythonLibrary(src, PythonLibraryOptions{Package: "legacy.policy", Stubs: true})
	if err != nil {
		t.Fatalf("CompilePythonLibrary(fari 2): %v", err)
	}
	out := py2RunScript(t, res.Code, res.Stubs, `
import fari_legacy as m

d = m.default_run_input()
assert d.score == 50 and d.tag == "clean" and d.urgent is False

r_ok = m.run(d)
assert r_ok.ruling == "grant"
assert r_ok.value == "pass"
assert r_ok.reason == "threshold met"
assert r_ok.status == "ok"

r_def = m.run(m.RunInput(score=20, tag="clean", urgent=False))
assert r_def.ruling == "defer"
assert r_def.value == "review"

r_den = m.run(m.RunInput(score=90, tag="spam", urgent=True))
assert r_den.ruling == "deny"
assert r_den.reason == "blocked tag"
assert r_den.recourse == ("remove tag", "appeal")

try:
    m.run(m.RunInput(score=True, tag="clean", urgent=False))
    raise AssertionError("expected FariValidationError")
except m.FariValidationError:
    pass
print("F2_OK")
`)
	if !strings.Contains(out, "F2_OK") {
		t.Fatalf("unexpected f2 output: %s", out)
	}
}

func TestCompilePythonLibraryRouteAdaptersWSGIASGIHTTP(t *testing.T) {
	src := []byte(`fari 2
input name "world"
input fail_now false
expect not fail_now == true because "forced error"
a_msg = a <say> $name
b_msg = b <say> "ready"
serve /hello $a_msg
serve /health $b_msg
`)

	t.Run("wsgi", func(t *testing.T) {
		res, err := CompilePythonLibrary(src, PythonLibraryOptions{RouteAdapter: "wsgi", Stubs: true})
		if err != nil {
			t.Fatalf("CompilePythonLibrary(wsgi): %v", err)
		}
		out := py2RunScript(t, res.Code, res.Stubs, `
import fari_legacy as m

def call_wsgi(path: str, qs: str = "") -> tuple[str, dict[str, str], bytes]:
    captured: dict[str, object] = {}
    def start_response(status, headers):
        captured["status"] = status
        captured["headers"] = {k.lower(): v for k, v in headers}
    chunks = m.wsgi_app({"PATH_INFO": path, "QUERY_STRING": qs}, start_response)
    return str(captured["status"]), captured["headers"], b"".join(chunks)

st, hdrs, body = call_wsgi("/hello", "name=alice")
assert st.startswith("200"), st
assert body == b"alice"
assert hdrs["x-fari-source-sha256"] == m.SOURCE_SHA256

st, _, body = call_wsgi("/health")
assert st.startswith("200") and body == b"ready"

st, _, _ = call_wsgi("/missing")
assert st.startswith("404")

st, _, body = call_wsgi("/hello", "fail_now=true")
assert st.startswith("400") and b"forced error" in body
print("WSGI_OK")
`)
		if !strings.Contains(out, "WSGI_OK") {
			t.Fatalf("unexpected wsgi output: %s", out)
		}
	})

	t.Run("asgi", func(t *testing.T) {
		res, err := CompilePythonLibrary(src, PythonLibraryOptions{RouteAdapter: "asgi", Stubs: true})
		if err != nil {
			t.Fatalf("CompilePythonLibrary(asgi): %v", err)
		}
		out := py2RunScript(t, res.Code, res.Stubs, `
import asyncio
import fari_legacy as m

async def call_asgi(path: str, qs: bytes = b"") -> tuple[int, bytes]:
    events = []
    async def receive():
        return {"type": "http.request", "body": b"", "more_body": False}
    async def send(ev):
        events.append(ev)
    await m.asgi_app({"type": "http", "path": path, "query_string": qs}, receive, send)
    return int(events[0]["status"]), bytes(events[1]["body"])

async def main():
    st, body = await call_asgi("/hello", b"name=bob")
    assert st == 200 and body == b"bob"
    st, body = await call_asgi("/health")
    assert st == 200 and body == b"ready"
    st, _ = await call_asgi("/nope")
    assert st == 404
    st, body = await call_asgi("/hello", b"fail_now=true")
    assert st == 400 and b"forced error" in body

asyncio.run(main())
print("ASGI_OK")
`)
		if !strings.Contains(out, "ASGI_OK") {
			t.Fatalf("unexpected asgi output: %s", out)
		}
	})

	t.Run("http", func(t *testing.T) {
		res, err := CompilePythonLibrary(src, PythonLibraryOptions{RouteAdapter: "http", Stubs: true})
		if err != nil {
			t.Fatalf("CompilePythonLibrary(http): %v", err)
		}
		out := py2RunScript(t, res.Code, res.Stubs, `
import threading
import urllib.error
import urllib.request
from http.server import HTTPServer
import fari_legacy as m

srv = HTTPServer(("127.0.0.1", 0), m.FariHTTPRequestHandler)
port = srv.server_address[1]
t = threading.Thread(target=srv.serve_forever, daemon=True)
t.start()
try:
    with urllib.request.urlopen(f"http://127.0.0.1:{port}/hello?name=carol", timeout=5) as resp:
        assert resp.status == 200
        assert resp.read() == b"carol"
        assert resp.headers.get("X-Fari-Source-SHA256") == m.SOURCE_SHA256

    try:
        urllib.request.urlopen(f"http://127.0.0.1:{port}/unknown", timeout=5)
        raise AssertionError("expected 404")
    except urllib.error.HTTPError as e:
        assert e.code == 404

    try:
        urllib.request.urlopen(f"http://127.0.0.1:{port}/hello?fail_now=true", timeout=5)
        raise AssertionError("expected 400")
    except urllib.error.HTTPError as e:
        assert e.code == 400
finally:
    srv.shutdown()
    srv.server_close()
print("HTTP_OK")
`)
		if !strings.Contains(out, "HTTP_OK") {
			t.Fatalf("unexpected http output: %s", out)
		}
	})
}

// Regression test for gen-1 witness dissent fix #4: malformed query strings
// (non-integer glyphs, truncated JSON arrays, invalid UTF-8 bytes in ASGI)
// must produce HTTP 400 via FariValidationError instead of leaking raw exceptions.
func TestCompilePythonLibraryRouteAdaptersMalformedQueryReturns400(t *testing.T) {
	untypedSrc := []byte(`fari 1
m = a <say> "ok"
serve /ok $m
`)
	namedGlyphSrc := []byte(`fari 3
input tone <15>
m = a <say> "ok"
serve /ok $m
`)

	for _, adapter := range []string{"wsgi", "asgi", "http"} {
		t.Run("untyped_"+adapter, func(t *testing.T) {
			res, err := CompilePythonLibrary(untypedSrc, PythonLibraryOptions{RouteAdapter: adapter})
			if err != nil {
				t.Fatalf("CompilePythonLibrary(%s): %v", adapter, err)
			}
			var script string
			switch adapter {
			case "wsgi":
				script = `
import fari_legacy as m

def status_of(qs: str) -> str:
    cap = {}
    def sr(st, hdrs):
        cap["st"] = st
    m.wsgi_app({"PATH_INFO": "/ok", "QUERY_STRING": qs}, sr)
    return cap["st"]

assert status_of("input=1,2").startswith("200")
assert status_of("input=[1,2]").startswith("200")
for bad in ("input=abc", "input=[1,", "input=[true]", "input=99"):
    assert status_of(bad).startswith("400"), f"{bad} -> {status_of(bad)}"
print("MALFORMED_OK")
`
			case "asgi":
				script = `
import asyncio
import fari_legacy as m

async def status_of(qs: bytes) -> int:
    events = []
    async def recv(): return {"type": "http.request", "body": b"", "more_body": False}
    async def send(ev): events.append(ev)
    await m.asgi_app({"type": "http", "path": "/ok", "query_string": qs}, recv, send)
    return int(events[0]["status"])

async def main():
    assert await status_of(b"input=1,2") == 200
    for bad in (b"input=abc", b"input=[1,", b"input=[true]", b"\xff\xfe"):
        st = await status_of(bad)
        assert st == 400, f"{bad!r} -> {st}"

asyncio.run(main())
print("MALFORMED_OK")
`
			case "http":
				script = `
import threading
import urllib.error
import urllib.request
from http.server import HTTPServer
import fari_legacy as m

srv = HTTPServer(("127.0.0.1", 0), m.FariHTTPRequestHandler)
port = srv.server_address[1]
t = threading.Thread(target=srv.serve_forever, daemon=True)
t.start()
try:
    with urllib.request.urlopen(f"http://127.0.0.1:{port}/ok?input=1,2", timeout=5) as resp:
        assert resp.status == 200
    for bad in ("input=abc", "input=[1,"):
        try:
            urllib.request.urlopen(f"http://127.0.0.1:{port}/ok?{bad}", timeout=5)
            raise AssertionError(f"expected 400 for {bad}")
        except urllib.error.HTTPError as e:
            assert e.code == 400, f"{bad} -> {e.code}"
finally:
    srv.shutdown()
    srv.server_close()
print("MALFORMED_OK")
`
			}
			out := py2RunScript(t, res.Code, nil, script)
			if !strings.Contains(out, "MALFORMED_OK") {
				t.Fatalf("unexpected output: %s", out)
			}
		})
	}

	// Named glyph input (fari 3) malformed query -> 400 in ASGI & WSGI
	resGlyph, err := CompilePythonLibrary(namedGlyphSrc, PythonLibraryOptions{RouteAdapter: "asgi"})
	if err != nil {
		t.Fatalf("CompilePythonLibrary(namedGlyph asgi): %v", err)
	}
	outG := py2RunScript(t, resGlyph.Code, nil, `
import asyncio
import fari_legacy as m

async def status_of(qs: bytes) -> int:
    events = []
    async def recv(): return {"type": "http.request", "body": b"", "more_body": False}
    async def send(ev): events.append(ev)
    await m.asgi_app({"type": "http", "path": "/ok", "query_string": qs}, recv, send)
    return int(events[0]["status"])

async def main():
    assert await status_of(b"tone=63") == 200
    assert await status_of(b"tone=[1,63]") == 200
    for bad in (b"tone=abc", b"tone=[1,", b"tone=64", b"\xff\xfe"):
        st = await status_of(bad)
        assert st == 400, f"{bad!r} -> {st}"

asyncio.run(main())
print("NAMED_GLYPH_OK")
`)
	if !strings.Contains(outG, "NAMED_GLYPH_OK") {
		t.Fatalf("unexpected named glyph output: %s", outG)
	}
}
