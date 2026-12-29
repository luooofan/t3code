package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"
)

type installOptions struct {
	Origin, Listen, Nginx, Node, CLI, Home, Contact, Cert, Key string
	ServerPort, PushPort                                       int
	Allow, Paired                                              []string
}

func (u updater) readOptions(path string) (site, error) {
	var o installOptions
	f, err := os.Open(path)
	if err != nil {
		return site{}, err
	}
	defer f.Close()
	js := json.NewDecoder(io.LimitReader(f, 65536))
	js.DisallowUnknownFields()
	if js.Decode(&o) != nil || js.Decode(&struct{}{}) != io.EOF {
		return site{}, errors.New("invalid local options, see lan.example.json")
	}
	base := filepath.Dir(u.dir)
	s := site{Origin: o.Origin, Listen: o.Listen, Nginx: o.Nginx, ServerPort: o.ServerPort, PushPort: o.PushPort, Node: o.Node, CLI: o.CLI, Home: o.Home, Contact: o.Contact, Allow: o.Allow, Paired: o.Paired, Root: u.live, Cert: o.Cert, Key: o.Key, Prefix: filepath.Join(base, "web-https"), State: filepath.Join(base, "web-push", "private")}
	s.Conf = filepath.Join(s.Prefix, "nginx.conf")
	if s.Home == "" {
		s.Home = base
	}
	if !safePath(s.Root) || !safePath(s.Prefix) || !safePath(s.Nginx) || !safePath(s.Home) {
		return s, errors.New("absolute executable and T3 home paths required")
	}
	if s.Cert == "" && s.Key == "" {
		s.Cert = filepath.Join(s.Prefix, "site.crt")
		s.Key = filepath.Join(s.Prefix, "site.key")
	} else if !safePath(s.Cert) || !safePath(s.Key) || under(s.Root, s.Key) || under(s.Prefix, s.Cert) || under(s.Prefix, s.Key) {
		return s, errors.New("provide existing external certificate and private key, or omit both")
	}
	if s.PushPort > 0 && (!safePath(s.CLI) || !safePath(s.Node) || s.Contact == "") {
		return s, errors.New("provide absolute Node, desktop CLI and VAPID contact for push")
	}
	if err = s.parseOrigin(); err != nil {
		return s, err
	}
	if _, err = s.render(); err != nil {
		return s, err
	}
	return s, nil
}

func (s site) initialize(u updater, a slot) error {
	if exists(filepath.Join(s.State, "config.json")) {
		_, err := s.summary(a)
		return err
	}
	mark := u.path("reader-issued")
	if exists(mark) {
		return errors.New("initialization interrupted, review local read sessions before retry; no second credential issued")
	}
	if err := writeAtomic(mark, []byte("pending")); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	issue := exec.CommandContext(ctx, s.CLI, "auth", "session", "issue", "--base-dir", s.Home, "--scope", "orchestration:read", "--scope", "access:read", "--label", "T3 Web Push reader", "--ttl", "90d", "--token-only")
	token, err := issue.Output()
	if err != nil || len(bytes.TrimSpace(token)) == 0 {
		return errors.New("issuing read-only session failed; check the desktop CLI")
	}
	defer clear(token)
	init := exec.CommandContext(ctx, s.Node, a.Main, "init", s.State)
	init.Env = append(os.Environ(), "T3_RUNTIME_FILE="+filepath.Join(s.Home, "userdata", "server-runtime.json"), "T3_PUSH_ORIGIN="+s.Origin, "T3_PUSH_PORT="+strconv.Itoa(s.PushPort), "T3_PUSH_CONTACT="+s.Contact)
	init.Stdin = bytes.NewReader(token)
	if init.Run() != nil {
		return errors.New("sender initialization failed, review issued credential locally")
	}
	return nil
}

func (u updater) installLAN(path string, apply bool) (result error) {
	s, e := u.readOptions(path)
	if e != nil {
		return e
	}
	if !isolated(s.Prefix) || !isolated(s.State) || !isolated(filepath.Join(u.home, ".t3", "web-push", "releases")) || !isolated(u.dir) || !privateDir(u.dir) {
		return errors.New("require private installation outside Git and symlinks")
	}
	if exists(u.path(managedFile)) {
		if apply && exists(u.path("install.ready")) {
			if e := u.recoverInstall(); e != nil {
				return e
			}
		}
		d, e := u.loadDeployment()
		if e != nil {
			return e
		}
		current := d.Site
		current.AgentHash = ""
		current.ConfHash = ""
		current.Template = ""
		current.ScheduleHash = ""
		if !reflect.DeepEqual(s, current) {
			return errors.New("existing management differs, review instead of reinitializing")
		}
		fmt.Println("Already installed, identity unchanged")
		return u.fingerprints(d)
	}
	pending := u.path("install.pending")
	if exists(u.agent(label)) {
		if e = u.knownSchedule(); e != nil {
			return e
		}
	}
	if exists(pending) {
		var started site
		if readJSON(pending, &started) != nil || !reflect.DeepEqual(started, s) {
			return errors.New("resume with the original options")
		}
	} else if exists(s.Prefix) || exists(s.State) || exists(u.agent(httpsLabel)) || exists(u.agent(pushLabel)) || exists(u.path("unmanaged.json")) {
		return errors.New("existing site or private state, use lan adopt; refusing initialization")
	}
	if exists(u.path("install.ready")) {
		fmt.Println("Interrupted first installation. Retry with the original options to recover only owned files.")
		if !apply {
			return nil
		}
		if e = u.recoverInstall(); e != nil {
			return e
		}
	}
	for _, name := range []string{pushLabel, httpsLabel} {
		if _, loaded := job(name); loaded {
			return errors.New("existing LaunchAgent detected, refusing duplicate registration")
		}
	}
	fmt.Printf("New local HTTPS on port %d, %d direct entries, %d gated entries. Trust unchanged.\n", s.Port, len(s.Allow), len(s.Paired))
	fmt.Println("Will manage", s.Conf, u.agent(httpsLabel))
	if s.PushPort != 0 {
		fmt.Println("One new scoped read session, local sender and private identity:", u.agent(pushLabel))
	}
	if _, e = command(s.Nginx, "-v"); e != nil {
		return e
	}
	if !s.backendUp() {
		return errOffline
	}
	if !available(s.localAddress()) || s.PushPort != 0 && !available(portAddr(s.PushPort)) {
		return errors.New("requested port already in use")
	}
	if s.PushPort != 0 {
		if _, e = command(s.Node, "--version"); e != nil {
			return e
		}
		if !strings.HasPrefix(s.Contact, "https://") && !strings.HasPrefix(s.Contact, "mailto:") {
			return errors.New("provide a VAPID HTTPS or mailto contact")
		}
		if _, e = exec.LookPath(s.CLI); e != nil {
			return errors.New("desktop CLI not executable")
		}
		var runtime struct{ Origin string }
		if readJSON(filepath.Join(s.Home, "userdata", "server-runtime.json"), &runtime) != nil || runtime.Origin != "http://"+portAddr(s.ServerPort) {
			return errors.New("check local desktop runtime and serverPort")
		}
	}
	if !under(s.Prefix, s.Cert) {
		if leaf, err := s.leaf(); err != nil || time.Now().After(leaf.NotAfter) {
			return errors.New("invalid external cert or host")
		}
	}
	if e = checkSpace(u.dir); e != nil {
		return e
	}
	d := deployment{Site: s}
	if e = u.baseline(&d); e != nil {
		return e
	}
	if !apply {
		return nil
	}

	version, e := u.detect()
	if e != nil {
		return e
	}
	next, swap, e := u.prepare(d, version, false)
	if e != nil {
		return e
	}
	if swap != "" {
		defer func() {
			if !exists(u.path("install.ready")) {
				if h, e := treeHash(swap); e == nil && h == next.WebTree {
					_ = os.RemoveAll(swap)
				}
			}
		}()
	}
	if !exists(pending) {
		if exists(s.Prefix) || exists(s.State) {
			return errors.New("site changed during preparation, rerun preview")
		}
		if e = saveJSON(pending, s); e != nil {
			return e
		}
	}
	if e = os.MkdirAll(filepath.Join(s.Prefix, "logs"), 0700); e != nil {
		return e
	}
	if !privateDir(s.Prefix) {
		return errors.New("require private user Nginx prefix")
	}
	if under(s.Prefix, s.Cert) && !exists(s.Cert) && !exists(s.Key) {
		if e = s.issue(false); e != nil {
			return e
		}
	}
	if cert, err := s.leaf(); err != nil || time.Now().Before(cert.NotBefore) || time.Now().After(cert.NotAfter) {
		return errors.New("invalid certificate dates or hostname")
	}
	config, e := s.render()
	if e != nil {
		return e
	}
	nginx := agentXML(httpsLabel, []string{s.Nginx, "-p", s.Prefix + "/", "-c", s.Conf})
	if e = os.MkdirAll(filepath.Dir(u.agent(httpsLabel)), 0700); e != nil {
		return e
	}
	writeNew := func(p string, b []byte) error {
		if exists(p) {
			if h, e := fileHash(p); e != nil || h != checksum(b) {
				return errors.New("local file differs, refusing overwrite")
			}
			return nil
		}
		return writeAtomic(p, b)
	}
	if e = writeNew(s.Conf, config); e != nil {
		return e
	}
	if e = s.checkNginx(s.Conf); e != nil {
		return e
	}
	if latest, e := u.detect(); e != nil || latest != version {
		return errors.New("desktop changed, retry")
	}
	if s.PushPort != 0 {
		if e = s.initialize(u, next); e != nil {
			return e
		}
	}
	s.ConfHash = checksum(config)
	s.Template = checksum([]byte(nginxTemplate))
	s.AgentHash = checksum([]byte(nginx))
	if exists(u.agent(httpsLabel)) || exists(u.agent(pushLabel)) {
		return errors.New("unrecognized job appeared, refusing overwrite")
	}
	before := d
	d.Site, d.Active = s, next
	if e = saveJSON(u.path("install.ready"), transaction{Before: before, After: d, Swap: swap}); e != nil {
		return e
	}
	defer func() { result = errors.Join(result, u.recoverInstall()) }()
	if swap != "" {
		if e = exchange(u.live, swap); e != nil {
			return e
		}
	}
	if s.PushPort != 0 {
		if e = writeNew(u.agent(pushLabel), []byte(next.PushPlist)); e != nil {
			return e
		}

		if e = u.start(pushLabel); e != nil {
			return e
		}
	}
	if e = writeNew(u.agent(httpsLabel), []byte(nginx)); e != nil {
		return e
	}

	if e = u.start(httpsLabel); e != nil {
		return e
	}
	if e = until(25*time.Second, func() bool { return u.probe(d) == nil }); e != nil {
		return e
	}
	if !exists(u.agent(label)) {
		if e = u.schedule(true); e != nil {
			return e
		}
	} else if e = u.start(label); e != nil {
		return e
	}
	d.Site.ScheduleHash, _ = fileHash(u.agent(label))
	if e = saveJSON(u.path(managedFile), d); e != nil {
		return e
	}
	return nil
}
func (s site) jobs() []string {
	if s.PushPort == 0 {
		return []string{httpsLabel}
	}
	return []string{httpsLabel, pushLabel}
}

func (u updater) adopt(apply bool) error {
	if exists(u.path(managedFile)) {
		d, e := u.loadDeployment()
		if e != nil {
			return e
		}
		fmt.Println("Already managed, no changes")
		return u.fingerprints(d)
	}
	fmt.Println("Adoption preview. Inspect login/hourly schedule and preserve the original settings.")
	for _, name := range []string{label, httpsLabel, pushLabel} {
		fmt.Println(u.agent(name))
	}
	d, e := u.discover()
	if e != nil {
		return e
	}
	fmt.Println("Shared frontend:", u.live, "management record:", u.path(managedFile))
	fmt.Println("Keep exact HTTPS configuration, certificate, access policy, and serve state:", d.Site.Conf)
	fmt.Println("Manage shared frontend and sender executable. No changes to credentials, bindings, or running jobs.")
	u.lanStatus(d)
	if !apply {
		return nil
	}
	if e = u.preflight(d); e != nil {
		return e
	}
	if e = saveJSON(u.path(managedFile), d); e != nil {
		return e
	}
	return nil
}

func (u updater) manageJobs(d deployment, op string) error {
	if e := u.fingerprints(d); e != nil {
		return e
	}
	jobs := d.Site.jobs()
	if op == "start" {
		if e := d.Site.checkNginx(d.Site.Conf); e != nil {
			return e
		}
		for i := len(jobs) - 1; i >= 0; i-- {
			name := jobs[i]
			if _, e := command("/bin/launchctl", "enable", domain()+"/"+name); e != nil {
				return e
			}
			if e := u.start(name); e != nil {
				return e
			}
		}
		d.Stopped = false
	} else {
		for _, name := range jobs {
			if _, e := command("/bin/launchctl", "disable", domain()+"/"+name); e != nil {
				return e
			}
			if e := stop(name); e != nil {
				return e
			}
		}
		d.Stopped = true
	}
	if e := saveJSON(u.path(managedFile), d); e != nil {
		return e
	}
	if op == "uninstall" {
		for _, name := range jobs {
			if err := os.Rename(u.agent(name), u.path(name+".plist.retained")); err != nil {
				return err
			}
		}
		return os.Rename(u.path(managedFile), u.path("unmanaged.json"))
	}
	return nil
}

func (u updater) templateChange(d deployment, op string, apply bool) (err error) {
	s := d.Site
	if err = u.fingerprints(d); err != nil {
		return err
	}
	if s.Adopted {
		return errors.New("custom site preserved; renew via the original CA and run lan reload")
	}
	if d.Stopped {
		return errors.New("start site first")
	}
	raw, err := s.render()
	if err != nil {
		return err
	}
	if op == "template" {
		if checksum(raw) == s.ConfHash {
			fmt.Println("HTTPS template unchanged")
			return nil
		}
		fmt.Println("Review template diff. Local addresses, networks, paths and ports remain fixed.")
		old, _ := os.ReadFile(s.Conf)
		before, after := strings.Split(string(old), "\n"), strings.Split(string(raw), "\n")
		for len(before) > 0 && len(after) > 0 && before[0] == after[0] {
			before, after = before[1:], after[1:]
		}
		for len(before) > 0 && len(after) > 0 && before[len(before)-1] == after[len(after)-1] {
			before, after = before[:len(before)-1], after[:len(after)-1]
		}
		for _, line := range before {
			fmt.Println("-", s.redact(line))
		}
		for _, line := range after {
			fmt.Println("+", s.redact(line))
		}
	} else {
		if !under(s.Prefix, s.Cert) {
			return errors.New("renew the external certificate with its original CA")
		}
		fmt.Println("Renew leaf only, preserving local CA and origin")
	}
	if !apply {
		return nil
	}
	pending := siteChange{Old: map[string][]byte{}, New: map[string]string{}}
	changes := map[string][]byte{s.Conf: raw}
	if op == "renew" {
		cert, key, e := s.newLeaf()
		if e != nil {
			return e
		}
		changes = map[string][]byte{s.Cert: cert, s.Key: key}
	} else {
		candidate, e := os.CreateTemp(s.Prefix, "candidate-")
		if e != nil {
			return e
		}
		defer os.Remove(candidate.Name())
		_, e = candidate.Write(raw)
		if e = errors.Join(e, candidate.Close()); e != nil {
			return e
		}
		if e = s.checkNginx(candidate.Name()); e != nil {
			return e
		}
		d.Site.ConfHash = checksum(raw)
		d.Site.Template = checksum([]byte(nginxTemplate))
	}
	for file, b := range changes {
		orig, e := os.ReadFile(file)
		if e != nil {
			return e
		}
		pending.Old[file] = orig
		pending.New[file] = checksum(b)
	}
	d.ChangeID = checksum(changes[s.Conf])
	if op == "renew" {
		d.ChangeID = checksum(changes[s.Cert])
	}
	pending.ID = d.ChangeID
	if err = saveJSON(u.path("site.pending"), pending); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, u.recoverConfig()) }()
	for file, b := range changes {
		if err = writeAtomic(file, b); err != nil {
			return err
		}
	}
	if err = s.reload(); err != nil {
		return err
	}
	if err = until(10*time.Second, func() bool { return s.webProbe() == nil }); err != nil {
		return err
	}
	return saveJSON(u.path(managedFile), d)
}
func (s site) redact(line string) string {
	for _, v := range append([]string{s.Cert, s.Key, s.Root, s.Origin, s.Authority, s.Host, s.Listen}, append(s.Allow, s.Paired...)...) {
		if v != "" {
			line = strings.ReplaceAll(line, v, "<local>")
		}
	}
	return line
}

func (u updater) lan(args []string) error {
	usage := errors.New("lan adopt | install OPTIONS.json | template | renew | reload | stop | start | uninstall [--apply]")
	if len(args) == 0 {
		return usage
	}
	apply := args[len(args)-1] == "--apply"
	if apply {
		args = args[:len(args)-1]
	}
	if len(args) == 0 {
		return usage
	}
	op := args[0]
	if op == "install" && len(args) == 2 {
		return u.installLAN(args[1], apply)
	}
	if len(args) != 1 {
		return usage
	}
	if op == "adopt" {
		return u.adopt(apply)
	}
	d, e := u.loadDeployment()
	if e != nil {
		return e
	}
	switch op {
	case "template", "renew":
		return u.templateChange(d, op, apply)
	case "start", "stop", "uninstall", "reload":
		if !apply {
			fmt.Println("Plan for managed user LAN jobs:", op, "; preserve configuration and private data")
			return u.fingerprints(d)
		}
		if op == "reload" {
			if e = u.fingerprints(d); e != nil {
				return e
			}
			return d.Site.reload()
		}
		return u.manageJobs(d, op)
	}
	return usage
}

// A certificate pair spans two renames. Store the protected originals before
// either rename and refuse to replace a file edited by someone else meanwhile.
type siteChange struct {
	ID  string
	Old map[string][]byte
	New map[string]string
}

func (u updater) recoverConfig() error {
	path := u.path("site.pending")
	if !exists(path) {
		return nil
	}
	d, e := u.loadDeployment()
	if e != nil {
		return e
	}
	var tx siteChange
	if e = readJSON(path, &tx); e != nil {
		return e
	}
	if tx.ID == d.ChangeID {
		return removeFile(path)
	}
	s := d.Site
	for file, old := range tx.Old {
		if file != s.Cert && file != s.Key && file != s.Conf {
			return errors.New("unexpected site recovery path")
		}
		h, e := fileHash(file)
		if e != nil || h != checksum(old) && h != tx.New[file] {
			return errors.New("site changed during recovery; review locally")
		}
	}
	for file, b := range tx.Old {
		if e = writeAtomic(file, b); e != nil {
			return e
		}
	}
	if e = s.reload(); e != nil {
		return e
	}
	return removeFile(path)
}

// On first installation no previous launchd jobs belong to us. Only remove
// jobs created by this exact attempt. Keep all credentials for the retry.
func (u updater) recoverInstall() error {
	path := u.path("install.ready")
	if !exists(path) {
		return nil
	}
	var tx transaction
	if e := readJSON(path, &tx); e != nil {
		return e
	}
	if exists(u.path(managedFile)) {
		d, e := u.loadDeployment()
		if e != nil || d.Active != tx.After.Active {
			return errors.New("review interrupted enrollment")
		}
		// The first LAN install replaces a standalone frontend. There is no
		// previous managed pair yet, but this is still the previous web build.
		if tx.Swap != "" {
			r, err := u.inventory(d)
			if err != nil {
				return err
			}
			r.Web = tx.Swap
			r.Trees[tx.Swap] = tx.Before.Active.WebTree
			if err := saveJSON(u.path(retentionFile), r); err != nil {
				return err
			}
		}
		if e = removeFile(u.path("install.pending")); e != nil {
			return e
		}
	} else {
		s := tx.After.Site
		for _, name := range s.jobs() {
			file := u.agent(name)
			if !exists(file) {
				continue
			}
			want := s.AgentHash
			if name == pushLabel {
				want = checksum([]byte(tx.After.Active.PushPlist))
			}
			if actual, e := fileHash(file); e != nil || actual != want {
				return errors.New("local job edited; refusing to remove")
			}
			if e := stop(name); e != nil {
				return e
			}
			if e := removeFile(file); e != nil {
				return e
			}
		}
		if e := u.exchangeWeb(tx, tx.After, tx.Before); e != nil {
			return e
		}
	}
	return removeFile(path)
}
