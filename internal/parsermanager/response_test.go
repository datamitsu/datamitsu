package parsermanager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecodeResponse(t *testing.T) {
	tests := []struct {
		name       string
		data       string
		exit       int32
		abi        int
		recognized bool
		format     string
		messages   []string
		partial    bool
	}{
		{format: "", partial: false, name: "v1 findings", data: `[{"message":"a"}]`, exit: 1, abi: 1, recognized: true, messages: []string{"a"}},
		{format: "", messages: nil, partial: false, name: "v1 empty on exit 0 is a clean run", data: `[]`, exit: 0, abi: 1, recognized: true},
		{recognized: false, format: "", messages: nil, partial: false, name: "v1 empty on a failure recognized nothing", data: `[]`, exit: 2, abi: 1},
		{recognized: false, format: "", messages: nil, partial: false, name: "v1 null reads as empty", data: `null`, exit: 1, abi: 1},
		{
			partial: false,
			name:    "v2 findings", data: `{"recognized":true,"format":"sarif","diagnostics":[{"message":"b","row":3}]}`,
			exit: 1, abi: 2, recognized: true, format: "sarif", messages: []string{"b"},
		},
		{
			messages: nil,
			partial:  false,
			name:     "v2 recognized and clean under a failure", data: ` {"recognized":true,"format":"eslint","diagnostics":[]}`,
			exit: 1, abi: 2, recognized: true, format: "eslint",
		},
		{recognized: false, messages: nil, partial: false, name: "v2 not recognized", data: `{"recognized":false,"format":"gcc","diagnostics":[]}`, exit: 0, abi: 2, format: "gcc"},
		{recognized: false, format: "", messages: nil, partial: false, name: "v2 diagnostics absent", data: "\n{\"recognized\":false}", exit: 1, abi: 2},
		{
			name: "v2 partial", data: `{"recognized":true,"format":"sarif","diagnostics":[{"message":"d"}],"partial":true}`,
			exit: 1, abi: 2, recognized: true, format: "sarif", messages: []string{"d"}, partial: true,
		},
		{
			partial: false,
			name:    "v2 fields a newer module adds are ignored",
			data:    `{"recognized":true,"format":"sarif","confidence":0.9,"diagnostics":[{"message":"c","extra":{"x":1}}]}`,
			exit:    0, abi: 2, recognized: true, format: "sarif", messages: []string{"c"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DecodeResponse([]byte(tt.data), tt.exit)
			if err != nil {
				t.Fatalf("DecodeResponse() error = %v", err)
			}
			if got.ABI != tt.abi || got.Recognized != tt.recognized || got.Format != tt.format || got.Partial != tt.partial {
				t.Errorf("DecodeResponse() = abi %d recognized %v format %q partial %v, want %d %v %q %v",
					got.ABI, got.Recognized, got.Format, got.Partial, tt.abi, tt.recognized, tt.format, tt.partial)
			}
			if got.Diagnostics == nil {
				t.Error("Diagnostics = nil, want a list")
			}
			if msgs := messages(got.Diagnostics); strings.Join(msgs, ",") != strings.Join(tt.messages, ",") {
				t.Errorf("messages = %v, want %v", msgs, tt.messages)
			}
		})
	}
}

func TestDecodeResponseRejects(t *testing.T) {
	for _, data := range []string{``, `{`, `"x"`, `{"format":"sarif","diagnostics":[]}`, `{"recognized":"yes"}`} {
		if _, err := DecodeResponse([]byte(data), 0); err == nil {
			t.Errorf("DecodeResponse(%q) error = nil, want one", data)
		}
	}
}

func TestDecodeResponseInputSkipsAndExtractionPrecision(t *testing.T) {
	cases := []struct {
		name                  string
		data                  string
		wantPartial           bool
		wantExtractionPartial bool
		wantSkips             int
	}{
		{"legacy partial", `{"recognized":true,"partial":true}`, true, true, 0},
		{"skip-only", `{"recognized":true,"partial":true,"extractionPartial":false,"skipped":[{"file":"a.yaml","reason":"ambiguous schema","category":"catalog-ambiguous"}]}`, true, false, 1},
		{"extraction plus skips", `{"recognized":true,"partial":true,"extractionPartial":true,"skipped":[{"file":"a.yaml","reason":"bad input","category":"unknown"}]}`, true, true, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeResponse([]byte(tc.data), 0)
			if err != nil {
				t.Fatal(err)
			}
			if got.Partial != tc.wantPartial || got.ExtractionWasPartial() != tc.wantExtractionPartial || len(got.Skipped) != tc.wantSkips {
				t.Fatalf("decoded response = %+v", got)
			}
		})
	}
}

// TestDecodeResponseHandWrittenV2 reads the object form a module of ABI 2
// answers with, written by hand before any such module existed.
func TestDecodeResponseHandWrittenV2(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "response-v2.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	got, err := DecodeResponse(data, 1)
	if err != nil {
		t.Fatalf("DecodeResponse() error = %v", err)
	}
	if got.ABI != 2 || !got.Recognized || got.Format != "checkstyle-xml" || len(got.Diagnostics) != 2 {
		t.Fatalf("DecodeResponse() = %+v", got)
	}
	d := got.Diagnostics[1]
	if d.File == nil || *d.File != "src/b.sh" || d.Row == nil || *d.Row != 7 || d.Code == nil || *d.Code != "SC2086" {
		t.Errorf("second diagnostic = %+v", d)
	}
}

func TestNormalizeSchema(t *testing.T) {
	tests := []struct {
		name       string
		in         Capabilities
		wantSchema int
		wantABI    int
	}{
		{"schema 1 answers arrays", Capabilities{Module: "", Version: "", ABI: 0, Features: nil, Tools: nil, Raw: nil, SchemaVersion: 1}, 1, 1},
		{"schema 2 answers arrays", Capabilities{Module: "", Version: "", ABI: 0, Features: nil, Tools: nil, Raw: nil, SchemaVersion: 2}, 2, 1},
		{"schema 3 declares its abi", Capabilities{Module: "", Version: "", Features: nil, Tools: nil, Raw: nil, SchemaVersion: 3, ABI: 2}, 3, 2},
		{"a newer schema retains its declared version", Capabilities{Module: "", Version: "", Features: nil, Tools: nil, Raw: nil, SchemaVersion: 99, ABI: 2}, 99, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caps := tt.in
			normalizeSchema(&caps)
			if caps.SchemaVersion != tt.wantSchema || caps.ABI != tt.wantABI {
				t.Errorf("normalizeSchema() = schema %d abi %d, want %d %d", caps.SchemaVersion, caps.ABI, tt.wantSchema, tt.wantABI)
			}
		})
	}
}

// TestParseAnswersOfTheCommittedModules reads the ABI 1 answers of the module
// the core is tested against and of the released one.
func TestParseAnswersOfTheCommittedModules(t *testing.T) {
	ctx := context.Background()
	modules := map[string][]byte{"echo.wasm": echoWASM(t), "released v1": releasedV1(t)}
	for name, wasm := range modules {
		t.Run(name, func(t *testing.T) {
			clean, err := ParseLocal(ctx, wasm, "yamllint", nil, nil, 0)
			if err != nil {
				t.Fatalf("ParseLocal() error = %v", err)
			}
			if !clean.Recognized || len(clean.Diagnostics) != 0 {
				t.Errorf("clean run = %+v, want recognized and empty", clean)
			}
			failed, err := ParseLocal(ctx, wasm, "yamllint", []byte("not yamllint output"), nil, 1)
			if err != nil {
				t.Fatalf("ParseLocal() error = %v", err)
			}
			if failed.Recognized {
				t.Errorf("an empty answer on a failure = %+v, want not recognized", failed)
			}
		})
	}
}

// TestTheCurrentModuleAnswersInABI2 reads echo.wasm, the module this crate
// builds today: an object that names the key it read.
func TestTheCurrentModuleAnswersInABI2(t *testing.T) {
	ctx := context.Background()
	wasm := echoWASM(t)
	caps, err := DescribeLocal(ctx, wasm)
	if err != nil {
		t.Fatalf("DescribeLocal() error = %v", err)
	}
	if caps.SchemaVersion != SchemaABI2 || caps.ABI != 2 {
		t.Fatalf("describe = schema %d abi %d, want %d and 2", caps.SchemaVersion, caps.ABI, SchemaABI2)
	}
	resp, err := ParseLocal(ctx, wasm, "sarif", []byte(`{"version":"2.1.0","runs":[]}`), nil, 1)
	if err != nil {
		t.Fatalf("ParseLocal() error = %v", err)
	}
	if resp.ABI != 2 || !resp.Recognized || resp.Format != "sarif" || len(resp.Diagnostics) != 0 {
		t.Errorf("a clean SARIF log = %+v, want recognized, format sarif, no diagnostics", resp)
	}
	resp, err = ParseLocal(ctx, wasm, "fallback", []byte("a.c:1:2: error: m\n"), nil, 1)
	if err != nil {
		t.Fatalf("ParseLocal() error = %v", err)
	}
	if !resp.Recognized || resp.Format != "gcc" || len(resp.Diagnostics) != 1 {
		t.Errorf("the sniffer = %+v, want gcc with one finding", resp)
	}
}
