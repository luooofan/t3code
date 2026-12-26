package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const repo = "luooofan/t3code"
const updaterTag = "frontend-updater"

type releases struct{ api, downloads string }

const releaseAPI = "https://api.github.com/repos/" + repo + "/releases/tags/"

var github = releases{releaseAPI, "https://github.com/" + repo + "/releases/download/"}
var client = &http.Client{
	Timeout: 12 * time.Minute,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// Never forward credentials, even to GitHub subdomains or signed asset URLs.
		req.Header.Del("Authorization")
		if len(via) >= 10 {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

func ghExecutable() string {
	if path, err := exec.LookPath("gh"); err == nil && filepath.IsAbs(path) {
		return path
	}
	// LaunchAgents and systemd user timers often have a minimal PATH.
	var paths []string
	switch runtime.GOOS {
	case "darwin":
		paths = []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"}
	case "linux":
		paths = []string{"/usr/bin/gh", "/usr/local/bin/gh", "/home/linuxbrew/.linuxbrew/bin/gh"}
	case "windows":
		paths = []string{filepath.Join(os.Getenv("ProgramFiles"), "GitHub CLI", "gh.exe")}
	}
	for _, path := range paths {
		if filepath.IsAbs(path) {
			if _, err := exec.LookPath(path); err == nil {
				return path
			}
		}
	}
	return ""
}

func readToken(gh string) string {
	if gh == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, gh, "auth", "token", "--hostname", "github.com")
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	out, err := cmd.Output()
	token := strings.TrimSpace(string(out))
	if err != nil || strings.ContainsAny(token, " \r\n\t") {
		return ""
	}
	return token
}

var githubToken = sync.OnceValue(func() string { return readToken(ghExecutable()) })

func get(url string) (io.ReadCloser, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(url, releaseAPI) {
		if token := githubToken(); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && req.Header.Get("Authorization") != "" {
		resp.Body.Close()
		req.Header.Del("Authorization")
		resp, err = client.Do(req)
		if err != nil {
			return nil, err
		}
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: HTTP %d (will retry at next check)", url, resp.StatusCode)
	}
	return resp.Body, nil
}

type asset struct {
	Name, Digest string
	Size         int64
}

// Read metadata by exact tag. GitHub computes the digest when the asset is uploaded.
func (r releases) lookup(tag, name string) (asset, error) {
	body, err := get(r.api + tag)
	if err != nil {
		return asset{}, err
	}
	defer body.Close()
	var release struct {
		Tag               string `json:"tag_name"`
		Draft, Prerelease bool
		Assets            []asset
	}
	if err = json.NewDecoder(io.LimitReader(body, 2<<20)).Decode(&release); err != nil {
		return asset{}, err
	}
	if release.Tag == tag && !release.Draft && (!release.Prerelease || tag == updaterTag) {
		for _, a := range release.Assets {
			if a.Name != name {
				continue
			}
			digest, ok := strings.CutPrefix(a.Digest, "sha256:")
			raw, err := hex.DecodeString(digest)
			if ok && err == nil && len(raw) == sha256.Size && a.Size > 0 && a.Size <= 512<<20 {
				return a, nil
			}
		}
	}
	return asset{}, fmt.Errorf("%s: missing or invalid %s / SHA-256", tag, name)
}

func sum(reader io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, reader)
	return fmt.Sprintf("sha256:%x", h.Sum(nil)), n, err
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash, _, err := sum(f)
	return hash, err
}

func (r releases) download(tag string, a asset, path string) error {
	// A same-tag re-upload can leave an old release redirect in a cache.
	body, err := get(r.downloads + tag + "/" + a.Name + "?sha256=" + strings.TrimPrefix(a.Digest, "sha256:"))
	if err != nil {
		return err
	}
	defer body.Close()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash, n, err := sum(io.TeeReader(io.LimitReader(body, a.Size+1), file))
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if hash != a.Digest || n != a.Size {
		return fmt.Errorf("%s: size or SHA-256 mismatch", a.Name)
	}
	return nil
}
