//go:build !windows

package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func freePort(t *testing.T) int {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	must(t, e)
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
func singleSite(t *testing.T, u updater) site {
	t.Helper()
	base := filepath.Join(u.home, ".t3", "web-https")
	must(t, os.MkdirAll(base, 0700))
	must(t, os.MkdirAll(u.live, 0700))
	ng, _ := exec.LookPath("nginx")
	s := site{Prefix: base, Conf: filepath.Join(base, "nginx.conf"), Root: u.live, Cert: filepath.Join(base, "site.crt"), Key: filepath.Join(base, "site.key"), Origin: "https://t3.test:" + strconv.Itoa(freePort(t)), Listen: "127.0.0.1", ServerPort: freePort(t), PushPort: freePort(t), Allow: []string{"127.0.0.2"}, Paired: []string{"127.0.0.0/24"}, Nginx: ng}
	must(t, s.parseOrigin())
	must(t, s.issue(false))
	return s
}

func TestSiteOptionsAndRenew(t *testing.T) {
	u := newUpdater(t.TempDir())
	s := singleSite(t, u)
	raw, e := s.render()
	must(t, e)
	must(t, writeAtomic(s.Conf, raw))
	must(t, s.scan())
	ca, _ := fileHash(filepath.Join(s.Prefix, "ca.crt"))
	cert, _ := fileHash(s.Cert)
	must(t, s.issue(true))
	ca2, _ := fileHash(filepath.Join(s.Prefix, "ca.crt"))
	cert2, _ := fileHash(s.Cert)
	if ca != ca2 || cert == cert2 {
		t.Fatal("renewal must only replace leaf")
	}
	s.Host = "other.test"
	if _, e := s.leaf(); e == nil {
		t.Fatal("accepted wrong host")
	}
	for _, bad := range []string{"0.0.0.0", "8.8.8.8", "127.0.0.1; allow all"} {
		s.Listen = bad
		if _, e := s.render(); e == nil {
			t.Fatalf("bad listen %s", bad)
		}
	}
}

func TestNginxPolicy(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses Linux loopback aliases")
	}
	t.Run("separate", func(t *testing.T) { testNginxPolicy(t, false) })
	t.Run("merged", func(t *testing.T) { testNginxPolicy(t, true) })
}
func testNginxPolicy(t *testing.T, merged bool) {
	u := newUpdater(filepath.Join(t.TempDir(), "Local User"))
	s := singleSite(t, u)
	if s.Nginx == "" {
		t.Skip("nginx with http_auth_request_module not installed")
	}
	var paired bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			w.WriteHeader(403)
			return
		}
		if r.URL.Path == "/ws" && r.Header.Get("Upgrade") != "websocket" {
			w.WriteHeader(400)
			return
		}
		fmt.Fprint(w, "api")
	}))
	defer backend.Close()
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Header.Get("Origin") != s.Origin || r.Header.Get("Authorization") != "" || r.Method != "POST" || r.Header.Get("Cookie") != "test=valid" || string(b) != "{}" || r.URL.Path != "/_t3-push/status" {
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, "verified")
	}))
	defer auth.Close()
	s.ServerPort = backend.Listener.Addr().(*net.TCPAddr).Port
	s.PushPort = auth.Listener.Addr().(*net.TCPAddr).Port
	raw, e := s.render()
	must(t, e)
	if merged {
		raw = []byte(mergeRoutes(string(raw), s.ServerPort))
	}
	must(t, writeAtomic(s.Conf, raw))
	must(t, s.scan())
	for path, data := range map[string]string{"index.html": "home", "notification-sw.js": "worker", "manifest.webmanifest": "manifest", "assets/app-abc12345.js": "code", "assets/app-abc12345.js.map": "map", ".env": "private"} {
		must(t, writeConfig(filepath.Join(u.live, path), data))
	}
	must(t, os.MkdirAll(filepath.Join(s.Prefix, "logs"), 0700))
	if out, e := exec.Command(s.Nginx, "-t", "-p", s.Prefix+"/", "-c", s.Conf).CombinedOutput(); e != nil {
		t.Fatalf("nginx -t: %s", out)
	}
	cmd := exec.Command(s.Nginx, "-p", s.Prefix+"/", "-c", s.Conf)
	cmd.Stderr = os.Stderr
	must(t, cmd.Start())
	defer func() { cmd.Process.Signal(os.Interrupt); cmd.Wait() }()
	must(t, until(4*time.Second, func() bool { return s.webProbe() == nil }))
	ca, _ := s.leaf()
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	request := func(ip, path, origin string, want int, contains string) {
		t.Helper()
		tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(ip)}}).DialContext(ctx, "tcp", s.localAddress())
		}}
		defer tr.CloseIdleConnections()
		method := "GET"
		if path == "/_t3-push/status" {
			method = "POST"
		}
		req, e := http.NewRequest(method, s.Origin+path, strings.NewReader("{}"))
		must(t, e)
		req.Header.Set("Origin", origin)
		req.Header.Set("Authorization", "ignored")
		req.Header.Set("Content-Type", "application/json")
		if paired {
			req.Header.Set("Cookie", "test=valid")
		}
		if path == "/ws" {
			req.Header.Set("Connection", "upgrade")
			req.Header.Set("Upgrade", "websocket")
		}
		if path == "/wronghost" {
			req.Host = "evil.test"
		}
		resp, e := (&http.Client{Transport: tr, Timeout: 4 * time.Second}).Do(req)
		must(t, e)
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want || !strings.Contains(string(data), contains) {
			t.Errorf("%s %s got %d %.80s expected %d %s", ip, path, resp.StatusCode, data, want, contains)
		}
		cache := resp.Header.Get("Cache-Control")
		if want == 200 && (contains == "home" || contains == "worker") && !strings.Contains(cache, "no-store") {
			t.Errorf("bad cache %s", cache)
		}
		if contains == "code" && !strings.Contains(cache, "immutable") {
			t.Error("missing immutable cache")
		}
	}
	direct, other := "127.0.0.2", "127.0.0.3"
	request(direct, "/", "", 200, "home")
	request(other, "/", "", 401, "")
	request(direct, "/wronghost", "", 403, "")
	request(direct, "/_paired_browser_check", "", 404, "")
	request(direct, "/health", "", 404, "")
	request(direct, "/_t3-push/status", s.Origin, 401, "")
	paired = true
	for path, body := range map[string]string{"/": "home", "/project/42": "home", "/api/session": "api", "/ws": "api", "/.well-known/t3/environment": "api", "/notification-sw.js": "worker", "/manifest.webmanifest": "manifest", "/assets/app-abc12345.js": "code", "/_t3-push/status": "verified"} {
		request(other, path, s.Origin, 200, body)
	}
	if merged {
		for _, path := range []string{"/api", "/oauth/authorize", "/mcp", "/vendor/serve-sim/helper/ws", "/vendor/serve-emu/ws"} {
			request(other, path, s.Origin, 200, "api")
		}
		for _, path := range []string{"/apis", "/ws-other", "/vendor/serve-simulator", "/vendor/serve-emuX", "/xwell-known/api"} {
			request(other, path, s.Origin, 200, "home")
		}
	}
	request(other, "/assets/app-abc12345.js.map", "", 404, "")
	request(other, "/.env", "", 404, "")
	request(other, "/_t3-push/status", "https://evil.test", 403, "")
	request("127.0.1.3", "/", "", 403, "")
	auth.Close()
	request(direct, "/", "", 200, "home")
	request(other, "/", "", 500, "")
	request(direct, "/_t3-push/status", s.Origin, 502, "")
}
