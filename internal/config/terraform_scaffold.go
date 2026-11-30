package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
	"github.com/tidwall/jsonc"
)

// terraformBunProjectFiles are written together or not at all: bun install
// --frozen-lockfile, which Vorpal runs, fails when the lock does not match the
// manifest, so a template lock beside a manifest the developer wrote, or the
// reverse, is worse than neither.
var terraformBunProjectFiles = []string{"package.json", "bun.lock"}

// terraformForeignLockFiles are other package managers' lockfiles. Bun reads
// one of them when no bun.lock exists, and prefers a text bun.lock over it.
var terraformForeignLockFiles = []string{"bun.lockb", "package-lock.json", "yarn.lock", "pnpm-lock.yaml"}

// terraformTSConfig is created on its own, since tsconfig.json is optional for
// the build and independent of the manifest.
const terraformTSConfig = "tsconfig.json"

// addTerraformScaffold adds the Bun project files the Vorpal config program
// builds from to files. Existing scaffold files are kept by default; an
// explicit metadata refresh only updates managed package.json versions and
// leaves lockfiles untouched. Before refreshing, managed versions must match
// the Bun lock's root workspace metadata. package.json and bun.lock are added
// only when neither exists, neither is in .bcignore and no other package
// manager's lockfile exists.
func addTerraformScaffold(files map[string]string, data any, refreshPackageMetadata bool) error {
	ignored, err := templates.GetIgnoredFiles(".")
	if err != nil {
		return fmt.Errorf("failed to get ignored files: %w", err)
	}

	packageExists, err := terraformScaffoldExists(terraformBunProjectFiles[0])
	if err != nil {
		return err
	}
	bunLockExists, err := terraformScaffoldExists(terraformBunProjectFiles[1])
	if err != nil {
		return err
	}

	pair := true
	for _, name := range terraformBunProjectFiles {
		if slices.Contains(ignored, path.Clean(name)) {
			pair = false
		}
	}

	if refreshPackageMetadata && !slices.Contains(ignored, path.Clean(terraformBunProjectFiles[0])) {
		if packageExists != bunLockExists {
			return fmt.Errorf("refreshing Terraform package metadata requires both %s and %s", terraformBunProjectFiles[0], terraformBunProjectFiles[1])
		}
		if packageExists {
			packageInfo, err := os.Lstat(terraformBunProjectFiles[0])
			if err != nil {
				return fmt.Errorf("checking %s: %w", terraformBunProjectFiles[0], err)
			}
			if packageInfo.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("cannot refresh %s through a symlink", terraformBunProjectFiles[0])
			}
			scaffoldPackage, err := templates.RenderTemplate(templates.TerraformCommonTemplates, terraformBunProjectFiles[0], data)
			if err != nil {
				return err
			}
			existingPackage, err := os.ReadFile(terraformBunProjectFiles[0])
			if err != nil {
				return fmt.Errorf("reading %s: %w", terraformBunProjectFiles[0], err)
			}
			refreshedPackage, changed, err := refreshTerraformPackageMetadata(existingPackage, []byte(scaffoldPackage))
			if err != nil {
				return fmt.Errorf("refreshing %s: %w", terraformBunProjectFiles[0], err)
			}
			bunLock, err := os.ReadFile(terraformBunProjectFiles[1])
			if err != nil {
				return fmt.Errorf("reading %s for package metadata refresh: %w", terraformBunProjectFiles[1], err)
			}
			if err := validateTerraformBunLockMetadata(bunLock, []byte(scaffoldPackage), refreshedPackage); err != nil {
				return fmt.Errorf("validating %s before package metadata refresh: %w", terraformBunProjectFiles[1], err)
			}
			if changed {
				files["./"+terraformBunProjectFiles[0]] = string(refreshedPackage)
			}
		}
	}
	for _, name := range append(slices.Clone(terraformBunProjectFiles), terraformForeignLockFiles...) {
		exists, err := terraformScaffoldExists(name)
		if err != nil {
			return err
		}
		if exists {
			pair = false
		}
	}

	names := []string{}
	if pair {
		names = append(names, terraformBunProjectFiles...)
	}
	exists, err := terraformScaffoldExists(terraformTSConfig)
	if err != nil {
		return err
	}
	if !exists {
		names = append(names, terraformTSConfig)
	}

	for _, name := range names {
		out, err := templates.RenderTemplate(templates.TerraformCommonTemplates, name, data)
		if err != nil {
			return err
		}
		files["./"+name] = out
	}

	return nil
}

func refreshTerraformPackageMetadata(existing, scaffold []byte) ([]byte, bool, error) {
	var existingPackage map[string]json.RawMessage
	if err := json.Unmarshal(existing, &existingPackage); err != nil {
		return nil, false, fmt.Errorf("parse existing package.json: %w", err)
	}
	if existingPackage == nil {
		return nil, false, errors.New("existing package.json must contain an object")
	}
	var scaffoldPackage map[string]json.RawMessage
	if err := json.Unmarshal(scaffold, &scaffoldPackage); err != nil {
		return nil, false, fmt.Errorf("parse scaffold package.json: %w", err)
	}
	if scaffoldPackage == nil {
		return nil, false, errors.New("scaffold package.json must contain an object")
	}

	changed := false
	for _, group := range []string{"dependencies", "devDependencies"} {
		groupChanged := false
		var existingDependencies map[string]json.RawMessage
		if raw := existingPackage[group]; len(raw) > 0 {
			if err := json.Unmarshal(raw, &existingDependencies); err != nil {
				return nil, false, fmt.Errorf("parse existing %s: %w", group, err)
			}
		}
		if existingDependencies == nil {
			existingDependencies = map[string]json.RawMessage{}
		}

		var scaffoldDependencies map[string]json.RawMessage
		if err := json.Unmarshal(scaffoldPackage[group], &scaffoldDependencies); err != nil {
			return nil, false, fmt.Errorf("parse scaffold %s: %w", group, err)
		}
		for name, version := range scaffoldDependencies {
			if current, ok := existingDependencies[name]; !ok || !bytes.Equal(bytes.TrimSpace(current), bytes.TrimSpace(version)) {
				existingDependencies[name] = version
				changed = true
				groupChanged = true
			}
		}
		if groupChanged {
			updatedDependencies, err := json.Marshal(existingDependencies)
			if err != nil {
				return nil, false, fmt.Errorf("marshal %s: %w", group, err)
			}
			existingPackage[group] = updatedDependencies
		}
	}

	if !changed {
		return existing, false, nil
	}
	updatedPackage, err := json.MarshalIndent(existingPackage, "", "  ")
	if err != nil {
		return nil, false, fmt.Errorf("marshal package.json: %w", err)
	}
	return append(updatedPackage, '\n'), true, nil
}

type terraformPackageDependencies struct {
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

type terraformBunLockWorkspace struct {
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

type terraformBunLockMetadata struct {
	Workspaces map[string]terraformBunLockWorkspace `json:"workspaces"`
}

func validateTerraformBunLockMetadata(bunLock, scaffoldPackage, refreshedPackage []byte) error {
	var managed terraformPackageDependencies
	if err := json.Unmarshal(scaffoldPackage, &managed); err != nil {
		return fmt.Errorf("parse scaffold package dependency metadata: %w", err)
	}
	var refreshed terraformPackageDependencies
	if err := json.Unmarshal(refreshedPackage, &refreshed); err != nil {
		return fmt.Errorf("parse refreshed package dependency metadata: %w", err)
	}

	var lock terraformBunLockMetadata
	if err := json.Unmarshal(jsonc.ToJSON(bunLock), &lock); err != nil {
		return fmt.Errorf("parse bun.lock JSONC: %w; copy a valid compatible bun.lock before refreshing package.json", err)
	}
	root, ok := lock.Workspaces[""]
	if !ok {
		return errors.New("bun.lock is missing root workspace metadata; copy a compatible bun.lock before refreshing package.json")
	}

	for _, group := range []struct {
		name      string
		managed   map[string]string
		refreshed map[string]string
		locked    map[string]string
	}{
		{name: "dependencies", managed: managed.Dependencies, refreshed: refreshed.Dependencies, locked: root.Dependencies},
		{name: "devDependencies", managed: managed.DevDependencies, refreshed: refreshed.DevDependencies, locked: root.DevDependencies},
	} {
		names := make([]string, 0, len(group.managed))
		for name := range group.managed {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			expected, ok := group.refreshed[name]
			if !ok {
				return fmt.Errorf("refreshed package.json is missing scaffold-managed %s entry %q", group.name, name)
			}
			actual, ok := group.locked[name]
			if !ok {
				return fmt.Errorf("bun.lock root workspace is missing scaffold-managed %s entry %q; copy a compatible bun.lock before refreshing package.json", group.name, name)
			}
			if actual != expected {
				return fmt.Errorf("bun.lock root workspace %s entry %q is %q, but refreshed package.json will pin %q; copy a compatible bun.lock or update the scaffold before refreshing", group.name, name, actual, expected)
			}
		}
	}
	return nil
}

// terraformScaffoldExists reports whether name exists in the working
// directory, without following a symlink.
func terraformScaffoldExists(name string) (bool, error) {
	if _, err := os.Lstat(name); err == nil {
		return true, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("checking %s: %w", name, err)
	}
	return false, nil
}
