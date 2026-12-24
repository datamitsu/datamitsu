package ocidigest

import (
	"context"
	"testing"

	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/credentials"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
)

type captureTokenCredential struct{ got credentials.Credential }

func (c *captureTokenCredential) FetchToken(_ context.Context, _ auth.TokenParams, cred credentials.Credential) (string, error) {
	c.got = cred
	return "fixture-bearer", nil
}

func TestGitHubTokenOrigin(t *testing.T) {
	for _, tc := range []struct {
		host, realm string
		allowed     bool
	}{
		{"ghcr.io", "https://ghcr.io/token", true},
		{"mirror.example", "https://ghcr.io/token", false},
		{"ghcr.io", "https://mirror.example/token", false},
		{"ghcr.io", "http://ghcr.io/token", false},
	} {
		capture := new(captureTokenCredential)
		fetcher := githubTokenFetcher{capture, "fixture-secret"}
		_, err := fetcher.FetchToken(t.Context(), auth.TokenParams{Resource: properties.Resource{Registry: tc.host, Path: "owner/repo"}, Realm: tc.realm, Service: "", Scopes: nil}, credentials.EmptyCredential)
		want := credentials.EmptyCredential
		if tc.allowed {
			want = credentials.Credential{Username: "x-access-token", Password: "fixture-secret", AccessToken: "", RefreshToken: ""}
		}
		if err != nil || capture.got != want {
			t.Errorf("registry %s realm %s: credential policy violated: %v", tc.host, tc.realm, err)
		}
	}
}
