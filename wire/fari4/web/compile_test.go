package web

import (
	"bufio"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const helloApp = `fari 4
export web hello
  title "Hello, Fari"
  page /
    main wrap
      h1 "Hello, world!"
      p "Served from one compiled Fari file."
    end
  end
end
`

const todoApp = `fari 4
export web todo
  title "Fari Todo"
  style "theme.fari"

  state clicks = 0

  store todos limit 3
    field title text 1..120
    field done bool false
  end

  seed todos title="First item" done=false

  action /add
    param title text 1..120
    insert todos title=title done=false
    inc clicks
    redirect /
  end

  action /toggle
    param id int
    param filter choice all active done default all
    toggle todos id done
    redirect "/?filter={filter}"
  end

  action /delete
    param id int
    delete todos id
    redirect /
  end

  action /clear
    delete_where todos done == true
    redirect /
  end

  page /
    query filter choice all active done default all
    main shell
      h1 "Tasks ({count todos !done} left, {clicks} adds)"
      form /add
        input title "Add task" required max 120
        button primary "Add"
      end
      when filter == "active"
        ul list
          each item in todos where done == false
            li row
              span "{item.title}"
            end
          end
        end
      else
        ul list
          each item in todos
            li row
              flag is-done item.done
              span "{item.title}"
              form /toggle
                hidden id "{item.id}"
                hidden filter "{filter}"
                submit toggle-btn "Toggle"
                  pressed item.done
                  svg 12 12
                    path "M1 6l3 3 7-7"
                  end
                end
              end
            end
          end
        end
      end
    end
  end
end
`

func TestIsWeb(t *testing.T) {
	if !IsWeb([]byte(helloApp)) || !IsWeb([]byte(todoApp)) {
		t.Fatal("failed to detect export web")
	}
	for _, s := range []string{
		"fari 4\nexport stylesheet s\nend\n",
		"fari 4\n# export web nope\n",
		"fari 1\nserve / \"export web nope\"\n",
	} {
		if IsWeb([]byte(s)) {
			t.Errorf("false positive for %q", s)
		}
	}
}

func TestCompileDeterminismAndMetadata(t *testing.T) {
	p1, err := Compile([]byte(todoApp), Options{CSS: []byte("body { margin: 0; }\n")})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := Compile([]byte(todoApp), Options{CSS: []byte("body { margin: 0; }\n")})
	if err != nil {
		t.Fatal(err)
	}
	if string(p1.Go) != string(p2.Go) {
		t.Fatal("nondeterministic codegen")
	}
	if p1.Entry != "todo" || len(p1.Pages) != 1 || len(p1.Actions) != 4 || len(p1.Stores) != 1 || len(p1.Styles) != 1 {
		t.Fatalf("unexpected metadata: %+v", p1)
	}
}

func TestRejectInvalid(t *testing.T) {
	cases := map[string]string{
		"no pages":         "fari 4\nexport web x\nend\n",
		"traversal style":  "fari 4\nexport web x\nstyle \"../a.fari\"\npage /\np \"hi\"\nend\nend\n",
		"abs style":        "fari 4\nexport web x\nstyle \"/etc/a.fari\"\npage /\np \"hi\"\nend\nend\n",
		"unknown action":   "fari 4\nexport web x\npage /\nform /nope\nbutton \"go\"\nend\nend\nend\n",
		"open redirect":    "fari 4\nexport web x\naction /a\nredirect \"//evil.com\"\nend\npage /\np \"hi\"\nend\nend\n",
		"text in redirect": "fari 4\nexport web x\naction /a\nparam u text 1..20\nredirect \"/?u={u}\"\nend\npage /\np \"hi\"\nend\nend\n",
		"bad svg path":     "fari 4\nexport web x\npage /\nsvg 10 10\npath \"M0 0\"><script>\"\nend\nend\nend\n",
		"js href":          "fari 4\nexport web x\npage /\nlink \"javascript:alert(1)\" \"bad\"\nend\nend\n",
		"script tag":       "fari 4\nexport web x\npage /\nscript \"alert(1)\"\nend\nend\n",
		"reserved route":   "fari 4\nexport web x\npage /style.css\np \"hi\"\nend\nend\n",
		"type mismatch":    "fari 4\nexport web x\nstate n = 1\npage /\nwhen n == \"1\"\np \"hi\"\nend\nend\nend\n",
		"store limit 0":    "fari 4\nexport web x\nstore s limit 0\nfield a bool false\nend\npage /\np \"hi\"\nend\nend\n",
		"missing redirect": "fari 4\nexport web x\naction /a\nend\npage /\np \"hi\"\nend\nend\n",
		"dup page":         "fari 4\nexport web x\npage /\np \"a\"\nend\npage /\np \"b\"\nend\nend\n",
	}
	for name, src := range cases {
		if _, err := Compile([]byte(src), Options{}); err == nil {
			t.Errorf("%s: unexpectedly accepted", name)
		}
	}
}

func TestEndToEndTodoServerAndPersistence(t *testing.T) {
	prog, err := Compile([]byte(todoApp), Options{CSS: []byte("body { color: #111; }\n")})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mainGo := filepath.Join(dir, "main.go")
	bin := filepath.Join(dir, "todo")
	dataFile := filepath.Join(dir, "state.json")
	if err := os.WriteFile(mainGo, prog.Go, 0600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", bin, mainGo)
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s\n%s", err, out, prog.Go)
	}

	start := func() (*exec.Cmd, string) {
		cmd := exec.Command(bin, "-addr", "127.0.0.1:0", "-data", dataFile)
		stderr, err := cmd.StderrPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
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
			_ = cmd.Process.Kill()
			t.Fatal("server did not print listen URL")
			return nil, ""
		}
	}

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       5 * time.Second,
	}
	get := func(u string) (int, http.Header, string) {
		resp, err := client.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(raw)
	}
	post := func(u string, vals url.Values) *http.Response {
		resp, err := client.PostForm(u, vals)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}

	cmd, base := start()
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()

	code, hdr, body := get(base + "/")
	if code != 200 || !strings.Contains(body, "First item") || !strings.Contains(body, "1 left, 0 adds") {
		t.Fatalf("GET / = %d, body=%s", code, body)
	}
	if !strings.Contains(hdr.Get("Content-Security-Policy"), "script-src 'none'") {
		t.Fatalf("missing script-src none CSP: %q", hdr.Get("Content-Security-Policy"))
	}
	code, _, css := get(base + "/style.css")
	if code != 200 || !strings.Contains(css, "color: #111") {
		t.Fatalf("GET /style.css = %d, %q", code, css)
	}

	// Add with XSS payload — must be escaped.
	r := post(base+"/add", url.Values{"title": {"<script>alert(1)</script>"}})
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/" {
		t.Fatalf("POST /add = %d loc=%q", r.StatusCode, r.Header.Get("Location"))
	}
	_, _, body = get(base + "/")
	if strings.Contains(body, "<script>alert") || !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("XSS payload not escaped: %s", body)
	}

	// Reject empty input.
	if r := post(base+"/add", url.Values{"title": {"   "}}); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty add = %d, want 400", r.StatusCode)
	}

	// Enforce store limit (3).
	if r := post(base+"/add", url.Values{"title": {"Third"}}); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("third add = %d", r.StatusCode)
	}
	if r := post(base+"/add", url.Values{"title": {"Fourth"}}); r.StatusCode != http.StatusConflict {
		t.Fatalf("fourth add = %d, want 409", r.StatusCode)
	}

	// Toggle id 1 preserving filter query.
	r = post(base+"/toggle", url.Values{"id": {"1"}, "filter": {"active"}})
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/?filter=active" {
		t.Fatalf("toggle = %d loc=%q", r.StatusCode, r.Header.Get("Location"))
	}
	_, _, body = get(base + "/?filter=active")
	if strings.Contains(body, "First item") || !strings.Contains(body, "Third") {
		t.Fatalf("active filter mismatch: %s", body)
	}

	// Clear completed and delete id 2.
	post(base+"/clear", nil)
	post(base+"/delete", url.Values{"id": {"2"}})

	// Restart and verify persistence.
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
	cmd2, base2 := start()
	defer func() { _ = cmd2.Process.Kill(); _, _ = cmd2.Process.Wait() }()
	_, _, body = get(base2 + "/")
	if !strings.Contains(body, "Third") || strings.Contains(body, "First item") || strings.Contains(body, "alert(1)") || !strings.Contains(body, "2 adds") {
		t.Fatalf("persisted state mismatch: %s", body)
	}
}

func TestSaveLockedWriteFaultLeavesStateUnchanged(t *testing.T) {
	prog, err := Compile([]byte(todoApp), Options{CSS: []byte("body { color: #111; }\n")})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mainGo := filepath.Join(dir, "main.go")
	bin := filepath.Join(dir, "todo")
	if err := os.WriteFile(mainGo, prog.Go, 0600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", bin, mainGo)
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	startServer := func(t *testing.T, dataFile string) (*exec.Cmd, string) {
		t.Helper()
		cmd := exec.Command(bin, "-addr", "127.0.0.1:0", "-data", dataFile)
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

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Timeout:       5 * time.Second,
	}
	get := func(t *testing.T, u string) (int, string) {
		t.Helper()
		resp, err := client.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}
	post := func(t *testing.T, u string, vals url.Values) int {
		t.Helper()
		resp, err := client.PostForm(u, vals)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	t.Run("rename_collision", func(t *testing.T) {
		subDir := filepath.Join(dir, "rename_fault")
		if err := os.MkdirAll(subDir, 0700); err != nil {
			t.Fatal(err)
		}
		dataFile := filepath.Join(subDir, "state.json")
		_, base := startServer(t, dataFile)

		if code := post(t, base+"/add", url.Values{"title": {"Persisted"}}); code != http.StatusSeeOther {
			t.Fatalf("initial add = %d, want 303", code)
		}
		// Force os.Rename in saveLocked to fail after temp write+fsync by replacing target with a directory.
		if err := os.Remove(dataFile); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dataFile, 0700); err != nil {
			t.Fatal(err)
		}

		for _, req := range []struct {
			path string
			vals url.Values
		}{
			{"/add", url.Values{"title": {"ShouldFail"}}},
			{"/toggle", url.Values{"id": {"1"}}},
			{"/delete", url.Values{"id": {"1"}}},
		} {
			if code := post(t, base+req.path, req.vals); code != http.StatusInternalServerError {
				t.Fatalf("POST %s under write fault = %d, want 500", req.path, code)
			}
		}

		code, body := get(t, base+"/")
		if code != http.StatusOK {
			t.Fatalf("GET / = %d", code)
		}
		if !strings.Contains(body, "Persisted") || !strings.Contains(body, "First item") || !strings.Contains(body, "1 adds") || strings.Contains(body, "ShouldFail") {
			t.Fatalf("in-memory state mutated despite saveLocked failure: %s", body)
		}
		entries, err := os.ReadDir(subDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), ".fari-web-") {
				t.Fatalf("leaked temp file after failed rename: %s", ent.Name())
			}
		}
	})

	t.Run("readonly_dir", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses directory write permissions")
		}
		subDir := filepath.Join(dir, "ro_fault")
		if err := os.MkdirAll(subDir, 0700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(subDir, 0700) })
		dataFile := filepath.Join(subDir, "state.json")
		_, base := startServer(t, dataFile)

		if code := post(t, base+"/add", url.Values{"title": {"Persisted"}}); code != http.StatusSeeOther {
			t.Fatalf("initial add = %d, want 303", code)
		}
		if err := os.Chmod(subDir, 0500); err != nil {
			t.Fatal(err)
		}

		if code := post(t, base+"/add", url.Values{"title": {"ShouldFail"}}); code != http.StatusInternalServerError {
			t.Fatalf("POST /add on readonly dir = %d, want 500", code)
		}
		_, body := get(t, base+"/")
		if !strings.Contains(body, "Persisted") || !strings.Contains(body, "1 adds") || strings.Contains(body, "ShouldFail") {
			t.Fatalf("in-memory state mutated despite readonly dir fault: %s", body)
		}
		rawDisk, err := os.ReadFile(dataFile)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(rawDisk), "Persisted") || strings.Contains(string(rawDisk), "ShouldFail") {
			t.Fatalf("disk state corrupted: %s", rawDisk)
		}

		if err := os.Chmod(subDir, 0700); err != nil {
			t.Fatal(err)
		}
		if code := post(t, base+"/add", url.Values{"title": {"Recovered"}}); code != http.StatusSeeOther {
			t.Fatalf("POST /add after recovery = %d, want 303", code)
		}
		_, body = get(t, base+"/")
		if !strings.Contains(body, "Recovered") || !strings.Contains(body, "2 adds") || strings.Contains(body, "ShouldFail") {
			t.Fatalf("post-recovery state mismatch: %s", body)
		}
	})
}
