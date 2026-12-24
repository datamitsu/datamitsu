package parsermanager

import (
	"context"
	"encoding/json"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/datamitsu/datamitsu/internal/config"
)

func TestDescribeLocal_Fixture(t *testing.T) {
	caps, err := DescribeLocal(context.Background(), echoWASM(t))
	if err != nil {
		t.Fatalf("DescribeLocal() error = %v", err)
	}
	if caps.Module != "datamitsu-parsers" || caps.Version == "" {
		t.Fatalf("unexpected module/version: %+v", caps)
	}
	got := make(map[string]bool, len(caps.Tools))
	for _, tc := range caps.Tools {
		got[tc.Name] = true
	}
	for _, want := range []string{"echo", "yamllint", "dotenv_linter", "cue_fmt"} {
		if !got[want] {
			t.Errorf("describe missing tool %q; got %+v", want, caps.Tools)
		}
	}
}

func TestCatalogFromCapabilities_FlattensSortsAndAttributes(t *testing.T) {
	caps := Capabilities{
		Features: nil, Raw: nil,
		SchemaVersion: 0,
		ABI:           0,
		Module:        "m",
		Version:       "9",
		Tools: []ToolCapability{
			{Description: "", URL: "", Operations: nil, Severities: nil, ColumnUnit: "", Category: "", Kind: "", Name: "zeta"},
			{Description: "", URL: "", Severities: nil, ColumnUnit: "", Category: "", Kind: "", Name: "alpha", Operations: map[string]OperationRecipe{"lint": {Stdin: false, Args: []string{"-x"}}}},
		},
	}
	cat := CatalogFromCapabilities("p", caps)
	if len(cat.Tools) != 2 || cat.Tools[0].Name != "alpha" || cat.Tools[1].Name != "zeta" {
		t.Fatalf("tools not sorted by name: %+v", cat.Tools)
	}
	if cat.Tools[0].Parser != "p" || cat.Tools[0].Version != "9" || cat.Tools[0].Module != "m" {
		t.Errorf("attribution wrong: %+v", cat.Tools[0])
	}
	if modes := cat.Tools[0].Modes(); len(modes) != 1 || modes[0] != "lint" {
		t.Errorf("modes = %v, want [lint]", modes)
	}
}

// TestListCapabilities_DeduplicatesSharedModule proves two config entries with
// the same module hash resolve to one module: it is described exactly once (one
// server hit), the tool is listed once, attributed to the alphabetically-first
// entry, with no spurious conflict.
func TestListCapabilities_DeduplicatesSharedModule(t *testing.T) {
	t.Setenv("DATAMITSU_PARSERS_DIR", t.TempDir())
	ctx := context.Background()

	wasm := echoWASM(t)
	srv, hits := serveWASM(t, wasm)
	hash := sha256Hex(wasm)

	m := New(config.MapOfParsers{
		"echo":  {OCI: nil, URL: srv.URL, Hash: hash},
		"echo2": {OCI: nil, URL: srv.URL, Hash: hash},
	})

	cat, err := m.ListCapabilities(ctx)
	if err != nil {
		t.Fatalf("ListCapabilities() error = %v", err)
	}
	// The module dispatches several tools; every one is listed exactly once and
	// attributed to the alphabetically-first config entry ("echo", not "echo2"),
	// with no conflicts (it is the same module content).
	if len(cat.Tools) < 4 {
		t.Fatalf("got %d tools, want >= 4 (echo + real parsers): %+v", len(cat.Tools), cat.Tools)
	}
	seen := make(map[string]int)
	for _, tool := range cat.Tools {
		seen[tool.Name]++
		if tool.Parser != "echo" {
			t.Errorf("tool %q attributed to %q, want first entry %q", tool.Name, tool.Parser, "echo")
		}
	}
	for name, n := range seen {
		if n != 1 {
			t.Errorf("tool %q listed %d times, want 1 (deduplicated)", name, n)
		}
	}
	if len(cat.Conflicts) != 0 {
		t.Errorf("identical module must not conflict, got %v", cat.Conflicts)
	}
	if n := atomic.LoadInt64(hits); n != 1 {
		t.Fatalf("server hits = %d, want 1 (shared module described once)", n)
	}
}

func TestListCapabilities_EmptyIsEmpty(t *testing.T) {
	cat, err := New(nil).ListCapabilities(context.Background())
	if err != nil {
		t.Fatalf("ListCapabilities(nil) error = %v", err)
	}
	if len(cat.Tools) != 0 || len(cat.Conflicts) != 0 {
		t.Errorf("empty manager should yield empty catalog, got %+v", cat)
	}
}

// TestNormalizeSeverities covers the two descriptor schemas the core reads: a
// schema-1 module declares no vocabulary even if its JSON carried one, and a
// schema-2 or later tool that left the field out declares an empty one.
func TestNormalizeSeverities(t *testing.T) {
	cases := []struct {
		name     string
		describe string
		contract bool
		want     []string
	}{
		{"schema 1", `{"schemaVersion":1,"tools":[{"name":"t","severities":["error"]}]}`, false, nil},
		{"schema 2 with a vocabulary", `{"schemaVersion":2,"tools":[{"name":"t","severities":["error","warning"]}]}`, true, []string{"error", "warning"}},
		{"schema 2 with an empty vocabulary", `{"schemaVersion":2,"tools":[{"name":"t","severities":[]}]}`, true, []string{}},
		{"schema 2 without the field", `{"schemaVersion":2,"tools":[{"name":"t"}]}`, true, []string{}},
		{"a later schema", `{"schemaVersion":3,"tools":[{"name":"t","severities":["hint"],"future":1}]}`, true, []string{"hint"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var caps Capabilities
			if err := json.Unmarshal([]byte(tc.describe), &caps); err != nil {
				t.Fatal(err)
			}
			normalizeSeverities(&caps)
			if caps.SeverityContract() != tc.contract {
				t.Errorf("SeverityContract() = %v, want %v", caps.SeverityContract(), tc.contract)
			}
			got := caps.Tools[0].Severities
			if (got == nil) != (tc.want == nil) || !slices.Equal(got, tc.want) {
				t.Errorf("severities = %#v, want %#v", got, tc.want)
			}
		})
	}
}
