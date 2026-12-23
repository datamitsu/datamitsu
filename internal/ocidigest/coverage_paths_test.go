package ocidigest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSHA256Digest_Errors(t *testing.T) {
	good := "sha256:" + strings.Repeat("ab", 32)
	if _, err := parseSHA256Digest(good); err != nil {
		t.Fatalf("parseSHA256Digest(%q) = %v, want nil", good, err)
	}

	cases := map[string]string{
		"missing prefix": strings.Repeat("ab", 32),
		"wrong algo":     "sha512:" + strings.Repeat("ab", 32),
		"too short":      "sha256:abcd",
		"non-hex":        "sha256:" + strings.Repeat("zz", 32),
		"uppercase hex":  "sha256:" + strings.Repeat("AB", 32),
	}
	for name, dgst := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseSHA256Digest(dgst); err == nil {
				t.Errorf("parseSHA256Digest(%q) = nil, want error", dgst)
			}
		})
	}
}

func TestNewResolver_DefaultsFromEnv(t *testing.T) {
	r := NewResolver()
	if r == nil {
		t.Fatal("NewResolver returned nil")
	}
	if r.Registry() == "" {
		t.Error("Registry() is empty; expected a default registry host")
	}
	if r.scheme != "https" {
		t.Errorf("scheme = %q, want https", r.scheme)
	}
}

func TestResolver_Registry(t *testing.T) {
	r := NewResolverForHost("registry.example")
	if got := r.Registry(); got != "registry.example" {
		t.Errorf("Registry() = %q, want registry.example", got)
	}
}

func TestPullManifest_BadDigestInputRejected(t *testing.T) {
	r := newTestResolver("http://127.0.0.1:1", t.TempDir())
	if _, err := r.PullManifest(context.Background(), "owner/repo", "not-a-sha256-digest"); err == nil {
		t.Fatal("expected rejection of a malformed digest before any network call")
	}
}

func TestPullManifest_OversizeManifestRejected(t *testing.T) {
	body := make([]byte, manifestMaxBytes+1)
	for i := range body {
		body[i] = 'a'
	}
	digest := sha256Digest(body)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "4194305")
		w.Header().Set("Docker-Content-Digest", digest)
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	r := newTestResolver(srv.URL, t.TempDir())
	_, err := r.PullManifest(context.Background(), "owner/repo", digest)
	if err == nil {
		t.Fatal("expected oversize rejection, got nil")
	}
	if !strings.Contains(err.Error(), "byte limit") {
		t.Errorf("error %q should mention the byte limit", err)
	}
}

func TestPullManifest_ServerErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	r := newTestResolver(srv.URL, t.TempDir())
	_, err := r.PullManifest(context.Background(), "owner/repo", sha256Digest([]byte("x")))
	if err == nil {
		t.Fatal("expected error on a 5xx manifest status")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("error %q should carry the status code", err)
	}
}

func TestSaveCachedDigest_MkdirFailure(t *testing.T) {
	// Place a regular file where the cache directory's parent must be, so
	// MkdirAll cannot create the digest cache directory underneath it.
	base := t.TempDir()
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// path's directory is blocker/.oci-digests — MkdirAll fails since blocker is a file.
	path := filepath.Join(blocker, ".oci-digests", "key.json")
	err := saveCachedDigest(path, "ghcr.io", "owner/repo", "1.0.0", testDigest)
	if err == nil {
		t.Fatal("expected MkdirAll failure when the parent is a file")
	}
	if !strings.Contains(err.Error(), "cache directory") {
		t.Errorf("error %q should mention the cache directory", err)
	}
}
