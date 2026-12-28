//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const combinedRoute = `^/(api|oauth|\.well-known|ws|mcp|vendor/serve-(sim|emu))(/|$)`
const fixtureLAN = "192.0.2.23"

func mergeRoutes(conf string, port int) string {
	from, to := strings.Index(conf, "location ^~ /.well-known/"), strings.Index(conf, "location ~ (^|/)")
	return conf[:from] + fmt.Sprintf("location ~ %s { proxy_pass http://127.0.0.1:%d; }\n    ", combinedRoute, port) + conf[to:]
}

// Exercise each historical difference separately so that one rejected
// LaunchAgent cannot mask a routing or TLS verification regression.
func legacyMac(t *testing.T, flags ...string) *macFixture {
	f, _ := setupMac(t)
	enabled := map[string]bool{}
	for _, flag := range flags {
		enabled[flag] = true
	}
	s := f.s
	raw, err := os.ReadFile(s.Conf)
	must(t, err)
	conf := string(raw)
	if enabled["stderr"] {
		conf = strings.Replace(conf, "daemon off;", "", 1)
	}
	if enabled["dual"] {
		// Preserve TLS/SNI and the real response checks. Only route the
		// documentation address back to our isolated TLS fixture.
		previousIPs, previousDial := interfaceAddrs, dialSite
		t.Cleanup(func() { interfaceAddrs, dialSite = previousIPs, previousDial })
		interfaceAddrs = func() ([]net.Addr, error) {
			return []net.Addr{&net.IPNet{IP: net.ParseIP(fixtureLAN).To4(), Mask: net.CIDRMask(24, 32)}}, nil
		}
		dialSite = func(ctx context.Context, network, address string) (net.Conn, error) {
			if address == net.JoinHostPort(fixtureLAN, strconv.Itoa(s.Port)) {
				address = portAddr(s.Port)
			}
			if address != portAddr(s.Port) {
				return nil, fmt.Errorf("unexpected test address")
			}
			return previousDial(ctx, network, address)
		}
		conf = strings.ReplaceAll(conf, s.Origin, "https://example.com:"+strconv.Itoa(s.Port))
		conf = strings.ReplaceAll(conf, "127.0.0.1:"+strconv.Itoa(s.Port)+`"`, "example.com:"+strconv.Itoa(s.Port)+`"`)
		conf = strings.ReplaceAll(conf, `"127.0.0.1"`, `"example.com"`)
		conf = strings.ReplaceAll(conf, "server_name 127.0.0.1;", "server_name example.com;")
		s.Origin = "https://example.com:" + strconv.Itoa(s.Port)
		runtime := filepath.Join(f.home, "userdata", "server-runtime.json")
		must(t, os.MkdirAll(filepath.Dir(runtime), 0700))
		must(t, saveJSON(runtime, map[string]any{"origin": "http://" + portAddr(s.ServerPort)}))
		must(t, saveJSON(filepath.Join(s.State, "config.json"), map[string]any{"origin": s.Origin, "port": s.PushPort, "runtime": runtime}))
		bind := "listen " + portAddr(s.Port) + " ssl;"
		conf = strings.Replace(conf, bind, bind+"\n    listen "+fixtureLAN+":"+strconv.Itoa(s.Port)+" ssl;", 1)
		conf = strings.Replace(conf, "127.0.0.0/24", "100.64.0.0/10", 1)
	}
	if enabled["merged"] {
		conf = mergeRoutes(conf, s.ServerPort)
	}
	must(t, writeAtomic(s.Conf, []byte(conf)))
	command = func(bin string, args ...string) ([]byte, error) {
		if bin == "/usr/sbin/lsof" && args[3] == "40" && enabled["dual"] {
			return []byte(fmt.Sprintf("p40\nf7\nn%s:%d\nf8\nn%s\n", fixtureLAN, s.Port, portAddr(s.Port))), nil
		}
		data, err := f.commands(bin, args...)
		if bin == "/usr/bin/plutil" && args[len(args)-1] == f.agent(httpsLabel) {
			var p map[string]any
			must(t, json.Unmarshal(data, &p))
			if enabled["keepalive"] {
				delete(p, "RunAtLoad")
			}
			if enabled["stderr"] {
				p["ProgramArguments"] = []string{s.Nginx, "-e", "stderr", "-p", s.Prefix + "/", "-c", "nginx.conf", "-g", "daemon off;"}
			}
			return json.Marshal(p)
		}
		return data, err
	}
	return f
}

func TestLegacyAdoption(t *testing.T) {
	for _, flag := range []string{"keepalive", "stderr", "dual", "merged"} {
		t.Run(flag, func(t *testing.T) {
			f := legacyMac(t, flag)
			must(t, f.adopt(false))
		})
	}
}

func TestMacAdoptionPreview(t *testing.T) {
	f := legacyMac(t, "keepalive", "stderr", "dual", "merged")
	before, e := treeHash(f.home)
	must(t, e)
	initial := map[string]os.FileInfo{}
	for _, p := range []string{f.agent(label), f.agent(httpsLabel), f.agent(pushLabel), f.s.Conf, f.s.Cert, filepath.Join(f.s.State, "config.json"), filepath.Join(f.s.State, "subscriptions.bin")} {
		st, e := os.Stat(p)
		must(t, e)
		initial[p] = st
	}
	original := command
	var nginxCalls [][]string
	command = func(bin string, args ...string) ([]byte, error) {
		if bin == f.s.Nginx {
			nginxCalls = append(nginxCalls, args)
		}
		if bin == "/bin/launchctl" && args[0] != "print" {
			t.Fatal("mutation during adoption")
		}
		return original(bin, args...)
	}
	for range 2 {
		must(t, f.adopt(false))
	}
	after, e := treeHash(f.home)
	must(t, e)
	if before != after || f.managed() || len(nginxCalls) != 0 {
		t.Fatal("preview wrote files or ran Nginx")
	}
	for p, st := range initial {
		got, e := os.Stat(p)
		must(t, e)
		if !os.SameFile(st, got) || !st.ModTime().Equal(got.ModTime()) {
			t.Fatal("preview modified a tracked file")
		}
	}
	for range 2 {
		must(t, f.adopt(true))
	}
	d, e := f.loadDeployment()
	must(t, e)
	if d.Site.SecondListen != fixtureLAN || d.Site.State != f.s.State || !d.Site.Adopted || f.starts+f.stops != 0 || d.Active.Main != f.main {
		t.Fatal("lost local settings or restarted service")
	}
	if len(nginxCalls) != 1 {
		t.Fatal("unexpected extra Nginx calls")
	}
	must(t, d.Site.reload()) // simulated, never signal a real server
	if len(nginxCalls) != 3 {
		t.Fatal("expected preflight and reload with validation")
	}
	for _, args := range nginxCalls {
		if !strings.Contains(strings.Join(args, " "), " -e stderr -g daemon off;") {
			t.Fatal("lost original logging or foreground options")
		}
	}
	// nginx -t checks address availability too. Substitute a second Linux
	// loopback address only in the disposable syntax-test copy.
	if nginx, err := exec.LookPath("nginx"); err == nil && runtime.GOOS == "linux" {
		must(t, os.MkdirAll(filepath.Join(f.s.Prefix, "logs"), 0700))
		cfg, e := os.ReadFile(f.s.Conf)
		must(t, e)
		testConf := filepath.Join(f.s.Prefix, "syntax-test.conf")
		must(t, writeAtomic(testConf, []byte(strings.ReplaceAll(string(cfg), fixtureLAN, "127.0.0.2"))))
		args := slices.Clone(nginxCalls[0])
		args[slices.Index(args, "-c")+1] = testConf
		if out, e := exec.Command(nginx, args...).CombinedOutput(); e != nil {
			t.Fatalf("test fixture failed nginx -t: %s", out)
		}
	}
}

func TestMacAgentConstraints(t *testing.T) {
	f := legacyMac(t, "keepalive", "stderr")
	original := command
	for _, tt := range []struct {
		name, job string
		modify    func(map[string]any)
	}{
		{"explicit false", httpsLabel, func(p map[string]any) { p["RunAtLoad"] = false }},
		{"explicit null", httpsLabel, func(p map[string]any) { p["RunAtLoad"] = nil }},
		{"KeepAlive false", httpsLabel, func(p map[string]any) { p["KeepAlive"] = false }},
		{"KeepAlive dictionary", httpsLabel, func(p map[string]any) { p["KeepAlive"] = map[string]bool{"SuccessfulExit": false} }},
		{"sender login", pushLabel, func(p map[string]any) { delete(p, "RunAtLoad") }},
		{"updater login", label, func(p map[string]any) { delete(p, "RunAtLoad") }},
		{"interval", label, func(p map[string]any) { p["StartInterval"] = 7200 }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			command = func(bin string, args ...string) ([]byte, error) {
				data, e := original(bin, args...)
				if bin == "/usr/bin/plutil" && args[len(args)-1] == f.agent(tt.job) {
					var p map[string]any
					must(t, json.Unmarshal(data, &p))
					tt.modify(p)
					return json.Marshal(p)
				}
				return data, e
			}
			if _, e := f.agentArgs(tt.job); e == nil {
				t.Fatal("unsafe launch policy accepted")
			}
		})
	}
	for _, suffix := range [][]string{{"-e", "stderr"}, {"-g", "daemon off;"}, {"-p", f.s.Prefix}, {"-c", f.s.Conf}, {"-e"}, {"-x", "stderr"}, {"-q"}} {
		t.Run(strings.Join(suffix, " "), func(t *testing.T) {
			command = func(bin string, args ...string) ([]byte, error) {
				data, e := original(bin, args...)
				if bin == "/usr/bin/plutil" && args[len(args)-1] == f.agent(httpsLabel) {
					var p map[string]json.RawMessage
					must(t, json.Unmarshal(data, &p))
					var argv []string
					must(t, json.Unmarshal(p["ProgramArguments"], &argv))
					p["ProgramArguments"], e = json.Marshal(append(argv, suffix...))
					must(t, e)
					return json.Marshal(p)
				}
				return data, e
			}
			if e := f.adopt(false); e == nil {
				t.Fatal("unsafe arguments accepted")
			}
		})
	}
	command = func(bin string, args ...string) ([]byte, error) {
		data, e := original(bin, args...)
		if bin == "/usr/bin/plutil" {
			data = []byte(strings.Replace(string(data), `"stderr"`, `"/tmp/out"`, 1))
		}
		return data, e
	}
	if e := f.adopt(false); e == nil {
		t.Fatal("arbitrary log path accepted")
	}
}

func TestRejectAmbiguousSite(t *testing.T) {
	f := legacyMac(t, "dual", "merged")
	s := f.s
	raw, e := os.ReadFile(s.Conf)
	must(t, e)
	conf := string(raw)
	listen := "listen " + fixtureLAN + ":" + strconv.Itoa(s.Port) + " ssl;"
	backend := "http://" + portAddr(s.ServerPort)
	push := "http://" + portAddr(s.PushPort)
	for _, tt := range []struct{ name, from, to string }{
		{"mixed ports", listen, "listen " + fixtureLAN + ":1 ssl;"},
		{"no TLS", listen, strings.Replace(listen, " ssl;", ";", 1)},
		{"unassigned address", fixtureLAN, "192.0.2.55"},
		{"wildcard", fixtureLAN, "0.0.0.0"},
		{"duplicate listener", fixtureLAN, "127.0.0.1"},
		{"third socket", listen, listen + listen},
		{"second site", "server {", "server {} server {"},
		{"unrecognized include", "server {", "include user-site.conf; server {"},
		{"missing guard", "auth_request /_paired_browser_check;", ""},
		{"bypass", combinedRoute + " {", combinedRoute + " { auth_request off;"},
		{"public pairing", "internal;", ""},
		{"wrong internal proxy", push + "/_t3-push/status", backend + "/_t3-push/status"},
		{"missing push proxy", "proxy_pass " + push + ";", ""},
		{"wrong push upstream", "proxy_pass " + push + ";", "proxy_pass " + backend + ";"},
		{"wrong server", backend, "http://127.0.0.1:1"},
		{"confused server", backend, push},
		{"missing boundary", combinedRoute, strings.TrimSuffix(combinedRoute, "(/|$)")},
		{"unescaped dot", `\.well-known`, ".well-known"},
		{"simulator wildcard", "serve-(sim|emu)", "serve-.*"},
		{"simulator extra", "serve-(sim|emu)", "serve-(sim|emu|admin)"},
		{"simulator incomplete", "serve-(sim|emu)", "serve-sim"},
		{"bad WS HTTP version", "proxy_http_version 1.1;", "proxy_http_version 1.0;"},
		{"unknown prefix", "|ws|", "|admin|ws|"},
		{"missing WS", "|ws|", "|"},
		{"upgrade only on sibling", "proxy_set_header Upgrade $http_upgrade;", "location /unrelated {proxy_set_header Upgrade $http_upgrade;}"},
		{"missing Connection", "proxy_set_header Connection $connection_upgrade;", ""},
		{"shadowed proxy headers", combinedRoute + " {", combinedRoute + " { proxy_set_header Host $host;"},
		{"external Authorization", `proxy_set_header Authorization "";`, `proxy_set_header Authorization $http_authorization;`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			replaced := strings.Replace(conf, tt.from, tt.to, 1)
			if replaced == conf {
				t.Fatal("fixture did not change")
			}
			must(t, writeAtomic(s.Conf, []byte(replaced)))
			if e := f.adopt(false); e == nil || f.managed() {
				t.Fatal("unsafe site accepted")
			}
		})
	}
}

func TestBothHTTPSBindingsRequired(t *testing.T) {
	f := legacyMac(t, "dual", "merged", "keepalive", "stderr")
	original := command
	for _, out := range []string{"n" + portAddr(f.s.Port), "n*:" + strconv.Itoa(f.s.Port), "n" + portAddr(f.s.Port) + "\nn" + fixtureLAN + ":" + strconv.Itoa(f.s.Port) + "\nn127.0.0.1:1"} {
		command = func(bin string, args ...string) ([]byte, error) {
			if bin == "/usr/sbin/lsof" && args[3] == "40" {
				return []byte(out), nil
			}
			return original(bin, args...)
		}
		if e := f.adopt(false); e == nil {
			t.Fatal("partial or unexpected listening sockets accepted")
		}
	}
	command = original
	wrong := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com:"+strconv.Itoa(f.s.Port) || r.TLS.ServerName != "example.com" {
			http.Error(w, "host", 400)
			return
		}
		if r.URL.Path == "/notification-sw.js" {
			fmt.Fprint(w, "stale")
			return
		}
		http.ServeFile(w, r, filepath.Join(f.live, "index.html"))
	}))
	defer wrong.Close()
	originalDial := dialSite
	var calls []string
	dialSite = func(ctx context.Context, network, address string) (net.Conn, error) {
		calls = append(calls, address)
		if strings.HasPrefix(address, fixtureLAN+":") {
			return (&net.Dialer{}).DialContext(ctx, network, wrong.Listener.Addr().String())
		}
		return originalDial(ctx, network, address)
	}
	e := f.adopt(false)
	if e == nil || !strings.Contains(e.Error(), "binding 2") || !strings.Contains(e.Error(), "notification-sw.js") || !slices.Contains(calls, portAddr(f.s.Port)) {
		t.Fatalf("missing dual TLS check: %v", e)
	}
}
