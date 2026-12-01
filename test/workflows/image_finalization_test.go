package workflows_test

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReleaseResultDoesNotPromoteBeforeEverySelectedPublisherCompletes(t *testing.T) {
	for _, tc := range []struct{ mode, job, outcome string }{
		{"unstable", "images", "failure"},
		{"prerelease", "github-release", "skipped"},
		{"rc", "rubygems", "cancelled"},
		{"stable", "editor", "failure"},
	} {
		t.Run(tc.mode+"/"+tc.job, func(t *testing.T) {
			results := resultMap(tc.mode)
			results[tc.job]["result"] = tc.outcome
			encoded, err := json.Marshal(results)
			if err != nil {
				t.Fatal(err)
			}
			data, err := runPython(t, ".", releaseResult, map[string]string{"RESULTS": string(encoded)}, tc.mode)
			if err == nil || !strings.Contains(string(data), "Promotion held") {
				t.Fatalf("promotion accepted %s=%s: %v: %s", tc.job, tc.outcome, err, data)
			}
		})
	}
}
