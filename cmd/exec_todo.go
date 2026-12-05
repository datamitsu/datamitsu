package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/datamitsu/datamitsu/internal/facts"
	"github.com/datamitsu/datamitsu/internal/traverser"
)

// GetRepositoryRoot returns the selected repository root for the current directory.
func GetRepositoryRoot(ctx context.Context) (string, error) {
	repoContext, err := facts.GetRepoContext(ctx)
	if err != nil {
		return "", err
	}
	if repoContext.Root == "" {
		return "", errors.New("no repository root found")
	}
	return repoContext.Root, nil
}

// GitignoreMatcher is the shared VCS-aware ignore matcher.
type GitignoreMatcher = traverser.GitIgnore

// CollectGitignoreRules builds the shared ignore matcher for root and target.
func CollectGitignoreRules(ctx context.Context, root, target string) (*GitignoreMatcher, error) {
	return traverser.NewRepositoryIgnore(ctx, root, target)
}

// GetGitignoreMatcher builds the selected repository's ignore matcher for cwd.
func GetGitignoreMatcher(ctx context.Context) (*GitignoreMatcher, error) {
	root, err := GetRepositoryRoot(ctx)
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("getwd: %w", err)
	}
	return CollectGitignoreRules(ctx, root, cwd)
}
