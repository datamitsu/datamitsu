package ocidigest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/datamitsu/datamitsu/internal/httpretry"
	"github.com/datamitsu/datamitsu/internal/httpx"
	"github.com/oras-project/oras-go/v3/content"
	"github.com/oras-project/oras-go/v3/errdef"
	"github.com/oras-project/oras-go/v3/registry/remote"
	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/errcode"
)

type registryClient struct{ *auth.Client }

func (c registryClient) Do(req *http.Request) (*http.Response, error) {
	if err := httpx.GuardOffline("oci registry request"); err != nil {
		return nil, httpretry.Permanent(err)
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("OCI registry request: %w", err)
	}
	return resp, nil
}

type githubTokenFetcher struct {
	auth.TokenFetcher

	token string
}

func (f githubTokenFetcher) FetchToken(ctx context.Context, params auth.TokenParams, _ credentials.Credential) (string, error) {
	var cred credentials.Credential
	realm, err := url.Parse(params.Realm)
	if err != nil {
		return "", fmt.Errorf("parse OCI token realm: %w", err)
	}
	if f.token != "" && params.Resource.Registry == "ghcr.io" && realm.Scheme == "https" && realm.Host == "ghcr.io" && realm.User == nil {
		cred = credentials.Credential{Username: "x-access-token", Password: f.token, AccessToken: "", RefreshToken: ""}
	}
	token, err := f.TokenFetcher.FetchToken(ctx, params, cred)
	if err != nil {
		return "", fmt.Errorf("fetch OCI token: %w", err)
	}
	return token, nil
}

func (r *Resolver) repository(name string, client *http.Client) (*remote.Repository, error) {
	repo, err := remote.NewRepository(r.registry + "/" + name)
	if err != nil {
		return nil, httpretry.Permanent(err)
	}
	repo.Registry.PlainHTTP = r.scheme == "http"
	if client == nil {
		client = r.httpClient
	}
	tokenHTTP := *r.httpClient
	tokenHTTP.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	repo.Registry.Client = registryClient{&auth.Client{Client: client, Header: nil, CredentialFunc: nil, ClientID: "", BlockedRealmPrefixes: nil, Cache: r.authCache, TokenFetcher: githubTokenFetcher{auth.NewCompositeTokenFetcher(&tokenHTTP, nil, "", true), r.token}}}
	return repo, nil
}

func classifyPullError(err error, manifest bool) error {
	if errors.Is(err, content.ErrMismatchedDigest) {
		return httpretry.Permanent(fmt.Errorf("%w: %w", errDigestMismatch, err))
	}
	if errors.Is(err, errdef.ErrNotFound) {
		if manifest {
			err = fmt.Errorf("%w: %w", ErrManifestNotFound, err)
		}
		return httpretry.Permanent(err)
	}
	var status *errcode.ErrorResponse
	if errors.As(err, &status) && !httpretry.RetryableStatus(status.StatusCode) {
		return httpretry.Permanent(err)
	}
	return err
}
