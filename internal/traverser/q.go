package traverser

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/datamitsu/datamitsu/internal/facts"
	"github.com/datamitsu/datamitsu/internal/repository"
	"github.com/go-git/go-git/v6/plumbing/format/gitignore"
	"golang.org/x/sync/errgroup"
)

type gitIgnoreFile struct {
	content []byte
	absPath string
	// repoWide marks an exclude file whose patterns are relative to the root
	// wherever the file itself lives (core.excludesFile, info/exclude).
	repoWide bool
}

// GitIgnore accumulates .gitignore files for a repository and compiles them
// into matchable patterns to decide whether a path is ignored.
type GitIgnore struct {
	root         string
	list         []gitIgnoreFile
	patterns     []gitignore.Pattern
	ignoredPaths map[string]struct{}
	repoContext  repository.Context
	isCompiled   bool
}

// NewGitIgnore returns a GitIgnore rooted at the given repository root path.
// A directly constructed matcher treats root as a Git working tree, so its
// repository-wide exclude files (core.excludesFile, info/exclude) apply.
// Callers that know the selected repository context replace it explicitly.
func NewGitIgnore(root string) *GitIgnore {
	root = filepath.Clean(root)
	return &GitIgnore{
		ignoredPaths: nil,
		repoContext:  repository.Context{Root: root, Kind: repository.KindGit, GitRoot: root, GitWorktreeRoot: "", GitBackendRoot: "", StatePath: ""},
		list:         nil,
		patterns:     nil,
		isCompiled:   false,
		root:         root,
	}
}

// NewRepositoryIgnore returns an ignore matcher for the repository containing root.
func NewRepositoryIgnore(ctx context.Context, root, target string) (*GitIgnore, error) {
	matcher := NewGitIgnore(root)
	if matcher.contains(target) {
		repoContext, err := facts.GetRepoContextAt(ctx, root)
		if err != nil {
			return nil, err
		}
		matcher.repoContext = repoContext
		if err := matcher.CollectRules(ctx, target); err != nil {
			return nil, err
		}
	}
	if err := matcher.Compile(); err != nil {
		return nil, err
	}
	return matcher, nil
}

// Compile parses all collected .gitignore files into gitignore patterns.
func (g *GitIgnore) Compile() error {
	for _, res := range g.list {
		domain := []string{}
		if !res.repoWide {
			relPath, err := filepath.Rel(g.root, filepath.Dir(res.absPath))
			if err != nil {
				continue
			}
			if relPath != "." {
				domain = strings.Split(relPath, string(filepath.Separator))
			}
		}

		scanner := bufio.NewScanner(bytes.NewReader(res.content))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}

			pattern := gitignore.ParsePattern(line, domain)
			g.patterns = append(g.patterns, pattern)
		}
	}

	g.isCompiled = true

	return nil
}

// CountPatterns returns the number of compiled patterns, or an error if the
// GitIgnore has not been compiled yet.
func (g *GitIgnore) CountPatterns() (int, error) {
	if !g.isCompiled {
		return 0, errors.New("is not compiled")
	}

	return len(g.patterns), nil
}

// Clone returns a copy of the GitIgnore with its collected files but without
// compiled patterns, so additional files can be added before compiling.
func (g *GitIgnore) Clone() *GitIgnore {
	ignored := make(map[string]struct{}, len(g.ignoredPaths))
	for path := range g.ignoredPaths {
		ignored[path] = struct{}{}
	}
	return &GitIgnore{
		root:         g.root,
		patterns:     nil,
		isCompiled:   false,
		list:         append([]gitIgnoreFile{}, g.list...),
		ignoredPaths: ignored,
		repoContext:  g.repoContext,
	}
}

// AddGitIgnoreFile registers a .gitignore file's content for later compilation.
// It panics if the GitIgnore has already been compiled.
func (g *GitIgnore) AddGitIgnoreFile(absPath string, content []byte) {
	if g.isCompiled {
		panic("already compiled")
	}

	g.list = append(g.list, gitIgnoreFile{
		repoWide: false,
		absPath:  absPath,
		content:  content,
	})
}

// IsIgnored reports whether the given path is ignored by the compiled patterns.
// It panics if the GitIgnore has not been compiled.
func (g *GitIgnore) IsIgnored(path string, isDir bool) bool {
	if !g.isCompiled {
		panic("is not compiled")
	}

	path = filepath.Clean(path)
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(g.root, path)
		if err != nil {
			return false
		}
		path = rel
	}
	path = filepath.ToSlash(path)
	if g.repoContext.Kind == repository.KindHg {
		if _, ignored := g.ignoredPaths[path]; ignored {
			return true
		}
	}
	if len(g.patterns) == 0 {
		return false
	}

	parts := strings.Split(path, "/")
	matcher := gitignore.NewMatcher(g.patterns)
	return matcher.Match(parts, isDir)
}

// CollectRules reads git's repository-wide exclude files and all .gitignore
// files from the root down to target, and adds them to the GitIgnore in
// increasing precedence. Targets outside the root are ignored.
func (g *GitIgnore) CollectRules(ctx context.Context, target string) error {
	if g.isCompiled {
		panic("already compiled")
	}

	target = filepath.Clean(target)

	if !g.contains(target) {
		return nil
	}

	if g.repoContext.Kind == repository.KindHg {
		return g.collectMercurialIgnored(ctx)
	}
	excludes := repoExcludeFilesFor(ctx, g.root, g.repoContext)
	paths := slices.Concat(excludes, collectGitignorePaths(g.root, target))

	type result struct {
		index int
		file  gitIgnoreFile
	}

	resultCh := make(chan result, len(paths))
	gr, gctx := errgroup.WithContext(ctx)

	for i, path := range paths {
		gr.Go(func() error {
			if err := gctx.Err(); err != nil {
				return fmt.Errorf("collect gitignore rules: %w", err)
			}

			content, err := os.ReadFile(path)
			if err != nil {
				return nil //nolint:nilerr // skip unreadable gitignore, keep collecting the rest
			}

			// relPath, err := filepath.Rel(root, filepath.Dir(path))
			// if err != nil {
			// 	return nil
			// }

			// domain := []string{}
			// if relPath != "." {
			// 	domain = strings.Split(relPath, string(filepath.Separator))
			// }

			// var patterns []gitignore.Pattern
			// var stringPatterns []string
			// scanner := bufio.NewScanner(bytes.NewReader(content))
			// for scanner.Scan() {
			// 	line := strings.TrimSpace(scanner.Text())
			// 	if line == "" || strings.HasPrefix(line, "#") {
			// 		continue
			// 	}

			// 	stringPatterns = append(stringPatterns, line)

			// 	pattern := gitignore.ParsePattern(line, domain)
			// 	patterns = append(patterns, pattern)
			// }

			file := gitIgnoreFile{
				content:  content,
				absPath:  path,
				repoWide: i < len(excludes),
			}

			resultCh <- result{index: i, file: file}
			return nil
		})
	}

	if err := gr.Wait(); err != nil {
		return fmt.Errorf("read gitignore files: %w", err)
	}
	close(resultCh)

	list := make([]gitIgnoreFile, len(paths))
	filled := make([]bool, len(paths))
	for res := range resultCh {
		list[res.index] = res.file
		filled[res.index] = true
	}

	for i, ok := range filled {
		if ok {
			g.list = append(g.list, list[i])
		}
	}

	return nil
}

func (g *GitIgnore) contains(target string) bool {
	rel, err := filepath.Rel(g.root, target)
	return err == nil && filepath.IsLocal(rel)
}

func (g *GitIgnore) collectMercurialIgnored(ctx context.Context) error {
	// The repository root is a discovered workspace path, not executable input.
	// #nosec G204 -- hg is fixed and root is passed as an argument.
	cmd := exec.CommandContext(ctx, "hg", "--repository", g.root, "status", "--ignored", "--print0")
	cmd.Dir = g.root
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("list Mercurial ignored paths: %w", err)
	}
	g.ignoredPaths = make(map[string]struct{})
	for record := range bytes.SplitSeq(out, []byte{0}) {
		if len(record) < 3 || record[0] != 'I' || record[1] != ' ' {
			continue
		}
		path := filepath.ToSlash(filepath.Clean(string(record[2:])))
		if path != "." {
			g.ignoredPaths[path] = struct{}{}
		}
	}
	return nil
}
