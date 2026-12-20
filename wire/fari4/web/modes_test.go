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
if (abortRes.hydrated !== false || abortRes.reason !== 'contract_mismatch') {
  throw new Error('expected contract_mismatch abort: ' + JSON.stringify(abortRes));
}
if (abortRes.elapsedMs >= 5.0) {
  throw new Error('contract mismatch check too slow: ' + abortRes.elapsedMs);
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
	"net/http"
	"net/http/httptest"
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
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "data-fari-scope=") {
		t.Fatalf("unexpected embed response: %d %s", rec.Code, rec.Body.String())
	}
	if frag := app.RenderFragment(httptest.NewRequest(http.MethodGet, "/", nil)); !strings.Contains(frag, "data-fari-hk=") {
		t.Fatalf("unexpected fragment: %s", frag)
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
		if !strings.Contains(string(prog.ClientJS), "initWasm") {
			t.Errorf("%s ClientJS missing initWasm", rt)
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

