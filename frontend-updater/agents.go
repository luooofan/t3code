package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const pushLabel = "local.t3code.web-push"
const httpsLabel = "com.luooofan.t3-web-https"

var errOffline = errors.New("desktop Server unavailable, keeping current listener for reconnect")

// Only non-sensitive summaries may leave this boundary. launchctl and plutil
// can include environment variables and private paths even in error messages.
var command = func(bin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	data, err := cmd.Output()
	if err != nil {
		return nil, errors.New("local dependency or user service check failed: " + filepath.Base(bin))
	}
	return data, nil
}

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }
func (u updater) agent(name string) string {
	return filepath.Join(u.home, "Library", "LaunchAgents", name+".plist")
}
func escape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
func agentXML(label string, args []string) string {
	var xml strings.Builder
	fmt.Fprintf(&xml, `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>Label</key><string>%s</string>
<key>ProgramArguments</key><array>`, label)
	for _, a := range args {
		fmt.Fprintf(&xml, "<string>%s</string>", escape(a))
	}
	xml.WriteString(`</array><key>RunAtLoad</key><true/><key>KeepAlive</key><true/><key>ThrottleInterval</key><integer>15</integer></dict></plist>`)
	return xml.String()
}
func (s site) senderPlist(old slot, main string) (string, error) {
	if old.Main == "" {
		return agentXML(pushLabel, []string{s.Node, main, "serve", s.State}), nil
	}
	from := "<string>" + escape(old.Main) + "</string>"
	if strings.Count(old.PushPlist, from) != 1 {
		return "", errors.New("unrecognized ProgramArguments, refusing to rewrite agent")
	}
	return strings.Replace(old.PushPlist, from, "<string>"+escape(main)+"</string>", 1), nil
}

func (u updater) agentArgs(name string) ([]string, error) {
	data, e := command("/usr/bin/plutil", "-convert", "json", "-o", "-", u.agent(name))
	var p struct {
		Label, Program       string
		ProgramArguments     []string
		RunAtLoad            json.RawMessage
		StartInterval        int
		KeepAlive            json.RawMessage
		EnvironmentVariables map[string]string
		Disabled             bool
	}
	if e != nil || json.Unmarshal(data, &p) != nil {
		return nil, errors.New("cannot read " + name + " LaunchAgent")
	}
	// KeepAlive=true implies launch on load, but only the dedicated HTTPS
	// job may omit the key. Never reinterpret an explicit false or null.
	onLoad := string(p.RunAtLoad) == "true" || (name == httpsLabel && p.RunAtLoad == nil && string(p.KeepAlive) == "true")
	keptAlive := string(p.KeepAlive) == "true" || bytes.HasPrefix(p.KeepAlive, []byte("{"))
	if p.Label != name || len(p.ProgramArguments) == 0 ||
		!filepath.IsAbs(p.ProgramArguments[0]) || p.Disabled || !onLoad || p.Program != "" && p.Program != p.ProgramArguments[0] ||
		name == label && p.StartInterval != 3600 || name != label && !keptAlive || name == pushLabel && len(p.EnvironmentVariables) > 0 {
		return nil, errors.New("unrecognized " + name + " LaunchAgent, compare local arguments, schedule and permissions")
	}
	return p.ProgramArguments, nil
}
func job(name string) (string, bool) {
	data, e := command("/bin/launchctl", "print", domain()+"/"+name)
	if e != nil {
		return "", false
	}
	match := regexp.MustCompile(`(?m)^\s*pid = ([0-9]+)\s*$`).FindSubmatch(data)
	if match == nil {
		return "", true
	}
	return string(match[1]), true
}
func (u updater) start(name string) error {
	if _, ok := job(name); ok {
		return nil
	}
	_, e := command("/bin/launchctl", "bootstrap", domain(), u.agent(name))
	return e
}
func stop(name string) error {
	if _, ok := job(name); !ok {
		return nil
	}
	if _, e := command("/bin/launchctl", "bootout", domain()+"/"+name); e != nil {
		return e
	}
	return until(10*time.Second, func() bool { _, ok := job(name); return !ok })
}
func until(limit time.Duration, ok func() bool) error {
	deadline := time.Now().Add(limit)
	for !ok() {
		if time.Now().After(deadline) {
			return errors.New("timed out waiting for user service")
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil
}
func listener(name, expect string, addresses ...string) bool {
	pid, ok := job(name)
	if !ok || pid == "" {
		return false
	}
	p, e := command("/bin/ps", "-ww", "-p", pid, "-o", "command=")
	if e != nil || !strings.Contains(string(p), expect) {
		return false
	}
	// Check the complete set of listening sockets owned by this job. A
	// wildcard or an additional port must not satisfy an explicit binding.
	out, e := command("/usr/sbin/lsof", "-nP", "-a", "-p", pid, "-iTCP", "-sTCP:LISTEN", "-Fn")
	if e != nil || len(addresses) == 0 {
		return false
	}
	pending := map[string]bool{}
	for _, addr := range addresses {
		pending[addr] = true
	}
	for _, line := range strings.Split(string(out), "\n") {
		addr, ok := strings.CutPrefix(line, "n")
		if !ok {
			continue
		}
		if !pending[addr] {
			return false
		}
		delete(pending, addr)
	}
	return len(pending) == 0
}
func (s site) running(a slot) bool {
	return listener(pushLabel, a.Main+" serve "+s.State, portAddr(s.PushPort))
}
func available(address string) bool {
	l, e := net.Listen("tcp", address)
	if e != nil {
		return false
	}
	l.Close()
	return true
}
func portAddr(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }
func health(port int) bool {
	cl := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: noRedirect}
	resp, e := cl.Get("http://" + portAddr(port) + "/health")
	if e != nil {
		return false
	}
	defer resp.Body.Close()
	var h struct{ Ready bool }
	return resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&h) == nil && h.Ready
}
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
func checkCode(node, dir string) error {
	// Exercise the actual installed dependency graph without contacting a gateway.
	const check = `import fs from "node:fs";import {pathToFileURL} from "node:url";
 const dir=process.argv[1];const [major,minor]=process.versions.node.split(".").map(Number);
 if(major<22||(major===22&&minor<15)||!globalThis.WebSocket)process.exit(1);
 for(const [k,v] of Object.entries(JSON.parse(fs.readFileSync(dir+"/package-lock.json")).packages)){
 if(!k.startsWith("node_modules/") && k!=="")process.exit(1);
 if(JSON.parse(fs.readFileSync(dir+"/"+k+"/package.json")).version!==v.version)process.exit(1);
 }
 for(const file of ["api","delivery","storage","source"])await import(pathToFileURL(dir+"/"+file+".mjs"));`
	if _, e := command(node, "--input-type=module", "-e", check, dir); e != nil {
		return errors.New("require Node >=22.15 and all locked production modules")
	}
	_, e := command(node, "--check", filepath.Join(dir, "main.mjs"))
	return e
}

// Keep config, keys and decrypted subscriptions in the sender process. Only
// a count and reader lifetime are returned to diagnostics.
type summary struct{ Count int }

func (s site) summary(a slot) (summary, error) {
	var r summary
	const code = `import {pathToFileURL} from "node:url";
 const {loadState}=await import(pathToFileURL(process.argv[1]));
 const {subscriptions,config}=loadState(process.argv[2]);
 if(config.origin!==process.argv[3]||config.port!==Number(process.argv[4]))process.exit(1);
 console.log(JSON.stringify({count:subscriptions.size}));`
	data, e := command(s.Node, "--input-type=module", "-e", code, filepath.Join(filepath.Dir(a.Main), "storage.mjs"), s.State, s.Origin, strconv.Itoa(s.PushPort))
	if e != nil || json.Unmarshal(data, &r) != nil {
		return r, errors.New("cannot read protected push state or origin/port mismatch")
	}
	return r, nil
}
func (s site) readerExpiry() string {
	// Credentials are read only inside Node and sent only to the loopback Server.
	const code = `import fs from "node:fs";
 const c=JSON.parse(fs.readFileSync(process.argv[1]+"/config.json"));
 const origin=c.runtime?JSON.parse(fs.readFileSync(c.runtime)).origin:c.server;
 const u=new URL(origin);if(!["127.0.0.1","[::1]","localhost"].includes(u.hostname)||origin!==u.origin)process.exit(1);
 const r=await fetch(origin+"/api/auth/session",{headers:{authorization:"Bearer "+c.token},redirect:"error",signal:AbortSignal.timeout(2500)});
 const s=await r.json();if(!s.authenticated)process.exit(1);console.log(new Date(s.expiresAt).toISOString());`
	data, e := command(s.Node, "--input-type=module", "-e", code, s.State)
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(data)))
	if e != nil || err != nil {
		return "unknown (check Server and read session)"
	}
	return validity(t, 14)
}
func validity(t time.Time, days int) string {
	label := t.Format("2006-01-02")
	if time.Until(t) < time.Duration(days)*24*time.Hour {
		label += " WARNING: renewal due"
	}
	return label
}
func (s site) backup(from, to slot) (string, error) {
	parent := s.backupsDir()
	if e := os.MkdirAll(parent, 0700); e != nil {
		return "", e
	}
	if !privateDir(parent) || !isolated(parent) || under(parent, s.State) {
		return "", errors.New("unsafe private backup directory")
	}
	dest, e := os.MkdirTemp(parent, ".partial-")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(dest)
	e = filepath.WalkDir(s.State, func(p string, d os.DirEntry, e error) error {
		if e != nil || p == s.State {
			return e
		}
		rel, _ := filepath.Rel(s.State, p)
		path := filepath.Join(dest, rel)
		if d.IsDir() {
			return os.Mkdir(path, 0700)
		}
		if !d.Type().IsRegular() {
			return errors.New("unexpected link in protected state")
		}
		if e := copyFile(p, path); e != nil {
			return e
		}
		return os.Chmod(path, 0600)
	})
	if e != nil {
		return "", errors.New("private backup failed")
	}
	before, e := s.summary(from)
	if e != nil {
		return "", e
	}
	after, e := s.summary(to)
	if e != nil || before.Count != after.Count {
		return "", errors.New("subscription count changed during offline validation")
	}
	for _, name := range []string{"config.json", "subscriptions.bin"} {
		original := filepath.Join(s.State, name)
		if !exists(original) {
			continue
		}
		a, e := fileHash(original)
		b, f := fileHash(filepath.Join(dest, name))
		if e != nil || f != nil || a != b {
			return "", errors.New("protected state changed during offline validation")
		}
	}
	complete := filepath.Join(parent, s.backupPrefix()+strconv.FormatInt(time.Now().UnixNano(), 10))
	if exists(complete) || os.Rename(dest, complete) != nil {
		return "", errors.New("private backup commit failed")
	}
	return complete, nil
}
func privateDir(path string) bool {
	st, e := os.Lstat(path)
	return e == nil && st.IsDir() && st.Mode().Perm()&0077 == 0
}

func writable(p string) error {
	f, e := os.CreateTemp(p, ".write-check-")
	if e != nil {
		return e
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

func (u updater) validateTarget(t transaction) error {
	target := t.After.Active
	if t.Swap != "" {
		if h, e := treeHash(t.Swap); e != nil || h != target.WebTree || verify(t.Swap) != nil {
			return errors.New("invalid staged frontend")
		}
	}
	if target.Main != t.Before.Active.Main {
		if err := checkSpace(filepath.Dir(t.Before.Site.State)); err != nil {
			return err
		}
		if err := writable(filepath.Dir(u.agent(pushLabel))); err != nil {
			return err
		}
		if h, e := treeHash(filepath.Dir(target.Main)); e != nil || h != target.ServiceTree {
			return errors.New("invalid staged sender")
		}
		if err := checkCode(t.After.Site.Node, filepath.Dir(target.Main)); err != nil {
			return err
		}
		if _, err := t.After.Site.summary(target); err != nil {
			return err
		}
	}
	return u.preflight(t.Before)
}

// Quiesce the one registered process before backing up. A rollback never copies
// the backup over current state: valid revocations must survive even a crash.
func (u updater) applyPair(t transaction, recovering bool) error {
	from, to := t.Before, t.After
	if recovering {
		from, to = to, from
	}
	if recovering {
		if e := u.exchangeWeb(t, from, to); e != nil {
			return e
		}
	}
	s := to.Site
	changed := from.Active.Main != to.Active.Main
	if changed {
		path := u.agent(pushLabel)
		b, e := os.ReadFile(path)
		if e != nil || !bytes.Equal(b, []byte(from.Active.PushPlist)) && !bytes.Equal(b, []byte(to.Active.PushPlist)) {
			return errors.New("push plist edited, restore the registered version before retrying")
		}
		if string(b) != to.Active.PushPlist || !s.running(to.Active) {
			if err := stop(pushLabel); err != nil {
				return err
			}
			if err := until(10*time.Second, func() bool { return available(portAddr(s.PushPort)) }); err != nil {
				return err
			}
			if !recovering {
				if _, e := s.backup(from.Active, to.Active); e != nil {
					return e
				}
			}
			if err := writeAtomic(path, []byte(to.Active.PushPlist)); err != nil {
				return err
			}
			if err := u.start(pushLabel); err != nil {
				return err
			}
		}
	}
	if !recovering {
		if e := u.exchangeWeb(t, from, to); e != nil {
			return e
		}
	}
	if changed {
		if err := until(20*time.Second, func() bool { return s.running(to.Active) && health(s.PushPort) }); err != nil {
			if !s.backendUp() && recovering && s.running(to.Active) {
				return nil
			}
			return errors.New("sender startup or event stream readiness failed")
		}
	}
	return u.probe(to)
}

func (u updater) exchangeWeb(t transaction, from, to deployment) error {
	if t.Swap != "" {
		h, e := treeHash(u.live)
		if e != nil {
			return e
		}
		if h != to.Active.WebTree {
			if h != from.Active.WebTree {
				return errors.New("live frontend changed outside updater")
			}
			if other, e := treeHash(t.Swap); e != nil || other != to.Active.WebTree {
				return errors.New("unexpected recovery tree")
			}
			if e := exchange(u.live, t.Swap); e != nil {
				return e
			}
		}
	}
	return nil
}
