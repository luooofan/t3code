//go:build trial

package main

// The offline rehearsal binary is never built by the release workflow.
// Reuse normal release validation and staging without publishing, opening a
// local server or depending on a test channel or an installed GitHub client.
import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

var trialDigest string

type trialTransport struct{}

func init() {
	githubToken = func() string { return "" }
	client.Transport = trialTransport{}
}
func (trialTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	fail := errors.New("set T3_TRIAL_DIR to the complete, verified trial directory")
	root := os.Getenv("T3_TRIAL_DIR")
	if root == "" {
		home, e := os.UserHomeDir()
		if e != nil {
			return nil, fail
		}
		root = newUpdater(home).path("trial")
	}
	if !filepath.IsAbs(root) || !digestPattern.MatchString(trialDigest) {
		return nil, fail
	}
	raw, e := os.ReadFile(filepath.Join(root, manifestFile))
	var m releaseManifest
	if e != nil || checksum(raw) != trialDigest || json.Unmarshal(raw, &m) != nil {
		return nil, fail
	}
	tag := "v" + m.Version + "-custom"
	var body io.ReadCloser
	path := req.URL.Path
	if strings.HasSuffix(path, "/releases/tags/"+tag) {
		a := append(m.Assets, asset{manifestFile, trialDigest, int64(len(raw))})
		info, _ := json.Marshal(map[string]any{"tag_name": tag, "assets": a, "body": "Built from `" + m.Commit + "`\nDeployment " + trialDigest})
		body = io.NopCloser(bytes.NewReader(info))
	} else {
		name := filepath.Base(path)
		if !strings.HasSuffix(path, "/releases/download/"+tag+"/"+name) || name != webFile && name != pushFile && name != manifestFile {
			return nil, fail
		}
		f, err := os.Open(filepath.Join(root, name))
		if err != nil {
			return nil, fail
		}
		body = f
	}
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: body, Request: req}, nil
}
