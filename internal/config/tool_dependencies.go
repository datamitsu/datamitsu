package config

import (
	"fmt"
	"slices"
	"strings"
)

func toolDependencyErrors(tools MapOfTools, names []string) []string {
	var errs []string
	for _, kind := range []OperationType{OpFix, OpLint} {
		state := make(map[string]uint8, len(names))
		var path []string
		var visit func(string)
		visit = func(name string) {
			state[name] = 1
			path = append(path, name)
			deps := tools[name].Operations[kind].DependsOn
			for i, dep := range deps {
				if slices.Contains(deps[:i], dep) {
					errs = append(errs, fmt.Sprintf("tool %q operation %q: duplicate dependsOn %q", name, kind, dep))
					continue
				}
				if _, ok := tools[dep].Operations[kind]; !ok {
					errs = append(errs, fmt.Sprintf("tool %q operation %q: dependsOn %q has no %s operation", name, kind, dep, kind))
					continue
				}
				switch state[dep] {
				case 0:
					visit(dep)
				case 1:
					errs = append(errs, fmt.Sprintf("tool %q operation %q: dependsOn cycle: %s -> %s", name, kind, strings.Join(path[slices.Index(path, dep):], " -> "), dep))
				}
			}
			path = path[:len(path)-1]
			state[name] = 2
		}
		for _, name := range names {
			if state[name] == 0 {
				visit(name)
			}
		}
	}
	return errs
}
