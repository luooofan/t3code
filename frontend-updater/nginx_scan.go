package main

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Read just the directives needed for adoption. Keep scopes separate: a
// proxy header in a sibling location does not protect the intended route.
// Never execute the configuration or expand variables and includes here.
type directive struct {
	name string
	args []string
	body block
}
type block []directive

func (b block) all(name string) []directive {
	var result []directive
	for _, d := range b {
		if d.name == name {
			result = append(result, d)
		}
	}
	return result
}

func (b block) value(name string) string {
	ds := b.all(name)
	if len(ds) == 1 && len(ds[0].args) == 1 {
		return ds[0].args[0]
	}
	return ""
}

func (b block) inherit(name string, parent block) block {
	if len(b.all(name)) > 0 {
		return b
	}
	return parent
}

var nginxToken = regexp.MustCompile(`#[^\n]*|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[;{}]|(?:\\.|\$\{\w+\}|[^\s{};#'"\\])+`)

func readSite(raw string) (block, block, error) {
	bad := errors.New("unrecognized Nginx structure, expected one dedicated user site")
	stack := []block{nil}
	var words []string
	end, sites := 0, 0
	for _, m := range nginxToken.FindAllStringIndex(raw, -1) {
		if strings.TrimSpace(raw[end:m[0]]) != "" {
			return nil, nil, bad
		}
		token := raw[m[0]:m[1]]
		end = m[1]
		top := len(stack) - 1
		switch token[0] {
		case '#':
			continue
		case '}':
			if top == 0 || len(words) != 0 {
				return nil, nil, bad
			}
			parent := stack[top-1]
			parent[len(parent)-1].body = stack[top]
			stack = stack[:top]
		case '{', ';':
			if len(words) == 0 || top > 24 {
				return nil, nil, bad
			}
			d := directive{name: words[0], args: words[1:]}
			if d.name == "server" && token == "{" {
				sites++
			}
			if d.name == "include" && (len(d.args) != 1 || filepath.Base(d.args[0]) != "mime.types") {
				return nil, nil, errors.New("unknown Nginx include, inspect custom sites before adoption")
			}
			stack[top] = append(stack[top], d)
			if token == "{" {
				stack = append(stack, nil)
			}
			words = nil
		default:
			if token[0] == '"' || token[0] == '\'' {
				token = token[1 : len(token)-1]
			}
			words = append(words, token)
		}
	}
	if len(stack) != 1 || len(words) > 0 || strings.TrimSpace(raw[end:]) != "" || sites != 1 {
		return nil, nil, bad
	}
	http := stack[0].all("http")
	if len(http) != 1 {
		return nil, nil, bad
	}
	servers := http[0].body.all("server")
	if len(servers) != 1 {
		return nil, nil, bad
	}
	return http[0].body, servers[0].body, nil
}

var interfaceAddrs = net.InterfaceAddrs

func assignedIPv4(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() {
		return false
	}
	addrs, err := interfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if prefix, err := netip.ParsePrefix(addr.String()); err == nil && prefix.Addr() == ip {
			return true
		}
	}
	return false
}

func (s *site) scanBindings(listens []directive) error {
	if len(listens) < 1 || len(listens) > 2 {
		return errors.New("expected one HTTPS listener or a loopback and LAN pair")
	}
	var hosts []string
	for _, d := range listens {
		if len(d.args) < 2 || !slices.Contains(d.args[1:], "ssl") {
			return errors.New("every HTTPS listener must use TLS")
		}
		addr := d.args[0]
		if !strings.Contains(addr, ":") {
			addr = "0.0.0.0:" + addr
		}
		host, port, e := net.SplitHostPort(addr)
		if e != nil || port != strconv.Itoa(s.Port) {
			return errors.New("each HTTPS listener must match the original origin port")
		}
		ip, e := netip.ParseAddr(host)
		if e != nil || !ip.Is4() {
			return errors.New("expected an explicit IPv4 HTTPS listener")
		}
		if host != "127.0.0.1" && !(len(listens) == 1 && host == "0.0.0.0") && !assignedIPv4(ip) {
			return errors.New("HTTPS address is not assigned to a local interface")
		}
		hosts = append(hosts, host)
	}
	s.Listen, s.SecondListen = hosts[0], ""
	if len(hosts) == 2 {
		if hosts[1] == "127.0.0.1" {
			hosts[0], hosts[1] = hosts[1], hosts[0]
		}
		if hosts[0] != "127.0.0.1" || hosts[0] == hosts[1] {
			return errors.New("require one loopback and one distinct local LAN binding")
		}
		if ip, e := netip.ParseAddr(s.Host); e == nil && ip.String() != hosts[1] {
			return errors.New("HTTPS source IP differs from LAN binding")
		}
		s.Listen, s.SecondListen = hosts[0], hosts[1]
	}
	return nil
}

func (s *site) scan() error {
	raw, e := os.ReadFile(s.Conf)
	if e != nil {
		return e
	}
	http, server, e := readSite(string(raw))
	if e != nil {
		return e
	}
	if server.inherit("root", http).value("root") != s.Root {
		return errors.New("expected one shared custom-frontend root")
	}
	s.Cert = server.inherit("ssl_certificate", http).value("ssl_certificate")
	s.Key = server.inherit("ssl_certificate_key", http).value("ssl_certificate_key")
	for _, p := range []*string{&s.Cert, &s.Key} {
		if !filepath.IsAbs(*p) {
			*p = filepath.Join(s.Prefix, *p)
		}
		if *p == s.Prefix || !safePath(*p) || under(s.Root, *p) {
			return errors.New("unrecognized certificate location")
		}
	}
	if s.PushPort == 0 || s.parseOrigin() != nil {
		return errors.New("invalid sender origin or backend port")
	}
	if e = s.scanBindings(server.all("listen")); e != nil {
		return e
	}
	text := regexp.MustCompile(`(?m)#.*$`).ReplaceAllString(string(raw), "")
	for _, pattern := range []string{`\$(http_)?host\b`, `\$http_origin\b`, `\bclient_max_body_size\s`, `\b(geo|allow)\s`} {
		if !regexp.MustCompile(pattern).MatchString(text) {
			return errors.New("unrecognized Host, origin, request limit or network policy")
		}
	}
	return s.scanRoutes(http, server)
}

// Recognize the existing site’s fixed location, including its nested group.
// Do not evaluate arbitrary PCRE or infer a match from example URLs.
const mergedT3Location = `^/(api|oauth|\.well-known|ws|mcp|vendor/serve-(sim|emu))(/|$)`

// nginx inherits the whole proxy_set_header list only when there are no
// local entries. Empty Authorization is distinct from an absent directive.
func (b block) header(name string) string {
	result := "<absent>"
	for _, d := range b.all("proxy_set_header") {
		if len(d.args) == 2 && strings.EqualFold(d.args[0], name) {
			if result != "<absent>" {
				return "<duplicate>"
			}
			result = d.args[1]
		}
	}
	return result
}

func upgradeHeaders(http, headers block) bool {
	if headers.header("Upgrade") != "$http_upgrade" {
		return false
	}
	connection := headers.header("Connection")
	if strings.EqualFold(connection, "upgrade") {
		return true
	}
	for _, m := range http.all("map") {
		if slices.Equal(m.args, []string{"$http_upgrade", connection}) && strings.EqualFold(m.body.value("default"), "upgrade") {
			return true
		}
	}
	return false
}

func (s site) scanRoutes(http, server block) error {
	pushUpstream := "http://" + portAddr(s.PushPort)
	upstream := "http://" + portAddr(s.ServerPort)
	const paired = "/_paired_browser_check"
	authorized := server.inherit("auth_request", http)
	common := server.inherit("proxy_set_header", http)
	var push, check, combined, api, discovery, ws, worker bool
	for _, loc := range server.all("location") {
		if len(loc.args) < 1 || len(loc.args) > 2 || len(loc.body.all("location")) > 0 {
			return errors.New("unrecognized or nested location")
		}
		path := loc.args[len(loc.args)-1]
		mod := ""
		if len(loc.args) == 2 {
			mod = loc.args[0]
		}
		prefix := mod == "" || mod == "^~"
		b := loc.body
		if path == "/notification-sw.js" && (prefix || mod == "=") {
			worker = true
		}
		if len(b.all("proxy_pass")) == 0 {
			continue
		}
		target := b.value("proxy_pass")
		headers := b.inherit("proxy_set_header", common)
		if path == paired && (mod == "=" || mod == "") {
			if check || len(b.all("internal")) != 1 || target != pushUpstream+"/_t3-push/status" || headers.header("Cookie") != "$http_cookie" {
				return errors.New("unrecognized internal pairing check or status upstream")
			}
			check = true
			continue
		}
		if b.inherit("auth_request", authorized).value("auth_request") != paired {
			return errors.New("missing pairing protection on user proxy")
		}
		if path == "/_t3-push/" && prefix {
			if push || target != pushUpstream || headers.header("Authorization") != "" || headers.header("Cookie") != "$http_cookie" || headers.header("Origin") != "$http_origin" {
				return errors.New("unexpected push proxy or credential handling")
			}
			push = true
			continue
		}
		if target != upstream {
			return errors.New("unexpected desktop upstream, compare sender runtime and nginx.conf")
		}
		switch {
		case mod == "~" && path == mergedT3Location && !combined:
			combined = true
		case prefix && path == "/api/":
			api = true
		case prefix && path == "/.well-known/":
			discovery = true
		case (mod == "=" && path == "/ws") || (prefix && path == "/ws/"):
			ws = true
		case prefix && (path == "/oauth/" || path == "/mcp/"), mod == "=" && path == "/mcp":
			continue
		default:
			return errors.New("unknown proxy location, check literal T3 prefixes and segment boundaries")
		}
		if mod == "~" || path == "/ws" || path == "/ws/" {
			version := b.inherit("proxy_http_version", server.inherit("proxy_http_version", http)).value("proxy_http_version")
			if version == "1.0" || !upgradeHeaders(http, headers) {
				return errors.New("check WebSocket HTTP version, Upgrade and Connection on T3 route")
			}
		}
	}
	if !check || !push || !worker || !(combined || (api && discovery && ws)) {
		return errors.New("missing internal pairing, Web Push, Worker or T3 routes")
	}
	return nil
}
