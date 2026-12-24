package ocidigest

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/datamitsu/datamitsu/internal/digest"

	"github.com/datamitsu/datamitsu/internal/httpretry"
	"github.com/datamitsu/datamitsu/internal/httpx"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
)

func sha256Digest(data []byte) string {
	sum := digest.SHA256Of(data)
	return "sha256:" + sum.Hex()
}

// setFastBlobRetries shrinks the shared backoff so retry tests run instantly.
func setFastBlobRetries(t *testing.T) {
	t.Helper()
	origBase, origMax := httpretry.RetryBase, httpretry.RetryMax
	httpretry.RetryBase, httpretry.RetryMax = time.Millisecond, time.Millisecond
	t.Cleanup(func() { httpretry.RetryBase, httpretry.RetryMax = origBase, origMax })
}

func TestPullManifest_VerifiesBody(t *testing.T) {
	body := []byte(`{"schemaVersion":2,"layers":[]}`)
	digest := sha256Digest(body)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	r := newTestResolver(srv.URL, t.TempDir())
	got, err := r.PullManifest(context.Background(), "owner/repo", digest)
	if err != nil {
		t.Fatalf("PullManifest: %v", err)
	}
	if string(got) != string(body) {
		t.Errorf("PullManifest body = %q, want %q", got, body)
	}
}

func TestPullManifest_BodyDigestMismatchIsFatal(t *testing.T) {
	body := []byte(`{"schemaVersion":2}`)
	otherDigest := sha256Digest([]byte("something else entirely"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Lie in the header too — the body hash is the only trusted input.
		w.Header().Set("Docker-Content-Digest", otherDigest)
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	r := newTestResolver(srv.URL, t.TempDir())
	_, err := r.PullManifest(context.Background(), "owner/repo", otherDigest)
	if err == nil {
		t.Fatal("expected digest mismatch error, got nil")
	}
	if !IsDigestMismatch(err) {
		t.Errorf("IsDigestMismatch(%v) = false, want true", err)
	}
}

func TestPullManifestRejectsConflictingRegistryDigest(t *testing.T) {
	body := []byte(`{"schemaVersion":2}`)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		w.Header().Set("Docker-Content-Digest", sha256Digest([]byte("different")))
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	r := newTestResolver(srv.URL, t.TempDir())
	_, err := r.PullManifest(t.Context(), "owner/repo", sha256Digest(body))
	if !IsDigestMismatch(err) || requests.Load() != 1 {
		t.Fatalf("expected permanent digest mismatch, got %v after %d requests", err, requests.Load())
	}
}

func TestPullBlobDoesNotRetryForbidden(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	r := newTestResolver(srv.URL, t.TempDir())
	_, err := r.PullBlob(t.Context(), "owner/repo", sha256Digest([]byte("x")), 1, 1024, "fixture", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "403") || requests.Load() != 1 {
		t.Fatalf("expected permanent HTTP 403, got %v after %d requests", err, requests.Load())
	}
}

func TestPullBlobRejectsFileAsDestination(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "not-a-directory")
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	r := newTestResolver("http://127.0.0.1:1", t.TempDir())
	_, err = r.PullBlob(t.Context(), "owner/repo", sha256Digest([]byte("x")), 1, 1024, "fixture", file.Name())
	if err == nil || !strings.Contains(err.Error(), "create blob temp directory") {
		t.Fatalf("expected destination error before download, got %v", err)
	}
}

func TestPullBlobRejectsOversizeBeforeNetwork(t *testing.T) {
	r := newTestResolver("http://127.0.0.1:1", t.TempDir())
	_, err := r.PullBlob(t.Context(), "owner/repo", sha256Digest([]byte("fixture")), 7, 6, "fixture", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "declared size 7 exceeds") {
		t.Fatalf("expected declared size rejection, got %v", err)
	}
}

func TestPullRejectsInvalidRepository(t *testing.T) {
	r := newTestResolver("http://127.0.0.1:1", t.TempDir())
	pin := sha256Digest([]byte("fixture"))
	if _, err := r.PullManifest(t.Context(), "invalid repository", pin); err == nil || !strings.Contains(err.Error(), "invalid reference") {
		t.Fatalf("expected invalid manifest repository error, got %v", err)
	}
	if _, err := r.PullBlob(t.Context(), "invalid repository", pin, 7, 1024, "fixture", t.TempDir()); err == nil || !strings.Contains(err.Error(), "invalid reference") {
		t.Fatalf("expected invalid blob repository error, got %v", err)
	}
}

func TestPullManifest_NotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	r := newTestResolver(srv.URL, t.TempDir())
	_, err := r.PullManifest(context.Background(), "owner/repo", sha256Digest([]byte("x")))
	if !errors.Is(err, ErrManifestNotFound) {
		t.Errorf("err = %v, want ErrManifestNotFound", err)
	}
}

func TestPullBlob_VerifiesDigestAndSize(t *testing.T) {
	blob := []byte("blob content here")
	digest := sha256Digest(blob)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(blob)
	}))
	defer srv.Close()

	r := newTestResolver(srv.URL, t.TempDir())
	path, err := r.PullBlob(context.Background(), "owner/repo", digest, int64(len(blob)), 1<<20, "test", t.TempDir())
	if err != nil {
		t.Fatalf("PullBlob: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pulled blob: %v", err)
	}
	if string(data) != string(blob) {
		t.Errorf("blob content = %q, want %q", data, blob)
	}
}

func TestPullBlob_DigestMismatchIsPermanentNoRetry(t *testing.T) {
	setFastBlobRetries(t)
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("tampered content"))
	}))
	defer srv.Close()

	wanted := sha256Digest([]byte("original content"))
	r := newTestResolver(srv.URL, t.TempDir())
	_, err := r.PullBlob(context.Background(), "owner/repo", wanted, int64(len("tampered content")), 1<<20, "test", t.TempDir())
	if err == nil {
		t.Fatal("expected digest mismatch error, got nil")
	}
	if !IsDigestMismatch(err) {
		t.Errorf("IsDigestMismatch(%v) = false, want true", err)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("server hits = %d, want 1 (no retry on digest mismatch)", got)
	}
}

func TestPullBlob_SizeMismatchIsPermanent(t *testing.T) {
	setFastBlobRetries(t)
	blob := []byte("content")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(blob)
	}))
	defer srv.Close()

	r := newTestResolver(srv.URL, t.TempDir())
	_, err := r.PullBlob(context.Background(), "owner/repo", sha256Digest(blob), int64(len(blob))+5, 1<<20, "test", t.TempDir())
	if err == nil {
		t.Fatal("expected size mismatch error, got nil")
	}
	if !IsDigestMismatch(err) {
		t.Errorf("IsDigestMismatch(%v) = false, want true", err)
	}
	if !strings.Contains(err.Error(), "expected") {
		t.Errorf("error %q should carry expected/got detail", err)
	}
}

func TestPullBlob_RetriesTransientFailures(t *testing.T) {
	setFastBlobRetries(t)
	blob := []byte("eventually served")
	digest := sha256Digest(blob)

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(blob)
	}))
	defer srv.Close()

	r := newTestResolver(srv.URL, t.TempDir())
	path, err := r.PullBlob(context.Background(), "owner/repo", digest, int64(len(blob)), 1<<20, "test", t.TempDir())
	if err != nil {
		t.Fatalf("PullBlob after retries: %v", err)
	}
	if got := hits.Load(); got != 3 {
		t.Errorf("server hits = %d, want 3", got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("pulled blob missing: %v", err)
	}
}

func TestAuthedGet_TokenIsCachedAcrossRequests(t *testing.T) {
	body := []byte(`{"schemaVersion":2,"layers":[]}`)
	digest := sha256Digest(body)

	var tokenHits atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		tokenHits.Add(1)
		_, _ = w.Write([]byte(`{"token":"cached-token"}`))
	})
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cached-token" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+r.Host+`/token",service="t"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(body)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	r := newTestResolver(srv.URL, t.TempDir())
	r.authCache = auth.NewCache()
	for range 3 {
		if _, err := r.PullManifest(context.Background(), "owner/repo", digest); err != nil {
			t.Fatalf("PullManifest: %v", err)
		}
	}
	if got := tokenHits.Load(); got != 1 {
		t.Errorf("token endpoint hits = %d, want 1 (token cached in process)", got)
	}
}

func TestPullBlob_OfflineRefused(t *testing.T) {
	t.Setenv("DATAMITSU_OFFLINE", "1")
	r := newTestResolver("http://127.0.0.1:1", t.TempDir())
	_, err := r.PullBlob(context.Background(), "owner/repo", sha256Digest([]byte("x")), 1, 1<<20, "test", t.TempDir())
	if err == nil {
		t.Fatal("expected offline error, got nil")
	}
	if !strings.Contains(err.Error(), "DATAMITSU_OFFLINE") {
		t.Errorf("error %q should mention DATAMITSU_OFFLINE", err)
	}
}

// TestPullBlob_SlowStreamSurvivesManifestDeadline pins the blob-client split:
// a download slower than the manifest client's end-to-end deadline must keep
// streaming (the old shared 30s client aborted any blob slower than
// size/30s mid-transfer, every time).
func TestPullBlob_SlowStreamSurvivesManifestDeadline(t *testing.T) {
	blob := bytes.Repeat([]byte("x"), 10*1024)
	digest := sha256Digest(blob)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(blob)))
		flusher := w.(http.Flusher)
		chunk := len(blob) / 10
		for i := 0; i < len(blob); i += chunk {
			_, _ = w.Write(blob[i:min(i+chunk, len(blob))])
			flusher.Flush()
			time.Sleep(100 * time.Millisecond)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	r := &Resolver{
		authCache: nil,
		token:     "",
		// Manifest client with a deadline far shorter than the ~1s stream.
		httpClient: httpx.NewHardenedClient(300 * time.Millisecond),
		blobClient: httpx.NewHardenedClient(0),
		registry:   u.Host,
		scheme:     u.Scheme,
		cacheDir:   t.TempDir(),
	}
	path, err := r.PullBlob(context.Background(), "owner/repo", digest, int64(len(blob)), 1<<20, "slow", t.TempDir())
	if err != nil {
		t.Fatalf("PullBlob over the manifest deadline: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("pulled blob missing: %v", err)
	}
}

// TestPullBlob_StallAbortsAndRetries pins the progress watchdog: a stream
// that stops delivering bytes is aborted (retryable) instead of hanging.
func TestPullBlob_StallAbortsAndRetries(t *testing.T) {
	setFastBlobRetries(t)
	origStall := httpx.DefaultStallWindow
	httpx.DefaultStallWindow = 150 * time.Millisecond
	t.Cleanup(func() { httpx.DefaultStallWindow = origStall })

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Length", "1048576")
		_, _ = w.Write([]byte("a few bytes then silence"))
		w.(http.Flusher).Flush()
		<-r.Context().Done() // stall until the watchdog cancels the attempt
	}))
	defer srv.Close()

	r := newTestResolver(srv.URL, t.TempDir())
	_, err := r.PullBlob(context.Background(), "owner/repo", sha256Digest([]byte("never arrives")), 1<<20, 1<<20, "stall", t.TempDir())
	if err == nil {
		t.Fatal("expected stall failure, got nil")
	}
	if !strings.Contains(err.Error(), "stalled: no data received") {
		t.Errorf("error %q should describe the stall", err)
	}
	if got := hits.Load(); got != int64(httpretry.DefaultMaxAttempts) {
		t.Errorf("attempts = %d, want %d (stall is retryable)", got, httpretry.DefaultMaxAttempts)
	}
}
