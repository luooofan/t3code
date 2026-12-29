//go:build linux

package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise a real unprivileged nginx, TLS and the CLI installation path. Only
// launchd, credential issuance and sender health are fixtures on this host.
func TestNewMacInstall(t *testing.T) {
	ng, e := exec.LookPath("nginx")
	if e != nil {
		t.Skip("nginx unavailable")
	}
	for _, push := range []bool{false, true} {
		t.Run(fmt.Sprint("push-", push), func(t *testing.T) {
			u := newUpdater(t.TempDir())
			base := filepath.Dir(u.dir)
			must(t, os.MkdirAll(u.dir, 0700))
			t.Setenv("T3CODE_HOME", base)
			local := httptest.NewServer(http.NotFoundHandler())
			defer local.Close()
			server := strings.TrimPrefix(local.URL, "http://127.0.0.1:")
			must(t, writeConfig(filepath.Join(base, "userdata", "server-runtime.json"), fmt.Sprintf(`{"origin":%q}`, local.URL)))
			must(t, writeConfig(filepath.Join(base, "userdata", "desktop-last-started-version"), "0.1.18"))
			must(t, writeConfig(filepath.Join(u.live, "index.html"), `T3 Code <script src="/assets/a.js"></script>`))
			must(t, writeConfig(filepath.Join(u.live, "assets/a.js"), "old"))
			must(t, writeConfig(u.agent(label), "original scheduler"))
			r := &testRelease{files: map[string][]byte{webFile: bundle(t, "hello", "notification-sw.js"), pushFile: zipData(t, map[string]string{"tools/web-push/main.mjs": "node fixture"}), "update-frontend.sh": []byte("v")}}
			r.publish(strings.Repeat("e", 40))
			api := httptest.NewServer(r)
			defer api.Close()
			u.remote = releases{api.URL + "/tags/", api.URL + "/download/"}
			spec := filepath.Join(u.home, "options.json")
			calls := filepath.Join(u.home, "issued")
			opts := map[string]any{"origin": fmt.Sprintf("https://t3.test:%d", freePort(t)), "listen": "127.0.0.1", "nginx": ng, "allow": []string{"127.0.0.2"}}
			var port int
			fmt.Sscan(server, &port)
			opts["serverPort"] = port
			if push {
				cli := filepath.Join(u.home, "cli")
				node := filepath.Join(u.home, "node")
				must(t, writeConfig(cli, "#!/bin/sh\necho read >> '"+calls+"'\necho temporary\n"))
				must(t, writeConfig(node, "#!/bin/sh\n[ \"$2\" = init ] || exit 1\nmkdir -m 700 \"$3\" && echo '{}' > \"$3/config.json\"\n"))
				must(t, os.Chmod(cli, 0700))
				must(t, os.Chmod(node, 0700))
				opts["cli"] = cli
				opts["node"] = node
				opts["pushPort"] = freePort(t)
				opts["contact"] = "https://example.org"
				opts["paired"] = []string{"127.0.0.0/24"}
			}
			must(t, saveJSON(spec, opts))
			s, e := u.readOptions(spec)
			must(t, e)
			f := macFixture{t: t, updater: u, s: s}
			var proc *exec.Cmd
			original := command
			defer func() {
				command = original
				if proc != nil {
					proc.Process.Signal(os.Interrupt)
					proc.Wait()
				}
				if f.healthServer != nil {
					_ = f.healthServer.Close()
				}
			}()
			launches := 0
			command = func(bin string, args ...string) ([]byte, error) {
				if bin == ng {
					return original(bin, args...)
				}
				if bin == "/bin/launchctl" {
					if args[0] == "print" && strings.HasSuffix(args[1], httpsLabel) && proc == nil {
						return nil, os.ErrNotExist
					}
					if args[0] == "bootstrap" {
						launches++
						if args[2] == u.agent(httpsLabel) {
							proc = exec.Command(ng, "-p", s.Prefix+"/", "-c", s.Conf)
							return nil, proc.Start()
						}
					}
					if args[0] == "bootout" && strings.HasSuffix(args[1], httpsLabel) {
						proc.Process.Signal(os.Interrupt)
						proc.Wait()
						proc = nil
						return nil, nil
					}
					if args[0] == "enable" || args[0] == "disable" {
						return nil, nil
					}
				}
				return f.commands(bin, args...)
			}
			must(t, u.installLAN(spec, false))
			if exists(s.Prefix) || exists(s.State) || exists(calls) || launches != 0 {
				t.Fatal("preview mutated local state")
			}
			must(t, u.installLAN(spec, true))
			ca, _ := fileHash(filepath.Join(s.Prefix, "ca.key"))
			must(t, u.installLAN(spec, true))
			after, _ := fileHash(filepath.Join(s.Prefix, "ca.key"))
			if ca == "" || ca != after || launches != len(s.jobs()) {
				t.Fatal("identity or job duplicated")
			}
			if push {
				if raw, _ := os.ReadFile(calls); string(raw) != "read\n" {
					t.Fatal("credential duplicated")
				}
			} else if exists(s.State) || exists(u.agent(pushLabel)) {
				t.Fatal("unexpected push setup")
			}
			d, e := u.loadDeployment()
			must(t, e)
			must(t, u.probe(d))
			retained, e := u.inventory(d)
			must(t, e)
			if b, e := os.ReadFile(filepath.Join(retained.Web, "assets", "a.js")); e != nil || string(b) != "old" {
				t.Fatal("first installation lost the preceding standalone frontend")
			}
			must(t, u.manageJobs(d, "stop"))
			if !available(s.localAddress()) {
				t.Fatal("HTTPS remained active")
			}
			d, e = u.loadDeployment()
			must(t, e)
			must(t, u.manageJobs(d, "start"))
			must(t, until(3*time.Second, func() bool { return u.probe(d) == nil }))
			d, e = u.loadDeployment()
			must(t, e)
			must(t, u.manageJobs(d, "uninstall"))
			if u.managed() || !exists(s.Cert) || push && !exists(s.State) || !exists(u.agent(label)) {
				t.Fatal("uninstall removed retained user data")
			}
		})
	}
}
