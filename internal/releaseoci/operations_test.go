package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3/content/oci"
)

func TestWriteManifest(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		fail             bool
	}{
		{name: "valid", body: `{"schemaVersion":2}`, want: `{"schemaVersion":2}`, fail: false},
		{name: "invalid JSON", body: `{`, want: "", fail: true},
		{name: "oversize", body: strings.Repeat("x", (4<<20)+1), want: "", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dst bytes.Buffer
			err := writeManifest(&dst, strings.NewReader(tc.body))
			if (err != nil) != tc.fail {
				t.Fatalf("writeManifest error = %v, want failure %v", err, tc.fail)
			}
			if !tc.fail && dst.String() != tc.want {
				t.Fatalf("manifest = %q, want %q", dst.String(), tc.want)
			}
		})
	}
}

func writeArchive(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := tar.NewWriter(f)
	for name, data := range entries {
		header := new(tar.Header)
		header.Name, header.Mode, header.Size = name, 0o600, int64(len(data))
		if err := w.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestMissingArchiveReportsFileError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.tar")
	if _, err := archiveRoot(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive root error = %v, want missing file", err)
	}
	if err := run(t.Context(), []string{"image", "config", "oci-archive:" + missing}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive config error = %v, want missing file", err)
	}
}

func TestArchiveRootValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries map[string]string
		want    string
		fail    bool
	}{
		{name: "single root", entries: map[string]string{"index.json": `{"schemaVersion":2,"manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","size":1}]}`}, want: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", fail: false},
		{name: "multiple roots", entries: map[string]string{"index.json": `{"manifests":[{},{}]}`}, want: "", fail: true},
		{name: "invalid index", entries: map[string]string{"index.json": `{`}, want: "", fail: true},
		{name: "missing index", entries: map[string]string{"layer": "data"}, want: "", fail: true},
		{name: "oversize index", entries: map[string]string{"index.json": strings.Repeat(" ", (4<<20)+1)}, want: "", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "image.tar")
			writeArchive(t, path, tc.entries)
			got, err := archiveRoot(path)
			if (err != nil) != tc.fail {
				t.Fatalf("archiveRoot error = %v, want failure %v", err, tc.fail)
			}
			if !tc.fail && got != tc.want {
				t.Fatalf("root = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCopyGraphLocalLayout(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	sourcePath := filepath.Join(base, "source")
	destinationPath := filepath.Join(base, "destination")
	source, err := oci.New(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	config := []byte(`{"architecture":"amd64","os":"linux"}`)
	configDesc := descriptor(ocispec.MediaTypeImageConfig, config)
	if err := source.Push(ctx, configDesc, bytes.NewReader(config)); err != nil {
		t.Fatal(err)
	}
	manifest := ocispec.Manifest{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageManifest, ArtifactType: "", Subject: nil, Annotations: nil, Config: configDesc, Layers: []ocispec.Descriptor{}}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	rootDesc := descriptor(ocispec.MediaTypeImageManifest, manifestBytes)
	if err := source.Push(ctx, rootDesc, bytes.NewReader(manifestBytes)); err != nil {
		t.Fatal(err)
	}
	if err := source.Tag(ctx, rootDesc, "source-tag"); err != nil {
		t.Fatal(err)
	}
	if err := copyGraph(ctx, "oci:"+sourcePath, rootDesc.Digest.String(), "oci:"+destinationPath, "copied-tag"); err != nil {
		t.Fatal(err)
	}
	destination, err := oci.New(destinationPath)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := destination.Resolve(ctx, "copied-tag")
	if err != nil {
		t.Fatalf("copied tag missing: %v", err)
	}
	if resolved.Digest != rootDesc.Digest {
		t.Fatalf("copied root = %s, want %s", resolved.Digest, rootDesc.Digest)
	}
	body, err := destination.Fetch(ctx, configDesc)
	if err != nil {
		t.Fatalf("config blob was not copied: %v", err)
	}
	gotConfig, err := io.ReadAll(body)
	_ = body.Close()
	if err != nil || !bytes.Equal(gotConfig, config) {
		t.Fatalf("copied config = %q, read error %v", gotConfig, err)
	}
}

func TestCopyGraphRejectsInvalidInputs(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ name, root, tag string }{
		{name: "bad digest", root: "sha256:not-a-digest", tag: "tag"},
		{name: "missing tag", root: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", tag: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := copyGraph(ctx, "oci:"+filepath.Join(t.TempDir(), "missing"), tc.root, "oci:"+filepath.Join(t.TempDir(), "destination"), tc.tag)
			if err == nil {
				t.Fatal("copyGraph unexpectedly succeeded")
			}
		})
	}
}

func TestRunRejectsMalformedRequests(t *testing.T) {
	for _, args := range [][]string{{}, {"manifest"}, {"manifest", "probe"}, {"manifest", "get"}, {"manifest", "put"}, {"manifest", "unknown"}, {"image", "inspect"}, {"config", "get"}, {"blob", "pull", "x", "y"}, {"graph", "copy", "x", "y"}, {"unknown", "operation"}} {
		if err := run(context.Background(), args); err == nil {
			t.Errorf("run(%q) unexpectedly succeeded", args)
		}
	}
}

func TestOpenImageLocalLayoutAndConfigSelection(t *testing.T) {
	ctx := context.Background()
	layout := filepath.Join(t.TempDir(), "layout")
	store, err := oci.New(layout)
	if err != nil {
		t.Fatal(err)
	}
	config := []byte(`{"architecture":"arm64","os":"linux"}`)
	configDesc := descriptor(ocispec.MediaTypeImageConfig, config)
	if err := store.Push(ctx, configDesc, bytes.NewReader(config)); err != nil {
		t.Fatal(err)
	}
	manifest := ocispec.Manifest{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageManifest, ArtifactType: "", Subject: nil, Annotations: nil, Config: configDesc, Layers: []ocispec.Descriptor{}}
	manifestBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifestDesc := descriptor(ocispec.MediaTypeImageManifest, manifestBytes)
	if err := store.Push(ctx, manifestDesc, bytes.NewReader(manifestBytes)); err != nil {
		t.Fatal(err)
	}
	manifestDesc.Platform = &ocispec.Platform{OS: "linux", Architecture: "arm64", OSVersion: "", OSFeatures: nil, Variant: ""}
	index := ocispec.Index{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageIndex, ArtifactType: "", Subject: nil, Annotations: nil, Manifests: []ocispec.Descriptor{manifestDesc}}
	indexBytes, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	indexDesc := descriptor(ocispec.MediaTypeImageIndex, indexBytes)
	if err := store.Push(ctx, indexDesc, bytes.NewReader(indexBytes)); err != nil {
		t.Fatal(err)
	}
	if err := store.Tag(ctx, indexDesc, "fixture"); err != nil {
		t.Fatal(err)
	}
	opened, body, err := openImage(ctx, "oci:"+layout+":fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := opened.Fetch(ctx, index.Manifests[0]); err != nil {
		t.Fatalf("platform manifest unavailable: %v", err)
	}
	if _, _, err := openImage(ctx, "oci:"+layout); err == nil {
		t.Fatal("layout without tag accepted")
	}
	if _, _, err := openLayoutRoot(ctx, store, "missing"); err == nil {
		t.Fatal("missing layout reference accepted")
	}
}
