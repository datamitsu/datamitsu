package ocidigest

import (
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
)

func TestPullManifestUnknownLength(t *testing.T) {
	const body = `{"schemaVersion":2,"layers":[]}`
	pin := sha256Digest([]byte(body))
	for _, encoding := range []string{"chunked", "gzip"} {
		t.Run(encoding, func(t *testing.T) {
			var heads atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
				w.Header().Set("Docker-Content-Digest", pin)
				if r.Method == http.MethodHead {
					heads.Add(1)
					w.Header().Set("Content-Length", strconv.Itoa(len(body)))
					return
				}
				if encoding == "gzip" {
					w.Header().Set("Content-Encoding", "gzip")
					gz := gzip.NewWriter(w)
					_, _ = gz.Write([]byte(body))
					_ = gz.Close()
					return
				}
				w.(http.Flusher).Flush()
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			resolver := newTestResolver(srv.URL, t.TempDir())
			got, err := resolver.PullManifest(t.Context(), "owner/repo", pin)
			if err != nil || string(got) != body {
				t.Fatalf("manifest = %q, err = %v", got, err)
			}
			if got := heads.Load(); got != 1 {
				t.Fatalf("expected one HEAD to resolve the unknown manifest size, got %d", got)
			}
		})
	}
}
