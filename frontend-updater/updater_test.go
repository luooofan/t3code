package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

func TestFrontendRepublish(t *testing.T) {
	f := &fixture{tag: "v0.1.16-custom", name: "t3code-web.zip", body: bundle(t, "v1", "")}
	u := setup(t, f)
	version := "0.1.16-nightly.123"
	if err := u.update(version, true); err == nil || f.downloads.Load() != 0 {
		t.Fatal("nightly must not pick a stable build")
	}
	version = "0.1.16"
	must(t, u.update(version, true))
	must(t, u.update(version, true))
	if f.downloads.Load() != 1 {
		t.Fatal("unchanged archive downloaded again")
	}
	first := readStamp(u.live)
	f.body = bundle(t, "v2", "")
	f.corrupt = true
	if err := u.update(version, true); err == nil || readStamp(u.live) != first {
		t.Fatal("accepted corrupt body")
	}
	f.corrupt = false
	must(t, u.update(version, true))
	second := readStamp(u.live)
	if second.Digest == first.Digest || readStamp(u.path("previous")) != first {
		t.Fatal("missing same-version update or backup")
	}
	must(t, u.rollback())
	must(t, u.update(version, true))
	if readStamp(u.live) != first {
		t.Fatal("automatic check undid rollback")
	}
	must(t, u.update(version, false))
	if readStamp(u.live) != second {
		t.Fatal("manual retry failed")
	}
	must(t, os.Remove(filepath.Join(u.live, "assets", "app.js")))
	must(t, u.update(version, true))
	must(t, verify(u.live))
	version = "0.1.17"
	if err := u.update(version, true); err == nil || readStamp(u.live) != second {
		t.Fatal("missing release must preserve current files")
	}
	f.tag = "v0.1.17-custom"
	must(t, u.update(version, true))
	if readStamp(u.live).Version != "0.1.17" {
		t.Fatal("did not install the newly published version")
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
	// Reinstalling the current build must not rotate the backup into a duplicate.
	prior, err := fileHash(src)
	must(t, err)
	stage := u.path("new" + suffix())
	must(t, copyFile(candidate, stage))
	must(t, u.installBinary(stage))
	if saved, err := fileHash(u.path("previous-updater.bin")); err != nil || saved != prior || exists(stage) {
		t.Fatal("repeated installation lost the previous updater")
	}
	must(t, u.selfUpdate())
	if f.downloads.Load() != 1 {
		t.Fatalf("download count %d", f.downloads.Load())
	}
}

func TestDesktopVersionSources(t *testing.T) {
	u := setup(t, &fixture{})
	root := t.TempDir()
	state := filepath.Join(root, "userdata")
	marker := filepath.Join(state, "desktop-last-started-version")
	must(t, writeConfig(marker, "0.1.16\n"))
	for _, tc := range []struct {
		installed []string
		want      string
	}{
		{nil, "0.1.16"},
		{[]string{"0.1.18\n", "v0.1.18"}, "0.1.18"},
		{[]string{"0.1.15"}, "0.1.15"},
		{[]string{"0.1.17", "0.1.18"}, ""},
		{[]string{"0.1.18-nightly.123"}, ""},
	} {
		got, err := u.installedVersion(state, tc.installed)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Fatalf("installed %v: %q, %v", tc.installed, got, err)
		}
	}
	must(t, writeConfig(filepath.Join(state, "logs", "desktop.trace.ndjson"), "{}"))
	earlier := time.Unix(100, 0)
	must(t, os.Chtimes(marker, earlier, earlier))
	if _, err := u.installedVersion(state, nil); err == nil {
		t.Fatal("used a marker from before the latest desktop session")
	}

	for _, cmd := range []string{
		"/Applications/T3 Code (Beta).app/Contents/Resources/app.asar/apps/server/dist/bin.mjs --bootstrap-fd 3",
		`"C:\Program Files\T3 Code\resources\server.asar\apps\server\dist\bin.mjs" --bootstrap-fd 3`,
		"/tmp/.mount_T3/resources/app.asar/apps/server/dist/bin.mjs --bootstrap-fd 3",
	} {
		if !isDesktopCommand(cmd) {
			t.Fatalf("missed packaged desktop: %q", cmd)
		}
	}
	if isDesktopCommand("t3 serve") || isDesktopCommand("/app.asar/apps/server/dist/bin.mjs serve") {
		t.Fatal("accepted standalone server")
	}
	path := filepath.Join(state, "server-runtime.json")
	for _, tc := range []struct {
		data string
		want string
	}{
		{`{"pid":42,"serverVersion":"0.1.18"}`, "0.1.18"},
		{`{"pid":42,"serverVersion":"0.1.19-nightly.1"}`, "0.1.19-nightly.1"},
		{`{"pid":3,"serverVersion":"0.1.11"}`, ""},
		{`{"pid":42,"serverVersion":"0.1.11","serviceManaged":true}`, ""},
		{`{"pid":42,"serverVersion":"0.1.11","devUrl":"http://localhost"}`, ""},
		{"broken", ""},
	} {
		must(t, writeConfig(path, tc.data))
		if v := runningDesktop(state, func(pid int) bool { return pid == 42 }); v != tc.want {
			t.Fatalf("got %q for %s", v, tc.data)
		}
	}
}

func TestLinuxDesktopUpgrade(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux package metadata")
	}
	f := &fixture{tag: "v0.1.18-custom", name: "t3code-web.zip", body: bundle(t, "v18", "")}
	u := setup(t, f)
	root := t.TempDir()
	must(t, writeConfig(u.path("desktop-home"), root))
	must(t, writeConfig(filepath.Join(root, "userdata", "desktop-last-started-version"), "0.1.16"))
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("T3CODE_HOME", "")
	v, err := u.detect()
	must(t, err)
	if v != "0.1.16" {
		t.Fatal("missing legacy desktop home")
	}
	dpkg := filepath.Join(bin, "dpkg-query")
	must(t, os.WriteFile(dpkg, []byte("#!/bin/sh\necho 'installed 0.1.18-1'\n"), 0700))
	must(t, u.update("", true))
	if readStamp(u.live).Version != "0.1.18" {
		t.Fatal("stale marker won over installed package")
	}
	// The desktop can update while the archive is in flight.
	f.tag = "v0.1.19-custom"
	f.body = bundle(t, "v19", "")
	must(t, os.WriteFile(dpkg, []byte(`#!/bin/sh
if [ -e "$0.checked" ]; then echo 'installed 0.1.20'; else
  : > "$0.checked"
  echo 'installed 0.1.19'
fi
`), 0700))
	if err := u.update("", true); err == nil || !strings.Contains(err.Error(), "desktop changed") || readStamp(u.live).Version != "0.1.18" {
		t.Fatalf("should keep the live frontend when the desktop changes during download: %v", err)
	}

	must(t, os.Remove(dpkg))
	if err := u.update("", true); err == nil || readStamp(u.live).Version != "0.1.18" {
		t.Fatal("lost package metadata should not downgrade to 0.1.16")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestReleaseCredentials(t *testing.T) {
	oldToken, oldClient := githubToken, client
	t.Cleanup(func() { githubToken, client = oldToken, oldClient })
	const secret = "test-only-token"
	var token string
	githubToken = func() string { return token }
	var auth []string
	status := 200
	c := *client
	c.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		auth = append(auth, req.Header.Get("Authorization"))
		if strings.Contains(req.URL.String(), secret) {
			t.Fatal("token in URL")
		}
		resp := &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(secret))}
		if status == 302 {
			resp.Header.Set("Location", "https://sub.api.github.com/asset")
		}
		status = 200
		return resp, nil
	})
	client = &c
	for _, tc := range []struct {
		url      string
		signedIn bool
		code     int
		want     string
	}{
		{releaseAPI + updaterTag, false, 200, ""},
		{releaseAPI + updaterTag, true, 200, "Bearer " + secret},
		{releaseAPI + "v0.1.18-custom", true, 302, "Bearer " + secret + ","},
		{releaseAPI + updaterTag, true, 401, "Bearer " + secret + ","},
		{releaseAPI + updaterTag, true, 403, "Bearer " + secret},
		{github.downloads + "asset", true, 200, ""},
		{"https://api.github.com.example.invalid/repos/" + repo + "/releases/tags/x", true, 200, ""},
		{strings.Replace(releaseAPI, "https:", "http:", 1) + "x", true, 200, ""},
	} {
		token = ""
		if tc.signedIn {
			token = secret
		}
		status = tc.code
		auth = nil
		body, err := get(tc.url)
		if body != nil {
			body.Close()
		}
		if (err != nil) != (tc.code == 403) || (err != nil && strings.Contains(err.Error(), secret)) {
			t.Fatalf("unexpected error handling for HTTP %d", tc.code)
		}
		if len(auth) == 0 || strings.Join(auth, ",") != tc.want {
			t.Fatalf("credential scope for %s (%d)", tc.url, tc.code)
		}
	}
}

func TestGitHubCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	gh := filepath.Join(t.TempDir(), "gh")
	if readToken(gh) != "" {
		t.Fatal("missing CLI")
	}
	must(t, os.WriteFile(gh, []byte(`#!/bin/sh
test "$*" = 'auth token --hostname github.com' && test "$GH_PROMPT_DISABLED" = 1 || exit 1
echo 'warning' >&2
echo 'test-only-token'
exit "$GH_TEST_STATUS"
`), 0700))
	t.Setenv("GH_TEST_STATUS", "0")
	if readToken(gh) != "test-only-token" {
		t.Fatal("failed to read GitHub CLI credentials")
	}
	t.Setenv("GH_TEST_STATUS", "1")
	if readToken(gh) != "" {
		t.Fatal("used stdout from a failed login")
	}
}
