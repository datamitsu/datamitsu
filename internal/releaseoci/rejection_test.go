package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content/oci"
)

func TestRunRejectsInvalidRegistryReferences(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "manifest probe", args: []string{"manifest", "probe", "not a reference"}},
		{name: "manifest get", args: []string{"manifest", "get", "not a reference"}},
		{name: "manifest put", args: []string{"manifest", "put", "not a reference", "unused"}},
		{name: "blob push", args: []string{"blob", "push", "not a reference", "unused"}},
		{name: "graph source", args: []string{"graph", "copy", "not a reference", "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "oci:/unused", "tag"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := run(context.Background(), tc.args); err == nil {
				t.Fatalf("run(%q) unexpectedly succeeded", tc.args)
			}
		})
	}
}

func TestRunRejectsMissingPayloads(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "manifest", args: []string{"manifest", "put", "registry.invalid/repo:tag", missing}},
		{name: "blob", args: []string{"blob", "push", "registry.invalid/repo", missing}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := run(context.Background(), tc.args)
			if err == nil || !strings.Contains(err.Error(), "read release payload") {
				t.Fatalf("run error = %v, want payload read failure", err)
			}
		})
	}
}

func TestRunRejectsInvalidJSON(t *testing.T) {
	t.Run("manifest put", func(t *testing.T) {
		payload := filepath.Join(t.TempDir(), "manifest.json")
		if err := os.WriteFile(payload, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := run(context.Background(), []string{"manifest", "put", "registry.invalid/repo:tag", payload})
		if err == nil || !strings.Contains(err.Error(), "decode OCI manifest") {
			t.Fatalf("run error = %v, want manifest decode failure", err)
		}
	})

	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "invalid JSON", body: "{"},
		{name: "missing JSON payload", body: ""},
	} {
		t.Run("registry "+tc.name, func(t *testing.T) {
			ref := withRegistryClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
				_, _ = io.WriteString(w, tc.body)
			}))
			err := run(context.Background(), []string{"manifest", "probe", ref})
			if err == nil || !strings.Contains(err.Error(), "invalid registry manifest body") {
				t.Fatalf("run error = %v, want invalid registry manifest body", err)
			}
		})
	}
}

func TestRunRejectsUnconfirmedRegistryResponses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "forbidden", status: http.StatusForbidden, body: `{"errors":[{"code":"DENIED"}]}`},
		{name: "unconfirmed missing", status: http.StatusNotFound, body: `{"errors":[{"code":"NAME_UNKNOWN"}]}`},
		{name: "malformed missing", status: http.StatusNotFound, body: `{`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := withRegistryClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodHead {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			err := run(context.Background(), []string{"manifest", "probe", ref})
			want := "unconfirmed manifest 404"
			if tc.status == http.StatusForbidden {
				want = "403"
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("run error = %v, want %q", err, want)
			}
		})
	}
}

func TestRunReportsMissingPlatform(t *testing.T) {
	ctx := context.Background()
	layout := filepath.Join(t.TempDir(), "layout")
	store, err := oci.New(layout)
	if err != nil {
		t.Fatal(err)
	}
	child := descriptor(ocispec.MediaTypeImageManifest, []byte("fixture"))
	child.Platform = &ocispec.Platform{OS: "linux", Architecture: "arm64", OSVersion: "", OSFeatures: nil, Variant: ""}
	index := ocispec.Index{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageIndex, ArtifactType: "", Subject: nil, Annotations: nil, Manifests: []ocispec.Descriptor{child}}
	indexBytes, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	desc := descriptor(ocispec.MediaTypeImageIndex, indexBytes)
	if err := store.Push(ctx, desc, strings.NewReader(string(indexBytes))); err != nil {
		t.Fatal(err)
	}
	if err := store.Tag(ctx, desc, "fixture"); err != nil {
		t.Fatal(err)
	}
	err = run(ctx, []string{"config", "get", "oci:" + layout + ":fixture", "linux/amd64"})
	if err == nil || !strings.Contains(err.Error(), "platform linux/amd64 absent") {
		t.Fatalf("run error = %v, want missing platform", err)
	}
}

func TestRunRejectsMalformedLayoutsAndFailedGraphCopy(t *testing.T) {
	t.Run("malformed layout", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "layout")
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "oci-layout"), []byte("not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := run(context.Background(), []string{"image", "inspect", "oci:" + path + ":tag"})
		if err == nil {
			t.Fatal("malformed layout unexpectedly opened")
		}
	})

	t.Run("missing graph root", func(t *testing.T) {
		source := filepath.Join(t.TempDir(), "source")
		if _, err := oci.New(source); err != nil {
			t.Fatal(err)
		}
		root := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		err := run(context.Background(), []string{"graph", "copy", "oci:" + source, root, "oci:" + filepath.Join(t.TempDir(), "destination"), "tag"})
		if err == nil || !strings.Contains(err.Error(), "copy OCI graph") {
			t.Fatalf("run error = %v, want graph copy failure", err)
		}
	})
}

func withRegistryClient(t *testing.T, handler http.Handler) string {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	originalClient := http.DefaultClient
	http.DefaultClient = server.Client()
	t.Cleanup(func() { http.DefaultClient = originalClient })
	return strings.TrimPrefix(server.URL, "https://") + "/repo:tag"
}
