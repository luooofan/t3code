package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"time"
)

//go:embed nginx.conf.tmpl
var nginxTemplate string

type site struct {
	Origin, Listen, Cert, Key, Nginx, Node, CLI, Home, Contact string
	ServerPort, PushPort                                       int
	Allow, Paired                                              []string
	Prefix, Conf, State, Root, Host, Authority                 string
	Port                                                       int
	Adopted                                                    bool
	SecondListen                                               string
	NginxStderr, NginxForeground                               bool
	ConfHash, AgentHash, ScheduleHash, Template                string
}

func (s *site) parseOrigin() error {
	v, e := url.Parse(s.Origin)
	if e != nil || v.Scheme != "https" || v.Host == "" || s.Origin != "https://"+v.Host || !regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`).MatchString(v.Hostname()) {
		return errors.New("use a canonical https origin with one host and no path")
	}
	s.Host, s.Authority = v.Hostname(), v.Host
	s.Port = 443
	if v.Port() != "" {
		s.Port, _ = strconv.Atoi(v.Port())
		if s.Port == 443 {
			return errors.New("omit default HTTPS port")
		}
	}
	if s.Port < 1 || s.Port > 65535 || s.ServerPort < 1 || s.ServerPort > 65535 || s.PushPort < 0 || s.PushPort > 65535 || s.Port == s.ServerPort || s.Port == s.PushPort || s.ServerPort == s.PushPort {
		return errors.New("invalid or overlapping ports")
	}
	return nil
}
func safePath(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.ContainsAny(p, "\x00\n\r\"$\\;{}")
}
func under(dir, p string) bool {
	return p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))
}
func localRange(p netip.Prefix) bool {
	for _, network := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8"} {
		base := netip.MustParsePrefix(network)
		if base.Contains(p.Addr()) && p.Bits() >= base.Bits() {
			return true
		}
	}
	return false
}
func (s site) render() ([]byte, error) {
	if err := s.parseOrigin(); err != nil {
		return nil, err
	}
	ip, e := netip.ParseAddr(s.Listen)
	if e != nil || !ip.Is4() || (!ip.IsPrivate() && !ip.IsLoopback()) {
		return nil, errors.New("choose one explicit local private IPv4 listen address")
	}
	if len(s.Allow) == 0 || len(s.Paired) > 0 && s.PushPort == 0 {
		return nil, errors.New("provide a direct pairing address, paired networks require push")
	}
	for _, set := range [][]string{s.Allow, s.Paired} {
		for _, cidr := range set {
			prefix, e := netip.ParsePrefix(cidr)
			if e != nil {
				addr, err := netip.ParseAddr(cidr)
				if err != nil {
					return nil, errors.New("invalid access IP or CIDR")
				}
				prefix = netip.PrefixFrom(addr, addr.BitLen())
			}
			if !prefix.Addr().Is4() || prefix.Bits() < 8 || prefix != prefix.Masked() || (!localRange(prefix)) {
				return nil, errors.New("use explicit local network ranges")
			}
		}
	}
	for _, p := range []string{s.Root, s.Cert, s.Key} {
		if !safePath(p) {
			return nil, errors.New("invalid site path")
		}
	}
	t, e := template.New("nginx").Parse(nginxTemplate)
	if e != nil {
		return nil, e
	}
	var b bytes.Buffer
	e = t.Execute(&b, s)
	return b.Bytes(), e
}
func (s site) nginxCommand(path string, args ...string) error {
	args = append(args, "-p", s.Prefix+"/", "-c", path)
	if s.NginxStderr {
		args = append(args, "-e", "stderr")
	}
	if s.NginxForeground {
		args = append(args, "-g", "daemon off;")
	}
	_, err := command(s.Nginx, args...)
	return err
}
func (s site) checkNginx(path string) error {
	if e := s.nginxCommand(path, "-t"); e != nil {
		return errors.New("nginx -t failed under managed prefix, check certificate, auth_request and paths")
	}
	return nil
}
func (s site) reload() error {
	if e := s.checkNginx(s.Conf); e != nil {
		return e
	}
	return s.nginxCommand(s.Conf, "-s", "reload")
}
func (s site) leaf() (*x509.Certificate, error) {
	raw, e := os.ReadFile(s.Cert)
	if e != nil {
		return nil, errors.New("cannot read HTTPS certificate")
	}
	b, _ := pem.Decode(raw)
	if b == nil {
		return nil, errors.New("invalid HTTPS certificate")
	}
	cert, e := x509.ParseCertificate(b.Bytes)
	if e != nil || cert.VerifyHostname(s.Host) != nil {
		return nil, errors.New("certificate hostname mismatch")
	}
	return cert, nil
}
func (s site) localAddress() string {
	ip := s.Listen
	if ip == "0.0.0.0" || ip == "*" {
		ip = "127.0.0.1"
	}
	return net.JoinHostPort(ip, strconv.Itoa(s.Port))
}
func (s site) bindings() []string {
	primary := s.Listen
	if primary == "0.0.0.0" {
		primary = "*"
	}
	hosts := []string{primary}
	if s.SecondListen != "" {
		hosts = append(hosts, s.SecondListen)
	}
	for i, h := range hosts {
		hosts[i] = net.JoinHostPort(h, strconv.Itoa(s.Port))
	}
	return hosts
}
func (s site) httpsRunning() bool {
	return listener(httpsLabel, s.Nginx, s.bindings()...)
}

var dialSite = (&net.Dialer{}).DialContext

func (s site) webProbe() error {
	leaf, e := s.leaf()
	if e != nil {
		return e
	}
	// Never pool connections across bindings. Both addresses must serve the
	// same origin, leaf certificate, index and Worker, including after a swap.
	for i, addr := range s.bindings() {
		if i == 0 {
			addr = s.localAddress()
		}
		if err := s.probeAddress(addr, leaf); err != nil {
			return fmt.Errorf("HTTPS binding %d: %w", i+1, err)
		}
	}
	return nil
}
func (s site) probeAddress(addr string, leaf *x509.Certificate) error {
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: s.Host, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialSite(ctx, "tcp", addr)
		}}
	defer tr.CloseIdleConnections()
	cl := http.Client{Transport: tr, Timeout: 5 * time.Second, CheckRedirect: noRedirect}
	for _, name := range []string{"index.html", "notification-sw.js"} {
		target := "/" + name
		if name == "index.html" {
			target = "/"
		}
		resp, e := cl.Get(s.Origin + target)
		if e != nil {
			return errors.New("HTTPS verification failed, check local access, certificate and hostname")
		}
		hash, _, e := sum(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		want, err := fileHash(filepath.Join(s.Root, name))
		if err != nil || e != nil || resp.StatusCode != 200 || hash != want || !bytes.Equal(resp.TLS.PeerCertificates[0].Raw, leaf.Raw) {
			return errors.New("HTTPS content or certificate mismatch: " + name)
		}
	}
	return nil
}
func (s site) backendUp() bool {
	conn, e := net.DialTimeout("tcp", portAddr(s.ServerPort), time.Second)
	if e != nil {
		return false
	}
	conn.Close()
	return true
}
func (u updater) probe(d deployment) error {
	s := d.Site
	if s.PushPort != 0 {
		if !s.running(d.Active) {
			return errors.New("running sender path or loopback listener mismatch")
		}
		if !s.backendUp() {
			return errOffline
		}
		if !health(s.PushPort) {
			return errors.New("sender waiting for all three T3 streams, check read session")
		}
		if _, err := s.summary(d.Active); err != nil {
			return err
		}
	}
	if !s.httpsRunning() {
		return errors.New("user HTTPS process or port mismatch")
	}
	return s.webProbe()
}

func (u updater) fingerprints(d deployment) error {
	s := d.Site
	files := map[string]string{s.Conf: s.ConfHash, u.agent(httpsLabel): s.AgentHash}
	if s.ScheduleHash != "" && exists(u.agent(label)) {
		files[u.agent(label)] = s.ScheduleHash
		if err := u.knownSchedule(); err != nil {
			return err
		}
	}
	if s.PushPort != 0 {
		files[u.agent(pushLabel)] = checksum([]byte(d.Active.PushPlist))
	}
	for p, h := range files {
		if st, e := os.Lstat(p); e != nil || !st.Mode().IsRegular() {
			return errors.New("managed file missing or linked")
		}
		if got, e := fileHash(p); e != nil || got != h {
			return errors.New("local override detected in " + filepath.Base(p) + ", restore registered file or review and re-adopt; kept original")
		}
	}
	return nil
}

func isolated(path string) bool {
	for p := path; p != filepath.Dir(p); p = filepath.Dir(p) {
		if exists(filepath.Join(p, ".git")) {
			return false
		}
		if st, e := os.Lstat(p); e == nil && st.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}
func (u updater) preflight(d deployment) error {
	if !privateDir(u.dir) || !isolated(u.dir) || !isolated(d.Site.Prefix) || d.Site.PushPort != 0 && (!isolated(d.Site.State) || !isolated(filepath.Join(u.home, ".t3", "web-push", "releases"))) {
		return errors.New("restrict frontend-updater directory to the current user (0700)")
	}
	if e := writable(filepath.Dir(u.live)); e != nil {
		return e
	}
	s := d.Site
	if err := u.fingerprints(d); err != nil {
		return err
	}
	if err := s.checkNginx(s.Conf); err != nil {
		return err
	}
	if e := checkSpace(u.dir); e != nil {
		return e
	}
	if s.PushPort != 0 {
		if !privateDir(s.State) {
			return errors.New("private PUSH_STATE permissions required")
		}
		if hash, e := treeHash(filepath.Dir(d.Active.Main)); e != nil || hash != d.Active.ServiceTree {
			return errors.New("sender code changed outside updater")
		}
		if err := checkCode(s.Node, filepath.Dir(d.Active.Main)); err != nil {
			return err
		}
	}
	if hash, e := treeHash(u.live); e != nil || hash != d.Active.WebTree {
		return errors.New("frontend changed outside updater, review before retrying")
	}
	if err := verify(u.live); err != nil {
		return err
	}
	return u.probe(d)
}
func checkSpace(p string) error {
	out, e := command("/bin/df", "-Pk", p)
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	fields := strings.Fields(lines[len(lines)-1])
	if e != nil || len(fields) < 6 {
		return errors.New("cannot verify free disk space")
	}
	n, _ := strconv.ParseInt(fields[3], 10, 64)
	if n < 1536*1024 {
		return errors.New("allow at least 1.5 GiB free before staging")
	}
	return nil
}

// The adoption scanner is deliberately conservative. Never re-render an
// existing site from a partial interpretation of its access rules.
func (u updater) knownSchedule() error {
	args, e := u.agentArgs(label)
	if e != nil || len(args) != 2 || args[0] != u.exe() || args[1] != "check" {
		return errors.New("unexpected updater program or schedule; kept local job")
	}
	return nil
}
func (u updater) discover() (deployment, error) {
	var d deployment
	s := &d.Site
	s.Root = u.live
	s.Adopted = true
	args, e := u.agentArgs(label)
	if e != nil || len(args) != 2 || args[0] != u.exe() || args[1] != "check" {
		return d, errors.New("expected original login/hourly updater job")
	}
	s.ScheduleHash, _ = fileHash(u.agent(label))
	if _, ok := job(label); !ok {
		return d, errors.New("login/hourly LaunchAgent is not loaded; inspect it before adoption")
	}
	args, e = u.agentArgs(pushLabel)
	if e != nil || len(args) != 4 || args[2] != "serve" || !strings.HasSuffix(args[1], "/tools/web-push/main.mjs") {
		return d, errors.New("expected one Web Push serve job")
	}
	s.Node, s.State = args[0], args[3]
	d.Active.Main = args[1]
	if !safePath(s.State) || !isolated(s.State) || !isolated(filepath.Dir(d.Active.Main)) || under(s.State, filepath.Dir(d.Active.Main)) || !safePath(d.Active.Main) || !privateDir(s.State) || under(u.live, s.State) || under(s.State, u.live) || under(u.dir, s.State) || under(s.State, u.dir) || under(filepath.Dir(d.Active.Main), s.State) {
		return d, errors.New("invalid private state location")
	}
	data, e := os.ReadFile(u.agent(pushLabel))
	if e != nil || !bytes.Contains(data, []byte("<plist")) {
		return d, errors.New("only XML push agents can be safely adopted")
	}
	d.Active.PushPlist = string(data)
	if _, e = s.senderPlist(d.Active, d.Active.Main); e != nil {
		return d, e
	}
	var cfg struct {
		Origin, Server, Runtime string
		Port                    int
	}
	if readJSON(filepath.Join(s.State, "config.json"), &cfg) != nil {
		return d, errors.New("cannot read existing local sender settings")
	}
	s.Origin, s.PushPort = cfg.Origin, cfg.Port
	// The sender is an independent source of truth for the T3 upstream.
	// Never infer the expected port from the proxy being checked.
	if cfg.Runtime != "" {
		var rt struct{ Origin string }
		if !filepath.IsAbs(cfg.Runtime) || readJSON(cfg.Runtime, &rt) != nil {
			return d, errOffline
		}
		cfg.Server = rt.Origin
	}
	server, e := url.Parse(cfg.Server)
	if e != nil || server.Scheme != "http" || cfg.Server != "http://"+server.Host || (server.Hostname() != "127.0.0.1" && server.Hostname() != "localhost" && server.Hostname() != "::1") {
		return d, errors.New("cannot confirm local desktop Server from sender configuration")
	}
	s.ServerPort, _ = strconv.Atoi(server.Port())
	args, e = u.agentArgs(httpsLabel)
	if e != nil {
		return d, e
	}
	if len(args)%2 != 1 {
		return d, errors.New("incomplete nginx arguments")
	}
	s.Nginx = args[0]
	seen := map[string]bool{}
	for i := 1; i < len(args); i += 2 {
		flag, value := args[i], args[i+1]
		if seen[flag] || value == "" {
			return d, errors.New("duplicate or empty nginx option")
		}
		seen[flag] = true
		switch {
		case flag == "-p":
			s.Prefix = filepath.Clean(value)
		case flag == "-c":
			s.Conf = value
		case flag == "-g" && strings.TrimSpace(value) == "daemon off;":
			s.NginxForeground = true
		case flag == "-e" && value == "stderr":
			s.NginxStderr = true
		default:
			return d, errors.New("unknown nginx option or value")
		}
	}
	if !seen["-p"] || !seen["-c"] {
		return d, errors.New("expected nginx prefix and configuration")
	}
	parent, e := filepath.EvalSymlinks(s.Prefix)
	if e != nil || parent != s.Prefix || s.Prefix != filepath.Join(u.home, ".t3", "web-https") {
		return d, errors.New("refuse system or shared Nginx prefix")
	}
	if !filepath.IsAbs(s.Conf) {
		s.Conf = filepath.Join(s.Prefix, s.Conf)
	}
	if s.Conf != filepath.Join(s.Prefix, "nginx.conf") {
		return d, errors.New("unrecognized Nginx configuration")
	}
	if !isolated(s.State) || !isolated(s.Prefix) || under(s.State, s.Prefix) || under(s.Root, s.State) {
		return d, errors.New("keep HTTPS and private state outside Git, symlinks and the web root")
	}
	if e = s.scan(); e != nil {
		return d, e
	}
	s.ConfHash, _ = fileHash(s.Conf)
	s.AgentHash, _ = fileHash(u.agent(httpsLabel))
	if e = u.baseline(&d); e != nil {
		return d, e
	}
	d.Active.ServiceTree, e = treeHash(filepath.Dir(d.Active.Main))
	if e != nil {
		return d, e
	}
	if !under(filepath.Join(u.home, ".t3", "web-push", "releases"), d.Active.Main) || codeVersion(d.Active.Main) == "local" {
		return d, errors.New("expected a full-commit sender under user web-push/releases")
	}
	if err := u.fingerprints(d); err != nil {
		return d, err
	}
	d.Active.Commit = codeVersion(d.Active.Main)
	return d, u.probe(d)
}
func codeVersion(main string) string {
	id := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(main))))
	if !commitPattern.MatchString(id) {
		return "local"
	}
	return id
}
func (u updater) baseline(d *deployment) error {
	if e := verify(u.live); e != nil {
		return e
	}
	s := readStamp(u.live)
	d.Active.Web = s.Digest
	d.Active.Version = s.Version
	if s.Version == "" {
		d.Active.Version = "local"
	}
	var err error
	d.Active.WebTree, err = treeHash(u.live)
	return err
}
func (u updater) lanStatus(d deployment) {
	s := d.Site
	fmt.Println("Managed frontend:", d.Active.Version, d.Active.Web, "release:", d.Active.Commit, "stopped:", d.Stopped)
	if d.Previous != nil {
		fmt.Println("Rollback available:", d.Previous.Version, d.Previous.Commit)
	}
	if d.Held != "" {
		fmt.Println("Held deployment:", d.Held)
	}
	if b, e := os.ReadFile(u.path("last-deployment")); e == nil {
		fmt.Println("Last check:", string(b))
	}
	if args, e := u.agentArgs(label); e == nil && len(args) > 0 {
		fmt.Println("Login/hourly job: configured")
	} else {
		fmt.Println("Login/hourly job: absent or unexpected")
	}
	listening := s.httpsRunning()
	fmt.Println("HTTPS homepage and Worker match:", listening && s.webProbe() == nil)
	fmt.Println("HTTPS port:", s.Port, "bindings:", len(s.bindings()), "listeners match:", listening, "Server:", s.backendUp())
	if leaf, e := s.leaf(); e == nil {
		fmt.Println("Host matches, certificate expires:", validity(leaf.NotAfter, 30))
	} else {
		fmt.Println("Check HTTPS certificate or host")
	}
	if s.PushPort != 0 {
		fmt.Println("Installed sender:", codeVersion(d.Active.Main), d.Active.Sender)
		running := "stopped or unexpected path"
		if pid, loaded := job(pushLabel); loaded && pid != "" {
			if data, e := command("/bin/ps", "-ww", "-p", pid, "-o", "command="); e == nil {
				if id := regexp.MustCompile(`/([a-f0-9]{40})/tools/web-push/main\.mjs serve `).FindSubmatch(data); id != nil {
					running = string(id[1]) + " (path or listener mismatch)"
				}
			}
		}
		if s.running(d.Active) {
			running = codeVersion(d.Active.Main)
		}
		fmt.Println("Running sender:", running, "loopback port:", s.PushPort, "streams ready:", health(s.PushPort))
		if r, e := s.summary(d.Active); e == nil {
			fmt.Println("Subscriptions:", r.Count)
		} else {
			fmt.Println("Subscription count unavailable")
		}
		fmt.Println("Read session expires:", s.readerExpiry())
	}
	if s.Adopted {
		fmt.Println("Original HTTPS configuration preserved. Local rules remain in nginx.conf")
	} else if s.Template != checksum([]byte(nginxTemplate)) {
		fmt.Println("Template changed. Preview with lan template")
	}
	if exists(u.path(journalFile)) || exists(u.path("site.pending")) {
		fmt.Println("Recovery pending")
	}
	if e := u.fingerprints(d); e != nil {
		fmt.Println(e)
	}
}
