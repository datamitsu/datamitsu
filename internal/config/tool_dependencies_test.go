package config

import (
	"strings"
	"testing"
)

func TestToolDependencyErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b []string
		want string
	}{
		{name: "valid", a: []string{"b"}, b: nil, want: ""},
		{name: "missing tool", a: []string{"missing"}, b: nil, want: `dependsOn "missing" has no fix operation`},
		{name: "other operation", a: []string{"lint-only"}, b: nil, want: `dependsOn "lint-only" has no fix operation`},
		{name: "duplicate", a: []string{"b", "b"}, b: nil, want: `duplicate dependsOn "b"`},
		{name: "self", a: []string{"a"}, b: nil, want: `a -> a`},
		{name: "cycle", a: []string{"b"}, b: []string{"a"}, want: `a -> b -> a`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a, b, lint ToolOperation
			a.DependsOn, b.DependsOn = tc.a, tc.b
			tools := MapOfTools{
				"a":         {Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", OutputParser: nil, Operations: map[OperationType]ToolOperation{OpFix: a}},
				"b":         {Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", OutputParser: nil, Operations: map[OperationType]ToolOperation{OpFix: b}},
				"lint-only": {Name: "", ProjectTypes: nil, Skip: false, SkipReason: "", OutputParser: nil, Operations: map[OperationType]ToolOperation{OpLint: lint}},
			}
			got := toolDependencyErrors(tools, []string{"a", "b", "lint-only"})
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("unexpected errors: %v", got)
				}
			} else if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Fatalf("errors = %v, want one containing %q", got, tc.want)
			}
		})
	}
}
