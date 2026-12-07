package traverser

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/datamitsu/datamitsu/internal/facts"
	"github.com/datamitsu/datamitsu/internal/repository"
	"github.com/datamitsu/datamitsu/internal/trace"

	"golang.org/x/sync/errgroup"
)

// cntWalks counts full gitignore-aware repository walks. One invocation should
// need one; more than that is duplicated discovery.
var cntWalks = trace.NewCounter("walk.repository_walks")

// Walker recursively collects non-ignored file paths under a directory,
// applying .gitignore rules relative to the repository root.
type Walker struct {
	rootPath string
	path     string
	git      *GitIgnore
	// onDir, when non-nil, is called with the absolute path of every directory
	// the walker descends into — after .git, symlink and gitignore filtering,
	// so only directories that would be walked are reported. It is called from
	// multiple goroutines (walk fans out over subdirectories): the callback
	// must be safe for concurrent use.
	onDir func(path string)
}

// Walk returns all non-ignored file paths discovered under the walker's path.
func (w *Walker) Walk(ctx context.Context) ([]string, error) {
	results := make([]string, 0, 10000)
	mu := &sync.Mutex{}

	err := w.walk(ctx, &results, mu)
	return results, err
}

func (w *Walker) walk(ctx context.Context, results *[]string, mu *sync.Mutex) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("walk %q: %w", w.path, ctx.Err())
	}

	// This directory survived the parent's filtering (and the scan root starts
	// its own walk here), so every descended-into directory is reported exactly
	// once.
	if w.onDir != nil {
		w.onDir(w.path)
	}

	git := w.git

	gitignorePath := filepath.Join(w.path, ".gitignore")
	if _, err := os.Stat(gitignorePath); err == nil {
		if content, err := os.ReadFile(gitignorePath); err == nil {
			git = w.git.Clone()
			git.AddGitIgnoreFile(gitignorePath, content)
			_ = git.Compile()
		}
	}

	entries, err := os.ReadDir(w.path)
	if err != nil {
		return fmt.Errorf("read dir %q: %w", w.path, err)
	}

	var localFiles []string
	var dirs []string

	localFiles = make([]string, 0, len(entries))
	dirs = make([]string, 0, len(entries)/4)

	for _, d := range entries {
		select {
		case <-ctx.Done():
			return fmt.Errorf("walk %q: %w", w.path, ctx.Err())
		default:
		}

		name := d.Name()

		// VCS metadata is not an input file.
		if name == ".git" || name == ".jj" || name == ".hg" {
			continue
		}

		currentPath := filepath.Join(w.path, name)

		if git.IsIgnored(currentPath, d.IsDir()) {
			continue
		}

		if d.Type()&fs.ModeSymlink != 0 {
			continue
		}

		if d.IsDir() {
			dirs = append(dirs, currentPath)
		} else {
			localFiles = append(localFiles, currentPath)
		}
	}

	if len(localFiles) > 0 {
		mu.Lock()
		*results = append(*results, localFiles...)
		mu.Unlock()
	}

	if len(dirs) == 0 {
		return nil
	}

	gg, gCtx := errgroup.WithContext(ctx)
	gg.SetLimit(8)

	for _, dir := range dirs {
		gg.Go(func() error {
			childWalker := Walker{
				rootPath: w.rootPath,
				path:     dir,
				git:      git,
				onDir:    w.onDir,
			}
			return childWalker.walk(gCtx, results, mu)
		})
	}

	if err := gg.Wait(); err != nil {
		return fmt.Errorf("walk subdirectories of %q: %w", w.path, err)
	}
	return nil
}

// FindFiles finds all files in the repository starting from rootPath, respecting .gitignore
func FindFiles(ctx context.Context, rootPath string) ([]string, error) {
	return FindFilesFromPath(ctx, rootPath, rootPath)
}

// FindFilesFromPath finds all files starting from scanPath, respecting .gitignore from rootPath
func FindFilesFromPath(ctx context.Context, rootPath string, scanPath string) ([]string, error) {
	return FindFilesFromPathVisit(ctx, rootPath, scanPath, nil)
}

// FindFilesFromPathVisit is FindFilesFromPath that also reports directories:
// onDir is called with the absolute path of every directory the walk descends
// into, scanPath itself included — after .git, symlink and gitignore filtering,
// so only directories that would be walked are reported. The walk fans out
// across goroutines, so onDir must be safe for concurrent use.
//
// Repository discovery errors (for example a malformed .git marker) are
// returned unchanged before any directory is visited and without any files. A
// directory with no repository marker is not an error: it is walked as a
// rootless scan.
func FindFilesFromPathVisit(ctx context.Context, rootPath string, scanPath string, onDir func(absPath string)) ([]string, error) {
	repoContext, err := facts.GetRepoContextAt(ctx, rootPath)
	if err != nil {
		return nil, err
	}
	return walkFiles(ctx, repoContext, rootPath, scanPath, onDir)
}

// WalkRepository visits the root selected from the invocation directory. It does
// not probe that root again: colocated markers can have different precedence
// when discovery starts on the other side of a filesystem boundary.
func WalkRepository(ctx context.Context, repo repository.Context, onDir func(string)) ([]string, error) {
	return walkFiles(ctx, repo, repo.Root, repo.Root, onDir)
}

func walkFiles(ctx context.Context, repoContext repository.Context, rootPath, scanPath string, onDir func(string)) ([]string, error) {
	cntWalks.Add(1)
	walkSpan := trace.Start(trace.CatWalk, "traverser.walk")
	git := NewGitIgnore(rootPath)
	git.repoContext = repoContext
	rulesSpan := trace.Start(trace.CatWalk, "gitignore.compile")
	if err := git.CollectRules(ctx, rootPath); err != nil {
		rulesSpan.End()
		walkSpan.End()
		return nil, err
	}
	if err := git.Compile(); err != nil {
		rulesSpan.End()
		walkSpan.End()
		return nil, err
	}
	rulesSpan.End()

	w := Walker{
		rootPath: rootPath,
		path:     scanPath,
		git:      git,
		onDir:    onDir,
	}

	files, err := w.Walk(ctx)

	// Sorted before returning. The walk fans out across directories and appends
	// under a mutex, so its natural order is whatever the goroutines won — which
	// made every consumer non-reproducible: the plan's file lists and therefore
	// the argv handed to each tool, and, less visibly, the precedence between two
	// .datamitsuignore files at equal depth, which internal/datamitsuignore
	// resolves by discovery order. Sorting here fixes all of them at one place,
	// for a few milliseconds on a repository of tens of thousands of files.
	sort.Strings(files)

	walkSpan.EndWith(trace.A("scanPath", scanPath), trace.A("files", len(files)))
	return files, err
}

// SortAscending returns a sorted copy of arr without mutating the input.
func SortAscending(arr []string) []string {
	result := make([]string, len(arr))
	copy(result, arr)
	sort.Strings(result)
	return result
}

// Diff returns the elements of slice1 that are not present in slice2.
func Diff(slice1, slice2 []string) []string {
	map2 := make(map[string]bool)
	for _, item := range slice2 {
		map2[item] = true
	}

	result := []string{}
	for _, item := range slice1 {
		if !map2[item] {
			result = append(result, item)
		}
	}
	return result
}
