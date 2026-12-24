// Package main transfers prepared OCI release artifacts without rebuilding them.
package main

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/datamitsu/datamitsu/internal/digest"
	ocidigest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/oras-project/oras-go/v3"
	"github.com/oras-project/oras-go/v3/content/oci"
	"github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
)

type anonymousKey struct{}

const maxMetadataBytes = 4 << 20

func readMetadata(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxMetadataBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read OCI metadata: %w", err)
	}
	if len(data) > maxMetadataBytes {
		return nil, errors.New("OCI metadata exceeds size limit")
	}
	return data, nil
}

type scopedTokens struct {
	auth.TokenFetcher

	realm string
}

func (s scopedTokens) FetchToken(ctx context.Context, params auth.TokenParams, cred credentials.Credential) (string, error) {
	realm, err := url.Parse(params.Realm)
	if err != nil || realm.Scheme != "https" || !strings.EqualFold(realm.Host, s.realm) || realm.User != nil {
		return "", errors.New("registry requested an unapproved token origin")
	}
	token, err := s.TokenFetcher.FetchToken(ctx, params, cred)
	if err != nil {
		return "", fmt.Errorf("fetch release token: %w", err)
	}
	return token, nil
}

func repository(ctx context.Context, input string) (*remote.Repository, string, error) {
	ref, err := properties.NewReference(strings.TrimPrefix(input, "docker://"))
	if err != nil {
		return nil, "", fmt.Errorf("parse OCI reference: %w", err)
	}
	reg, err := remote.NewRegistry(ref.Registry)
	if err != nil {
		return nil, "", fmt.Errorf("open registry: %w", err)
	}
	client := new(auth.Client)
	client.Cache = auth.NewCache()
	if ctx.Value(anonymousKey{}) != true {
		store, err := credentials.NewStoreFromDocker(credentials.StoreOptions{AllowPlaintextPut: false, IgnoreDefaultNativeStore: false, Hierarchical: false})
		if err != nil {
			return nil, "", fmt.Errorf("open Docker credentials: %w", err)
		}
		client.CredentialFunc = func(ctx context.Context, resource properties.Resource) (credentials.Credential, error) {
			if resource.Registry != ref.Registry {
				return credentials.EmptyCredential, nil
			}
			return store.Get(ctx, remote.ServerAddressFromRegistry(ref.Registry))
		}
	}
	realm := ref.Host()
	if ref.Registry == "docker.io" {
		realm = "auth.docker.io"
	}
	tokenHTTP := *http.DefaultClient
	tokenHTTP.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.TokenFetcher = scopedTokens{auth.NewCompositeTokenFetcher(&tokenHTTP, nil, "", true), realm}
	reg.Client = client
	repo, err := reg.Repository(ctx, ref.Repository)
	if err != nil {
		return nil, "", fmt.Errorf("open repository: %w", err)
	}
	concrete, ok := repo.(*remote.Repository)
	if !ok {
		return nil, "", errors.New("unexpected OCI repository type")
	}
	return concrete, ref.ReferenceOrDefault(), nil
}

var errManifestAbsent = errors.New("registry confirmed manifest absence")

type manifestLookup struct{ remote.Client }

func (c manifestLookup) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read registry response: %w", err)
	}
	if resp.StatusCode != http.StatusNotFound || req.Method != http.MethodGet {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	var payload struct {
		Errors []struct {
			Code string `json:"code"`
		} `json:"errors"`
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 64<<10))
	if decoder.Decode(&payload) == nil && len(payload.Errors) != 0 && decoder.Decode(new(any)) == io.EOF {
		for _, entry := range payload.Errors {
			if entry.Code != "MANIFEST_UNKNOWN" {
				return nil, errors.New("registry returned an unconfirmed manifest 404")
			}
		}
		return nil, errManifestAbsent
	}
	return nil, errors.New("registry returned an unconfirmed manifest 404")
}

func readRef(ctx context.Context, ref string) (*remote.Repository, io.ReadCloser, error) {
	r, tag, err := repository(ctx, ref)
	if err != nil {
		return nil, nil, err
	}
	r.Registry.Client = manifestLookup{r.Registry.Client}
	_, body, err := r.FetchReference(ctx, tag)
	if err != nil {
		return nil, nil, fmt.Errorf("fetch manifest: %w", err)
	}
	return r, body, nil
}

func writeManifest(dst io.Writer, body io.Reader) error {
	data, err := io.ReadAll(io.LimitReader(body, (4<<20)+1))
	if err != nil {
		return fmt.Errorf("read OCI payload: %w", err)
	}
	if len(data) > 4<<20 || !json.Valid(data) {
		return errors.New("invalid registry manifest body")
	}
	_, err = dst.Write(data)
	if err != nil {
		return fmt.Errorf("write release output: %w", err)
	}
	return nil
}

func descriptor(mediaType string, b []byte) ocispec.Descriptor {
	d := digest.SHA256Of(b)
	return ocispec.Descriptor{MediaType: mediaType, Digest: ocidigest.Digest(d.String()), Size: int64(len(b)), URLs: nil, Annotations: nil, Data: nil, Platform: nil, ArtifactType: ""}
}

func archiveRoot(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open OCI archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	reader := tar.NewReader(f)
	for {
		header, err := reader.Next()
		if err != nil {
			return "", fmt.Errorf("read OCI archive index: %w", err)
		}
		if header.Name != "index.json" && header.Name != "./index.json" {
			continue
		}
		if header.Size > 4<<20 {
			return "", errors.New("OCI archive index exceeds size limit")
		}
		var index ocispec.Index
		if err := json.NewDecoder(reader).Decode(&index); err != nil {
			return "", fmt.Errorf("decode OCI index: %w", err)
		}
		if len(index.Manifests) != 1 {
			return "", errors.New("OCI archive must identify exactly one root")
		}
		return index.Manifests[0].Digest.String(), nil
	}
}

func openImage(ctx context.Context, input string) (oras.ReadOnlyTarget, io.ReadCloser, error) {
	if path, ok := strings.CutPrefix(input, "oci-archive:"); ok {
		store, err := oci.NewFromTar(ctx, path)
		if err != nil {
			return nil, nil, fmt.Errorf("open OCI archive: %w", err)
		}
		root, err := archiveRoot(path)
		if err != nil {
			return nil, nil, err
		}
		return openLayoutRoot(ctx, store, root)
	}
	if path, ok := strings.CutPrefix(input, "oci:"); ok {
		dir, tag, ok := strings.Cut(path, ":")
		if !ok || tag == "" {
			return nil, nil, errors.New("OCI layout reference must include a tag")
		}
		store, err := oci.NewFromFS(ctx, os.DirFS(dir))
		if err != nil {
			return nil, nil, fmt.Errorf("open OCI layout: %w", err)
		}
		return openLayoutRoot(ctx, store, tag)
	}
	repo, body, err := readRef(ctx, input)
	return repo, body, err
}

func openLayoutRoot(ctx context.Context, store oras.ReadOnlyTarget, ref string) (oras.ReadOnlyTarget, io.ReadCloser, error) {
	desc, err := store.Resolve(ctx, ref)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve OCI root: %w", err)
	}
	body, err := store.Fetch(ctx, desc)
	if err != nil {
		return nil, nil, fmt.Errorf("fetch OCI root: %w", err)
	}
	return store, body, nil
}

func run(ctx context.Context, args []string) error {
	if len(args) < 2 {
		return errors.New("usage: releaseoci <manifest|blob|image|config|graph> <operation>")
	}
	switch args[0] {
	case "manifest":
		switch args[1] {
		case "probe":
			if len(args) != 3 {
				return errors.New("usage: manifest probe <registry/repository:tag>")
			}
			_, body, err := readRef(ctx, args[2])
			if errors.Is(err, errManifestAbsent) {
				_, err = fmt.Fprintln(os.Stdout, "absent")
				if err != nil {
					return fmt.Errorf("write release output: %w", err)
				}
				return nil
			}
			if err != nil {
				return fmt.Errorf("probe manifest: %w", err)
			}
			defer func() { _ = body.Close() }()
			data, err := io.ReadAll(io.LimitReader(body, (4<<20)+1))
			if err != nil {
				return fmt.Errorf("read OCI payload: %w", err)
			}
			if len(data) > 4<<20 || !json.Valid(data) {
				return errors.New("invalid registry manifest body")
			}
			_, err = fmt.Fprintln(os.Stdout, digest.SHA256Of(data).String())
			if err != nil {
				return fmt.Errorf("write release output: %w", err)
			}
			return nil
		case "get", "get-if-present":
			if len(args) != 3 {
				return errors.New("usage: manifest get <registry/repository:tag>")
			}
			_, body, err := readRef(ctx, args[2])
			if args[1] == "get-if-present" && errors.Is(err, errManifestAbsent) {
				return nil
			}
			if err != nil {
				return err
			}
			defer func() { _ = body.Close() }()
			return writeManifest(os.Stdout, body)
		case "put":
			if len(args) != 4 {
				return errors.New("usage: manifest put <registry/repository:tag> <file>")
			}
			r, ref, err := repository(ctx, args[2])
			if err != nil {
				return err
			}
			b, err := os.ReadFile(args[3])
			if err != nil {
				return fmt.Errorf("read release payload: %w", err)
			}
			var m ocispec.Manifest
			if err := json.Unmarshal(b, &m); err != nil {
				return fmt.Errorf("decode OCI manifest: %w", err)
			}
			d := descriptor(ocispec.MediaTypeImageManifest, b)
			if err := r.PushReference(ctx, d, strings.NewReader(string(b)), ref); err != nil {
				return fmt.Errorf("push OCI manifest: %w", err)
			}
			_, err = fmt.Fprintln(os.Stdout, d.Digest)
			if err != nil {
				return fmt.Errorf("write release output: %w", err)
			}
			return nil
		default:
			return errors.New("unknown manifest operation")
		}
	case "blob":
		if args[1] != "push" || len(args) != 4 {
			return errors.New("usage: blob push <registry/repository> <file>")
		}
		r, _, err := repository(ctx, args[2])
		if err != nil {
			return err
		}
		b, err := os.ReadFile(args[3])
		if err != nil {
			return fmt.Errorf("read release payload: %w", err)
		}
		d := descriptor("application/octet-stream", b)
		if err := r.Push(ctx, d, strings.NewReader(string(b))); err != nil {
			return fmt.Errorf("push OCI blob: %w", err)
		}
		return nil
	case "image":
		if args[1] == "inspect" && len(args) == 3 {
			_, body, err := openImage(ctx, args[2])
			if err != nil {
				return err
			}
			defer func() { _ = body.Close() }()
			data, err := readMetadata(body)
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(data)
			if err != nil {
				return fmt.Errorf("write release output: %w", err)
			}
			return nil
		}
		if args[1] == "config" && (len(args) == 3 || len(args) == 4) {
			return run(ctx, append([]string{"config", "get"}, args[2:]...))
		}
		return errors.New("usage: image <inspect|config> <registry/repository:ref> [os/arch]")
	case "config":
		if args[1] != "get" || len(args) < 3 || len(args) > 4 {
			return errors.New("usage: config get <registry/repository:ref> [os/arch]")
		}
		r, body, err := openImage(ctx, args[2])
		if err != nil {
			return err
		}
		defer func() { _ = body.Close() }()
		b, err := readMetadata(body)
		if err != nil {
			return fmt.Errorf("read OCI payload: %w", err)
		}
		var idx ocispec.Index
		if json.Unmarshal(b, &idx) == nil && len(idx.Manifests) > 0 {
			want := "linux/amd64"
			if len(args) > 3 {
				want = args[3]
			}
			found := false
			for _, x := range idx.Manifests {
				if x.Platform != nil && x.Platform.OS+"/"+x.Platform.Architecture == want {
					rc, e := r.Fetch(ctx, x)
					if e != nil {
						return fmt.Errorf("fetch platform manifest: %w", e)
					}
					b, e = readMetadata(rc)
					_ = rc.Close()
					if e != nil {
						return fmt.Errorf("read platform manifest: %w", e)
					}
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("platform %s absent", want)
			}
		}
		var m ocispec.Manifest
		if err := json.Unmarshal(b, &m); err != nil {
			return fmt.Errorf("decode OCI manifest: %w", err)
		}
		rc, err := r.Fetch(ctx, m.Config)
		if err != nil {
			return fmt.Errorf("fetch OCI content: %w", err)
		}
		defer func() { _ = rc.Close() }()
		data, err := readMetadata(rc)
		if err != nil {
			return err
		}
		if descriptor(m.Config.MediaType, data).Digest != m.Config.Digest {
			return errors.New("OCI config digest mismatch")
		}
		_, err = os.Stdout.Write(data)
		if err != nil {
			return fmt.Errorf("write release output: %w", err)
		}
		return nil
	case "graph":
		if args[1] != "copy" || len(args) != 6 {
			return errors.New("usage: graph copy <source> <root-digest> <destination> <tag>")
		}
		return copyGraph(ctx, args[2], args[3], args[4], args[5])
	default:
		return errors.New("unknown release OCI command")
	}
}

func copyGraph(ctx context.Context, source, root, destination, tag string) error {
	if _, err := digest.ParseSHA256(root); err != nil {
		return err
	}
	if tag == "" {
		return errors.New("destination tag is required")
	}
	var src oras.ReadOnlyTarget
	var err error
	switch {
	case strings.HasPrefix(source, "oci-archive:"):
		src, err = oci.NewFromTar(ctx, strings.TrimPrefix(source, "oci-archive:"))
	case strings.HasPrefix(source, "oci:"):
		src, err = oci.New(filepath.Clean(strings.TrimPrefix(source, "oci:")))
	default:
		src, _, err = repository(ctx, source)
	}
	if err != nil {
		return err
	}
	var dst oras.Target
	if layout, ok := strings.CutPrefix(destination, "oci:"); ok {
		dst, err = oci.New(filepath.Clean(layout))
	} else {
		dst, _, err = repository(ctx, destination)
	}
	if err != nil {
		return err
	}
	desc, err := oras.Copy(ctx, src, root, dst, tag, oras.DefaultCopyOptions)
	if err != nil {
		return fmt.Errorf("copy OCI graph: %w", err)
	}
	if desc.Digest.String() != root {
		return fmt.Errorf("copied root %s differs from expected %s", desc.Digest, root)
	}
	return nil
}

func main() {
	anonymous := flag.Bool("anonymous", false, "do not load Docker credentials")
	flag.Parse()
	ctx := context.WithValue(context.Background(), anonymousKey{}, *anonymous)
	if err := run(ctx, flag.Args()); err != nil {
		if errors.Is(err, errManifestAbsent) {
			fmt.Fprintln(os.Stderr, errManifestAbsent)
			os.Exit(3)
		}
		// Registry errors can contain credential-bearing URLs and CI commands.
		fmt.Fprintln(os.Stderr, "OCI release operation failed")
		os.Exit(1)
	}
}
