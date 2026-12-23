// Package ocidigest is datamitsu's thin OCI registry v2 client. It resolves
// image tags to content digests (with a local cache) and pulls manifest and
// blob content with digest verification.
//
// Tag resolution is used by `datamitsu devtools dockerfile` to pin the
// generated base image by digest; it is best-effort and only the transport is
// exercised — no artifact is downloaded or executed. The pull path
// (PullManifest/PullBlob) is used by internal/ocibundle to seed the store from
// an OCI bundle; there every byte is verified against the sha256 digest chain
// before use.
package ocidigest

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/oras-project/oras-go/v3/registry/remote/auth"

	"github.com/datamitsu/datamitsu/internal/env"

	"github.com/datamitsu/datamitsu/internal/httpx"
)

const (
	// defaultTimeout bounds manifest/token requests end-to-end. These carry
	// at most a few MiB, so even a noisy 1 Mbps VPN fits comfortably; the
	// old 30s left no headroom for that. Blob streaming deliberately does
	// NOT use this client — see blobClient.
	defaultTimeout = 120 * time.Second
)

// Resolver resolves image tags to content digests and pulls manifest/blob
// content against a single registry.
type Resolver struct {
	httpClient *http.Client
	registry   string // registry host, e.g. "ghcr.io"
	scheme     string // URL scheme, "https" in production (overridden in tests)
	token      string // GITHUB_TOKEN, used to mint scoped pull tokens

	cacheDir string // local digest cache root

	// blobClient streams layer blobs. It has NO overall timeout: bundle
	// layers run to hundreds of MiB and an end-to-end deadline would abort
	// any download slower than size/timeout (a 120 MiB layer at 3 MiB/s
	// needs ~40s — the old shared 30s client cut it off mid-stream every
	// time). Stalls are caught instead by the per-attempt progress watchdog
	// in PullBlob.
	blobClient *http.Client

	authCache auth.Cache
}

// NewResolver returns a Resolver configured from the environment: the registry
// host from DATAMITSU_OCI_REGISTRY (default ghcr.io) and GITHUB_TOKEN for auth.
func NewResolver() *Resolver {
	return NewResolverForHost(env.GetOCIRegistry())
}

// NewResolverForHost returns a Resolver against an explicit registry host —
// for bundle pulls, where the host comes from the config's oci.ref rather
// than DATAMITSU_OCI_REGISTRY.
func NewResolverForHost(host string) *Resolver {
	return &Resolver{
		httpClient: httpx.NewHardenedClient(defaultTimeout),
		blobClient: httpx.NewHardenedClient(0), // no overall deadline; see field doc
		registry:   host,
		scheme:     "https",
		token:      os.Getenv("GITHUB_TOKEN"), //nolint:forbidigo // third-party token, not a datamitsu env var
		cacheDir:   env.GetCachePath(),
		authCache:  auth.NewCache(),
	}
}

// Registry returns the registry host the resolver targets.
func (r *Resolver) Registry() string { return r.registry }

// ResolveCached returns the content digest for repo:tag, consulting the local
// cache first. On a cache miss it resolves over the network and records the
// result. A failure to write the cache is non-fatal — the digest is returned.
func (r *Resolver) ResolveCached(ctx context.Context, repo, tag string) (string, error) {
	path := digestCachePath(r.cacheDir, r.registry, repo, tag)
	if digest, ok := loadCachedDigest(path); ok {
		return digest, nil
	}
	digest, err := r.Resolve(ctx, repo, tag)
	if err != nil {
		return "", err
	}
	_ = saveCachedDigest(path, r.registry, repo, tag, digest)
	return digest, nil
}

// Resolve returns the registry's content digest for repo:tag.
func (r *Resolver) Resolve(ctx context.Context, repo, tag string) (string, error) {
	registry, err := r.repository(repo, nil)
	if err != nil {
		return "", err
	}
	desc, err := registry.Resolve(ctx, tag)
	if err != nil {
		return "", fmt.Errorf("resolve OCI tag: %w", err)
	}
	return desc.Digest.String(), nil
}
