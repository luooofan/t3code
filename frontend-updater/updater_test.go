package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func bundle(t *testing.T, js string, extra string) []byte {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	files := map[string]string{"index.html": `<title>T3 Code</title><script src="/assets/app.js"></script>`, "assets/app.js": js}
	if extra != "" {
		files[extra] = "outside"
	}
	for path, content := range files {
		w, err := z.Create(path)
		must(t, err)
		_, err = w.Write([]byte(content))
		must(t, err)
	}
	must(t, z.Close())
	return buf.Bytes()
}

type fixture struct {
	body      []byte
	downloads atomic.Int32
	corrupt   bool
	tag, name string
}

func (f *fixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/tags/" + f.tag:
		a := asset{f.name, fmt.Sprintf("sha256:%x", sha256.Sum256(f.body)), int64(len(f.body))}
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": f.tag, "assets": []asset{a}})
	case "/download/" + f.tag + "/" + f.name:
		f.downloads.Add(1)
		if f.corrupt {
			w.Write(bytes.Repeat([]byte{'?'}, len(f.body)))
		} else {
			w.Write(f.body)
		}
	default:
		http.NotFound(w, r)
	}
}

func setup(t *testing.T, f *fixture) updater {
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	u := newUpdater(filepath.Join(t.TempDir(), "Test User 中文"))
	u.remote = releases{server.URL + "/tags/", server.URL + "/download/"}
	must(t, os.MkdirAll(u.dir, 0700))
	return u
}

func TestDesktopAndRepublish(t *testing.T) {
	f := &fixture{tag: "v0.1.16-custom", name: "t3code-web.zip", body: bundle(t, "v1", "")}
	u := setup(t, f)
	marker := filepath.Join(u.home, ".t3", "userdata", "desktop-last-started-version")
	must(t, writeConfig(marker, "0.1.16-nightly.123"))
	if err := u.update("", true); err == nil || f.downloads.Load() != 0 {
		t.Fatal("nightly must not pick a stable build")
	}
	must(t, writeConfig(marker, "0.1.16\n"))
	must(t, u.update("", true))
	must(t, u.update("", true))
	if f.downloads.Load() != 1 {
		t.Fatal("unchanged archive downloaded again")
	}
	first := readStamp(u.live)
	f.body = bundle(t, "v2", "")
	f.corrupt = true
	if err := u.update("", true); err == nil || readStamp(u.live) != first {
		t.Fatal("accepted corrupt body")
	}
	f.corrupt = false
	must(t, u.update("", true))
	second := readStamp(u.live)
	if second.Digest == first.Digest || readStamp(u.path("previous")) != first {
		t.Fatal("missing same-version update or backup")
	}
	must(t, u.rollback())
	must(t, u.update("", true))
	if readStamp(u.live) != first {
		t.Fatal("automatic check undid rollback")
	}
	must(t, u.update("", false))
	if readStamp(u.live) != second {
		t.Fatal("manual retry failed")
	}
	must(t, os.Remove(filepath.Join(u.live, "assets", "app.js")))
	must(t, u.update("", true))
	must(t, verify(u.live))
	must(t, writeConfig(marker, "0.1.17"))
	if err := u.update("", true); err == nil || readStamp(u.live) != second {
		t.Fatal("missing release must preserve current files")
	}
	f.tag = "v0.1.17-custom"
	must(t, u.update("", true))
	if readStamp(u.live).Version != "0.1.17" {
		t.Fatal("did not follow local desktop")
	}
}

func TestUnsafeArchives(t *testing.T) {
	f := &fixture{tag: "v0.1.16-custom", name: "t3code-web.zip", body: bundle(t, "good", "")}
	u := setup(t, f)
	must(t, u.update("0.1.16", true))
	for _, bad := range [][]byte{bundle(t, "bad", "../escaped"), bundle(t, "bad", "a\\b"), bundle(t, "bad", stampName), bundle(t, "", ""), []byte("not a zip")} {
		f.body = bad
		if err := u.update("0.1.16", true); err == nil {
			t.Fatal("accepted malformed or unsafe ZIP")
		}
		got, err := os.ReadFile(filepath.Join(u.live, "assets", "app.js"))
		must(t, err)
		if string(got) != "good" {
			t.Fatal("damaged live frontend")
		}
	}
	if _, err := os.Stat(u.path("escaped")); !os.IsNotExist(err) {
		t.Fatal("wrote outside staging")
	}
}

func TestRecoverAndLock(t *testing.T) {
	u := setup(t, &fixture{})
	first, err := os.Create(u.path("lock"))
	must(t, err)
	defer first.Close()
	must(t, lock(first))
	if err := u.run([]string{"update"}); err == nil || !strings.Contains(err.Error(), "another update") {
		t.Fatalf("lock: %v", err)
	}
	must(t, os.Mkdir(u.live, 0700))
	must(t, os.Mkdir(u.path("staging"), 0700))
	must(t, os.WriteFile(filepath.Join(u.live, "old"), nil, 0600))
	failed := errors.New("failed post-install validation")
	err = replace(u.live, u.path("staging"), u.path("previous"), func(string) error { return failed })
	if !errors.Is(err, failed) {
		t.Fatalf("expected injected failure: %v", err)
	}
	_, err = os.Stat(filepath.Join(u.live, "old"))
	must(t, err)
	must(t, os.Rename(u.live, u.path("custom-frontend.moving")))
	must(t, recoverMove(u.live, u.path("previous")))
	_, err = os.Stat(filepath.Join(u.live, "old"))
	must(t, err)
}

func TestRunningUpdater(t *testing.T) {
	// Run an actual replacement from the executable being replaced, including on Windows.
	if url := os.Getenv("T3_TEST_UPDATE_URL"); url != "" {
		u := newUpdater(os.Getenv("T3_TEST_HOME"))
		u.remote = releases{url + "/tags/", url + "/download/"}
		must(t, u.selfUpdate())
		return
	}
	f := &fixture{tag: updaterTag, name: "t3-frontend-" + runtime.GOOS + "-" + runtime.GOARCH + suffix()}
	candidate := filepath.Join(t.TempDir(), "candidate"+suffix())
	cmd := exec.Command("go", "build", "-o", candidate, ".")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %v: %s", err, output)
	}
	var err error
	f.body, err = os.ReadFile(candidate)
	must(t, err)
	u := setup(t, f)
	src, err := os.Executable()
	must(t, err)
	must(t, copyFile(src, u.exe()))
	child := exec.Command(u.exe(), "-test.run=^TestRunningUpdater$")
	child.Env = append(os.Environ(), "T3_TEST_HOME="+u.home, "T3_TEST_UPDATE_URL="+strings.TrimSuffix(u.remote.api, "/tags/"))
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	must(t, checkBinary(u.exe()))
	must(t, u.selfUpdate())
	if f.downloads.Load() != 1 {
		t.Fatalf("download count %d", f.downloads.Load())
	}
}
