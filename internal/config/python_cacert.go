package config

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
	"github.com/BurntSushi/toml"
)

const (
	vorpalLock       = "Vorpal.lock"
	pythonCACertName = "python-cacert"
)

// pythonCACertLock pins the CA bundle that src/vorpal.ts downloads. The
// python-cacert command updates both together.
//
//go:embed python_cacert.lock
var pythonCACertLock string

type vorpalLockSource struct {
	Name     string `toml:"name"`
	Digest   string `toml:"digest"`
	Platform string `toml:"platform"`
}

type vorpalLockfile struct {
	Lockfile *uint32            `toml:"lockfile"`
	Sources  []vorpalLockSource `toml:"sources"`
}

// renderPythonCACertLock returns Vorpal.lock with the image's CA pins, or false
// when the repository owns the lock or the program that reads the pins.
func renderPythonCACertLock() (string, bool, error) {
	ignored, err := templates.GetIgnoredFiles(".")
	if err != nil {
		return "", false, fmt.Errorf("read .bcignore: %w", err)
	}
	if slices.Contains(ignored, vorpalLock) || slices.Contains(ignored, "src/vorpal.ts") {
		return "", false, nil
	}
	existing, err := os.ReadFile(vorpalLock)
	if errors.Is(err, fs.ErrNotExist) {
		return "lockfile = 1\n\n" + pythonCACertLock, true, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read %s: %w", vorpalLock, err)
	}
	merged, err := mergePythonCACertLock(string(existing))
	if err != nil {
		return "", false, fmt.Errorf("merge %s: %w", vorpalLock, err)
	}
	return merged, true, nil
}

// mergePythonCACertLock replaces the python-cacert entries, keeping every other
// entry byte for byte and the name order Vorpal writes.
func mergePythonCACertLock(existing string) (string, error) {
	var lock vorpalLockfile
	if _, err := toml.Decode(existing, &lock); err != nil {
		return "", err
	}
	if lock.Lockfile == nil || *lock.Lockfile != 1 {
		return "", errors.New("expected lockfile = 1")
	}
	for _, source := range lock.Sources {
		if source.Name == "" || source.Digest == "" {
			return "", errors.New("every source needs a name and a digest")
		}
	}
	if len(lock.Sources) == 0 {
		return "lockfile = 1\n\n" + pythonCACertLock, nil
	}

	header, blocks := splitLockSources(existing)
	if len(blocks) != len(lock.Sources) {
		return "", errors.New("sources must be written as [[sources]] tables")
	}
	var before, after strings.Builder
	before.WriteString(header)
	for i, block := range blocks {
		switch name := lock.Sources[i].Name; {
		case name == pythonCACertName:
		case name < pythonCACertName && after.Len() == 0:
			before.WriteString(block)
		default:
			after.WriteString(block)
		}
	}

	merged := strings.TrimRight(before.String(), "\n") + "\n\n" + pythonCACertLock
	if after.Len() > 0 {
		merged += "\n" + after.String()
	}
	return strings.TrimRight(merged, "\n") + "\n", nil
}

func splitLockSources(content string) (header string, blocks []string) {
	var starts []int
	offset := 0
	for _, line := range strings.SplitAfter(content, "\n") {
		if strings.TrimSpace(line) == "[[sources]]" {
			starts = append(starts, offset)
		}
		offset += len(line)
	}
	if len(starts) == 0 {
		return content, nil
	}
	for i, start := range starts {
		end := len(content)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		blocks = append(blocks, content[start:end])
	}
	return content[:starts[0]], blocks
}
