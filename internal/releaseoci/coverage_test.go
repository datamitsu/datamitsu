package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content/oci"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
)

type tokenFetcherFunc func(context.Context, auth.TokenParams, credentials.Credential) (string, error)

func (f tokenFetcherFunc) FetchToken(ctx context.Context, params auth.TokenParams, cred credentials.Credential) (string, error) {
	return f(ctx, params, cred)
}

func TestScopedTokensChecksCredentialTokenOrigin(t *testing.T) {
	calls := 0
	fetcher := tokenFetcherFunc(func(context.Context, auth.TokenParams, credentials.Credential) (string, error) {
		calls++
		return "token", nil
	})
	tokens := scopedTokens{TokenFetcher: fetcher, realm: "registry.example"}
	cred := credentials.Credential{Username: "fixture", Password: "secret", RefreshToken: "", AccessToken: ""}
	for _, tc := range []struct {
		name  string
		realm string
		cred  credentials.Credential
		want  error
	}{
		{name: "approved secure realm", realm: "https://REGISTRY.example/token", cred: cred, want: nil},
		{name: "anonymous approved realm", realm: "https://registry.example/token", cred: credentials.EmptyCredential, want: nil},
		{name: "anonymous rejects foreign realm", realm: "https://other.example/token", cred: credentials.EmptyCredential, want: errors.New("unapproved")},
		{name: "anonymous rejects insecure realm", realm: "http://registry.example/token", cred: credentials.EmptyCredential, want: errors.New("unapproved")},
		{name: "rejects insecure credential realm", realm: "http://registry.example/token", cred: cred, want: errors.New("unapproved")},
		{name: "rejects foreign credential realm", realm: "https://other.example/token", cred: cred, want: errors.New("unapproved")},
		{name: "rejects userinfo", realm: "https://user@registry.example/token", cred: cred, want: errors.New("unapproved")},
		{name: "rejects malformed realm", realm: "://bad", cred: cred, want: errors.New("unapproved")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls
			got, err := tokens.FetchToken(t.Context(), auth.TokenParams{Realm: tc.realm, Resource: properties.Resource{Registry: "registry.example", Path: "repo"}, Service: "", Scopes: nil}, tc.cred)
			if tc.want != nil {
				if err == nil || !strings.Contains(err.Error(), tc.want.Error()) {
					t.Fatalf("FetchToken error = %v, want %q", err, tc.want)
				}
				if calls != before {
					t.Fatal("rejected token origin reached token fetcher")
				}
				return
			}
			if err != nil || got != "token" {
				t.Fatalf("FetchToken = %q, %v; want token", got, err)
			}
			if calls != before+1 {
				t.Fatal("approved token request did not reach token fetcher")
			}
		})
	}
}

func TestRunInspectsOCIArchiveAndGetsConfig(t *testing.T) {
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
	manifest := ocispec.Manifest{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageManifest, Config: configDesc, Layers: []ocispec.Descriptor{}, ArtifactType: "", Subject: nil, Annotations: nil}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	child := descriptor(ocispec.MediaTypeImageManifest, manifestBytes)
	if err := store.Push(ctx, child, bytes.NewReader(manifestBytes)); err != nil {
		t.Fatal(err)
	}
	child.Platform = &ocispec.Platform{OS: "linux", Architecture: "amd64", OSVersion: "", OSFeatures: nil, Variant: ""}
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
	archive := filepath.Join(t.TempDir(), "image.tar")
	entries := make(map[string]string)
	for _, name := range []string{"index.json", "oci-layout", "blobs/sha256/" + rootDesc.Digest.Encoded(), "blobs/sha256/" + child.Digest.Encoded(), "blobs/sha256/" + configDesc.Digest.Encoded()} {
		data, err := os.ReadFile(filepath.Join(layout, name))
		if err != nil {
			t.Fatal(err)
		}
		entries[name] = string(data)
	}
	wrapper := ocispec.Index{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageIndex, ArtifactType: "", Subject: nil, Annotations: nil, Manifests: []ocispec.Descriptor{rootDesc}}
	wrapperBytes, err := json.Marshal(wrapper)
	if err != nil {
		t.Fatal(err)
	}
	entries["index.json"] = string(wrapperBytes)
	writeArchive(t, archive, entries)

	out := captureRunStdout(t, func() error {
		return run(ctx, []string{"image", "inspect", "oci-archive:" + archive})
	})
	if out != string(indexBytes) {
		t.Fatalf("image inspect output = %q, want %q", out, indexBytes)
	}
	out = captureRunStdout(t, func() error {
		return run(ctx, []string{"image", "config", "oci-archive:" + archive, "linux/amd64"})
	})
	if out != string(config) {
		t.Fatalf("config get output = %q, want %q", out, config)
	}
	output := filepath.Join(t.TempDir(), "copied")
	if err := run(ctx, []string{"graph", "copy", "oci-archive:" + archive, rootDesc.Digest.String(), "oci:" + output, "copied"}); err != nil {
		t.Fatal(err)
	}
	got := captureRunStdout(t, func() error {
		return run(ctx, []string{"image", "inspect", "oci:" + output + ":copied"})
	})
	if got != string(indexBytes) {
		t.Fatalf("copied index = %q, want %q", got, indexBytes)
	}
}

func TestReadRefRejectsUnexpectedSuccessfulHTTPResponse(t *testing.T) {
	ref := withRegistryClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "not an OCI manifest")
	}))
	if err := run(context.Background(), []string{"manifest", "probe", ref}); err == nil {
		t.Fatal("probe accepted a successful response with non-JSON body")
	}
}

func TestCopyGraphRejectsInvalidSourceAndDestination(t *testing.T) {
	root := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, tc := range []struct {
		name, source, destination string
	}{
		{name: "invalid source", source: "oci:" + filepath.Join(t.TempDir(), "missing-source"), destination: "oci:" + filepath.Join(t.TempDir(), "destination")},
		{name: "invalid destination", source: "oci:" + filepath.Join(t.TempDir(), "missing-source"), destination: "bad destination"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := copyGraph(context.Background(), tc.source, root, tc.destination, "tag")
			if err == nil {
				t.Fatal("copyGraph unexpectedly accepted invalid graph endpoint")
			}
		})
	}
}
