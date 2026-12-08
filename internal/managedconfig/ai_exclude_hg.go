package managedconfig

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// cspell:words hgrc rootglob
const hgAIIgnorePath = ".hg/datamitsu-ai.ignore"

func ensureHgAIExclude(root string) (bool, error) {
	hgDir := filepath.Join(root, ".hg")
	info, err := os.Lstat(hgDir)
	if err != nil {
		return false, fmt.Errorf("inspect Mercurial metadata directory: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false, fmt.Errorf("mercurial metadata path is not a real directory: %s", hgDir)
	}
	hgrc := filepath.Join(hgDir, "hgrc-not-shared")
	currentConfig, err := readHgHgrc(hgrc)
	if err != nil {
		return false, err
	}
	sharedConfig, err := readHgHgrc(filepath.Join(hgDir, "hgrc"))
	if err != nil {
		return false, err
	}
	for _, data := range [][]byte{sharedConfig, currentConfig} {
		if value, found, err := hgAISetting(data); err != nil {
			return false, err
		} else if found && value != filepath.ToSlash(hgAIIgnorePath) {
			return false, fmt.Errorf("mercurial ui.ignore.datamitsu already points to %q", value)
		}
	}

	ignoreFile := filepath.Join(root, filepath.FromSlash(hgAIIgnorePath))
	block := []byte("# datamitsu managed AI artifacts\nsyntax: rootglob\n" + strings.Join(aiExcludePatterns(), "\n") + "\n")
	ignoreChanged, err := updateAIManagedFile(ignoreFile, "Mercurial AI ignore", os.Rename, func(current []byte) ([]byte, error) {
		return appendHgAIExclude(current, block), nil
	})
	if err != nil {
		return false, err
	}

	entry := "ignore.datamitsu = " + filepath.ToSlash(hgAIIgnorePath)
	hgrcChanged, err := updateAIManagedFile(hgrc, "Mercurial local config", os.Rename, func(current []byte) ([]byte, error) {
		return appendHgAISetting(current, entry)
	})
	if err != nil {
		return false, err
	}
	return ignoreChanged || hgrcChanged, nil
}

func appendHgAIExclude(current, block []byte) []byte {
	if bytes.Contains(current, block) {
		return current
	}
	updated := append([]byte(nil), current...)
	if len(updated) > 0 && updated[len(updated)-1] != '\n' {
		updated = append(updated, '\n')
	}
	return append(updated, block...)
}

func appendHgAISetting(current []byte, entry string) ([]byte, error) {
	value, found, err := hgAISetting(current)
	if err != nil {
		return nil, err
	}
	if found {
		if value != filepath.ToSlash(hgAIIgnorePath) {
			return nil, fmt.Errorf("mercurial ui.ignore.datamitsu already points to %q", value)
		}
		return current, nil
	}
	updated := append([]byte(nil), current...)
	if len(updated) > 0 && updated[len(updated)-1] != '\n' {
		updated = append(updated, '\n')
	}
	if len(updated) > 0 {
		updated = append(updated, '\n')
	}
	updated = append(updated, []byte("[ui]\n"+entry+"\n")...)
	return updated, nil
}

func readHgHgrc(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect Mercurial local config: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("mercurial local config is not a regular file: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read Mercurial local config: %w", err)
	}
	return data, nil
}

func hgAISetting(data []byte) (string, bool, error) {
	section := ""
	value := ""
	found := false
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		text := strings.TrimSpace(string(line))
		if text == "" || strings.HasPrefix(text, "#") || strings.HasPrefix(text, ";") {
			continue
		}
		if strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]") {
			section = strings.TrimSpace(text[1 : len(text)-1])
			continue
		}
		if section != "ui" {
			continue
		}
		key, raw, ok := strings.Cut(text, "=")
		if !ok || strings.TrimSpace(key) != "ignore.datamitsu" {
			continue
		}
		current := strings.TrimSpace(raw)
		if found && value != current {
			return "", true, errors.New("mercurial ui.ignore.datamitsu has conflicting local values")
		}
		value, found = current, true
	}
	return value, found, nil
}
