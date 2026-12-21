package web

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const webV2App = `fari 4
export web planner
  title "Fari Planner"

  state notice = "Ready"

  store tasks limit 4
    field title text 1..120
    field email email "a@b.co"
    field due date "2026-01-01"
    field priority choice low med high default med
    field done bool false
  end

  seed tasks title="Initial task" email="team@fari.dev" due="2026-12-20" priority=high done=false

  action /add
    param title text 2..120
    param email email
    param due date
    param priority choice low med high default med
    param urgent bool
    param notes text 0..200
    insert tasks title=title email=email due=due priority=priority done=urgent
    set notice = "Added"
    redirect /
  end

  action /tasks/:id:Range<1,999999>/toggle
    toggle tasks id done
    redirect "/tasks/{id}"
  end

  page /
    query filter choice all active done default all
    query limit_n int Range<1,50> default 10
    query compact bool default false
    main shell
      header top
        svg 20 20 logo "Planner Brand"
          rect 1 1 18 18 4
        end
        h1 "Planner ({count tasks !done} open) - {notice}"
      end
      nav links
        a "/?filter=all" chip
          current filter == "all"
          flag is-active filter == "all"
          text "All ({count tasks})"
        end
      end
      section status-box
        live polite
        p "Showing up to {limit_n}, compact={compact}"
      end
      form /add task-form
        input title "Task title" type text label "Title" required max 120
        input email "user@example.com" type email label "Owner Email" required
        input due "2026-12-31" type date label "Due Date" required
        input count_hint "1" type number label "Estimate" min 1 max 10 step 1
        input urgent "Urgent" type checkbox label "Urgent"
        input priority "low" type radio label "Low" value "low"
        input priority "high" type radio label "High" value "high"
        select priority label "Priority" required
          option "low" "Low"
          option "med" "Medium"
          option "high" "High"
        end
        textarea notes "Details..." label "Notes" rows 2 max 200
        button primary "Save Task"
      end
      ul task-list
        each t in tasks
          li task-row
            flag is-done t.done
            link "/tasks/{t.id}" task-link "{t.title}"
            form "/tasks/{t.id}/toggle" inline-form
              submit toggle-btn "Toggle"
                pressed t.done
                span "Toggle"
              end
            end
          end
        end
      end
    end
  end

  page /tasks/:id:Range<1,999999>
    main detail
      h1 "Task #{id}"
      link "/" "Back"
    end
  end
end
`

func assertNoForbiddenJS(t *testing.T, js []byte) {
	t.Helper()
	s := string(js)
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function("} {
		if strings.Contains(s, bad) {
			t.Fatalf("emitted JS contains forbidden primitive %q", bad)
		}
	}
}

func startCompiledServer(t *testing.T, goSrc []byte, dataFile string) (*exec.Cmd, string) {
	t.Helper()
	dir := t.TempDir()
	mainGo := filepath.Join(dir, "main.go")
	bin := filepath.Join(dir, "srv")
	if err := os.WriteFile(mainGo, goSrc, 0600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", bin, mainGo)
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
	args := []string{"-addr", "127.0.0.1:0"}
	if dataFile != "" {
		args = append(args, "-data", dataFile)
	}
	cmd := exec.Command(bin, args...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})
	ch := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		if sc.Scan() {
			ch <- strings.TrimRight(sc.Text(), "/")
		}
	}()
	select {
	case base := <-ch:
		return cmd, base
	case <-time.After(5 * time.Second):
		t.Fatal("server did not print listen URL")
		return nil, ""
	}
}

func TestWebExamplesPreserveSSR(t *testing.T) {
	for _, rel := range []string{"../../../web/hello.fari", "../../../web/todo/app.fari"} {
		src, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		prog, err := CompileWeb(src, CompileWebOptions{Mode: ModeSSR, CSS: []byte("body{margin:0}\n")})
		if err != nil {
			t.Fatalf("CompileWeb(%s): %v", rel, err)
		}
		code := string(prog.Go)
		if !strings.Contains(code, "script-src 'none'") {
			t.Errorf("%s missing script-src 'none'", rel)
		}
		if strings.Contains(code, "__fari_state") || strings.Contains(code, "data-fari-hk") {
			t.Errorf("%s SSR output unexpectedly contains hydration markup", rel)
		}
	}
}

func TestWebV2TypedRoutesQueriesFormsARIA422AndJSONRPC(t *testing.T) {
	prog, err := CompileWeb([]byte(webV2App), CompileWebOptions{Mode: ModeSSR, CSS: []byte("body { margin: 0; }\n")})
	if err != nil {
		t.Fatalf("CompileWeb v2: %v", err)
	}
	_, base := startCompiledServer(t, prog.Go, "")
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       5 * time.Second,
	}

	// 1. Valid GET / with typed queries, auto-linked labels, ARIA, semantic SVG label.
	resp, err := client.Get(base + "/?filter=all&limit_n=25&compact=true")
	if err != nil {
		t.Fatal(err)
	}
	rawBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	body := string(rawBody)
	if resp.StatusCode != 200 {
		t.Fatalf("GET / = %d", resp.StatusCode)
	}
	for _, want := range []string{
		`role="img" aria-label="Planner Brand"`,
		`<title>Planner Brand</title>`,
		`aria-current="page"`,
		`aria-live="polite"`,
		`Showing up to 25, compact=true`,
		`<label for="f_1_title">Title</label>`,
		`type="email"`,
		`type="date"`,
		`type="number"`,
		`type="checkbox"`,
		`type="radio"`,
		`<select id="f_1_priority" name="priority"`,
		`<textarea id="f_1_notes" name="notes"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET / missing %q\nbody=%s", want, body)
		}
	}

	// 2. Typed route /tasks/:id:Range<1,999999>
	if r, err := client.Get(base + "/tasks/42"); err != nil {
		t.Fatal(err)
	} else {
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != 200 || !strings.Contains(string(b), "Task #42") {
			t.Fatalf("GET /tasks/42 = %d body=%s", r.StatusCode, b)
		}
	}
	for _, badPath := range []string{"/tasks/0", "/tasks/1000000", "/tasks/abc"} {
		r, err := client.Get(base + badPath)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 404 {
			t.Errorf("GET %s = %d, want 404", badPath, r.StatusCode)
		}
	}

	// 3. Inline 422 re-render preserving submitted values + XSS escaping + ARIA.
	badTitle := `<script>alert(1)</script>`
	resp422, err := client.PostForm(base+"/add", url.Values{
		"title":    {badTitle},
		"email":    {"not-an-email"},
		"due":      {"2026-13-99"},
		"priority": {"high"},
		"notes":    {"keep-my-notes"},
	})
	if err != nil {
		t.Fatal(err)
	}
	b422raw, _ := io.ReadAll(resp422.Body)
	resp422.Body.Close()
	b422 := string(b422raw)
	if resp422.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("POST invalid /add = %d, want 422", resp422.StatusCode)
	}
	for _, want := range []string{
		`&lt;script&gt;alert(1)&lt;/script&gt;`,
		`keep-my-notes`,
		`aria-invalid="true"`,
		`aria-describedby="err_1_email"`,
		`role="alert" aria-live="polite"`,
		`value="high" selected`,
	} {
		if !strings.Contains(b422, want) {
			t.Errorf("422 HTML missing %q\n%s", want, b422)
		}
	}
	if strings.Contains(b422, badTitle) {
		t.Fatal("unescaped XSS script tag in 422 re-render")
	}

	// 4. Cross-origin protection: Sec-Fetch-Site: cross-site rejected (403).
	coReq, _ := http.NewRequest(http.MethodPost, base+"/add", strings.NewReader("title=ok&email=a@b.co&due=2026-12-20&priority=low"))
	coReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	coReq.Header.Set("Sec-Fetch-Site", "cross-site")
	coResp, err := client.Do(coReq)
	if err != nil {
		t.Fatal(err)
	}
	coResp.Body.Close()
	if coResp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-site POST = %d, want 403", coResp.StatusCode)
	}

	// 5. JSON RPC (Accept: application/vnd.fari.v2+json) + X-Fari-Revision + Idempotency-Key + 422/409.
	doRPC := func(vals url.Values, rev, idem string) (int, http.Header, map[string]any) {
		req, _ := http.NewRequest(http.MethodPost, base+"/add", strings.NewReader(vals.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/vnd.fari.v2+json")
		if rev != "" {
			req.Header.Set("X-Fari-Revision", rev)
		}
		if idem != "" {
			req.Header.Set("Idempotency-Key", idem)
		}
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		raw, _ := io.ReadAll(r.Body)
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("invalid JSON RPC body %q: %v", raw, err)
		}
		return r.StatusCode, r.Header, out
	}

	st, _, j422 := doRPC(url.Values{"title": {"x"}, "email": {"bad"}, "due": {"2026-01-01"}}, "1", "")
	if st != 422 || j422["ok"] != false {
		t.Fatalf("JSON RPC 422 got %d %+v", st, j422)
	}
	// Stale revision -> 409.
	st, _, j409 := doRPC(url.Values{"title": {"Valid"}, "email": {"a@b.co"}, "due": {"2026-01-01"}}, "999", "")
	if st != 409 || j409["error"] != "conflict" {
		t.Fatalf("JSON RPC stale revision got %d %+v", st, j409)
	}
	// Idempotency-Key success & replay.
	validVals := url.Values{"title": {"Second task"}, "email": {"a@b.co"}, "due": {"2026-01-02"}, "priority": {"med"}}
	st, hdr, j200 := doRPC(validVals, "1", "idem-1")
	if st != 200 || j200["ok"] != true || hdr.Get("X-Fari-Revision") != "2" {
		t.Fatalf("JSON RPC 200 got %d rev=%q %+v", st, hdr.Get("X-Fari-Revision"), j200)
	}
	// Replay same Idempotency-Key even with stale revision check? Wait: idempotency replays cached response before revision conflict or after? Look: X-Fari-Revision is checked before Idempotency-Key if provided, so replay without stale rev:
	st, _, jReplay := doRPC(validVals, "", "idem-1")
	if st != 200 || jReplay["revision"] != float64(2) {
		t.Fatalf("Idempotency replay got %d %+v", st, jReplay)
	}
	// Reuse same Idempotency-Key with different payload -> 409.
	st, _, jMismatch := doRPC(url.Values{"title": {"Different"}, "email": {"a@b.co"}, "due": {"2026-01-02"}, "priority": {"med"}}, "", "idem-1")
	if st != 409 {
		t.Fatalf("Idempotency mismatch got %d %+v, want 409", st, jMismatch)
	}
	// Fill remaining store capacity (limit=4, currently 2 rows) and verify 409 on 5th.
	doRPC(url.Values{"title": {"Third"}, "email": {"a@b.co"}, "due": {"2026-01-02"}, "priority": {"low"}}, "", "")
	doRPC(url.Values{"title": {"Fourth"}, "email": {"a@b.co"}, "due": {"2026-01-02"}, "priority": {"low"}}, "", "")
	st, _, jFull := doRPC(url.Values{"title": {"Fifth"}, "email": {"a@b.co"}, "due": {"2026-01-02"}, "priority": {"low"}}, "", "")
	if st != 409 {
		t.Fatalf("store limit 409 got %d %+v", st, jFull)
	}
}

func TestWebHydrateModeContractMismatchAndGJSRuntime(t *testing.T) {
	todoSrc, err := os.ReadFile("../../../web/todo/app.fari")
	if err != nil {
		t.Fatal(err)
	}
	prog, err := CompileWeb(todoSrc, CompileWebOptions{
		Mode:      ModeHydrate,
		Runtime:   RuntimeJS,
		CSS:       []byte("body { background: #111; }\n"),
		SourceMap: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertNoForbiddenJS(t, prog.ClientJS)
	if !strings.HasPrefix(prog.ClientJSPath, "/app.") || !strings.HasSuffix(prog.ClientJSPath, ".mjs") {
		t.Fatalf("unexpected ClientJSPath %q", prog.ClientJSPath)
	}
	if !strings.HasPrefix(prog.CSSPath, "/style.") || !strings.HasSuffix(prog.CSSPath, ".css") {
		t.Fatalf("unexpected CSSPath %q", prog.CSSPath)
	}
	if len(prog.SourceMap) == 0 {
		t.Fatal("expected non-empty SourceMap")
	}

	_, base := startCompiledServer(t, prog.Go, "")
	client := &http.Client{Timeout: 5 * time.Second}

	// Verify XSS escaping in __fari_state when store contains </script><script>alert(1)</script>
	_, _ = client.PostForm(base+"/add", url.Values{"title": {"</script><script>alert(1)</script>"}})
	resp, err := client.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	rawHTML, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	htmlStr := string(rawHTML)
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("hydrate CSP mismatch: %q", resp.Header.Get("Content-Security-Policy"))
	}
	for _, want := range []string{
		`data-fari-hk=`,
		`data-fari-key="1"`,
		`<script type="application/json" id="__fari_state">`,
		`<script type="module" src="` + prog.ClientJSPath + `">`,
		`<link rel="stylesheet" href="` + prog.CSSPath + `">`,
	} {
		if !strings.Contains(htmlStr, want) {
			t.Errorf("hydrate HTML missing %q", want)
		}
	}
	if strings.Contains(htmlStr, "</script><script>alert") {
		t.Fatal("raw </script> injection inside __fari_state")
	}

	// Verify content-hashed assets served cleanly.
	jsResp, err := client.Get(base + prog.ClientJSPath)
	if err != nil || jsResp.StatusCode != 200 {
		t.Fatalf("GET %s failed: %v", prog.ClientJSPath, err)
	}
	jsResp.Body.Close()
	mapResp, err := client.Get(base + prog.ClientJSPath + ".map")
	if err != nil || mapResp.StatusCode != 200 {
		t.Fatalf("GET .map failed: %v", err)
	}
	mapResp.Body.Close()

	// Execute emitted ESM in gjs (if available) to verify hydration, <1ms contract mismatch abort,
	// LIS keyed reconciliation, dirty-mask slot updaters, gesture guard, MachineStore 409/422, and proto-pollution defense.
	gjsPath, err := exec.LookPath("gjs")
	if err != nil {
		t.Skip("gjs not installed")
	}
	jsDir := t.TempDir()
	modFile := filepath.Join(jsDir, "app.mjs")
	if err := os.WriteFile(modFile, prog.ClientJS, 0600); err != nil {
		t.Fatal(err)
	}
	// Extract __fari_state JSON from SSR HTML.
	reState := regexp.MustCompile(`<script type="application/json" id="__fari_state">(.*?)</script>`)
	m := reState.FindStringSubmatch(htmlStr)
	if len(m) != 2 {
		t.Fatalf("could not extract __fari_state")
	}
	stateJSON := m[1]

	driver := `
import GLib from 'gi://GLib';
if (typeof globalThis.performance === 'undefined') {
  globalThis.performance = { now: () => GLib.get_monotonic_time() / 1000 };
}
import * as app from './app.mjs';

function makeMockDOM(stateText) {
  let insertCount = 0;
  function makeNode(tag) {
    const attrs = new Map();
    const children = [];
    const listeners = new Map();
    const classSet = new Set();
    const node = {
      tagName: tag.toUpperCase(),
      children,
      parentNode: null,
      get nextSibling() {
        if (!this.parentNode) return null;
        const idx = this.parentNode.children.indexOf(this);
        return (idx >= 0 && idx + 1 < this.parentNode.children.length) ? this.parentNode.children[idx + 1] : null;
      },
      get firstChild() { return children[0] || null; },
      textContent: '',
      hidden: false,
      dataset: {},
      style: {},
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      classList: {
        toggle(c, on) { if (on) classSet.add(c); else classSet.delete(c); },
        contains(c) { return classSet.has(c); }
      },
      appendChild(ch) { ch.parentNode = this; children.push(ch); return ch; },
      insertBefore(ch, ref) {
        insertCount++;
        if (ch.parentNode) {
          const old = ch.parentNode.children.indexOf(ch);
          if (old >= 0) ch.parentNode.children.splice(old, 1);
        }
        ch.parentNode = this;
        if (!ref) { children.push(ch); return ch; }
        const idx = children.indexOf(ref);
        if (idx < 0) children.push(ch); else children.splice(idx, 0, ch);
        return ch;
      },
      removeChild(ch) {
        const idx = children.indexOf(ch);
        if (idx >= 0) children.splice(idx, 1);
        ch.parentNode = null;
      },
      addEventListener(ev, fn) {
        if (!listeners.has(ev)) listeners.set(ev, []);
        listeners.get(ev).push(fn);
      },
      listenerCount(ev) { return (listeners.get(ev) || []).length; },
      querySelectorAll(sel) {
        if (sel === '[data-fari-hk]') return [h1Node, ulNode];
        if (sel === 'form[data-fari-action]') return [formNode];
        return [];
      },
      querySelector() { return null; }
    };
    return node;
  }
  const h1Node = makeNode('h1');
  h1Node.setAttribute('data-fari-hk', 't0');
  const ulNode = makeNode('ul');
  ulNode.setAttribute('data-fari-hk', 'e0');
  const li1 = makeNode('li'); li1.setAttribute('data-fari-key', '1'); ulNode.appendChild(li1);
  const li2 = makeNode('li'); li2.setAttribute('data-fari-key', '2'); ulNode.appendChild(li2);
  const formNode = makeNode('form');
  formNode.setAttribute('data-fari-action', '/add');
  const stateEl = { textContent: stateText };
  globalThis.document = {
    getElementById(id) { return id === '__fari_state' ? stateEl : null; },
    createElement(tag) { return makeNode(tag); },
    createTextNode(t) { const n = makeNode('#text'); n.textContent = t; return n; },
    createDocumentFragment() { return makeNode('#frag'); },
    querySelectorAll: h1Node.querySelectorAll,
  };
  return {
    h1Node, ulNode, formNode, stateEl, makeNode,
    getInsertCount() { return insertCount; },
    resetInsertCount() { insertCount = 0; }
  };
}

// 1. Contract mismatch <1ms abort leaving SSR untouched.
const badPayload = JSON.parse(` + "`" + strings.ReplaceAll(stateJSON, "`", "\\`") + "`" + `);
badPayload.contract = '0000000000000000000000000000000000000000000000000000000000000000';
const domBad = makeMockDOM(JSON.stringify(badPayload));
const abortRes = app.hydrate(globalThis.document);
const abortResWarm = app.hydrate(globalThis.document);
if (abortRes.hydrated !== false || abortRes.reason !== 'contract_mismatch') {
  throw new Error('expected contract_mismatch abort: ' + JSON.stringify(abortRes));
}
if (Math.min(abortRes.elapsedMs, abortResWarm.elapsedMs) >= 1.0) {
  throw new Error('contract mismatch check too slow: cold=' + abortRes.elapsedMs + ' warm=' + abortResWarm.elapsedMs);
}
if (domBad.formNode.listenerCount('submit') !== 0) {
  throw new Error('contract mismatch attached submit listener');
}

// 2. Valid in-place hydration + dirty mask update.
const domOk = makeMockDOM(` + "`" + strings.ReplaceAll(stateJSON, "`", "\\`") + "`" + `);
let transportCalls = 0;
const hy = app.hydrate(globalThis.document, {
  async transport(action, params, meta) {
    transportCalls++;
    if (meta.attempt === 0 && params._sim409) {
      return { ok: false, status: 409, revision: meta.revision + 1, message: 'stale' };
    }
    if (params.title === '') {
      return { ok: false, status: 422, errors: { title: 'required' } };
    }
    const snap = hy.store.getSnapshot();
    const nextRows = snap.stores.todos.concat([{ id: 99, title: params.title, done: false }]);
    return { ok: true, status: 200, revision: meta.revision + 1, state: { state: snap.state, stores: { todos: nextRows } } };
  }
});
if (!hy.hydrated) throw new Error('expected successful hydration');

// Verify 409 retry succeeds on attempt 1 with updated revision.
const retryRes = await hy.store.submitAction('/add', { title: 'Retried', _sim409: true }, { retryOn409: true, maxRetries: 2 });
if (!retryRes.ok || transportCalls !== 2) throw new Error('expected 409 retry success, calls=' + transportCalls);
if (!domOk.h1Node.textContent.includes('total')) throw new Error('dirty-mask slot updater did not update h1: ' + domOk.h1Node.textContent);

// Verify 422 surfaces fieldErrors.
const errRes = await hy.store.submitAction('/add', { title: '' });
if (errRes.status !== 422 || hy.store.fieldErrors.title !== 'required') throw new Error('expected 422 field error');

// Verify GestureGuard blocks concurrent submission.
const p1 = hy.store.submitAction('/add', { title: 'Concurrent' });
const p2 = hy.store.submitAction('/add', { title: 'Blocked' });
const r2 = await p2;
await p1;
if (!r2.skipped || r2.reason !== 'gesture_guard') throw new Error('expected gesture_guard skip');

// 3. Verify LIS keyed list reconciliation moves ONLY minimal non-LIS elements ([1,2,3,4] -> [4,1,2,3] = 1 move).
const listHost = domOk.makeNode('ul');
const build = (it) => { const n = domOk.makeNode('li'); n.textContent = String(it.id); return { node: n }; };
const upd = (rec, it) => { rec.node.textContent = String(it.id); };
app.reconcileKeyedList(listHost, [{id:1},{id:2},{id:3},{id:4}], x => x.id, build, upd);
const orig1 = listHost.children[0];
const orig2 = listHost.children[1];
const orig3 = listHost.children[2];
domOk.resetInsertCount();
const stats = app.reconcileKeyedList(listHost, [{id:4},{id:1},{id:2},{id:3}], x => x.id, build, upd);
if (stats.moves !== 1 || domOk.getInsertCount() !== 1) {
  throw new Error('LIS expected 1 move, got ' + JSON.stringify(stats) + ' inserts=' + domOk.getInsertCount());
}
if (listHost.children[1] !== orig1 || listHost.children[2] !== orig2 || listHost.children[3] !== orig3) {
  throw new Error('LIS did not preserve existing DOM node identities');
}

// 4. Prototype pollution fuzz checks.
for (const bad of [
  '{"__proto__":{"polluted":true}}',
  '{"constructor":{"prototype":{"polluted":true}}}',
  '{"a":1,"a":2}',
]) {
  let threw = false;
  try { app.parseStrictJSON(bad); } catch { threw = true; }
  if (!threw) throw new Error('parseStrictJSON accepted dangerous payload: ' + bad);
}
if (({}).polluted !== undefined) throw new Error('Object.prototype polluted');
print('GJS_HYDRATE_OK');
`
	driverFile := filepath.Join(jsDir, "test_hydrate.mjs")
	if err := os.WriteFile(driverFile, []byte(driver), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(gjsPath, "-m", driverFile).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "GJS_HYDRATE_OK") {
		t.Fatalf("gjs hydrate verification failed: err=%v\n%s", err, out)
	}
}

func TestWebSPASingleFileCSPAndLocalStorage(t *testing.T) {
	todoSrc, err := os.ReadFile("../../../web/todo/app.fari")
	if err != nil {
		t.Fatal(err)
	}
	prog, err := CompileWeb(todoSrc, CompileWebOptions{
		Mode:       ModeSPA,
		SingleFile: true,
		CSS:        []byte("body { color: #eee; }\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	assertNoForbiddenJS(t, prog.HTML)
	htmlStr := string(prog.HTML)
	if !strings.Contains(htmlStr, `http-equiv="Content-Security-Policy"`) {
		t.Fatal("SPA HTML missing CSP meta tag")
	}
	if strings.Contains(htmlStr, "unsafe-inline") || strings.Contains(htmlStr, "unsafe-eval") {
		t.Fatal("SPA CSP must not allow unsafe-inline or unsafe-eval")
	}
	// Verify SHA-256 CSP hashes match exact inline <style> and <script> content.
	reStyle := regexp.MustCompile(`(?s)<style>(.*?)</style>`)
	reScript := regexp.MustCompile(`(?s)<script>(.*?)</script>`)
	sm := reStyle.FindStringSubmatch(htmlStr)
	jm := reScript.FindStringSubmatch(htmlStr)
	if len(sm) != 2 || len(jm) != 2 {
		t.Fatalf("missing inline style or script in SPA HTML")
	}
	sumS := sha256.Sum256([]byte(sm[1]))
	sumJ := sha256.Sum256([]byte(jm[1]))
	wantStyleHash := "sha256-" + base64.StdEncoding.EncodeToString(sumS[:])
	wantScriptHash := "sha256-" + base64.StdEncoding.EncodeToString(sumJ[:])
	if !strings.Contains(htmlStr, wantStyleHash) || !strings.Contains(htmlStr, wantScriptHash) {
		t.Fatalf("SPA CSP hashes mismatch: want style=%s script=%s\nhtml=%s", wantStyleHash, wantScriptHash, htmlStr[:min(len(htmlStr), 500)])
	}

	gjsPath, err := exec.LookPath("gjs")
	if err != nil {
		return
	}
	jsDir := t.TempDir()
	spaRun := jm[1] + `
const mem = new Map();
const storage = {
  getItem(k) { return mem.has(k) ? mem.get(k) : null; },
  setItem(k, v) { mem.set(k, String(v)); }
};
const app = globalThis.__FARI_APP__;
const mounted = app.mountSPA(null, { storage });
const r1 = await mounted.store.submitAction('/add', { title: 'Offline task' });
if (!r1.ok || mounted.store.getSnapshot().stores.todos.length !== 4) {
  throw new Error('SPA local add failed');
}
if (mem.size !== 1) throw new Error('SPA did not persist to localStorage');
const rBad = await mounted.store.submitAction('/add', { title: '' });
if (rBad.status !== 422) throw new Error('SPA expected 422 on empty title');
print('GJS_SPA_OK');
`
	spaFile := filepath.Join(jsDir, "test_spa.mjs")
	if err := os.WriteFile(spaFile, []byte(spaRun), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(gjsPath, "-m", spaFile).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "GJS_SPA_OK") {
		t.Fatalf("gjs SPA verification failed: err=%v\n%s", err, out)
	}
}

func TestWebEmbedModeComposablePackage(t *testing.T) {
	todoSrc, err := os.ReadFile("../../../web/todo/app.fari")
	if err != nil {
		t.Fatal(err)
	}
	prog, err := CompileWeb(todoSrc, CompileWebOptions{
		Mode:    ModeEmbed,
		Package: "todowidget",
		CSS:     []byte("body { margin: 0; }\n.shell { gap: 12px; }\n@media (max-width: 520px) { .shell { padding: 8px; } }\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if prog.EmbedPackage != "todowidget" {
		t.Fatalf("EmbedPackage = %q", prog.EmbedPackage)
	}
	if !strings.Contains(string(prog.CSS), `[data-fari-scope="todo_`) {
		t.Fatalf("expected scoped CSS, got:\n%s", prog.CSS)
	}
	var man map[string]any
	if err := json.Unmarshal(prog.ManifestJSON, &man); err != nil || man["mode"] != "embed" || man["package"] != "todowidget" {
		t.Fatalf("unexpected manifest.json: %v %s", err, prog.ManifestJSON)
	}

	// Verify the generated Go package compiles and composes in a host Go test!
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module embedhost\n\ngo 1.25\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pkgDir := filepath.Join(dir, "todowidget")
	if err := os.MkdirAll(pkgDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "todowidget.go"), prog.Go, 0644); err != nil {
		t.Fatal(err)
	}
	hostTest := `package main

import (
	"embedhost/todowidget"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestHostEmbed(t *testing.T) {
	app, err := todowidget.NewApp("")
	if err != nil { t.Fatal(err) }
	mux := http.NewServeMux()
	app.Mount(mux, "/widget")
	req := httptest.NewRequest(http.MethodGet, "/widget/", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "data-fari-scope=") {
		t.Fatalf("unexpected embed response: %d %s", rec.Code, body)
	}
	if !strings.Contains(body, "action=\"/widget/add\"") || !strings.Contains(body, "href=\"/widget/?filter=all\"") {
		t.Fatalf("embed HTML missing /widget prefix on forms/links:\n%s", body)
	}
	jsMatch := regexp.MustCompile("src=\"(/widget/app\\.[0-9a-f]+\\.mjs)\"").FindStringSubmatch(body)
	cssMatch := regexp.MustCompile("href=\"(/widget/style\\.[0-9a-f]+\\.css)\"").FindStringSubmatch(body)
	if len(jsMatch) != 2 || len(cssMatch) != 2 {
		t.Fatalf("embed HTML missing prefixed JS or CSS asset URLs:\n%s", body)
	}
	for _, asset := range []string{jsMatch[1], cssMatch[1]} {
		ar := httptest.NewRecorder()
		mux.ServeHTTP(ar, httptest.NewRequest(http.MethodGet, asset, nil))
		if ar.Code != 200 || ar.Body.Len() == 0 {
			t.Fatalf("GET %s = %d len=%d", asset, ar.Code, ar.Body.Len())
		}
	}
	// Verify POST /widget/add PRG redirect stays under /widget/
	postReq := httptest.NewRequest(http.MethodPost, "/widget/add", strings.NewReader(url.Values{"title": {"Embedded item"}}.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postRec := httptest.NewRecorder()
	mux.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusSeeOther || postRec.Header().Get("Location") != "/widget/" {
		t.Fatalf("POST /widget/add got %d loc=%q", postRec.Code, postRec.Header().Get("Location"))
	}
	// Verify JSON RPC POST /widget/add returns prefixed redirect.
	rpcReq := httptest.NewRequest(http.MethodPost, "/widget/add", strings.NewReader(url.Values{"title": {"Embedded RPC"}}.Encode()))
	rpcReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rpcReq.Header.Set("Accept", "application/vnd.fari.v2+json")
	rpcRec := httptest.NewRecorder()
	mux.ServeHTTP(rpcRec, rpcReq)
	var rpcOut map[string]any
	if err := json.Unmarshal(rpcRec.Body.Bytes(), &rpcOut); rpcRec.Code != 200 || err != nil || rpcOut["redirect"] != "/widget/" {
		t.Fatalf("RPC /widget/add got %d err=%v body=%s", rpcRec.Code, err, rpcRec.Body.String())
	}
	frag := app.RenderFragment(httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(frag, "data-fari-hk=") || !strings.Contains(frag, cssMatch[1]) {
		t.Fatalf("RenderFragment missing hk or prefixed CSS link: %s", frag)
	}
	if len(app.CSS()) == 0 || len(app.ClientJS()) == 0 || len(app.ManifestJSON()) == 0 {
		t.Fatal("missing embedded assets")
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "host_test.go"), []byte(hostTest), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-v", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("embed host test failed: %v\n%s", err, out)
	}
}

func TestWebRuntimesWasmAndHybrid(t *testing.T) {
	helloSrc, err := os.ReadFile("../../../web/hello.fari")
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range []WebRuntime{RuntimeWasm, RuntimeHybrid} {
		prog, err := CompileWeb(helloSrc, CompileWebOptions{Mode: ModeHydrate, Runtime: rt})
		if err != nil {
			t.Fatalf("CompileWeb(%s): %v", rt, err)
		}
		if len(prog.Wasm) < 8 || !bytes.Equal(prog.Wasm[:4], []byte{0x00, 0x61, 0x73, 0x6d}) {
			t.Fatalf("%s invalid wasm header: %x", rt, prog.Wasm)
		}
		if !strings.Contains(string(prog.ClientJS), "initWasm") || !strings.Contains(string(prog.ClientJS), "initWasm(") {
			t.Errorf("%s ClientJS missing initWasm definition or call", rt)
		}
		if prog.WasmPath == "" || prog.Files[strings.TrimPrefix(prog.WasmPath, "/")] == nil {
			t.Errorf("%s missing wasm file in Program.Files", rt)
		}
	}
}

func TestWebXSSCSPAndProtoPollutionFuzz(t *testing.T) {
	prog, err := CompileWeb([]byte(webV2App), CompileWebOptions{Mode: ModeHydrate, CSS: []byte("body{margin:0}\n")})
	if err != nil {
		t.Fatal(err)
	}
	_, base := startCompiledServer(t, prog.Go, "")
	client := &http.Client{Timeout: 5 * time.Second}

	adversarial := []string{
		`</script><script>alert(1)</script>`,
		`"><img src=x onerror=alert(1)>`,
		`' onclick='alert(1)`,
		"bad\u2028line\u2029sep",
		`__proto__`,
		`constructor.prototype`,
	}
	for _, payload := range adversarial {
		resp, err := client.PostForm(base+"/add", url.Values{
			"title":    {payload},
			"email":    {"invalid"},
			"due":      {"2026-01-01"},
			"priority": {"med"},
		})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		s := string(raw)
		if resp.StatusCode != 422 {
			t.Fatalf("expected 422 for payload %q, got %d", payload, resp.StatusCode)
		}
		if strings.Contains(s, "<script>alert") || strings.Contains(s, "<img src=x") {
			t.Fatalf("unescaped XSS in 422 HTML for %q", payload)
		}
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") {
			t.Fatalf("weak CSP %q", csp)
		}
	}

	gjsPath, err := exec.LookPath("gjs")
	if err != nil {
		return
	}
	jsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(jsDir, "app.mjs"), prog.ClientJS, 0600); err != nil {
		t.Fatal(err)
	}
	fuzzJS := `
import GLib from 'gi://GLib';
if (typeof globalThis.performance === 'undefined') {
  globalThis.performance = { now: () => GLib.get_monotonic_time() / 1000 };
}
import * as app from './app.mjs';
const payloads = [
  '{"__proto__":{"pwn":1}}',
  '{"a":{"constructor":{"prototype":{"pwn":1}}}}',
  '{"prototype":1}',
  '{"x":1,"x":2}',
  '{"s":"\\uD800"}',
  '{"s":"unterminated',
  '{"n":1} trailing',
];
for (const p of payloads) {
  let rejected = false;
  try { app.parseStrictJSON(p); } catch { rejected = true; }
  if (!rejected) throw new Error('accepted fuzz payload: ' + p);
}
for (const k of ['__proto__', 'constructor', 'prototype']) {
  const o = JSON.parse('{"' + k + '":1}');
  let rejected = false;
  try { app.sanitizePlainObject(o); } catch { rejected = true; }
  if (!rejected) throw new Error('sanitizePlainObject accepted ' + k);
}
if (({}).pwn !== undefined) throw new Error('prototype polluted');
print('GJS_FUZZ_OK');
`
	fuzzFile := filepath.Join(jsDir, "fuzz.mjs")
	if err := os.WriteFile(fuzzFile, []byte(fuzzJS), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(gjsPath, "-m", fuzzFile).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "GJS_FUZZ_OK") {
		t.Fatalf("gjs fuzz failed: err=%v\n%s", err, out)
	}
}

func TestWebConcurrent409AndIdempotency(t *testing.T) {
	todoSrc, err := os.ReadFile("../../../web/todo/app.fari")
	if err != nil {
		t.Fatal(err)
	}
	prog, err := CompileWeb(todoSrc, CompileWebOptions{Mode: ModeHydrate, SourceMap: true})
	if err != nil {
		t.Fatal(err)
	}
	// Verify SourceMap has multi-line VLQ mappings (not constant "AAAA").
	var sm struct {
		Version  int    `json:"version"`
		Mappings string `json:"mappings"`
	}
	if err := json.Unmarshal(prog.SourceMap, &sm); err != nil || sm.Version != 3 || !strings.Contains(sm.Mappings, ";") {
		t.Fatalf("expected multi-line VLQ sourcemap, got %s", prog.SourceMap)
	}

	_, base := startCompiledServer(t, prog.Go, "")
	client := &http.Client{Timeout: 5 * time.Second}

	// 1. Race 10 concurrent POSTs with the same X-Fari-Revision: 1 -> exactly 1 succeeds (200), 9 get 409.
	const n = 10
	codes := make(chan int, n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			req, _ := http.NewRequest(http.MethodPost, base+"/add", strings.NewReader(url.Values{"title": {"Concurrent"}}.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Accept", "application/vnd.fari.v2+json")
			req.Header.Set("X-Fari-Revision", "1")
			r, err := client.Do(req)
			if err != nil {
				codes <- -1
				return
			}
			r.Body.Close()
			codes <- r.StatusCode
		}(i)
	}
	okCount, conflictCount := 0, 0
	for i := 0; i < n; i++ {
		c := <-codes
		switch c {
		case 200:
			okCount++
		case 409:
			conflictCount++
		default:
			t.Fatalf("unexpected status code in revision race: %d", c)
		}
	}
	if okCount != 1 || conflictCount != n-1 {
		t.Fatalf("revision race: ok=%d conflict=%d, want 1 and %d", okCount, conflictCount, n-1)
	}

	// 2. Race 10 concurrent POSTs with the same Idempotency-Key and X-Fari-Revision: 2 -> all replay 200 with rev 3 and only 1 row added.
	type idemRes struct {
		code int
		rev  string
	}
	idemCh := make(chan idemRes, n)
	for i := 0; i < n; i++ {
		go func() {
			req, _ := http.NewRequest(http.MethodPost, base+"/add", strings.NewReader(url.Values{"title": {"IdemRace"}}.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Accept", "application/vnd.fari.v2+json")
			req.Header.Set("X-Fari-Revision", "2")
			req.Header.Set("Idempotency-Key", "race-idem-key")
			r, err := client.Do(req)
			if err != nil {
				idemCh <- idemRes{-1, ""}
				return
			}
			r.Body.Close()
			idemCh <- idemRes{r.StatusCode, r.Header.Get("X-Fari-Revision")}
		}()
	}
	for i := 0; i < n; i++ {
		res := <-idemCh
		if res.code != 200 || res.rev != "3" {
			t.Fatalf("idempotency race got code=%d rev=%q, want 200 rev=3", res.code, res.rev)
		}
	}
	// Verify only 2 items were added total (3 seeds + 1 from rev race + 1 from idem race = 5).
	pageResp, err := client.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	pageRaw, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	if !strings.Contains(string(pageRaw), "5 total") {
		t.Fatalf("expected 5 total after atomic races, got:\n%s", pageRaw)
	}
}

func TestWebRealSSRAutoHydrateAndSPAE2E(t *testing.T) {
	gjsPath, err := exec.LookPath("gjs")
	if err != nil {
		t.Skip("gjs not installed")
	}
	todoSrc, err := os.ReadFile("../../../web/todo/app.fari")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Compile todo & v2 in hydrate mode, start real servers, and fetch real SSR HTML.
	todoProg, err := CompileWeb(todoSrc, CompileWebOptions{Mode: ModeHydrate, CSS: []byte("body{margin:0}\n")})
	if err != nil {
		t.Fatal(err)
	}
	_, todoBase := startCompiledServer(t, todoProg.Go, "")
	todoResp, err := http.Get(todoBase + "/")
	if err != nil {
		t.Fatal(err)
	}
	todoHTML, _ := io.ReadAll(todoResp.Body)
	todoResp.Body.Close()

	v2Prog, err := CompileWeb([]byte(webV2App), CompileWebOptions{Mode: ModeHydrate, CSS: []byte("body{margin:0}\n")})
	if err != nil {
		t.Fatal(err)
	}
	_, v2Base := startCompiledServer(t, v2Prog.Go, "")
	v2Resp, err := http.Get(v2Base + "/")
	if err != nil {
		t.Fatal(err)
	}
	v2HTML, _ := io.ReadAll(v2Resp.Body)
	v2Resp.Body.Close()

	// 2. Compile todo & v2 in SPA single-file mode.
	todoSPA, err := CompileWeb(todoSrc, CompileWebOptions{Mode: ModeSPA, SingleFile: true})
	if err != nil {
		t.Fatal(err)
	}
	v2SPA, err := CompileWeb([]byte(webV2App), CompileWebOptions{Mode: ModeSPA, SingleFile: true})
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	mustWrite := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("todo_hydrate.mjs", todoProg.ClientJS)
	mustWrite("todo_ssr.json", func() []byte { b, _ := json.Marshal(string(todoHTML)); return b }())
	mustWrite("v2_hydrate.mjs", v2Prog.ClientJS)
	mustWrite("v2_ssr.json", func() []byte { b, _ := json.Marshal(string(v2HTML)); return b }())
	mustWrite("todo_spa.mjs", bytes.ReplaceAll(extractInlineScript(t, todoSPA.HTML), []byte("document.addEventListener('DOMContentLoaded'"), []byte("void(0);//")))
	mustWrite("v2_spa.mjs", bytes.ReplaceAll(extractInlineScript(t, v2SPA.HTML), []byte("document.addEventListener('DOMContentLoaded'"), []byte("void(0);//")))

	// Pure-JS lightweight HTML-to-DOM harness that parses real SSR HTML (no hardcoded t0/e0!).
	mustWrite("dom_harness.mjs", []byte(gjsDOMHarnessSource()))

	driver := `
import { readText, createDOMHarness } from './dom_harness.mjs';

// --- 1. Real todo SSR HTML + auto-start via DOMContentLoaded ---
const todoHTML = JSON.parse(readText('todo_ssr.json'));
const todoDoc = createDOMHarness(todoHTML);
globalThis.document = todoDoc;
const todoMod = await import('./todo_hydrate.mjs');
// Fire DOMContentLoaded: auto-hydration MUST attach without calling todoMod.hydrate() manually!
await todoDoc.dispatchEvent({ type: 'DOMContentLoaded' });

// Verify real DOM has 3 SSR rows in visible todo list (e2, under filter=all)
const allLists = todoDoc.querySelectorAll('ul[data-fari-hk]');
const listEl = allLists[2];
if (!listEl || listEl.children.length !== 3) {
  throw new Error('expected 3 SSR rows in todo list, got ' + (listEl && listEl.children.length));
}
const firstSSRRow = listEl.children[0];
const firstRowSVG = firstSSRRow.querySelector('svg');
if (!firstRowSVG) throw new Error('SSR row missing delete/check svg');

// Verify contract mismatch <1ms abort on real SSR HTML.
const badDoc = createDOMHarness(todoHTML.replace(todoMod.FARI_CONTRACT_SHA256, '0'.repeat(64)));
const badRes = todoMod.hydrate(badDoc);
const badResWarm = todoMod.hydrate(badDoc);
if (badRes.hydrated !== false || badRes.reason !== 'contract_mismatch' || Math.min(badRes.elapsedMs, badResWarm.elapsedMs) >= 1.0) {
  throw new Error('contract mismatch failed or too slow: cold=' + JSON.stringify(badRes) + ' warm=' + JSON.stringify(badResWarm));
}

// Now drive real form submissions through delegated submit on todoDoc using applyLocalAction transport:
// Re-hydrate with local transport on a fresh DOM copy to drive real mutations end-to-end.
const todoDoc2 = createDOMHarness(todoHTML);
globalThis.document = todoDoc2;
let snap = null;
const hyTodo = todoMod.hydrate(todoDoc2, {
  transport: async (actionPath, params) => {
    const cur = snap || hyTodo.store.getSnapshot();
    const res = todoMod.applyLocalAction(cur, actionPath, params);
    if (res.ok) snap = res.state;
    return res;
  }
});
const ul2 = todoDoc2.querySelectorAll('ul[data-fari-hk]')[2];
const navChips = todoDoc2.querySelectorAll('nav.filters a');
if (navChips.length !== 3 || navChips[0].textContent !== 'All (3)' || navChips[1].textContent !== 'Active (2)' || navChips[2].textContent !== 'Done (1)') {
  throw new Error('unexpected initial todo chips: ' + navChips.map(c => c.textContent).join(', '));
}
const row2Ref = ul2.children[1]; // initially done=false
const toggleForm2 = row2Ref.querySelectorAll('form')[0];
await toggleForm2.dispatchEvent({ type: 'submit' });
if (navChips[0].textContent !== 'All (3)' || navChips[1].textContent !== 'Active (1)' || navChips[2].textContent !== 'Done (2)') {
  throw new Error('todo chips did not update live after toggle: ' + navChips.map(c => c.textContent).join(', '));
}
if (ul2.children[1] !== row2Ref) {
  throw new Error('SSR row was replaced instead of hydrated in-place!');
}
if (!row2Ref.classList.contains('is-done')) {
  throw new Error('in-place SSR row did not toggle is-done class');
}
const checkWrap = row2Ref.querySelector('[data-fari-rhk$="_then"]');
if (!checkWrap || checkWrap.hidden !== false || !checkWrap.querySelector('svg')) {
  throw new Error('in-place SSR row checkmark SVG did not become visible');
}

// Add a new task and verify newly built row preserves SVG delete icon and delegated submit works!
const addForm = todoDoc2.querySelector('form[action="/add"]');
addForm.querySelector('input[name="title"]').value = 'Built row';
await addForm.dispatchEvent({ type: 'submit' });
if (ul2.children.length !== 4) throw new Error('expected 4 rows after add, got ' + ul2.children.length);
if (navChips[0].textContent !== 'All (4)' || navChips[1].textContent !== 'Active (2)' || navChips[2].textContent !== 'Done (2)') {
  throw new Error('todo chips did not update live after add: ' + navChips.map(c => c.textContent).join(', '));
}
const newRow = ul2.children[3];
if (!newRow.querySelector('svg')) throw new Error('newly built row missing SVG icon');

// Delete ALL rows one by one using each row's delegated delete form, and verify 'when' empty-state + footer toggle!
for (let step = 0; step < 10 && ul2.children.length > 0; step++) {
  const before = ul2.children.length;
  const row = ul2.children[0];
  const forms = row.querySelectorAll('form');
  const delForm = forms[forms.length - 1];
  await delForm.dispatchEvent({ type: 'submit' });
  if (ul2.children.length >= before) {
    throw new Error('delete did not shrink list: before=' + before + ' after=' + ul2.children.length + ' snap=' + JSON.stringify(snap));
  }
}
if (ul2.children.length !== 0) throw new Error('expected empty list, got ' + ul2.children.length);
const emptyMsg = todoDoc2.querySelectorAll('p.empty')[2];
if (!emptyMsg || !emptyMsg.parentNode || emptyMsg.parentNode.hidden !== false) {
  throw new Error('when empty-state did not become visible after deleting last todo!');
}
if (ul2.parentNode.hidden !== true) {
  throw new Error('when todo-list wrapper did not hide after deleting last todo!');
}

// --- 2. Real v2 planner SSR HTML + typed route action in row ---
const v2HTML = JSON.parse(readText('v2_ssr.json'));
const v2Doc = createDOMHarness(v2HTML);
globalThis.document = v2Doc;
const v2Mod = await import('./v2_hydrate.mjs');
let v2Snap = null;
const hyV2 = v2Mod.hydrate(v2Doc, {
  transport: async (actionPath, params) => {
    const cur = v2Snap || hyV2.store.getSnapshot();
    const res = v2Mod.applyLocalAction(cur, actionPath, params);
    if (res.ok) v2Snap = res.state;
    return res;
  }
});
// Add a task via /add form, verify row retains <a class="task-link"> and toggle works via /tasks/2/toggle
const v2Add = v2Doc.querySelector('form[action="/add"]');
v2Add.querySelector('input[name="title"]').value = 'Second';
v2Add.querySelector('input[name="email"]').value = 'a@b.co';
v2Add.querySelector('input[name="due"]').value = '2026-12-31';
await v2Add.dispatchEvent({ type: 'submit' });
const v2List = v2Doc.querySelector('ul[data-fari-hk]');
if (v2List.children.length !== 2) throw new Error('v2 expected 2 rows, got ' + v2List.children.length);
const newV2Row = v2List.children[1];
const linkEl = newV2Row.querySelector('a.task-link');
if (!linkEl || linkEl.getAttribute('href') !== '/tasks/2' || linkEl.textContent !== 'Second') {
  throw new Error('v2 built row lost link: ' + (linkEl && linkEl.getAttribute('href')));
}
const rowToggleForm = newV2Row.querySelector('form');
await rowToggleForm.dispatchEvent({ type: 'submit' });
if (!newV2Row.classList.contains('is-done')) {
  throw new Error('v2 typed-route /tasks/2/toggle failed on row!');
}
// Out-of-range typed-route action must 404
const badAct = v2Mod.applyLocalAction(hyV2.store.getSnapshot(), '/tasks/0/toggle', {});
if (badAct.status !== 404) throw new Error('expected 404 on /tasks/0/toggle, got ' + JSON.stringify(badAct));

// --- 3. Full SPA rendering + multi-page routing + row toggle/delete ---
globalThis.__FARI_NO_AUTO__ = true;
const spaTodoDoc = createDOMHarness('');
globalThis.document = spaTodoDoc;
await import('./todo_spa.mjs');
const spaTodo = globalThis.__FARI_APP__.mountSPA(spaTodoDoc.body);
if (!spaTodoDoc.body.querySelector('nav.filters') || spaTodoDoc.body.querySelectorAll('nav.filters a').length !== 3) {
  throw new Error('todo SPA missing filter nav links');
}
if (!spaTodoDoc.body.querySelector('svg')) throw new Error('todo SPA missing SVG');
// Navigate to /?filter=active by clicking link
const activeLink = spaTodoDoc.body.querySelectorAll('nav.filters a')[1];
await activeLink.dispatchEvent({ type: 'click' });
if (spaTodo.getContext().query.filter !== 'active') throw new Error('todo SPA link click did not navigate to active');
// Toggle first active item via delegated form submit inside row
const spaRowForm = spaTodoDoc.body.querySelector('ul.todo-list form');
await spaRowForm.dispatchEvent({ type: 'submit' });
if (spaTodo.store.getSnapshot().stores.todos.filter(r => !r.done).length !== 1) {
  throw new Error('todo SPA row toggle failed');
}
const spaChips = spaTodoDoc.body.querySelectorAll('nav.filters a');
if (spaChips[0].textContent !== 'All (3)' || spaChips[1].textContent !== 'Active (1)' || spaChips[2].textContent !== 'Done (2)') {
  throw new Error('todo SPA chips did not update live after toggle: ' + spaChips.map(c => c.textContent).join(', '));
}

const spaV2Doc = createDOMHarness('');
globalThis.document = spaV2Doc;
await import('./v2_spa.mjs');
const spaV2 = globalThis.__FARI_APP__.mountSPA(spaV2Doc.body);
if (!spaV2Doc.body.querySelector('select[name="priority"]') || !spaV2Doc.body.querySelector('textarea[name="notes"]')) {
  throw new Error('v2 SPA missing select or textarea');
}
if (!spaV2Doc.body.querySelector('svg[role="img"][aria-label="Planner Brand"]')) {
  throw new Error('v2 SPA missing semantic SVG ARIA');
}
// Navigate to detail page /tasks/1 via link click
const detailLink = spaV2Doc.body.querySelector('a.task-link');
await detailLink.dispatchEvent({ type: 'click' });
if (!spaV2Doc.body.textContent.includes('Task #1')) {
  throw new Error('v2 SPA did not route to /tasks/1: ' + spaV2Doc.body.textContent);
}
print('GJS_REAL_E2E_OK');
`
	mustWrite("e2e.mjs", []byte(driver))
	out, err := exec.Command(gjsPath, "-m", filepath.Join(dir, "e2e.mjs")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "GJS_REAL_E2E_OK") {
		t.Fatalf("real SSR->hydrate & SPA E2E failed: err=%v\n%s", err, out)
	}
}

func extractInlineScript(t *testing.T, htmlBytes []byte) []byte {
	t.Helper()
	re := regexp.MustCompile(`(?s)<script>(.*?)</script>`)
	m := re.FindSubmatch(htmlBytes)
	if len(m) != 2 {
		t.Fatalf("missing inline script in SPA HTML")
	}
	return m[1]
}

func gjsDOMHarnessSource() string {
	return `
import Gio from 'gi://Gio';
import GLib from 'gi://GLib';
if (typeof globalThis.performance === 'undefined') {
  globalThis.performance = { now: () => GLib.get_monotonic_time() / 1000 };
}

export function readText(rel) {
  const f = Gio.File.new_for_uri(import.meta.url).get_parent().get_child(rel);
  const [, bytes] = f.load_contents(null);
  return new TextDecoder().decode(bytes);
}

export function createDOMHarness(htmlStr) {
  const voidTags = new Set(['meta', 'link', 'input', 'br', 'hr']);
  function makeNode(tag, ns = null) {
    const attrs = new Map();
    const children = [];
    const listeners = new Map();
    const classSet = new Set();
    let _text = '';
    const node = {
      tagName: tag.toUpperCase(),
      namespaceURI: ns,
      children,
      parentNode: null,
      get firstChild() { return children[0] || null; },
      get nextSibling() {
        if (!this.parentNode) return null;
        const i = this.parentNode.children.indexOf(this);
        return (i >= 0 && i + 1 < this.parentNode.children.length) ? this.parentNode.children[i + 1] : null;
      },
      get textContent() {
        if (tag === '#text' || tag === 'script' || tag === 'style' || tag === 'title') return _text;
        if (children.length === 0) return _text;
        return children.map(c => c.textContent).join('');
      },
      set textContent(v) {
        _text = String(v);
        if (tag !== '#text' && tag !== 'script') {
          for (const c of children) c.parentNode = null;
          children.length = 0;
        }
      },
      get className() { return Array.from(classSet).join(' '); },
      set className(v) {
        classSet.clear();
        for (const c of String(v).split(/\s+/)) if (c) classSet.add(c);
        attrs.set('class', Array.from(classSet).join(' '));
      },
      hidden: false,
      checked: false,
      selected: false,
      required: false,
      value: '',
      name: '',
      type: '',
      dataset: {},
      classList: {
        toggle(c, on) {
          const want = on === undefined ? !classSet.has(c) : Boolean(on);
          if (want) classSet.add(c); else classSet.delete(c);
          attrs.set('class', Array.from(classSet).join(' '));
        },
        contains(c) { return classSet.has(c); }
      },
      setAttribute(k, v) {
        const s = String(v);
        attrs.set(k, s);
        if (k === 'class') { classSet.clear(); for (const c of s.split(/\s+/)) if (c) classSet.add(c); }
        else if (k === 'hidden') this.hidden = true;
        else if (k === 'checked') this.checked = true;
        else if (k === 'selected') this.selected = true;
        else if (k === 'value') this.value = s;
        else if (k === 'name') this.name = s;
        else if (k === 'type') this.type = s;
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === 'hidden') this.hidden = false;
        else if (k === 'checked') this.checked = false;
        else if (k === 'selected') this.selected = false;
      },
      appendChild(ch) {
        if (ch.tagName === '#FRAG') {
          for (const sub of ch.children.slice()) this.appendChild(sub);
          return ch;
        }
        if (ch.parentNode) ch.parentNode.removeChild(ch);
        ch.parentNode = this;
        children.push(ch);
        return ch;
      },
      insertBefore(ch, ref) {
        if (ch.parentNode) ch.parentNode.removeChild(ch);
        ch.parentNode = this;
        if (!ref) { children.push(ch); return ch; }
        const idx = children.indexOf(ref);
        if (idx < 0) children.push(ch); else children.splice(idx, 0, ch);
        return ch;
      },
      removeChild(ch) {
        const idx = children.indexOf(ch);
        if (idx >= 0) children.splice(idx, 1);
        ch.parentNode = null;
      },
      addEventListener(ev, fn) {
        if (!listeners.has(ev)) listeners.set(ev, []);
        listeners.get(ev).push(fn);
      },
      async dispatchEvent(ev) {
        if (!ev.target) ev.target = this;
        ev.preventDefault = () => { ev.defaultPrevented = true; };
        let cur = this;
        while (cur) {
          const list = cur._listeners.get(ev.type) || [];
          for (const fn of list) await fn(ev);
          cur = cur.parentNode;
        }
      },
      _listeners: listeners,
      matches(sel) {
        const matchSimple = (n, s) => {
          let rem = s.trim();
          const tagM = /^[a-zA-Z0-9*]+/.exec(rem);
          if (tagM) {
            if (tagM[0] !== '*' && n.tagName !== tagM[0].toUpperCase()) return false;
            rem = rem.slice(tagM[0].length);
          }
          while (rem.length > 0) {
            if (rem[0] === '.') {
              const cm = /^\.([a-zA-Z0-9_-]+)/.exec(rem);
              if (!cm || !n.classList.contains(cm[1])) return false;
              rem = rem.slice(cm[0].length);
            } else if (rem[0] === '[') {
              const am = /^\[([a-zA-Z0-9_-]+)(?:(\$?=)(?:"([^"]*)"|([^\]\s]+)))?\]/.exec(rem);
              if (!am) return false;
              if (am[1] === 'hidden') return Boolean(this.hidden) || attrs.has('hidden');
              const val = n.getAttribute(am[1]);
              if (val === null) return false;
              const want = am[3] !== undefined ? am[3] : (am[4] !== undefined ? am[4] : '');
              if (am[2] === '=' && val !== want) return false;
              if (am[2] === '$=' && !val.endsWith(want)) return false;
              rem = rem.slice(am[0].length);
            } else {
              return false;
            }
          }
          return true;
        };
        const segs = sel.trim().match(/(?:[^\s"]+|"[^"]*")+/g) || [];
        if (!matchSimple(this, segs[segs.length - 1])) return false;
        let cur = this.parentNode;
        for (let si = segs.length - 2; si >= 0; si--) {
          while (cur && !matchSimple(cur, segs[si])) cur = cur.parentNode;
          if (!cur) return false;
          cur = cur.parentNode;
        }
        return true;
      },
      closest(sel) {
        let cur = this;
        while (cur) {
          if (cur.matches && cur.matches(sel)) return cur;
          cur = cur.parentNode;
        }
        return null;
      },
      querySelectorAll(sel) {
        const out = [];
        const parts = sel.split(',').map(s => s.trim());
        function walk(n) {
          for (const ch of n.children) {
            if (parts.some(p => ch.matches(p))) out.push(ch);
            walk(ch);
          }
        }
        walk(this);
        return out;
      },
      querySelector(sel) { return this.querySelectorAll(sel)[0] || null; },
      reset() {},
    };
    return node;
  }

  const doc = makeNode('document');
  doc.readyState = 'loading';
  doc.body = makeNode('body');
  doc.appendChild(doc.body);
  doc.createElement = (t) => makeNode(t, null);
  doc.createElementNS = (ns, t) => makeNode(t, ns);
  doc.createTextNode = (t) => { const n = makeNode('#text'); n.textContent = t; return n; };
  doc.createDocumentFragment = () => makeNode('#frag');
  doc.getElementById = (id) => {
    let found = null;
    function walk(n) {
      if (found) return;
      if (n.getAttribute('id') === id) { found = n; return; }
      for (const ch of n.children) walk(ch);
    }
    walk(doc);
    return found;
  };

  if (htmlStr) {
    const stack = [doc.body];
    let i = 0;
    const decodeEnt = (s) => s.replace(/&lt;/g,'<').replace(/&gt;/g,'>').replace(/&quot;/g,'"').replace(/&#39;/g,"'").replace(/&amp;/g,'&');
    while (i < htmlStr.length) {
      if (htmlStr[i] === '<') {
        if (htmlStr.slice(i, i + 9).toLowerCase() === '<!doctype') {
          i = htmlStr.indexOf('>', i) + 1; continue;
        }
        if (htmlStr[i + 1] === '/') {
          const end = htmlStr.indexOf('>', i);
          if (stack.length > 1) stack.pop();
          i = end + 1; continue;
        }
        const end = htmlStr.indexOf('>', i);
        const rawTag = htmlStr.slice(i + 1, end);
        const sp = rawTag.search(/\s/);
        const tname = (sp < 0 ? rawTag : rawTag.slice(0, sp)).toLowerCase();
        const attrStr = sp < 0 ? '' : rawTag.slice(sp + 1);
        const ns = (tname === 'svg' || stack[stack.length - 1].namespaceURI === 'http://www.w3.org/2000/svg') ? 'http://www.w3.org/2000/svg' : null;
        const el = makeNode(tname, ns);
        const attrRe = /([a-zA-Z0-9_-]+)(?:="([^"]*)")?/g;
        let m;
        while ((m = attrRe.exec(attrStr)) !== null) {
          el.setAttribute(m[1], m[2] !== undefined ? decodeEnt(m[2]) : '');
        }
        stack[stack.length - 1].appendChild(el);
        i = end + 1;
        if (tname === 'script' || tname === 'style') {
          const closeIdx = htmlStr.toLowerCase().indexOf('</' + tname + '>', i);
          if (closeIdx >= 0) {
            el.textContent = htmlStr.slice(i, closeIdx);
            i = closeIdx + tname.length + 3;
          }
          continue;
        }
        if (!voidTags.has(tname) && !rawTag.endsWith('/')) {
          stack.push(el);
        }
      } else {
        const next = htmlStr.indexOf('<', i);
        const txt = next < 0 ? htmlStr.slice(i) : htmlStr.slice(i, next);
        if (txt) {
          const tn = doc.createTextNode(decodeEnt(txt));
          stack[stack.length - 1].appendChild(tn);
        }
        i = next < 0 ? htmlStr.length : next;
      }
    }
  }
  return doc;
}
`
}

func TestWebReworkRegressions(t *testing.T) {
	// 1. Dynamic-route idempotency key includes concrete path (/tasks/1/toggle vs /tasks/2/toggle).
	v2Prog, err := CompileWeb([]byte(webV2App), CompileWebOptions{Mode: ModeHydrate})
	if err != nil {
		t.Fatal(err)
	}
	_, v2Base := startCompiledServer(t, v2Prog.Go, "")
	client := &http.Client{Timeout: 5 * time.Second}
	addR, err := client.PostForm(v2Base+"/add", url.Values{
		"title": {"Second"}, "email": {"a@b.co"}, "due": {"2026-12-31"}, "priority": {"med"},
	})
	if err != nil {
		t.Fatal(err)
	}
	addR.Body.Close()

	rpcPost := func(path, idem string) map[string]any {
		req, _ := http.NewRequest(http.MethodPost, v2Base+path, nil)
		req.Header.Set("Accept", "application/vnd.fari.v2+json")
		req.Header.Set("Idempotency-Key", idem)
		r, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	res1 := rpcPost("/tasks/1/toggle", "shared-empty-idem")
	res2 := rpcPost("/tasks/2/toggle", "shared-empty-idem")
	if res1["redirect"] != "/tasks/1" || res2["redirect"] != "/tasks/2" {
		t.Fatalf("idempotency key collided across dynamic paths: res1=%v res2=%v", res1, res2)
	}

	// 2. Wasm SLEB128 i32.const encoding produces non-negative contract_tag even when bit 27..30 are set.
	modBytes := buildWebWasmModule("88000000" + strings.Repeat("0", 56))
	// Check that code section body0 ends with 0x00 before 0x0b (positive sign extension for 0x08000000).
	if len(modBytes) < 10 || !bytes.HasSuffix(modBytes, []byte{0x00, 0x0b, 0x07, 0x00, 0x20, 0x00, 0x41, 0x01, 0x6a, 0x0b}) {
		t.Fatalf("unexpected SLEB128 wasm bytes: %x", modBytes)
	}

	// 3. Single-file SPA with -runtime wasm includes FARI_WASM_B64 and 'wasm-unsafe-eval' in CSP.
	spaWasm, err := CompileWeb([]byte(webV2App), CompileWebOptions{Mode: ModeSPA, Runtime: RuntimeWasm, SingleFile: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(spaWasm.HTML), "&#39;wasm-unsafe-eval&#39;") || !strings.Contains(string(spaWasm.HTML), "FARI_WASM_B64") {
		t.Fatalf("single-file wasm SPA missing wasm-unsafe-eval or FARI_WASM_B64")
	}

	// 4. >64 reactive slots (Blocking 1) + non-container/multi-child each rows (Blocking 2) + hydrate progressive enhancement (Blocking 3) + SPA bounds/int validation.
	var slotsSrc strings.Builder
	slotsSrc.WriteString("fari 4\nexport web big\n  title \"Big\"\n  state early = \"e0\"\n  state late = \"l0\"\n")
	slotsSrc.WriteString("  store items limit 10\n    field title text 1..40\n    field done bool false\n  end\n")
	slotsSrc.WriteString("  seed items title=\"One\" done=false\n")
	slotsSrc.WriteString("  action /bump\n    set early = \"e1\"\n    set late = \"l1\"\n    redirect /\n  end\n")
	slotsSrc.WriteString("  action /add_item\n    param title text 1..40\n    param n int\n    param est text 1..10\n    insert items title=title done=false\n    redirect /\n  end\n")
	slotsSrc.WriteString("  page /\n    main wrap\n")
	for i := 0; i < 66; i++ {
		slotsSrc.WriteString("      p \"{early}\"\n")
	}
	slotsSrc.WriteString("      div multi-list\n        each it in items\n          p \"{it.title}\"\n          small \"sub\"\n        end\n      end\n")
	slotsSrc.WriteString("      div leaf-list\n        each it in items\n          p \"{it.title}\"\n        end\n      end\n")
	slotsSrc.WriteString("      div when-list\n        each it in items\n          when it.done\n            p \"done\"\n          else\n            p \"open\"\n          end\n        end\n      end\n")
	slotsSrc.WriteString("    end\n  end\n")
	slotsSrc.WriteString("  page /late\n    main wrap\n      p late-target \"{late}\"\n    end\n  end\nend\n")

	bigProg, err := CompileWeb([]byte(slotsSrc.String()), CompileWebOptions{Mode: ModeHydrate})
	if err != nil {
		t.Fatal(err)
	}
	_, bigBase := startCompiledServer(t, bigProg.Go, "")
	bigResp, err := http.Get(bigBase + "/late")
	if err != nil {
		t.Fatal(err)
	}
	lateHTML, _ := io.ReadAll(bigResp.Body)
	bigResp.Body.Close()

	homeResp, err := http.Get(bigBase + "/")
	if err != nil {
		t.Fatal(err)
	}
	homeHTML, _ := io.ReadAll(homeResp.Body)
	homeResp.Body.Close()

	// Also compile a number-bounded action to verify SPA number bounds and int "1e3" rejection.
	numApp := `fari 4
export web numapp
  title "Num"
  state ok_cnt = 0
  action /go
    param qty int
    param est number 1..10
    inc ok_cnt
    redirect /
  end
  page /
    form /go
      input qty "1" type number min 1 max 10
      input est "2" type number min 1 max 10
      button "Go"
    end
  end
end
`
	numSPA, err := CompileWeb([]byte(numApp), CompileWebOptions{Mode: ModeSPA, SingleFile: true})
	if err != nil {
		t.Fatal(err)
	}

	gjsPath, err := exec.LookPath("gjs")
	if err != nil {
		t.Skip("gjs not installed")
	}
	dir := t.TempDir()
	mustWrite := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("dom_harness.mjs", []byte(gjsDOMHarnessSource()))
	mustWrite("big_hydrate.mjs", bigProg.ClientJS)
	mustWrite("big_home.json", func() []byte { b, _ := json.Marshal(string(homeHTML)); return b }())
	mustWrite("big_late.json", func() []byte { b, _ := json.Marshal(string(lateHTML)); return b }())
	mustWrite("v2_hydrate.mjs", v2Prog.ClientJS)
	v2HomeResp, err := http.Get(v2Base + "/")
	if err != nil {
		t.Fatal(err)
	}
	v2HomeHTML, _ := io.ReadAll(v2HomeResp.Body)
	v2HomeResp.Body.Close()
	mustWrite("v2_home.json", func() []byte { b, _ := json.Marshal(string(v2HomeHTML)); return b }())
	mustWrite("num_spa.mjs", bytes.ReplaceAll(extractInlineScript(t, numSPA.HTML), []byte("document.addEventListener('DOMContentLoaded'"), []byte("void(0);//")))

	reworkDriver := `
import { readText, createDOMHarness } from './dom_harness.mjs';

// 1. >64 slots: late slot on page /late (bit >= 66) updates when state 'late' changes!
const lateHTML = JSON.parse(readText('big_late.json'));
const lateDoc = createDOMHarness(lateHTML);
globalThis.document = lateDoc;
const bigMod = await import('./big_hydrate.mjs');
const hyLate = bigMod.hydrate(lateDoc, { transport: async () => ({ ok: true, status: 200 }) });
hyLate.store.replaceState({ state: { early: 'e0', late: 'UPDATED_LATE' }, stores: hyLate.store.getSnapshot().stores });
const lateEl = lateDoc.querySelector('p.late-target');
if (!lateEl || lateEl.textContent !== 'UPDATED_LATE') {
  throw new Error('slot >=64 did not update: ' + (lateEl && lateEl.textContent));
}

// 2. Non-container and multi-child each rows: SSR key seeding + in-place update + new row preserves all children.
const homeHTML = JSON.parse(readText('big_home.json'));
const homeDoc = createDOMHarness(homeHTML);
globalThis.document = homeDoc;
const hyHome = bigMod.hydrate(homeDoc, { transport: async () => ({ ok: true, status: 200 }) });
const multiHost = homeDoc.querySelector('div.multi-list');
const leafHost = homeDoc.querySelector('div.leaf-list');
const whenHost = homeDoc.querySelector('div.when-list');
if (!multiHost.getAttribute('data-fari-hk') || !leafHost.getAttribute('data-fari-hk') || !whenHost.getAttribute('data-fari-hk')) {
  throw new Error('each host container missing data-fari-hk');
}
if (multiHost.children.length !== 1 || leafHost.children.length !== 1 || whenHost.children.length !== 1) {
  throw new Error('unexpected initial SSR each child counts');
}
if (!multiHost.children[0].getAttribute('data-fari-key') || !leafHost.children[0].getAttribute('data-fari-key') || !whenHost.children[0].getAttribute('data-fari-key')) {
  throw new Error('missing SSR data-fari-key on non-container each row');
}
hyHome.store.replaceState({
  state: hyHome.store.getSnapshot().state,
  stores: { items: [{ id: 1, title: 'OneEdited', done: true }, { id: 2, title: 'Two', done: false }] }
});
if (multiHost.children.length !== 2 || leafHost.children.length !== 2 || whenHost.children.length !== 2) {
  throw new Error('SSR rows duplicated or dropped on store update: multi=' + multiHost.children.length + ' leaf=' + leafHost.children.length + ' when=' + whenHost.children.length);
}
if (multiHost.children[1].children.length !== 2 || multiHost.children[1].children[1].textContent !== 'sub') {
  throw new Error('client-built multi-child each row lost children');
}
if (leafHost.children[0].textContent !== 'OneEdited') {
  throw new Error('in-place leaf each row did not update');
}

// 3. Hydrate progressive enhancement: redirect navigation, native fallback on 500/throw, no fallback on 422/409, and matching err_<formIdx>_<name>.
const v2HTML = JSON.parse(readText('v2_home.json'));
const v2Doc = createDOMHarness(v2HTML);
globalThis.document = v2Doc;
const v2Mod = await import('./v2_hydrate.mjs');
const navigations = [];
let mode = 'ok_redirect';
const hyV2 = v2Mod.hydrate(v2Doc, {
  navigate(url) { navigations.push(url); },
  transport: async (actionPath, params, meta) => {
    if (mode === 'throw') throw new Error('network down');
    if (mode === '500') return { ok: false, status: 500, message: 'boom' };
    if (mode === '403') return { ok: false, status: 403, message: 'forbidden' };
    if (mode === '409') return { ok: false, status: 409, revision: meta.revision, message: 'conflict' };
    if (mode === '422') return { ok: false, status: 422, errors: { email: 'bad email' } };
    if (mode === 'same_url') return { ok: true, status: 200, redirect: '/', state: hyV2.store.getSnapshot() };
    return { ok: true, status: 200, redirect: '/tasks/1', state: hyV2.store.getSnapshot() };
  }
});
const addForm = v2Doc.querySelector('form[action="/add"]');
let nativeSubmits = 0;
addForm.submit = () => { nativeSubmits++; };

// Same URL redirect should NOT navigate.
mode = 'same_url';
await addForm.dispatchEvent({ type: 'submit' });
if (navigations.length !== 0) throw new Error('unexpected navigation on same-URL redirect');

// Different URL redirect (/tasks/1) MUST navigate.
mode = 'ok_redirect';
await addForm.dispatchEvent({ type: 'submit' });
if (navigations.length !== 1 || navigations[0] !== '/tasks/1') {
  throw new Error('expected navigation to /tasks/1, got ' + JSON.stringify(navigations));
}

// 422 must NOT call form.submit() and must bind err_<formIdx>_<name> matching SSR.
mode = '422';
await addForm.dispatchEvent({ type: 'submit' });
if (nativeSubmits !== 0) throw new Error('422 unexpectedly triggered native submit');
const emailInput = addForm.querySelector('input[name="email"]');
if (emailInput.getAttribute('aria-describedby') !== 'err_1_email' || !v2Doc.getElementById('err_1_email')) {
  throw new Error('client error id mismatch: got ' + emailInput.getAttribute('aria-describedby'));
}

// 409 must NOT call form.submit().
mode = '409';
await addForm.dispatchEvent({ type: 'submit' });
if (nativeSubmits !== 0) throw new Error('409 unexpectedly triggered native submit');

// 403, 500, and thrown fetch MUST fall back to form.submit().
for (const m of ['403', '500', 'throw']) {
  const before = nativeSubmits;
  mode = m;
  await addForm.dispatchEvent({ type: 'submit' });
  if (nativeSubmits !== before + 1) throw new Error(m + ' did not fall back to form.submit()');
}

// 4. SPA int "1e3" and number bounds parity with server.
globalThis.__FARI_NO_AUTO__ = true;
const numDoc = createDOMHarness('');
globalThis.document = numDoc;
await import('./num_spa.mjs');
const numApp = globalThis.__FARI_APP__;
const rExp = numApp.applyLocalAction(numApp.defaultState(), '/go', { qty: '1e3', est: '5' });
if (rExp.status !== 422 || !rExp.errors.qty) throw new Error('SPA int accepted 1e3: ' + JSON.stringify(rExp));
const rBound = numApp.applyLocalAction(numApp.defaultState(), '/go', { qty: '5', est: '99' });
if (rBound.status !== 422 || !rBound.errors.est) throw new Error('SPA number ignored bounds: ' + JSON.stringify(rBound));

print('GJS_REWORK_OK');
`
	mustWrite("rework.mjs", []byte(reworkDriver))
	out, err := exec.Command(gjsPath, "-m", filepath.Join(dir, "rework.mjs")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "GJS_REWORK_OK") {
		t.Fatalf("gjs rework regression check failed: err=%v\n%s", err, out)
	}
}

func TestWebP3A1FixRegressions(t *testing.T) {
	// 1. Nested `each`: allowed in SSR mode, rejected with clear compile-time diagnostic in hydrate/spa/embed.
	nestedSrc := `fari 4
export web nested
  title "Nested"
  store groups limit 10
    field name text 1..40
  end
  store items limit 10
    field label text 1..40
  end
  seed groups name="G1"
  seed items label="I1"
  page /
    ul outer
      each g in groups
        li group-item
          span "{g.name}"
          ul inner
            each it in items
              li
                span "{it.label}"
              end
            end
          end
        end
      end
    end
  end
end
`
	if _, err := CompileWeb([]byte(nestedSrc), CompileWebOptions{Mode: ModeSSR}); err != nil {
		t.Fatalf("nested each should still compile in ssr mode, got: %v", err)
	}
	for _, m := range []WebMode{ModeHydrate, ModeSPA, ModeEmbed} {
		_, err := CompileWeb([]byte(nestedSrc), CompileWebOptions{Mode: m})
		if err == nil {
			t.Fatalf("expected compile-time error for nested each in %s mode", m)
		}
		if !strings.Contains(err.Error(), "nested each") {
			t.Fatalf("unexpected diagnostic for nested each in %s mode: %v", m, err)
		}
	}

	// 2. Reactive in-row `text "{t.f}"`, href interpolation path-escaping (no //evil.example),
	//    and reactive `checked` / `selected` slots across SSR, hydrate, and SPA.
	fixApp := `fari 4
export web fixcheck
  title "Fix Check"
  state slug = "/evil.example"
  state is_on = false
  state cur_mode = "a"

  store items limit 10
    field title text 1..80
    field slug text 1..80
  end

  seed items title="Alpha" slug="/evil.example"

  action /mutate
    param slug text 1..80
    set slug = slug
    set is_on = true
    set cur_mode = "b"
    redirect /
  end

  action /rename
    param id int
    param title text 1..80
    param slug text 1..80
    set_field items id title = title
    set_field items id slug = slug
    redirect /
  end

  page /
    main wrap
      link "/{slug}" top-link "Top"
      a "/go/{slug}" top-a
        text "Slug: {slug}"
      end
      form /mutate cfg-form
        input slug "slug" type text
        input flag_in "Flag" type checkbox checked is_on
        select mode
          option "a" "A" selected cur_mode == "a"
          option "b" "B" selected cur_mode == "b"
        end
        button "Save"
      end
      ul item-list
        each it in items
          li item-row
            text "Row: {it.title}"
            link "/{it.slug}" row-link "Open"
          end
        end
      end
    end
  end
end
`
	// Verify SSR HTML path-escapes leading `/` so `href="//evil.example"` NEVER appears.
	for _, mode := range []WebMode{ModeSSR, ModeHydrate} {
		prog, err := CompileWeb([]byte(fixApp), CompileWebOptions{Mode: mode})
		if err != nil {
			t.Fatalf("CompileWeb(%s): %v", mode, err)
		}
		_, base := startCompiledServer(t, prog.Go, "")
		resp, err := http.Get(base + "/")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		body := string(raw)
		if strings.Contains(body, `href="//evil.example"`) {
			t.Fatalf("%s SSR emitted protocol-relative off-site href:\n%s", mode, body)
		}
		if !strings.Contains(body, `href="/%2Fevil.example"`) || !strings.Contains(body, `href="/go/%2Fevil.example"`) {
			t.Fatalf("%s SSR missing path-escaped hrefs:\n%s", mode, body)
		}
		if mode == ModeSSR && strings.Contains(body, `data-fari-hk`) {
			t.Fatalf("SSR mode unexpectedly emitted hydration anchors")
		}
		if mode == ModeHydrate {
			if !strings.Contains(body, `<span data-fari-hk="tx`) || !strings.Contains(body, `<span data-fari-rhk="r`) {
				t.Fatalf("hydrate SSR missing wrapped reactive text spans:\n%s", body)
			}
			// Run gjs end-to-end check on real hydrated SSR HTML + SPA.
			gjsPath, err := exec.LookPath("gjs")
			if err != nil {
				continue
			}
			spaProg, err := CompileWeb([]byte(fixApp), CompileWebOptions{Mode: ModeSPA, SingleFile: true})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			mustWrite := func(name string, data []byte) {
				if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			mustWrite("dom_harness.mjs", []byte(gjsDOMHarnessSource()))
			mustWrite("fix_hydrate.mjs", prog.ClientJS)
			mustWrite("fix_ssr.json", func() []byte { b, _ := json.Marshal(body); return b }())
			mustWrite("fix_spa.mjs", bytes.ReplaceAll(extractInlineScript(t, spaProg.HTML), []byte("document.addEventListener('DOMContentLoaded'"), []byte("void(0);//")))

			driver := `
import { readText, createDOMHarness } from './dom_harness.mjs';

// 1. Hydrate mode: in-row text, top-level text, href escaping, checked, selected.
const ssrHTML = JSON.parse(readText('fix_ssr.json'));
const doc = createDOMHarness(ssrHTML);
globalThis.document = doc;
const mod = await import('./fix_hydrate.mjs');
let snap = null;
const hy = mod.hydrate(doc, {
  transport: async (actionPath, params) => {
    const cur = snap || hy.store.getSnapshot();
    const res = mod.applyLocalAction(cur, actionPath, params);
    if (res.ok) snap = res.state;
    return res;
  }
});
// Verify initial SSR state.
const topLink = doc.querySelector('a.top-link');
const topA = doc.querySelector('a.top-a');
const chk = doc.querySelector('input[type="checkbox"]');
const sel = doc.querySelector('select[name="mode"]');
const row = doc.querySelector('li.item-row');
if (topLink.getAttribute('href') !== '/%2Fevil.example') throw new Error('bad initial topLink href: ' + topLink.getAttribute('href'));
if (chk.checked !== false) throw new Error('expected initial checkbox unchecked');
if (sel.children[0].selected !== true || sel.children[1].selected !== false) throw new Error('unexpected initial select options');

// Trigger /mutate with another leading-slash payload -> updates href, text, checked, selected live!
const rMut = await hy.store.submitAction('/mutate', { slug: '/other.evil' });
if (!rMut.ok) throw new Error('mutate failed: ' + JSON.stringify(rMut));
if (topLink.getAttribute('href') !== '/%2Fother.evil') throw new Error('client href not path-escaped: ' + topLink.getAttribute('href'));
if (topA.getAttribute('href') !== '/go/%2Fother.evil') throw new Error('client a href not path-escaped: ' + topA.getAttribute('href'));
if (topA.textContent !== 'Slug: /other.evil') throw new Error('reactive top-level text node did not update: ' + topA.textContent);
if (chk.checked !== true || chk.getAttribute('checked') === null) throw new Error('reactive checked slot did not update');
if (sel.children[0].selected !== false || sel.children[1].selected !== true || sel.value !== 'b') {
  throw new Error('reactive selected slot did not update: v=' + sel.value + ' s0=' + sel.children[0].selected + ' s1=' + sel.children[1].selected);
}

// Trigger /rename on row 1 -> updates in-row text "{it.title}" and in-row path-escaped href live!
const rRen = await hy.store.submitAction('/rename', { id: '1', title: 'Beta', slug: '/row.evil' });
if (!rRen.ok) throw new Error('rename failed: ' + JSON.stringify(rRen));
const rowTextSpan = row.querySelector('span[data-fari-rhk]');
const rowLink = row.querySelector('a.row-link');
if (!rowTextSpan || rowTextSpan.textContent !== 'Row: Beta') {
  throw new Error('in-row text node did not update live: ' + (rowTextSpan && rowTextSpan.textContent));
}
if (!rowLink || rowLink.getAttribute('href') !== '/%2Frow.evil') {
  throw new Error('in-row href not path-escaped: ' + (rowLink && rowLink.getAttribute('href')));
}

// 2. SPA mode: verify initial render & live updates for href escaping, text, checked, selected.
globalThis.__FARI_NO_AUTO__ = true;
const spaDoc = createDOMHarness('');
globalThis.document = spaDoc;
await import('./fix_spa.mjs');
const spa = globalThis.__FARI_APP__.mountSPA(spaDoc.body);
const spaTopLink = spaDoc.body.querySelector('a.top-link');
const spaRowLink = spaDoc.body.querySelector('a.row-link');
if (spaTopLink.getAttribute('href') !== '/%2Fevil.example' || spaRowLink.getAttribute('href') !== '/%2Fevil.example') {
  throw new Error('SPA initial href not path-escaped: ' + spaTopLink.getAttribute('href') + ' ' + spaRowLink.getAttribute('href'));
}
await spa.store.submitAction('/mutate', { slug: '/spa.evil' });
await spa.store.submitAction('/rename', { id: '1', title: 'Gamma', slug: '/spa-row.evil' });
if (spaTopLink.getAttribute('href') !== '/%2Fspa.evil') throw new Error('SPA updated href not path-escaped');
if (spaDoc.body.querySelector('a.top-a').textContent !== 'Slug: /spa.evil') throw new Error('SPA top text did not update');
if (spaDoc.body.querySelector('input[type="checkbox"]').checked !== true) throw new Error('SPA checkbox did not update');
if (spaDoc.body.querySelector('select[name="mode"]').value !== 'b') throw new Error('SPA select did not update');
if (spaDoc.body.querySelector('li.item-row span[data-fari-rhk]').textContent !== 'Row: Gamma') throw new Error('SPA in-row text did not update');
if (spaRowLink.getAttribute('href') !== '/%2Fspa-row.evil') throw new Error('SPA in-row href not path-escaped');

print('GJS_P3A1_FIX_OK');
`
			mustWrite("fix.mjs", []byte(driver))
			out, err := exec.Command(gjsPath, "-m", filepath.Join(dir, "fix.mjs")).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "GJS_P3A1_FIX_OK") {
				t.Fatalf("gjs p3_a1_fix verification failed: err=%v\n%s", err, out)
			}
		}
	}
}

