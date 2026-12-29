//go:build !windows

package main

import (
	"archive/zip"
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func zipData(t *testing.T, entries map[string]string) []byte {
	var b bytes.Buffer
	writer := zip.NewWriter(&b)
	for name, data := range entries {
		w, e := writer.Create(name)
		must(t, e)
		_, e = w.Write([]byte(data))
		must(t, e)
	}
	must(t, writer.Close())
	return b.Bytes()
}

type testRelease struct {
	files     map[string][]byte
	meta      map[string]any
	bad, slow string
}

func (r *testRelease) publish(commit string) {
	var assets []asset
	for _, name := range []string{webFile, pushFile, "update-frontend.sh"} {
		b := r.files[name]
		assets = append(assets, asset{name, checksum(b), int64(len(b))})
	}
	b, _ := json.Marshal(releaseManifest{1, "0.1.18", commit, assets})
	r.files[manifestFile] = b
	r.meta = map[string]any{"assets": append(assets, asset{manifestFile, checksum(b), int64(len(b))}), "tag_name": "v0.1.18-custom", "body": "Built from `" + commit + "`\nDeployment " + checksum(b)}
}
func (r *testRelease) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if strings.HasPrefix(req.URL.Path, "/tags/") {
		_ = json.NewEncoder(w).Encode(r.meta)
		return
	}
	name := filepath.Base(req.URL.Path)
	if r.slow == name {
		<-req.Context().Done()
		return
	}
	if name == r.bad {
		w.Write([]byte("broken"))
		return
	}
	w.Write(r.files[name])
}

type macFixture struct {
	updater
	s                      site
	t                      *testing.T
	healthServer           *http.Server
	stops, starts          int
	fail, invalid, missing bool
	oldMain, main          string
}

func (f *macFixture) launch() {
	ln, e := net.Listen("tcp", portAddr(f.s.PushPort))
	must(f.t, e)
	f.healthServer = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"ready":true}`) })}
	go f.healthServer.Serve(ln)
}
func (f *macFixture) commands(bin string, args ...string) ([]byte, error) {
	s := f.s
	ok := func(v string) ([]byte, error) { return []byte(v), nil }
	failed := errors.New("fixture unavailable")
	switch bin {
	case "/usr/bin/plutil":
		name := strings.TrimSuffix(filepath.Base(args[len(args)-1]), ".plist")
		a := map[string][]string{label: {f.exe(), "check"}, httpsLabel: {s.Nginx, "-p", s.Prefix + "/", "-c", s.Conf}, pushLabel: {s.Node, f.main, "serve", s.State}}
		return json.Marshal(map[string]any{"Label": name, "ProgramArguments": a[name], "StartInterval": 3600, "RunAtLoad": true, "KeepAlive": true})
	case "/bin/launchctl":
		switch args[0] {
		case "print":
			if strings.HasSuffix(args[1], pushLabel) {
				if f.healthServer == nil {
					return nil, failed
				}
				return ok("pid = 42")
			}
			return ok("pid = 40")
		case "bootout":
			f.stops++
			if f.healthServer != nil {
				_ = f.healthServer.Close()
				f.healthServer = nil
			}
			return ok("")
		case "bootstrap":
			raw, _ := os.ReadFile(f.agent(pushLabel))
			f.main = regexp.MustCompile(`<string>([^<>]+/main.mjs)</string>`).FindStringSubmatch(string(raw))[1]
			if f.fail && f.main != f.oldMain {
				f.fail = false
				return nil, failed
			}
			f.starts++
			f.launch()
			return ok("")
		}
	case "/bin/ps":
		return ok(s.Nginx + " " + s.Node + " " + f.main + " serve " + s.State)
	case "/usr/sbin/lsof":
		if args[3] == "42" {
			return ok("n" + portAddr(s.PushPort))
		}
		return ok("n" + portAddr(s.Port))
	case "/bin/df":
		return ok("disk 123 10 3456789 1% /")
	case s.Node:
		if f.missing && strings.Contains(strings.Join(args, " "), "prepare-") {
			return nil, failed
		}
		return ok(`{"count":1}`)
	case s.Nginx:
		if f.invalid {
			return nil, failed
		}
		return ok("")
	}
	return nil, failed
}
func setupMac(t *testing.T) (*macFixture, *testRelease) {
	f := &macFixture{updater: newUpdater(t.TempDir()), t: t}
	u := f.updater
	must(t, os.MkdirAll(u.dir, 0700))
	r := &testRelease{files: map[string][]byte{webFile: bundle(t, "new", "notification-sw.js"), pushFile: zipData(t, map[string]string{"tools/web-push/main.mjs": "new"}), "update-frontend.sh": []byte("updater")}}
	r.publish(strings.Repeat("a", 40))
	api := httptest.NewServer(r)
	t.Cleanup(api.Close)
	f.remote = releases{api.URL + "/tags/", api.URL + "/files/"}
	s := singleSite(t, u)
	s.Nginx = "/opt/nginx"
	s.Node = "/opt/node"
	web := httptest.NewTLSServer(http.FileServer(http.Dir(u.live)))
	t.Cleanup(web.Close)
	s.Origin = web.URL
	s.ServerPort = web.Listener.Addr().(*net.TCPAddr).Port
	// Distinct loopback Server with controllable availability.
	local := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(local.Close)
	s.ServerPort = local.Listener.Addr().(*net.TCPAddr).Port
	must(t, s.parseOrigin())
	must(t, writeAtomic(s.Cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: web.Certificate().Raw})))
	key, err := x509.MarshalPKCS8PrivateKey(web.TLS.Certificates[0].PrivateKey)
	must(t, err)
	must(t, writeAtomic(s.Key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})))
	s.State = filepath.Join(u.home, "legacy test-id-in-use")
	must(t, os.MkdirAll(s.State, 0700))
	must(t, saveJSON(filepath.Join(s.State, "config.json"), map[string]any{"origin": s.Origin, "server": local.URL, "port": s.PushPort, "token": "do-not-copy-this"}))
	must(t, writeConfig(filepath.Join(s.State, "subscriptions.bin"), "original"))
	f.oldMain = filepath.Join(u.home, ".t3", "web-push", "releases", strings.Repeat("b", 40), "tools", "web-push", "main.mjs")
	f.main = f.oldMain
	must(t, writeConfig(f.main, "old sender"))
	config, e := s.render()
	must(t, e)
	must(t, writeAtomic(s.Conf, config))
	must(t, writeConfig(u.agent(pushLabel), agentXML(pushLabel, []string{s.Node, f.main, "serve", s.State})))
	must(t, writeConfig(u.agent(httpsLabel), "existing-https"))
	must(t, writeConfig(u.agent(label), "existing-schedule"))
	must(t, writeConfig(filepath.Join(u.live, "index.html"), `T3 Code <script src="/assets/a.js"></script>`))
	must(t, writeConfig(filepath.Join(u.live, "assets/a.js"), "old"))
	must(t, writeConfig(filepath.Join(u.live, "notification-sw.js"), "worker"))
	f.s = s
	f.launch()
	prev := command
	command = f.commands
	t.Cleanup(func() {
		command = prev
		if f.healthServer != nil {
			f.healthServer.Close()
		}
	})
	return f, r
}
func (f *macFixture) active() slot { d, e := f.loadDeployment(); must(f.t, e); return d.Active }

func TestManagedPair(t *testing.T) {
	f, r := setupMac(t)
	must(t, f.adopt(false))
	if f.managed() {
		t.Fatal("preview wrote state")
	}
	must(t, f.adopt(true))
	must(t, f.adopt(true))
	if f.stops != 0 || f.starts != 0 {
		t.Fatal("adoption restarted agent")
	}
	update := func(auto bool) error { return f.update("0.1.18", auto) }
	must(t, update(true))
	first := f.active()
	if first.Main == f.oldMain || first.Main != f.main {
		t.Fatal("wrong executable")
	}
	must(t, update(true))
	if f.starts != 1 || f.stops != 1 {
		t.Fatal("no-op restarted service")
	}
	r.files[webFile] = bundle(t, "newer", "notification-sw.js")
	r.publish(strings.Repeat("c", 40))
	must(t, update(true))
	second := f.active()
	if second.Web == first.Web || second.Main != first.Main || f.starts != 1 {
		t.Fatal("web-only update")
	}
	r.files[pushFile] = zipData(t, map[string]string{"tools/web-push/main.mjs": "newer"})
	r.publish(strings.Repeat("d", 40))
	must(t, update(true))
	third := f.active()
	if third.Web != second.Web || third.Main == second.Main || f.starts != 2 {
		t.Fatal("sender-only update")
	}
	file := filepath.Join(f.s.State, "subscriptions.bin")
	must(t, writeConfig(file, "new subscription after revocation"))
	must(t, f.run([]string{"rollback"}))
	must(t, update(true))
	if f.active() != second || f.main != second.Main {
		t.Fatal("rollback did not hold group")
	}
	if b, _ := os.ReadFile(file); string(b) != "new subscription after revocation" {
		t.Fatal("resurrected old data")
	}
	must(t, update(false))
	if f.active() != third {
		t.Fatal("manual retry")
	}
	if b, _ := os.ReadFile(f.path(managedFile)); bytes.Contains(b, []byte("do-not-copy-this")) {
		t.Fatal("credential leaked")
	}
}
func TestManagedFailures(t *testing.T) {
	f, r := setupMac(t)
	must(t, f.adopt(true))
	before := f.active()
	reject := func() {
		t.Helper()
		if f.update("0.1.18", true) == nil || before != f.active() || !f.s.running(before) || !health(f.s.PushPort) {
			t.Fatal("expected preservation")
		}
	}
	r.meta["assets"] = r.meta["assets"].([]asset)[:1]
	reject()
	r.publish(strings.Repeat("a", 40))
	r.meta["assets"].([]asset)[1].Digest = checksum([]byte("mixed"))
	reject()
	r.publish(strings.Repeat("a", 40))
	for _, name := range []string{manifestFile, webFile, pushFile} {
		r.bad = name
		reject()
	}
	r.bad = ""
	orig := client.Timeout
	client.Timeout = 100 * time.Millisecond
	r.slow = pushFile
	reject()
	r.slow = ""
	client.Timeout = orig
	f.missing = true
	reject()
	f.missing = false
	f.invalid = true
	reject()
	f.invalid = false
	raw, _ := os.ReadFile(f.s.Conf)
	must(t, writeAtomic(f.s.Conf, append(raw, '#')))
	reject()
	must(t, writeAtomic(f.s.Conf, raw))
	if f.stops != 0 {
		t.Fatal("stopped before preparation finished")
	}
	f.fail = true
	reject()
	if f.main != f.oldMain || exists(f.path(journalFile)) {
		t.Fatal("service restore failed")
	}
	must(t, f.update("0.1.18", true))
}

func TestManagedCrash(t *testing.T) {
	f, _ := setupMac(t)
	must(t, f.adopt(true))
	d, e := f.loadDeployment()
	must(t, e)
	next, swap, e := f.prepare(d, "0.1.18", false)
	must(t, e)
	after := d
	after.Active = next
	tx := transaction{d, after, swap}
	must(t, saveJSON(f.path(journalFile), tx))
	must(t, f.applyPair(tx, false))
	must(t, f.recoverDeployment())
	must(t, f.recoverDeployment())
	if f.main != f.oldMain || exists(f.path(journalFile)) {
		t.Fatal("recovery failed")
	}
	h, e := treeHash(f.live)
	must(t, e)
	if h != d.Active.WebTree {
		t.Fatal("live frontend not restored")
	}
	d.Site.ServerPort = freePort(t)
	must(t, saveJSON(f.path(managedFile), d))
	if !errors.Is(f.update("0.1.18", true), errOffline) {
		t.Fatal("should wait for offline backend")
	}
}
func TestManagedShell(t *testing.T) {
	u := newUpdater(t.TempDir())
	must(t, os.MkdirAll(u.dir, 0700))
	must(t, writeConfig(u.path(managedFile), "{}"))
	must(t, writeConfig(u.exe(), "#!/bin/sh\nif test \"$1\" = deployment-protocol; then echo 1; else echo manager \"$@\"; fi\n"))
	must(t, os.Chmod(u.exe(), 0700))
	t.Setenv("HOME", u.home)
	for i, args := range [][]string{{"--dry-run"}, {"--version", "0.1.18"}} {
		out, e := exec.Command("bash", append([]string{"../scripts/update-frontend.sh"}, args...)...).CombinedOutput()
		must(t, e)
		if !strings.Contains(string(out), []string{"dry run", "manager update --version 0.1.18"}[i]) {
			t.Fatal(string(out))
		}
	}
}

func TestFirstInstallRecoveryAndEditedFile(t *testing.T) {
	f, _ := setupMac(t)
	d, e := f.discover()
	must(t, e)
	// Recreate a power loss after the very first swap and sender bootstrap.
	spare := f.path("prepare-new-web")
	must(t, os.MkdirAll(spare, 0700))
	must(t, writeConfig(filepath.Join(spare, "index.html"), "staged"))
	next := d
	next.Active.WebTree, e = treeHash(spare)
	must(t, e)
	tx := transaction{Before: d, After: next, Swap: spare}
	must(t, saveJSON(f.path("install.ready"), tx))
	must(t, exchange(f.live, spare))
	file := filepath.Join(f.s.State, "subscriptions.bin")
	must(t, writeConfig(file, "preserve"))
	must(t, writeConfig(f.agent(httpsLabel), "operator override"))
	if f.recoverInstall() == nil {
		t.Fatal("clobbered local agent")
	}
	must(t, writeConfig(f.agent(httpsLabel), "existing-https"))
	// Only the sender has started in this interrupted attempt.
	old := command
	command = func(bin string, args ...string) ([]byte, error) {
		if bin == "/bin/launchctl" && args[0] == "print" && strings.HasSuffix(args[1], httpsLabel) {
			return nil, os.ErrNotExist
		}
		return old(bin, args...)
	}
	defer func() { command = old }()
	must(t, f.recoverInstall())
	if e = verify(f.live); e != nil {
		t.Fatal(e)
	}
	if b, _ := os.ReadFile(file); string(b) != "preserve" || exists(f.agent(pushLabel)) || exists(f.path("install.ready")) {
		t.Fatal("first-install recovery did not isolate state")
	}
}

func TestNginxTransactionRecovery(t *testing.T) {
	f, _ := setupMac(t)
	must(t, f.adopt(true))
	path := f.s.Conf
	old, _ := os.ReadFile(path)
	changed := []byte("broken")
	tx := siteChange{ID: checksum(changed), Old: map[string][]byte{path: old}, New: map[string]string{path: checksum(changed)}}
	must(t, saveJSON(f.path("site.pending"), tx))
	must(t, writeAtomic(path, []byte("private edits")))
	if f.recoverConfig() == nil {
		t.Fatal("overwrote manual edit")
	}
	must(t, writeAtomic(path, changed))
	must(t, f.recoverConfig())
	if h, _ := fileHash(path); h != checksum(old) || exists(f.path("site.pending")) {
		t.Fatal("config not recovered")
	}
}

func TestPackagedNodeModules(t *testing.T) {
	dir := os.Getenv("T3_TEST_PUSH_DIR")
	if dir == "" {
		t.Skip("set T3_TEST_PUSH_DIR to the unpacked production service")
	}
	node, e := exec.LookPath("node")
	must(t, e)
	must(t, checkCode(node, dir))
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/t3/environment":
			fmt.Fprint(w, `{"environmentId":"fixture","orchestrationProtocolVersion":2}`)
		case "/api/auth/session":
			fmt.Fprint(w, `{"authenticated":true,"permissions":["access:read","orchestration:read"],"expiresAt":"2038-02-01T00:00:00Z"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer backend.Close()
	u := newUpdater(t.TempDir())
	must(t, os.MkdirAll(u.dir, 0700))
	s := site{Node: node, Home: u.home, CLI: filepath.Join(u.home, "fixture"), Contact: "https://example.org", State: filepath.Join(u.home, "private"), PushPort: freePort(t), Origin: "https://site.test"}
	must(t, writeConfig(s.CLI, "#!/bin/sh\necho fixture\n"))
	must(t, os.Chmod(s.CLI, 0700))
	must(t, writeConfig(filepath.Join(s.Home, "userdata", "server-runtime.json"), fmt.Sprintf(`{"origin":%q}`, backend.URL)))
	a := slot{Main: filepath.Join(dir, "main.mjs")}
	must(t, s.initialize(u, a))
	cfg := filepath.Join(s.State, "config.json")
	before, e := fileHash(cfg)
	must(t, e)
	must(t, s.initialize(u, a))
	after, e := fileHash(cfg)
	must(t, e)
	result, e := s.summary(a)
	must(t, e)
	if after != before || result.Count != 0 || s.readerExpiry() != "2038-02-01" {
		t.Fatal("unexpected initialization or diagnostics")
	}
}

func TestRetentionAcrossPartialUpdatesAndRollback(t *testing.T) {
	f, r := setupMac(t)
	must(t, f.adopt(true))
	install := func() deployment {
		t.Helper()
		must(t, f.update("0.1.18", true))
		d, err := f.loadDeployment()
		must(t, err)
		return d
	}
	// Also exercise migration of the last standalone updater slot.
	prior := f.path("previous")
	must(t, writeConfig(filepath.Join(prior, "index.html"), `T3 Code <script src="/assets/x.js"></script>`))
	must(t, writeConfig(filepath.Join(prior, "assets/x.js"), "prior"))
	idx, e := inspect(prior)
	must(t, e)
	must(t, saveJSON(filepath.Join(prior, stampName), stamp{"0.1.17", checksum([]byte("prior")), idx}))
	a := install()
	if exists(prior) || !exists(a.Spare) || !exists(f.oldMain) {
		t.Fatal("first managed update did not rotate the standalone slot")
	}
	// A pre-retention installation has only deployment.json to identify the pair.
	must(t, os.Remove(f.path(retentionFile)))
	r.files[webFile] = bundle(t, "only web", "notification-sw.js")
	r.publish(strings.Repeat("c", 40))
	b := install()
	if exists(a.Spare) || !exists(b.Spare) || !exists(f.oldMain) || f.starts != 1 {
		t.Fatal("web-only rotation disturbed the previous sender")
	}
	// Same commit, two different sender downloads, both in the repack layout.
	sender := func(body string) {
		r.files[pushFile] = zipData(t, map[string]string{"tools/web-push/main.mjs": body})
		r.publish(a.Active.Commit)
	}
	sender("repack 1")
	c := install()
	if exists(f.oldMain) || !exists(a.Active.Main) || !exists(b.Spare) || c.Spare != "" || !strings.Contains(c.Active.Main, "/repacked/") {
		t.Fatal("sender-only rotation lost web history or kept stale sender")
	}
	sender("repack 2")
	d := install()
	if exists(a.Active.Main) || !exists(c.Active.Main) || !exists(d.Active.Main) || !exists(b.Spare) {
		t.Fatal("repack rotation must use actual service paths")
	}
	state := filepath.Join(f.s.State, "subscriptions.bin")
	must(t, writeConfig(state, "after revocation"))
	must(t, f.run([]string{"rollback"}))
	if got := install(); got.Active != c.Active || !exists(d.Active.Main) || !exists(b.Spare) {
		t.Fatal("rollback or held check pruned the other half of the pair")
	}
	r.files[webFile] = bundle(t, "final", "notification-sw.js")
	sender("repack 3")
	last := install()
	if exists(b.Spare) || exists(d.Active.Main) || !exists(c.Active.Main) || !exists(last.Active.Main) || !exists(last.Spare) {
		t.Fatal("obsolete builds survived or rollback target disappeared")
	}
	must(t, f.run([]string{"rollback"}))
	if f.active() != c.Active || f.main != c.Active.Main {
		t.Fatal("could not roll back to the retained pair")
	}
	if b, e := os.ReadFile(state); e != nil || string(b) != "after revocation" {
		t.Fatal("retention changed live subscriptions")
	}
	snapshots, e := os.ReadDir(f.s.backupsDir())
	must(t, e)
	if len(snapshots) != 2 {
		t.Fatalf("got %d backups after rollback", len(snapshots))
	}
}

func TestRetentionWaitsForHealthAndCommit(t *testing.T) {
	f, r := setupMac(t)
	must(t, f.adopt(true))
	must(t, f.update("0.1.18", true))
	before, err := f.loadDeployment()
	must(t, err)
	oldest, err := f.s.backup(before.Active, before.Active)
	must(t, err)
	past := time.Unix(1000, 0)
	must(t, os.Chtimes(oldest, past, past))
	r.files[webFile] = bundle(t, "fails", "notification-sw.js")
	r.files[pushFile] = zipData(t, map[string]string{"tools/web-push/main.mjs": "fails"})
	r.publish(strings.Repeat("c", 40))
	f.fail = true
	if f.update("0.1.18", true) == nil || f.main != before.Active.Main || !exists(oldest) || !exists(before.Spare) || !exists(f.oldMain) {
		t.Fatal("failed launch must preserve both versions and all snapshots")
	}
	failed := filepath.Join(f.releasesDir(), strings.Repeat("c", 40))
	if !exists(failed) {
		t.Fatal("expected a staged sender")
	}
	r.publish(strings.Repeat("d", 40))
	next, swap, err := f.prepare(before, "0.1.18", true)
	must(t, err)
	after := before
	after.Active, after.Spare, after.Previous = next, swap, &before.Active
	tx := transaction{before, after, swap}
	must(t, saveJSON(f.path(journalFile), tx))
	must(t, f.applyPair(tx, false))
	must(t, saveJSON(f.path(managedFile), after))
	f.prune(after)
	if !exists(oldest) || !exists(failed) || !exists(before.Spare) || !exists(f.oldMain) {
		t.Fatal("pruned while commit journal still present")
	}
	must(t, f.recoverDeployment())
	f.invalid = true
	if f.update("0.1.18", true) == nil || !exists(oldest) || !exists(failed) {
		t.Fatal("cleanup ran on invalid config")
	}
	f.invalid = false
	starts := f.starts
	must(t, f.update("0.1.18", true))
	must(t, f.update("0.1.18", true))
	if f.starts != starts || exists(oldest) || exists(failed) || exists(before.Spare) || exists(f.oldMain) || !exists(before.Active.Main) || !exists(swap) {
		t.Fatal("healthy no-op check did not finish deferred cleanup safely")
	}
}

func TestRetentionProtectsUnknownAndEditedFiles(t *testing.T) {
	f, r := setupMac(t)
	must(t, f.adopt(true))
	must(t, f.update("0.1.18", true))
	d, err := f.loadDeployment()
	must(t, err)
	edited := filepath.Join(d.Spare, "user-file")
	unknown := filepath.Join(f.releasesDir(), strings.Repeat("e", 40), "tools", "web-push", "main.mjs")
	for _, p := range []string{edited, unknown, f.oldMain} {
		must(t, writeConfig(p, "manual"))
	}
	r.files[webFile] = bundle(t, "replacement", "notification-sw.js")
	r.files[pushFile] = zipData(t, map[string]string{"tools/web-push/main.mjs": "replacement"})
	r.publish(strings.Repeat("d", 40))
	must(t, f.update("0.1.18", true))
	if !exists(edited) || !exists(unknown) || !exists(f.oldMain) {
		t.Fatal("removed unowned or locally edited files")
	}
	// A forged, even correctly fingerprinted, path cannot escape a release root.
	outside := filepath.Join(f.home, "unmanaged")
	must(t, writeConfig(filepath.Join(outside, "main.mjs"), "keep"))
	link := filepath.Join(f.releasesDir(), strings.Repeat("f", 40))
	must(t, os.Symlink(outside, link))
	sibling := filepath.Join(outside, "tools", "web-push")
	must(t, writeConfig(filepath.Join(sibling, "main.mjs"), "keep"))
	for _, p := range []string{outside, filepath.Join(link, "tools", "web-push"), f.s.State, filepath.Dir(f.main), filepath.Dir(d.Active.Main)} {
		hash, e := treeHash(p)
		must(t, e)
		current, e := f.loadDeployment()
		must(t, e)
		if f.removeTree(current, p, hash) == nil || !exists(p) {
			t.Fatal("removed protected path")
		}
	}
	must(t, os.Remove(edited))
	must(t, writeConfig(f.oldMain, "old sender"))
	must(t, f.update("0.1.18", true))
	if exists(d.Spare) || exists(f.oldMain) || !exists(unknown) {
		t.Fatal("failed to retry cleanup")
	}
}

func TestOfflineSnapshotRetention(t *testing.T) {
	f, _ := setupMac(t)
	s := f.s
	dir := s.backupsDir()
	must(t, os.MkdirAll(dir, 0700))
	old := func(name string, second int64) string {
		p := filepath.Join(dir, name)
		must(t, os.Mkdir(p, 0700))
		for _, file := range []string{"config.json", "subscriptions.bin"} {
			must(t, copyFile(filepath.Join(s.State, file), filepath.Join(p, file)))
		}
		when := time.Unix(second, 0)
		must(t, os.Chtimes(p, when, when))
		return p
	}
	older := old("offline-987", 5)
	latest := old("offline-2", 6)
	manual := old("offline-manual", 7)
	partial := old(".partial-123", 8)
	foreign := old("offline-123", 9)
	must(t, writeConfig(filepath.Join(foreign, "config.json"), "different"))
	incomplete := old("offline-456", 10)
	must(t, os.Remove(filepath.Join(incomplete, "subscriptions.bin")))
	link := filepath.Join(dir, "offline-999")
	must(t, os.Symlink(s.State, link))
	fresh, err := s.backup(slot{Main: f.main}, slot{Main: f.main})
	must(t, err)
	must(t, s.pruneBackups())
	if exists(older) || !exists(latest) || !exists(fresh) {
		t.Fatal("wrong snapshot order")
	}
	for _, p := range []string{manual, partial, foreign, incomplete, link, s.State} {
		if !exists(p) {
			t.Fatal("removed unverified directory")
		}
	}
	must(t, os.Symlink(f.home, filepath.Join(s.State, "unsafe")))
	if _, err := s.backup(slot{Main: f.main}, slot{Main: f.main}); err == nil {
		t.Fatal("accepted incomplete snapshot")
	}
	must(t, s.pruneBackups())
	if !exists(latest) || !exists(fresh) {
		t.Fatal("incomplete backup displaced good copies")
	}
}
