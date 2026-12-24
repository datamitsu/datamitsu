package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content/oci"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
)

func TestScopedTokensReturnsFetcherFailure(t *testing.T) {
	want := errors.New("token service unavailable")
	tokens := scopedTokens{realm: "registry.example", TokenFetcher: tokenFetcherFunc(func(context.Context, auth.TokenParams, credentials.Credential) (string, error) {
		return "", want
	})}
	_, err := tokens.FetchToken(t.Context(), auth.TokenParams{Realm: "https://registry.example/token", Resource: properties.Resource{Registry: "registry.example", Path: "repo"}, Service: "", Scopes: nil}, credentials.EmptyCredential)
	if !errors.Is(err, want) {
		t.Fatalf("FetchToken error = %v, want wrapped %v", err, want)
	}
}

func TestRunRegistryGetAndInspect(t *testing.T) {
	manifest := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","size":0},"layers":[]}`)
	ref := withRegistryClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/blobs/") {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet || !strings.Contains(r.URL.Path, "/manifests/tag") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ocispec.MediaTypeImageManifest)
		_, _ = w.Write(manifest)
	}))
	out := captureRunStdout(t, func() error { return run(context.Background(), []string{"manifest", "get", ref}) })
	if out != string(manifest) {
		t.Fatalf("manifest get = %q, want %q", out, manifest)
	}
	out = captureRunStdout(t, func() error { return run(context.Background(), []string{"manifest", "get-if-present", ref}) })
	if out != string(manifest) {
		t.Fatalf("manifest get-if-present = %q, want %q", out, manifest)
	}
	if err := run(t.Context(), []string{"image", "config", ref}); err == nil || !strings.Contains(err.Error(), "fetch OCI content") {
		t.Fatalf("missing config error = %v", err)
	}
}

func TestRunConfigRejectsMissingPlatform(t *testing.T) {
	ctx := context.Background()
	layout := filepath.Join(t.TempDir(), "layout")
	store, err := oci.New(layout)
	if err != nil {
		t.Fatal(err)
	}
	config := []byte(`{"architecture":"amd64","os":"linux"}`)
	configDesc := descriptor(ocispec.MediaTypeImageConfig, config)
	if err := store.Push(ctx, configDesc, bytes.NewReader(config)); err != nil {
		t.Fatal(err)
	}
	child := descriptor(ocispec.MediaTypeImageManifest, []byte(`{}`))
	child.Platform = &ocispec.Platform{OS: "linux", Architecture: "arm64", OSVersion: "", OSFeatures: nil, Variant: ""}
	index := ocispec.Index{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageIndex, ArtifactType: "", Subject: nil, Annotations: nil, Manifests: []ocispec.Descriptor{child}}
	indexBytes, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	rootDesc := descriptor(ocispec.MediaTypeImageIndex, indexBytes)
	if err := store.Push(ctx, rootDesc, bytes.NewReader(indexBytes)); err != nil {
		t.Fatal(err)
	}
	if err := store.Tag(ctx, rootDesc, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"config", "get", "oci:" + layout + ":fixture", "linux/amd64"}); err == nil || !strings.Contains(err.Error(), "platform linux/amd64 absent") {
		t.Fatalf("missing platform error = %v", err)
	}
	if err := run(ctx, []string{"config", "get", "oci:" + layout + ":fixture", "linux/arm64"}); err == nil || !strings.Contains(err.Error(), "fetch platform manifest") {
		t.Fatalf("missing platform manifest error = %v", err)
	}
}

func TestCopyGraphCopiesLayoutAndRoot(t *testing.T) {
	ctx := context.Background()
	sourcePath := filepath.Join(t.TempDir(), "source")
	source, err := oci.New(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	config := []byte(`{"architecture":"amd64","os":"linux"}`)
	configDesc := descriptor(ocispec.MediaTypeImageConfig, config)
	if err := source.Push(ctx, configDesc, bytes.NewReader(config)); err != nil {
		t.Fatal(err)
	}
	manifest := ocispec.Manifest{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageManifest, Config: configDesc, Layers: []ocispec.Descriptor{}, ArtifactType: "", Subject: nil, Annotations: nil}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	rootDesc := descriptor(ocispec.MediaTypeImageManifest, manifestBytes)
	if err := source.Push(ctx, rootDesc, bytes.NewReader(manifestBytes)); err != nil {
		t.Fatal(err)
	}
	if err := source.Tag(ctx, rootDesc, "source"); err != nil {
		t.Fatal(err)
	}
	destinationPath := filepath.Join(t.TempDir(), "destination")
	if err := copyGraph(ctx, "oci:"+sourcePath, rootDesc.Digest.String(), "oci:"+destinationPath, "copied"); err != nil {
		t.Fatal(err)
	}
	destination, err := oci.New(destinationPath)
	if err != nil {
		t.Fatal(err)
	}
	got, err := destination.Resolve(ctx, "copied")
	if err != nil {
		t.Fatal(err)
	}
	if got.Digest != rootDesc.Digest {
		t.Fatalf("copied root = %s, want %s", got.Digest, rootDesc.Digest)
	}
	reader, err := destination.Fetch(ctx, configDesc)
	if err != nil {
		t.Fatal(err)
	}
	copiedConfig, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || !bytes.Equal(copiedConfig, config) {
		t.Fatalf("copied config = %q, %v; want %q", copiedConfig, err, config)
	}
}
