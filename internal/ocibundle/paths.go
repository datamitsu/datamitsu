package ocibundle

import (
	"fmt"
	"path/filepath"
	"sort"

	"github.com/datamitsu/datamitsu/internal/binmanager"
	"github.com/datamitsu/datamitsu/internal/config"
	"github.com/datamitsu/datamitsu/internal/parsermanager"
	"github.com/datamitsu/datamitsu/internal/runtimemanager"
	"github.com/datamitsu/datamitsu/internal/storelock"

	"go.uber.org/zap"
)

// storeManagers bundles the two managers used to replicate the store path
// math. They are cheap to construct and stateless for path computation.
type storeManagers struct {
	rm *runtimemanager.RuntimeManager
	bm *binmanager.BinManager
}

func newStoreManagers(cfg *config.Config) storeManagers {
	rm := runtimemanager.New(cfg.Runtimes)
	return storeManagers{rm: rm, bm: binmanager.New(cfg.Apps, cfg.Bundles, rm)}
}

// subtreeRel converts an absolute store path into the store-relative subtree
// string used by the com.datamitsu.subtree annotations.
func subtreeRel(storeRoot, abs string) (string, error) {
	rel, err := storelock.RelativeTarget(storeRoot, abs)
	if err != nil {
		return "", fmt.Errorf("path %q is outside the store root %q", abs, storeRoot)
	}
	return filepath.ToSlash(rel), nil
}

// parserOwnerPrefix labels the parser entries of expectedSubtrees. They are an
// over-pull rather than a requirement — a tool runs without its output parser —
// so completeness checks skip them; see the parser loop below.
const parserOwnerPrefix = "parser "

// expectedSubtrees computes the store-relative subtrees the given tools (and
// their transitive store dependencies: the runtime of a runtime app, the
// shared CPython for uv) are expected to occupy.
// neededRuntimes adds standalone runtime targets (install --runtime). The map
// value is a human-readable owner label for diagnostics. Tools whose path
// cannot be computed (unknown name, shell app, platform-unavailable binary)
// contribute nothing — the regular network path reports those.
func expectedSubtrees(cfg *config.Config, storeRoot string, needed, neededRuntimes []string) map[string]string {
	mgrs := newStoreManagers(cfg)
	expected := make(map[string]string)

	addPath := func(abs, owner string) {
		rel, err := subtreeRel(storeRoot, abs)
		if err != nil {
			log.Debug("skipping expected path outside store", zap.String("owner", owner), zap.Error(err))
			return
		}
		expected[rel] = owner
	}

	addRuntime := func(runtimeName string) {
		rc, ok := cfg.Runtimes[runtimeName]
		if !ok {
			return
		}
		if rc.Kind != config.RuntimeKindGo {
			if runtimePath, managed, err := mgrs.rm.ComputeRuntimeStorePath(runtimeName); err != nil {
				log.Debug("cannot compute runtime store path",
					zap.String("runtime", runtimeName), zap.Error(err))
			} else if managed {
				addPath(runtimePath, "runtime "+runtimeName)
			}
		}
		if rc.Kind == config.RuntimeKindUV {
			dataPath, err := mgrs.rm.ComputeRuntimeDataPath(runtimeName)
			if err != nil {
				log.Debug("cannot compute Python runtime data path", zap.String("runtime", runtimeName), zap.Error(err))
			} else {
				addPath(filepath.Join(dataPath, "python"), "Python runtime "+runtimeName)
			}
		}
	}

	for _, runtimeName := range neededRuntimes {
		addRuntime(runtimeName)
	}

	names, closureErr := binmanager.AppDependencyClosure(cfg.Apps, needed)
	if closureErr != nil {
		log.Debug("cannot resolve every needed app", zap.Error(closureErr))
	}
	for _, name := range names {
		app, ok := cfg.Apps[name]
		if !ok || app.Shell != nil {
			continue
		}

		abs, err := mgrs.bm.ComputeInstallPath(name)
		if err != nil {
			log.Debug("cannot compute install path for needed tool; bundle cannot cover it",
				zap.String("app", name), zap.Error(err))
			continue
		}
		addPath(abs, name)

		// A declared prepare step adds the prepared state subtree to the
		// expected set: seeding it means the consumer never runs the step
		// (the marker's presence is the readiness the run path checks).
		// ComputePreparedKey is a pure function of the config, so the
		// builder and the consumer agree on the path.
		if app.Prepare != nil {
			if key, kerr := mgrs.bm.ComputePreparedKey(name); kerr == nil {
				addPath(filepath.Join(binmanager.PreparePath(), name, key), "prepared "+name)
			} else {
				log.Debug("cannot compute prepared key; bundle cannot cover the step",
					zap.String("app", name), zap.Error(kerr))
			}
		}
		kind, runtimeRef, isRuntimeApp := runtimeAppKind(app)
		if !isRuntimeApp {
			continue
		}

		runtimeName, _, err := mgrs.rm.ResolveRuntime(runtimeRef, kind)
		if err != nil {
			log.Debug("cannot resolve runtime for needed tool",
				zap.String("app", name), zap.Error(err))
			continue
		}

		addRuntime(runtimeName)
	}
	// WASM output-parser modules referenced by any tool. They are small and shared
	// across tools, so a demand-driven seed includes every referenced module rather
	// than mapping each tool→app→parser precisely — keeping the airgapped parser
	// path working with a negligible over-pull. The full seed covers them anyway
	// (exact target validation accepts .parsers/<module>/<identity>); this is only for `seed --apps`.
	for module := range referencedParserModules(cfg) {
		p, ok := cfg.Parsers[module]
		if !ok {
			continue // a dangling outputParser reference is a config-validation concern
		}
		addPath(parsermanager.ModuleStorePath(module, p), parserOwnerPrefix+module)
	}

	return expected
}

// referencedParserModules collects the distinct `parsers` module keys referenced
// by any tool's outputParser. A tool with no parser contributes nothing.
func referencedParserModules(cfg *config.Config) map[string]struct{} {
	modules := make(map[string]struct{})
	for _, tool := range cfg.Tools {
		if tool.OutputParser != nil && tool.OutputParser.Module != "" {
			modules[tool.OutputParser.Module] = struct{}{}
		}
	}
	return modules
}

// runtimeAppKind reports a runtime-managed app's kind and explicit runtime
// reference, mirroring the App.* sub-config precedence used by runtimemanager.
func runtimeAppKind(app binmanager.App) (kind config.RuntimeKind, runtimeRef string, ok bool) {
	switch {
	case app.Bun != nil:
		return config.RuntimeKindBun, app.Bun.Runtime, true
	case app.Uv != nil:
		return config.RuntimeKindUV, app.Uv.Runtime, true
	case app.Node != nil:
		return config.RuntimeKindNode, app.Node.Runtime, true
	case app.Jvm != nil:
		return config.RuntimeKindJVM, app.Jvm.Runtime, true
	case app.Go != nil:
		return config.RuntimeKindGo, app.Go.Runtime, true
	default:
		return "", "", false
	}
}

type subtreeIndex map[string]subtreeSpec

type subtreeSpec struct {
	relPath    string
	sha256     string
	owner      string
	executable bool
	verifyHash bool
	// legacyRel is, for a configured single-file binary app, the store target older cores
	// published it at (a bare file .bin/<app>/<configHash>). It is never an installation of this
	// core; see legacyOwner.
	legacyRel string
}

// buildSubtreeIndex describes known single-file installs and artifacts whose
// published hash covers the installed bytes. For an extracted executable the
// published hash covers the archive, so only the OCI digest chain verifies it.
// A single-file install also records the target the older single-file layout
// used for the same configuration, so that layout is recognized, not seeded.
func buildSubtreeIndex(cfg *config.Config, storeRoot string) subtreeIndex {
	mgrs := newStoreManagers(cfg)
	index := make(subtreeIndex)

	for name, app := range cfg.Apps {
		switch {
		case app.Binary != nil:
			info, err := mgrs.bm.ResolvedBinaryInfo(name)
			if err != nil {
				continue
			}
			if info.ExtractDir {
				continue
			}
			abs, err := mgrs.bm.ComputeInstallPath(name)
			if err != nil {
				continue
			}
			rel, err := subtreeRel(storeRoot, abs)
			if err != nil {
				continue
			}
			spec := subtreeSpec{relPath: singleFileCommand(name), sha256: info.Hash, owner: name, executable: true, verifyHash: info.ContentType == binmanager.BinContentTypeBinary, legacyRel: ""}
			if legacyAbs, ok, err := mgrs.bm.LegacySingleFileStorePath(name); err == nil && ok {
				if legacy, err := subtreeRel(storeRoot, legacyAbs); err == nil && legacy != rel {
					spec.legacyRel = legacy
				}
			}
			index[rel] = spec
		case app.Jvm != nil:
			abs, err := mgrs.bm.ComputeInstallPath(name)
			if err != nil {
				continue
			}
			rel, err := subtreeRel(storeRoot, abs)
			if err != nil {
				continue
			}
			index[rel] = subtreeSpec{relPath: name + ".jar", sha256: app.Jvm.JarHash, owner: name, executable: false, verifyHash: true, legacyRel: ""}
		}
	}

	// WASM parser modules are the ideal re-verify case: a single module.wasm stored
	// verbatim, whose published SHA-256 (config Hash) is the content hash. Index
	// every declared parser; only subtrees actually seeded are re-verified.
	parserNames := make([]string, 0, len(cfg.Parsers))
	for name := range cfg.Parsers {
		parserNames = append(parserNames, name)
	}
	sort.Strings(parserNames)
	for _, name := range parserNames {
		p := cfg.Parsers[name]
		if p.Hash == "" {
			continue // hash is mandatory; a missing one is a config error reported elsewhere
		}
		rel, err := subtreeRel(storeRoot, parsermanager.ModuleStorePath(name, p))
		if err != nil {
			continue
		}
		index[rel] = subtreeSpec{relPath: parsermanager.WASMFileName, sha256: p.Hash, owner: "parser " + name, executable: false, verifyHash: true, legacyRel: ""}
	}
	return index
}

// legacyOwner reports the configured single-file binary app that older cores published at
// subtree, as a bare file named by its configuration hash. Such a target is never an installation
// of this core: it is never ready, and a bundle layer for it is never placed.
func (index subtreeIndex) legacyOwner(subtree string) (string, bool) {
	if subtree == "" {
		return "", false
	}
	for _, spec := range index {
		if spec.legacyRel == subtree {
			return spec.owner, true
		}
	}
	return "", false
}
