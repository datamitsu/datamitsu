package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/oras-project/oras-go/v3/registry/remote/auth"
	"github.com/oras-project/oras-go/v3/registry/remote/properties"
)

func TestDockerHubCredentials(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKER_CONFIG", dir)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"auths":{"https://index.docker.io/v1/":{"auth":"`+base64.StdEncoding.EncodeToString([]byte("fixture:not-a-secret"))+`"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	repo, _, err := repository(t.Context(), "docker.io/example/image:tag")
	if err != nil {
		t.Fatal(err)
	}
	resolve := repo.Registry.Client.(*auth.Client).CredentialFunc
	cred, err := resolve(t.Context(), properties.Resource{Registry: "docker.io", Path: "example/image"})
	if err != nil || cred.Username != "fixture" || cred.Password != "not-a-secret" {
		t.Fatalf("Docker Hub credentials not resolved: %v", err)
	}
	cred, err = resolve(t.Context(), properties.Resource{Registry: "ghcr.io", Path: "example/image"})
	if err != nil || cred.Username != "" || cred.Password != "" {
		t.Fatalf("credentials escaped registry scope: %v", err)
	}
}
