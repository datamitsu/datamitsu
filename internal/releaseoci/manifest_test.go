package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type registryResponse func(*http.Request) (*http.Response, error)

func (f registryResponse) Do(req *http.Request) (*http.Response, error) { return f(req) }

func TestEmptySuccessfulManifestIsRejected(t *testing.T) {
	client := manifestLookup{registryResponse(func(*http.Request) (*http.Response, error) {
		return httptest.NewRecorder().Result(), nil
	})}
	response, err := client.Do(httptest.NewRequest(http.MethodGet, "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if err := writeManifest(io.Discard, response.Body); err == nil || errors.Is(err, errManifestAbsent) {
		t.Fatalf("empty HTTP 200 must fail without signaling absence: %v", err)
	}
}

func TestManifestLookupRequiresExplicitAbsence(t *testing.T) {
	for _, tc := range []struct {
		body   string
		absent bool
	}{
		{`{"errors":[{"code":"MANIFEST_UNKNOWN"}]}`, true},
		{`{"errors":[{"code":"MANIFEST_UNKNOWN"},{"code":"DENIED"}]}`, false},
		{"gateway rejected request", false},
	} {
		client := manifestLookup{registryResponse(func(*http.Request) (*http.Response, error) {
			recorder := httptest.NewRecorder()
			recorder.WriteHeader(http.StatusNotFound)
			_, _ = io.Copy(recorder, strings.NewReader(tc.body))
			return recorder.Result(), nil
		})}
		response, err := client.Do(httptest.NewRequest(http.MethodGet, "/", nil))
		if response != nil {
			_ = response.Body.Close()
		}
		if err == nil || errors.Is(err, errManifestAbsent) != tc.absent {
			t.Errorf("body %q: got %v, want absence %v", tc.body, err, tc.absent)
		}
	}
}
