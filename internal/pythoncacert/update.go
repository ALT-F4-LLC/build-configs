// Package pythoncacert moves the python-service image's Mozilla CA pin to the
// one Vorpal ships.
package pythoncacert

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	commitURL = "https://api.github.com/repos/ALT-F4-LLC/vorpal/commits/main"
	rawURL    = "https://raw.githubusercontent.com/ALT-F4-LLC/vorpal/"
	mirrorURL = "https://sdk.vorpal.build/source/cacert-%s.pem"

	pinFile      = "internal/config/python_cacert.lock"
	templateFile = "internal/templates/templates/python-service/src__vorpal.ts.tmpl"
	goldenFiles  = "internal/config/testdata/python-service-*.golden"
)

var (
	platforms      = []string{"x86_64-linux", "aarch64-linux"}
	commitPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	digestPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	versionPattern = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)
)

// Fetch returns the body of a successful GET.
type Fetch func(ctx context.Context, url string) ([]byte, error)

type Result struct {
	Commit, From, To string
	// Files lists the repository files that change.
	Files []string
}

type lockSource struct {
	Name     string   `toml:"name"`
	Path     string   `toml:"path"`
	Includes []string `toml:"includes"`
	Excludes []string `toml:"excludes"`
	Digest   string   `toml:"digest"`
	Platform string   `toml:"platform"`
}

type pin struct{ version, digest string }

// Update checks the pin in the build-configs checkout at root against Vorpal's
// main branch and, unless dryRun, rewrites the files that carry it.
func Update(ctx context.Context, root string, fetch Fetch, dryRun bool) (Result, error) {
	current, err := currentPin(root)
	if err != nil {
		return Result{}, fmt.Errorf("%s: %w", pinFile, err)
	}
	commit, next, err := vorpalPin(ctx, fetch)
	if err != nil {
		return Result{}, err
	}
	result := Result{Commit: commit, From: current.version, To: next.version}
	if err := verifyMirror(ctx, fetch, next); err != nil {
		return result, err
	}

	from, _ := strconv.ParseInt(current.version, 10, 64)
	to, _ := strconv.ParseInt(next.version, 10, 64)
	switch {
	case to < from:
		return result, fmt.Errorf("rollback: Vorpal pins %s, older than %s", next.version, current.version)
	case to == from && next.digest != current.digest:
		return result, fmt.Errorf("digest of %s changed from %s to %s", next.version, current.digest, next.digest)
	case to == from:
		return result, nil
	}

	files, err := rewrite(root, current, next)
	if err != nil {
		return result, err
	}
	for name := range files {
		result.Files = append(result.Files, name)
	}
	slices.Sort(result.Files)
	if dryRun {
		return result, nil
	}
	for _, name := range result.Files {
		if err := os.WriteFile(filepath.Join(root, name), files[name], 0o644); err != nil { //nolint:gosec // tracked source files stay world-readable
			return result, err
		}
	}
	return result, nil
}

func currentPin(root string) (pin, error) {
	content, err := os.ReadFile(filepath.Join(root, pinFile)) //nolint:gosec // fixed path under the checkout
	if err != nil {
		return pin{}, err
	}
	return lockPin(content, "python-cacert")
}

// vorpalPin reads the registry and the lock at one commit, so a push between
// the two reads cannot mix versions.
func vorpalPin(ctx context.Context, fetch Fetch) (string, pin, error) {
	head, err := fetch(ctx, commitURL)
	if err != nil {
		return "", pin{}, err
	}
	commit := strings.TrimSpace(string(head))
	if !commitPattern.MatchString(commit) {
		return "", pin{}, errors.New("cannot resolve the Vorpal main commit")
	}

	content, err := fetch(ctx, rawURL+commit+"/script/source/registry.json")
	if err != nil {
		return commit, pin{}, err
	}
	var registry struct {
		Sources []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"sources"`
	}
	if err := json.Unmarshal(content, &registry); err != nil {
		return commit, pin{}, fmt.Errorf("registry.json: %w", err)
	}
	var versions []string
	for _, source := range registry.Sources {
		if source.Name == "curl-cacert" {
			versions = append(versions, source.Version)
		}
	}
	if len(versions) != 1 || !versionPattern.MatchString(versions[0]) {
		return commit, pin{}, fmt.Errorf("registry.json: want one numeric curl-cacert version, got %q", versions)
	}

	content, err = fetch(ctx, rawURL+commit+"/Vorpal.lock")
	if err != nil {
		return commit, pin{}, err
	}
	locked, err := lockPin(content, "curl-cacert")
	if err != nil {
		return commit, pin{}, fmt.Errorf("vorpal.lock: %w", err)
	}
	if locked.version != versions[0] {
		return commit, pin{}, fmt.Errorf("mismatch: registry.json has curl-cacert %s, Vorpal.lock has %s", versions[0], locked.version)
	}
	return commit, locked, nil
}

// lockPin returns the pin that both image platforms share for the named source.
func lockPin(content []byte, name string) (pin, error) {
	var lock struct {
		Sources []lockSource `toml:"sources"`
	}
	if _, err := toml.NewDecoder(bytes.NewReader(content)).Decode(&lock); err != nil {
		return pin{}, err
	}
	found := map[string]pin{}
	for _, source := range lock.Sources {
		if source.Name != name || !slices.Contains(platforms, source.Platform) {
			continue
		}
		if _, ok := found[source.Platform]; ok {
			return pin{}, fmt.Errorf("duplicate %s entry for %s", name, source.Platform)
		}
		version := strings.TrimSuffix(strings.TrimPrefix(source.Path, strings.Split(mirrorURL, "%s")[0]), ".pem")
		if !versionPattern.MatchString(version) || source.Path != fmt.Sprintf(mirrorURL, version) {
			return pin{}, fmt.Errorf("unexpected %s path %q", name, source.Path)
		}
		if !digestPattern.MatchString(source.Digest) || len(source.Includes) > 0 || len(source.Excludes) > 0 {
			return pin{}, fmt.Errorf("unexpected %s entry for %s", name, source.Platform)
		}
		found[source.Platform] = pin{version, source.Digest}
	}
	for _, platform := range platforms {
		if _, ok := found[platform]; !ok {
			return pin{}, fmt.Errorf("missing %s entry for %s", name, platform)
		}
	}
	if found[platforms[0]] != found[platforms[1]] {
		return pin{}, fmt.Errorf("mismatch: %s differs between platforms", name)
	}
	return found[platforms[0]], nil
}

// verifyMirror recomputes the digest Vorpal gives a single-file source: the
// hash of the file's hex hash.
func verifyMirror(ctx context.Context, fetch Fetch, want pin) error {
	url := fmt.Sprintf(mirrorURL, want.version)
	pem, err := fetch(ctx, url)
	if err != nil {
		return err
	}
	file := fmt.Sprintf("%x", sha256.Sum256(pem))
	if digest := fmt.Sprintf("%x", sha256.Sum256([]byte(file))); digest != want.digest {
		return fmt.Errorf("mismatch: %s has digest %s, Vorpal.lock has %s", url, digest, want.digest)
	}
	if !bytes.Contains(pem, []byte("-----BEGIN CERTIFICATE-----")) {
		return fmt.Errorf("%s holds no certificate", url)
	}
	return nil
}

func rewrite(root string, from, to pin) (map[string][]byte, error) {
	goldens, err := filepath.Glob(filepath.Join(root, goldenFiles))
	if err != nil {
		return nil, err
	}
	names := []string{pinFile, templateFile}
	for _, golden := range goldens {
		name, err := filepath.Rel(root, golden)
		if err != nil {
			return nil, err
		}
		names = append(names, filepath.ToSlash(name))
	}
	replacer := strings.NewReplacer(from.version, to.version, from.digest, to.digest)
	files := map[string][]byte{}
	for _, name := range names {
		content, err := os.ReadFile(filepath.Join(root, name)) //nolint:gosec // fixed paths under the checkout
		if err != nil {
			return nil, err
		}
		if name == templateFile && !bytes.Contains(content, []byte(`const caBundleVersion = "`+from.version+`";`)) {
			return nil, fmt.Errorf("%s does not pin %s", templateFile, from.version)
		}
		if updated := replacer.Replace(string(content)); updated != string(content) {
			files[name] = []byte(updated)
		}
	}
	return files, nil
}
