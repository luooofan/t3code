package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const repo = "luooofan/t3code"
const updaterTag = "frontend-updater"

type releases struct{ api, downloads string }

var github = releases{"https://api.github.com/repos/" + repo + "/releases/tags/", "https://github.com/" + repo + "/releases/download/"}
var client = &http.Client{Timeout: 12 * time.Minute}

func get(url string) (io.ReadCloser, error) {
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s (will retry at next check)", url, resp.Status)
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
