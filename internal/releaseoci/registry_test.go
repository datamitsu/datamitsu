package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datamitsu/datamitsu/internal/digest"
)

func TestRunRegistryManifestPublishProbeAndRead(t *testing.T) {
	const repositoryPath = "/v2/releases/tool"
	manifest := []byte("{ \"schemaVersion\": 2,\n \"mediaType\": \"application/vnd.oci.image.manifest.v1+json\", \"config\": {\"mediaType\":\"application/vnd.oci.image.config.v1+json\",\"digest\":\"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\",\"size\":0}, \"layers\": [] }\n")
	blob := []byte("local release blob\n")
	manifestDigest := digest.SHA256Of(manifest)
	blobDigest := digest.SHA256Of(blob)
	var uploadedManifest []byte
	var uploadedBlob []byte
	var manifestPresent bool

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead && r.URL.Path == repositoryPath+"/manifests/v1":
			if manifestPresent {
				w.Header().Set("Docker-Content-Digest", manifestDigest.String())
				w.WriteHeader(http.StatusOK)
			} else {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"errors":[{"code":"MANIFEST_UNKNOWN"}]}`)
			}
		case r.Method == http.MethodGet && r.URL.Path == repositoryPath+"/manifests/v1":
			if !manifestPresent {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"errors":[{"code":"MANIFEST_UNKNOWN"}]}`)
				return
			}
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			_, _ = w.Write(uploadedManifest)
		case r.Method == http.MethodPost && r.URL.Path == repositoryPath+"/blobs/uploads/":
			w.Header().Set("Location", "/upload/blob")
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodPut && r.URL.Path == "/upload/blob":
			uploadedBlob, _ = io.ReadAll(r.Body)
			w.Header().Set("Docker-Content-Digest", blobDigest.String())
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPut && r.URL.Path == repositoryPath+"/manifests/v1":
			uploadedManifest, _ = io.ReadAll(r.Body)
			manifestPresent = true
			w.Header().Set("Docker-Content-Digest", manifestDigest.String())
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPut && r.URL.Path == repositoryPath+"/manifests/denied":
			http.Error(w, "denied", http.StatusForbidden)
		default:
			t.Errorf("unexpected registry request: %s %s", r.Method, r.URL.String())
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := server.Client()
	originalClient := http.DefaultClient
	http.DefaultClient = client
	t.Cleanup(func() { http.DefaultClient = originalClient })
	registry := strings.TrimPrefix(server.URL, "https://")
	ref := registry + "/releases/tool:v1"

	out := captureRunStdout(t, func() error {
		return run(context.Background(), []string{"manifest", "probe", ref})
	})
	if out != "absent\n" {
		t.Fatalf("initial probe output = %q, want absent", out)
	}
	if got := captureRunStdout(t, func() error {
		return run(t.Context(), []string{"manifest", "get-if-present", ref})
	}); got != "" {
		t.Fatalf("optional absent manifest output = %q, want empty", got)
	}

	blobFile := filepath.Join(t.TempDir(), "blob")
	if err := os.WriteFile(blobFile, blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), []string{"blob", "push", registry + "/releases/tool", blobFile}); err != nil {
		t.Fatalf("blob push: %v", err)
	}
	if !bytes.Equal(uploadedBlob, blob) {
		t.Fatalf("uploaded blob = %q, want %q", uploadedBlob, blob)
	}
	if got := digest.SHA256Of(uploadedBlob); got != blobDigest {
		t.Fatalf("uploaded blob digest = %s, want %s", got, blobDigest)
	}

	manifestFile := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(manifestFile, manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"manifest", "put", registry + "/releases/tool:denied", manifestFile}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("manifest push rejection = %v, want HTTP 403", err)
	}
	out = captureRunStdout(t, func() error {
		return run(context.Background(), []string{"manifest", "put", ref, manifestFile})
	})
	wantDigest := manifestDigest.String() + "\n"
	if out != wantDigest {
		t.Fatalf("manifest publish output = %q, want %q", out, wantDigest)
	}
	if !bytes.Equal(uploadedManifest, manifest) {
		t.Fatalf("published manifest bytes changed:\n got %q\nwant %q", uploadedManifest, manifest)
	}
	if got := digest.SHA256Of(uploadedManifest); got != manifestDigest {
		t.Fatalf("published manifest digest = %s, want %s", got, manifestDigest)
	}

	out = captureRunStdout(t, func() error {
		return run(context.Background(), []string{"manifest", "probe", ref})
	})
	if out != wantDigest {
		t.Fatalf("present probe output = %q, want %q", out, wantDigest)
	}
	out = captureRunStdout(t, func() error {
		return run(context.Background(), []string{"manifest", "get", ref})
	})
	if out != string(manifest) {
		t.Fatalf("manifest read changed bytes:\n got %q\nwant %q", out, manifest)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("read manifest is not JSON: %v", err)
	}
	output, err := os.CreateTemp(t.TempDir(), "closed-output")
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = output
	defer func() { os.Stdout = stdout }()
	for _, args := range [][]string{{"manifest", "probe", ref}, {"image", "inspect", ref}, {"manifest", "put", ref, manifestFile}} {
		if err := run(t.Context(), args); !errors.Is(err, os.ErrClosed) {
			t.Errorf("run(%q) with closed stdout: got %v, want closed file error", args, err)
		}
	}
}

func TestManifestOutputReportsClosedFile(t *testing.T) {
	output, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	err = writeManifest(output, strings.NewReader(`{"schemaVersion":2}`))
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("write manifest to closed output: got %v, want closed file error", err)
	}
}

func captureRunStdout(t *testing.T, runFn func() error) string {
	t.Helper()
	oldStdout := os.Stdout
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = writeEnd
	runErr := runFn()
	if err := writeEnd.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdout = oldStdout
	data, err := io.ReadAll(readEnd)
	if err != nil {
		t.Fatal(err)
	}
	if err := readEnd.Close(); err != nil {
		t.Fatal(err)
	}
	if runErr != nil {
		t.Fatal(fmt.Errorf("run failed: %w", runErr))
	}
	return string(data)
}
