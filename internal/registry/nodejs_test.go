package registry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGetLatestNodeLTSVersion(t *testing.T) {
	t.Run("successful fetch returns latest LTS", func(t *testing.T) {
		releases := []nodejsRelease{
			{Cycle: "25", Latest: "25.1.0", LTS: false, EOL: false},
			{Cycle: "24", Latest: "24.14.0", LTS: "Nomad", EOL: false},
			{Cycle: "22", Latest: "22.16.0", LTS: "Jod", EOL: false},
			{Cycle: "20", Latest: "20.19.0", LTS: "Iron", EOL: "2026-04-30"},
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(releases)
		}))
		defer server.Close()

		origClient := nodejsHTTPClient
		nodejsHTTPClient = server.Client()
		defer func() { nodejsHTTPClient = origClient }()

		version, err := getLatestNodeLTSVersionFromURL(context.Background(), server.URL)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if version != "24.14.0" {
			t.Errorf("expected '24.14.0', got '%s'", version)
		}
	})

	t.Run("LTS with boolean true", func(t *testing.T) {
		releases := []nodejsRelease{
			{Cycle: "24", Latest: "24.14.0", LTS: true, EOL: false},
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(releases)
		}))
		defer server.Close()

		origClient := nodejsHTTPClient
		nodejsHTTPClient = server.Client()
		defer func() { nodejsHTTPClient = origClient }()

		version, err := getLatestNodeLTSVersionFromURL(context.Background(), server.URL)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if version != "24.14.0" {
			t.Errorf("expected '24.14.0', got '%s'", version)
		}
	})

	t.Run("skips non-LTS versions", func(t *testing.T) {
		releases := []nodejsRelease{
			{Cycle: "25", Latest: "25.1.0", LTS: false, EOL: false},
			{Cycle: "23", Latest: "23.11.0", LTS: false, EOL: true},
			{Cycle: "22", Latest: "22.16.0", LTS: "Jod", EOL: false},
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(releases)
		}))
		defer server.Close()

		origClient := nodejsHTTPClient
		nodejsHTTPClient = server.Client()
		defer func() { nodejsHTTPClient = origClient }()

		version, err := getLatestNodeLTSVersionFromURL(context.Background(), server.URL)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if version != "22.16.0" {
			t.Errorf("expected '22.16.0', got '%s'", version)
		}
	})

	t.Run("no LTS versions returns fallback", func(t *testing.T) {
		releases := []nodejsRelease{
			{Cycle: "25", Latest: "25.1.0", LTS: false, EOL: false},
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(releases)
		}))
		defer server.Close()

		origClient := nodejsHTTPClient
		nodejsHTTPClient = server.Client()
		defer func() { nodejsHTTPClient = origClient }()

		version, err := getLatestNodeLTSVersionFromURL(context.Background(), server.URL)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if version != nodejsFallbackLTSVersion {
			t.Errorf("expected fallback '%s', got '%s'", nodejsFallbackLTSVersion, version)
		}
	})

	t.Run("server error returns fallback", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("internal error"))
		}))
		defer server.Close()

		origClient := nodejsHTTPClient
		nodejsHTTPClient = server.Client()
		defer func() { nodejsHTTPClient = origClient }()

		version, err := getLatestNodeLTSVersionFromURL(context.Background(), server.URL)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if version != nodejsFallbackLTSVersion {
			t.Errorf("expected fallback '%s', got '%s'", nodejsFallbackLTSVersion, version)
		}
	})

	t.Run("invalid JSON returns fallback", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("not json"))
		}))
		defer server.Close()

		origClient := nodejsHTTPClient
		nodejsHTTPClient = server.Client()
		defer func() { nodejsHTTPClient = origClient }()

		version, err := getLatestNodeLTSVersionFromURL(context.Background(), server.URL)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if version != nodejsFallbackLTSVersion {
			t.Errorf("expected fallback '%s', got '%s'", nodejsFallbackLTSVersion, version)
		}
	})

	t.Run("connection error returns fallback", func(t *testing.T) {
		version, err := getLatestNodeLTSVersionFromURL(context.Background(), "http://127.0.0.1:1")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if version != nodejsFallbackLTSVersion {
			t.Errorf("expected fallback '%s', got '%s'", nodejsFallbackLTSVersion, version)
		}
	})

	t.Run("empty releases returns fallback", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("[]"))
		}))
		defer server.Close()

		origClient := nodejsHTTPClient
		nodejsHTTPClient = server.Client()
		defer func() { nodejsHTTPClient = origClient }()

		version, err := getLatestNodeLTSVersionFromURL(context.Background(), server.URL)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if version != nodejsFallbackLTSVersion {
			t.Errorf("expected fallback '%s', got '%s'", nodejsFallbackLTSVersion, version)
		}
	})
}

func TestFilterLatestLTS(t *testing.T) {
	t.Run("returns first LTS version", func(t *testing.T) {
		releases := []nodejsRelease{
			{EOL: nil, Cycle: "25", Latest: "25.1.0", LTS: false},
			{EOL: nil, Cycle: "24", Latest: "24.14.0", LTS: "Nomad"},
			{EOL: nil, Cycle: "22", Latest: "22.16.0", LTS: "Jod"},
		}
		got := filterLatestLTS(releases)
		if got != "24.14.0" {
			t.Errorf("expected '24.14.0', got '%s'", got)
		}
	})

	t.Run("empty list returns empty", func(t *testing.T) {
		got := filterLatestLTS(nil)
		if got != "" {
			t.Errorf("expected empty, got '%s'", got)
		}
	})

	t.Run("all non-LTS returns empty", func(t *testing.T) {
		releases := []nodejsRelease{
			{EOL: nil, Cycle: "25", Latest: "25.1.0", LTS: false},
			{EOL: nil, Cycle: "23", Latest: "23.11.0", LTS: false},
		}
		got := filterLatestLTS(releases)
		if got != "" {
			t.Errorf("expected empty, got '%s'", got)
		}
	})

	t.Run("skips EOL LTS versions", func(t *testing.T) {
		releases := []nodejsRelease{
			{Cycle: "20", Latest: "20.19.0", LTS: "Iron", EOL: "2024-01-01"},
			{Cycle: "22", Latest: "22.16.0", LTS: "Jod", EOL: false},
		}
		got := filterLatestLTS(releases)
		if got != "22.16.0" {
			t.Errorf("expected '22.16.0', got '%s'", got)
		}
	})

	t.Run("all LTS versions EOL returns empty", func(t *testing.T) {
		releases := []nodejsRelease{
			{Cycle: "20", Latest: "20.19.0", LTS: "Iron", EOL: true},
			{Cycle: "18", Latest: "18.20.0", LTS: "Hydrogen", EOL: "2024-01-01"},
		}
		got := filterLatestLTS(releases)
		if got != "" {
			t.Errorf("expected empty, got '%s'", got)
		}
	})

	t.Run("future EOL date is not EOL", func(t *testing.T) {
		releases := []nodejsRelease{
			{Cycle: "24", Latest: "24.14.0", LTS: "Nomad", EOL: "2030-04-30"},
		}
		got := filterLatestLTS(releases)
		if got != "24.14.0" {
			t.Errorf("expected '24.14.0', got '%s'", got)
		}
	})
}

func TestIsLTS(t *testing.T) {
	tests := []struct {
		name string
		lts  any
		want bool
	}{
		{"bool true", true, true},
		{"bool false", false, false},
		{"string codename", "Nomad", true},
		{"empty string", "", false},
		{"string false", "false", false},
		{"nil", nil, false},
		{"number", float64(1), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := nodejsRelease{Cycle: "", Latest: "", EOL: nil, LTS: tt.lts}
			got := isLTS(r)
			if got != tt.want {
				t.Errorf("isLTS(%v) = %v, want %v", tt.lts, got, tt.want)
			}
		})
	}
}

func TestSelectNodeLTSRelease(t *testing.T) {
	cutoff := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	releases := []nodeDistRelease{
		{Version: "v26.15.1", Date: "2026-12-17", LTS: "Example"},
		{Version: "v26.14.0", Date: "2026-11-30", LTS: "Example"},
		{Version: "v26.15.0", Date: "2026-12-12", LTS: "Example"},
		{Version: "v27.0.0", Date: "2026-12-01", LTS: "Other"},
		{Version: "v26.15.1-rc.1", Date: "2026-12-01", LTS: "Example"},
	}
	got, err := selectNodeLTSRelease(releases, "v26.15.1", cutoff)
	if err != nil || got != "26.15.0" {
		t.Fatalf("got %q, %v; want 26.15.0", got, err)
	}
	if _, err := selectNodeLTSRelease(releases[:1], "v26.15.1", cutoff); err == nil {
		t.Fatal("accepted a release younger than cutoff")
	}
	preLTS := []nodeDistRelease{
		releases[0],
		{Version: "v26.0.0", Date: "2026-04-01", LTS: false},
	}
	if got, err := selectNodeLTSRelease(preLTS, "v26.15.1", cutoff); err == nil {
		t.Fatalf("selected %q when no LTS release meets the cutoff", got)
	}
}

func TestNodeLTSRelease(t *testing.T) {
	for _, tc := range []struct {
		name, latest, index, want, wantError string
		minAge                               int
		status                               int
	}{
		{name: "eligible patch", latest: "26.2.1", minAge: 10080, status: http.StatusOK, index: `[{"version":"v26.2.1","date":"2099-01-01","lts":"Example"},{"version":"v26.2.0","date":"2020-01-01","lts":"Example"}]`, want: "26.2.0", wantError: ""},
		{name: "too young", latest: "26.2.1", minAge: 10080, status: http.StatusOK, index: `[{"version":"v26.2.1","date":"2099-01-01","lts":"Example"},{"version":"v26.2.0","date":"2020-01-01","lts":false}]`, want: "", wantError: "--min-age 0"},
		{name: "zero age", latest: "26.2.1", minAge: 0, status: 0, index: "", want: "26.2.1", wantError: ""},
		{name: "invalid latest", latest: "invalid", minAge: 0, status: 0, index: "", want: "", wantError: "invalid Node.js LTS version"},
		{name: "negative age", latest: "26.2.1", minAge: -1, status: 0, index: "", want: "", wantError: "cannot be negative"},
		{name: "index unavailable", latest: "26.2.1", minAge: 10080, status: http.StatusNotFound, index: "", want: "", wantError: "fetch Node.js distribution index"},
		{name: "invalid date", latest: "26.2.1", minAge: 10080, status: http.StatusOK, index: `[{"version":"v26.2.1","date":"invalid","lts":"Example"}]`, want: "", wantError: "invalid release date"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.status == 0 || r.URL.Path != "/index.json" {
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.index))
			}))
			t.Cleanup(server.Close)
			got, err := NodeLTSRelease(t.Context(), server.Client(), server.URL, tc.latest, tc.minAge)
			if got != tc.want {
				t.Errorf("got version %q, want %q", got, tc.want)
			}
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("got error %v, want %q", err, tc.wantError)
			}
			if tc.name == "invalid date" && strings.Contains(err.Error(), "--min-age 0") {
				t.Fatalf("malformed metadata must not suggest disabling the age filter: %v", err)
			}
		})
	}
}
