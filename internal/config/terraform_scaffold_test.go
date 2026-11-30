package config

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tidwall/jsonc"
)

// terraformScaffoldRender renders template (terraform or terraform-module)
// named name into the current directory, which the caller has made.
func terraformScaffoldRender(t *testing.T, template, name string) {
	t.Helper()

	tpl, err := Config{Name: name, Template: template}.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
}

func terraformScaffoldRenderWithParameters(t *testing.T, name string, parameters map[string]interface{}) {
	t.Helper()

	tpl, err := (Config{Name: name, Template: TerraformName, Parameters: parameters}).GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
}

func terraformScaffoldRenderResult(t *testing.T, name string, parameters map[string]interface{}) error {
	t.Helper()

	tpl, err := (Config{Name: name, Template: TerraformName, Parameters: parameters}).GetTemplater()
	if err != nil {
		return err
	}
	return tpl.Render()
}

type terraformScaffoldPackage struct {
	Name            string            `json:"name"`
	Private         bool              `json:"private"`
	Type            string            `json:"type"`
	Dependencies    map[string]string `json:"dependencies"`
	DevDependencies map[string]string `json:"devDependencies"`
}

type terraformScaffoldLock struct {
	LockfileVersion int `json:"lockfileVersion"`
	Workspaces      map[string]struct {
		Name            string            `json:"name"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	} `json:"workspaces"`
	Packages map[string]json.RawMessage `json:"packages"`
}

func terraformScaffoldReadLock(t *testing.T) terraformScaffoldLock {
	t.Helper()

	raw, err := os.ReadFile("bun.lock")
	if err != nil {
		t.Fatalf("bun.lock was not written: %v", err)
	}
	var lock terraformScaffoldLock
	if err := json.Unmarshal(jsonc.ToJSON(raw), &lock); err != nil {
		t.Fatalf("bun.lock is not JSON with trailing commas: %v", err)
	}
	return lock
}

func TestTerraformScaffoldWritesBunProject(t *testing.T) {
	for _, template := range []string{TerraformName, TerraformModuleName} {
		t.Run(template, func(t *testing.T) {
			t.Chdir(t.TempDir())
			terraformScaffoldRender(t, template, "demo-infra")

			var pkg terraformScaffoldPackage
			raw, err := os.ReadFile("package.json")
			if err != nil {
				t.Fatalf("package.json was not written: %v", err)
			}
			if err := json.Unmarshal(raw, &pkg); err != nil {
				t.Fatalf("package.json is not JSON: %v\n%s", err, raw)
			}
			if pkg.Name != "demo-infra" || !pkg.Private || pkg.Type != "module" {
				t.Errorf("package.json = %+v, want name demo-infra, private, type module", pkg)
			}
			if got := pkg.Dependencies["@altf4llc/vorpal-sdk"]; got != "0.6.0" {
				t.Errorf("@altf4llc/vorpal-sdk = %q, want the exact version 0.6.0", got)
			}
			for name, version := range pkg.Dependencies {
				if strings.ContainsAny(version, "^~*<>= ") {
					t.Errorf("dependency %s = %q, want an exact version", name, version)
				}
			}
			for name, version := range pkg.DevDependencies {
				if strings.ContainsAny(version, "^~*<>= ") {
					t.Errorf("devDependency %s = %q, want an exact version", name, version)
				}
			}

			var tsconfig struct {
				CompilerOptions map[string]any `json:"compilerOptions"`
				Include         []string       `json:"include"`
			}
			raw, err = os.ReadFile("tsconfig.json")
			if err != nil {
				t.Fatalf("tsconfig.json was not written: %v", err)
			}
			if err := json.Unmarshal(raw, &tsconfig); err != nil {
				t.Fatalf("tsconfig.json is not JSON: %v\n%s", err, raw)
			}
			if tsconfig.CompilerOptions["strict"] != true || tsconfig.CompilerOptions["noEmit"] != true {
				t.Errorf("tsconfig compilerOptions = %v, want strict and noEmit", tsconfig.CompilerOptions)
			}
			if len(tsconfig.Include) != 1 || tsconfig.Include[0] != "src" {
				t.Errorf("tsconfig include = %q, want [src]", tsconfig.Include)
			}
		})
	}
}

// bun install --frozen-lockfile fails when the lockfile and package.json
// disagree, so the rendered pair must agree on name and every dependency.
func TestTerraformScaffoldLockMatchesPackage(t *testing.T) {
	for _, template := range []string{TerraformName, TerraformModuleName} {
		t.Run(template, func(t *testing.T) {
			t.Chdir(t.TempDir())
			terraformScaffoldRender(t, template, "demo-infra")

			var pkg terraformScaffoldPackage
			raw, err := os.ReadFile("package.json")
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &pkg); err != nil {
				t.Fatal(err)
			}
			lock := terraformScaffoldReadLock(t)

			root, ok := lock.Workspaces[""]
			if !ok || len(lock.Workspaces) != 1 {
				t.Fatalf("bun.lock workspaces = %v, want only the root workspace", lock.Workspaces)
			}
			if root.Name != pkg.Name {
				t.Errorf("bun.lock workspace name = %q, package.json name = %q", root.Name, pkg.Name)
			}
			for _, group := range []struct {
				kind      string
				lock, pkg map[string]string
			}{
				{"dependencies", root.Dependencies, pkg.Dependencies},
				{"devDependencies", root.DevDependencies, pkg.DevDependencies},
			} {
				if len(group.lock) != len(group.pkg) {
					t.Errorf("%s: bun.lock has %v, package.json has %v", group.kind, group.lock, group.pkg)
				}
				for name, version := range group.pkg {
					if group.lock[name] != version {
						t.Errorf("%s %s: bun.lock %q, package.json %q", group.kind, name, group.lock[name], version)
					}
					entry, ok := lock.Packages[name]
					if !ok {
						t.Errorf("bun.lock has no packages entry for %s", name)
						continue
					}
					if !strings.Contains(string(entry), "\""+name+"@"+version+"\"") || !strings.Contains(string(entry), "sha512-") {
						t.Errorf("bun.lock entry for %s = %s, want %s@%s and a sha512 integrity", name, entry, name, version)
					}
				}
			}
		})
	}
}

// sha512Integrity matches the integrity field of a locked package.
var sha512Integrity = regexp.MustCompile(`^sha512-[A-Za-z0-9+/]{86}==$`)

// Every locked package is a registry package pinned by integrity hash, so a
// registry cannot swap a tarball unnoticed and nothing resolves from a URL, a
// path or a git ref.
func TestTerraformScaffoldLockPinsEveryPackage(t *testing.T) {
	t.Chdir(t.TempDir())
	terraformScaffoldRender(t, TerraformName, "demo-infra")

	lock := terraformScaffoldReadLock(t)
	if len(lock.Packages) == 0 {
		t.Fatal("bun.lock has no packages")
	}
	if lock.LockfileVersion != 1 {
		t.Errorf("lockfileVersion = %d, want 1, which bun 1.2 and later read", lock.LockfileVersion)
	}
	for name, raw := range lock.Packages {
		var entry []json.RawMessage
		if err := json.Unmarshal(raw, &entry); err != nil || len(entry) != 4 {
			t.Errorf("bun.lock entry for %s = %s, want [name@version, registry, metadata, integrity]", name, raw)
			continue
		}
		var ident, registry, integrity string
		if err := json.Unmarshal(entry[0], &ident); err != nil || !strings.HasPrefix(ident, name+"@") {
			t.Errorf("bun.lock entry for %s has identifier %s, want %s@<version>", name, entry[0], name)
		}
		if err := json.Unmarshal(entry[1], &registry); err != nil || registry != "" {
			t.Errorf("bun.lock entry for %s has registry %s, want the default registry (empty)", name, entry[1])
		}
		if err := json.Unmarshal(entry[3], &integrity); err != nil || !sha512Integrity.MatchString(integrity) {
			t.Errorf("bun.lock entry for %s has integrity %s, want sha512-<base64>", name, entry[3])
		}
		version := strings.TrimPrefix(ident, name+"@")
		if version == "" || strings.ContainsAny(version, ":/^~*<>= ") {
			t.Errorf("bun.lock entry for %s = %s, want an exact registry version", name, ident)
		}
	}
}

// package.json and bun.lock are written together or not at all, since a lock
// that does not match its manifest fails bun install --frozen-lockfile.
func TestTerraformScaffoldWritesTheBunPairTogether(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing map[string]string
		ignore   string
		wantPkg  bool
		wantLock bool
	}{
		{name: "empty", wantPkg: true, wantLock: true},
		{name: "own package.json", existing: map[string]string{"package.json": "{}\n"}},
		{name: "own bun.lock", existing: map[string]string{"bun.lock": "{}\n"}},
		{name: "bun.lockb", existing: map[string]string{"bun.lockb": "x"}},
		{name: "package-lock.json", existing: map[string]string{"package-lock.json": "{}\n"}},
		{name: "yarn.lock", existing: map[string]string{"yarn.lock": "x"}},
		{name: "package.json ignored", ignore: "package.json\n", wantLock: false},
		{name: "bun.lock ignored", ignore: "bun.lock\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for name, content := range tc.existing {
				if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.ignore != "" {
				if err := os.WriteFile(".bcignore", []byte(tc.ignore), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			terraformScaffoldRender(t, TerraformName, "demo-infra")

			for name, want := range map[string]bool{"package.json": tc.wantPkg, "bun.lock": tc.wantLock} {
				got, err := fs.ReadFile(os.DirFS("."), name)
				_, existed := tc.existing[name]
				switch {
				case want && err != nil:
					t.Errorf("%s was not written: %v", name, err)
				case !want && !existed && err == nil:
					t.Errorf("%s was written beside the developer's files:\n%s", name, got)
				case existed && string(got) != tc.existing[name]:
					t.Errorf("%s = %q, want the existing %q", name, got, tc.existing[name])
				}
			}
			if _, err := os.Stat("tsconfig.json"); err != nil {
				t.Errorf("tsconfig.json was not written: %v", err)
			}
		})
	}
}

// A dangling symlink counts as an existing file, so the render never writes
// through it.
func TestTerraformScaffoldDoesNotWriteThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	target := filepath.Join(t.TempDir(), "outside.json")
	if err := os.Symlink(target, "tsconfig.json"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	terraformScaffoldRender(t, TerraformName, "demo-infra")

	if _, err := os.Stat(target); err == nil {
		t.Errorf("render wrote through the tsconfig.json symlink to %s", target)
	}
}

// The files are owned by Renovate, bun and the developer after the first run,
// so a second render leaves each one as it is.
func TestTerraformScaffoldKeepsExistingFiles(t *testing.T) {
	for _, template := range []string{TerraformName, TerraformModuleName} {
		t.Run(template, func(t *testing.T) {
			t.Chdir(t.TempDir())
			mine := map[string]string{
				"package.json":  "{\"name\": \"mine\"}\n",
				"bun.lock":      "",
				"tsconfig.json": "{}\n",
			}
			for name, content := range mine {
				if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			terraformScaffoldRender(t, template, "demo-infra")

			for name, want := range mine {
				got, err := fs.ReadFile(os.DirFS("."), name)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != want {
					t.Errorf("%s = %q, want the existing %q", name, got, want)
				}
			}
			// The generated files are still rewritten.
			if _, err := os.Stat("src/vorpal.ts"); err != nil {
				t.Errorf("src/vorpal.ts was not written: %v", err)
			}
		})
	}
}

const terraformScaffoldRefreshPackageJSON = `{
  "name": "terraform-entra",
  "version": "0.1.0",
  "private": true,
  "type": "module",
  "scripts": {"build": "tsc", "start": "bun run src/main.ts"},
  "dependencies": {"@altf4llc/vorpal-sdk": "0.4.1", "custom": "1.0.0"},
  "devDependencies": {"@types/bun": "1.3.13", "typescript": "6.0.3"}
}
`

const terraformScaffoldCopiedTerraformGitHubBunLock = `{
  // Root metadata from terraform-github, plus the user's extra dependency.
  "lockfileVersion": 1,
  "configVersion": 1,
  "workspaces": {
    "": {
      "name": "terraform-github",
      "dependencies": {
        "@altf4llc/vorpal-sdk": "0.6.0",
        "custom": "1.0.0",
      },
      "devDependencies": {
        "@types/bun": "1.4.4",
        "typescript": "7.0.2",
      },
    },
  },
  "packages": {},
}
`

func TestTerraformScaffoldRefreshesPackageMetadataWithoutTouchingBunLock(t *testing.T) {
	t.Chdir(t.TempDir())
	packageJSON := terraformScaffoldRefreshPackageJSON
	bunLock := terraformScaffoldCopiedTerraformGitHubBunLock
	for name, contents := range map[string]string{"package.json": packageJSON, "bun.lock": bunLock} {
		if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	parameters := map[string]interface{}{
		"scaffold": map[string]interface{}{"refreshPackageMetadata": true},
	}
	terraformScaffoldRenderWithParameters(t, "terraform-entra", parameters)
	firstPackage, err := os.ReadFile("package.json")
	if err != nil {
		t.Fatal(err)
	}
	var pkg struct {
		Name            string            `json:"name"`
		Scripts         map[string]string `json:"scripts"`
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(firstPackage, &pkg); err != nil {
		t.Fatalf("package.json is not JSON: %v\n%s", err, firstPackage)
	}
	if pkg.Name != "terraform-entra" || pkg.Scripts["start"] != "bun run src/main.ts" || pkg.Dependencies["custom"] != "1.0.0" {
		t.Errorf("refresh changed user-owned package metadata: %+v", pkg)
	}
	if got := pkg.Dependencies["@altf4llc/vorpal-sdk"]; got != "0.6.0" {
		t.Errorf("Vorpal SDK = %q, want 0.6.0", got)
	}
	if got := pkg.DevDependencies["@types/bun"]; got != "1.4.4" {
		t.Errorf("@types/bun = %q, want 1.4.4", got)
	}
	if got := pkg.DevDependencies["typescript"]; got != "7.0.2" {
		t.Errorf("TypeScript = %q, want 7.0.2", got)
	}
	gotLock, err := os.ReadFile("bun.lock")
	if err != nil {
		t.Fatal(err)
	}
	if string(gotLock) != bunLock {
		t.Errorf("refresh changed the copied bun.lock: %q", gotLock)
	}

	terraformScaffoldRenderWithParameters(t, "terraform-entra", parameters)
	secondPackage, err := os.ReadFile("package.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(secondPackage) != string(firstPackage) {
		t.Errorf("second refresh changed package.json\nfirst:\n%s\nsecond:\n%s", firstPackage, secondPackage)
	}
	gotLock, err = os.ReadFile("bun.lock")
	if err != nil {
		t.Fatal(err)
	}
	if string(gotLock) != bunLock {
		t.Errorf("second refresh changed the copied bun.lock: %q", gotLock)
	}
}

func TestTerraformScaffoldRefreshRejectsIncompatibleBunLockWithoutWrites(t *testing.T) {
	packageJSON := strings.NewReplacer(
		"\"@altf4llc/vorpal-sdk\": \"0.4.1\"", "\"@altf4llc/vorpal-sdk\": \"0.6.0\"",
		"\"@types/bun\": \"1.3.13\"", "\"@types/bun\": \"1.4.4\"",
		"\"typescript\": \"6.0.3\"", "\"typescript\": \"7.0.3\"",
	).Replace(terraformScaffoldRefreshPackageJSON)
	bunLock := strings.Replace(terraformScaffoldCopiedTerraformGitHubBunLock, "\"typescript\": \"7.0.2\"", "\"typescript\": \"7.0.3\"", 1)
	if !strings.Contains(packageJSON, "\"typescript\": \"7.0.3\"") || !strings.Contains(bunLock, "\"typescript\": \"7.0.3\"") {
		t.Fatal("test setup must put TypeScript 7.0.3 in both package.json and bun.lock")
	}

	assertTerraformScaffoldRefreshRejectedWithoutWrites(t, packageJSON, bunLock,
		`devDependencies`,
		"\"typescript\"",
		`7.0.3`,
		`7.0.2`,
		`copy a compatible bun.lock`,
	)
}

func TestTerraformScaffoldRefreshRejectsInvalidOrMissingBunLockMetadataWithoutWrites(t *testing.T) {
	for _, tc := range []struct {
		name         string
		bunLock      string
		wantMessages []string
	}{
		{
			name:    `malformed JSONC`,
			bunLock: `{"workspaces": {"": { /* unfinished comment`,
			wantMessages: []string{
				`parse bun.lock JSONC`,
				`copy a valid compatible bun.lock`,
			},
		},
		{
			name:    `missing root workspace`,
			bunLock: `{"lockfileVersion": 1, "workspaces": {},}`,
			wantMessages: []string{
				`missing root workspace metadata`,
				`copy a compatible bun.lock`,
			},
		},
		{
			name:    `missing managed dependency`,
			bunLock: `{"workspaces": {"": {"dependencies": {"@altf4llc/vorpal-sdk": "0.6.0",}, "devDependencies": {"@types/bun": "1.4.4",},},},}`,
			wantMessages: []string{
				`missing scaffold-managed devDependencies entry "typescript"`,
				`copy a compatible bun.lock`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertTerraformScaffoldRefreshRejectedWithoutWrites(t, terraformScaffoldRefreshPackageJSON, tc.bunLock, tc.wantMessages...)
		})
	}
}

func TestTerraformScaffoldRefreshLockValidationIsOptIn(t *testing.T) {
	t.Chdir(t.TempDir())
	packageJSON := terraformScaffoldRefreshPackageJSON
	bunLock := `not a Bun lock`
	if err := os.WriteFile(`package.json`, []byte(packageJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(`bun.lock`, []byte(bunLock), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := terraformScaffoldRenderResult(t, `terraform-entra`, nil); err != nil {
		t.Fatalf(`Render without metadata refresh: %v`, err)
	}
	for name, want := range map[string]string{`package.json`: packageJSON, `bun.lock`: bunLock} {
		got, err := os.ReadFile(name) //nolint:gosec // name is a fixed package.json or bun.lock fixture in t.TempDir
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf(`%s = %q, want unchanged %q`, name, got, want)
		}
	}
}

func assertTerraformScaffoldRefreshRejectedWithoutWrites(t *testing.T, packageJSON, bunLock string, wantMessages ...string) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.WriteFile(`package.json`, []byte(packageJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(`bun.lock`, []byte(bunLock), 0o600); err != nil {
		t.Fatal(err)
	}

	err := terraformScaffoldRenderResult(t, `terraform-entra`, map[string]interface{}{
		`scaffold`: map[string]interface{}{`refreshPackageMetadata`: true},
	})
	if err == nil {
		t.Fatal(`Render succeeded, want a Bun lock metadata error`)
	}
	for _, want := range wantMessages {
		if !strings.Contains(err.Error(), want) {
			t.Errorf(`Render error = %q, want it to contain %q`, err, want)
		}
	}

	for name, want := range map[string]string{`package.json`: packageJSON, `bun.lock`: bunLock} {
		got, err := os.ReadFile(name) //nolint:gosec // name is a fixed package.json or bun.lock fixture in t.TempDir
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf(`%s changed after refresh failed: got %q, want %q`, name, got, want)
		}
	}
	entries, err := os.ReadDir(`.`)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Name() != `bun.lock` || entries[1].Name() != `package.json` {
		t.Errorf(`directory contents after failed refresh = %v, want only bun.lock and package.json`, entries)
	}
}

func TestTerraformScaffoldRefreshHonorsIgnoredPackageManifest(t *testing.T) {
	t.Chdir(t.TempDir())
	packageJSON := "{\"name\":\"mine\",\"dependencies\":{\"@altf4llc/vorpal-sdk\":\"0.4.1\"}}\n"
	bunLock := "copied reference lock\n"
	for name, contents := range map[string]string{
		".bcignore":    "package.json\n",
		"package.json": packageJSON,
		"bun.lock":     bunLock,
	} {
		if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := terraformScaffoldRenderResult(t, "terraform-entra", map[string]interface{}{
		"scaffold": map[string]interface{}{"refreshPackageMetadata": true},
	}); err != nil {
		t.Fatalf("Render with ignored package manifest: %v", err)
	}
	for name, want := range map[string]string{"package.json": packageJSON, "bun.lock": bunLock} {
		got, err := os.ReadFile(name) //nolint:gosec // name is a fixed package.json or bun.lock fixture in t.TempDir
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s = %q, want unchanged %q", name, got, want)
		}
	}
}

func TestTerraformScaffoldRefreshRejectsMalformedManifestWithoutWrites(t *testing.T) {
	t.Chdir(t.TempDir())
	packageJSON := "{not valid JSON\n"
	bunLock := "copied reference lock\n"
	if err := os.WriteFile("package.json", []byte(packageJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("bun.lock", []byte(bunLock), 0o600); err != nil {
		t.Fatal(err)
	}
	err := terraformScaffoldRenderResult(t, "terraform-entra", map[string]interface{}{
		"scaffold": map[string]interface{}{"refreshPackageMetadata": true},
	})
	if err == nil || !strings.Contains(err.Error(), "parse existing package.json") {
		t.Fatalf("Render error = %v, want malformed manifest error", err)
	}
	for name, want := range map[string]string{"package.json": packageJSON, "bun.lock": bunLock} {
		got, err := os.ReadFile(name) //nolint:gosec // name is a fixed package.json or bun.lock fixture in t.TempDir
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s changed after refresh failed: got %q, want %q", name, got, want)
		}
	}
	if _, err := os.Stat("justfile"); !os.IsNotExist(err) {
		t.Errorf("Render wrote justfile before failing (stat error: %v)", err)
	}
}

func TestTerraformScaffoldRefreshRequiresCompletePackageLockPair(t *testing.T) {
	for _, tc := range []struct {
		name        string
		packageJSON string
		bunLock     string
	}{
		{name: "missing bun lock", packageJSON: "{\"name\":\"mine\"}\n"},
		{name: "missing package manifest", bunLock: "copied reference lock\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if tc.packageJSON != "" {
				if err := os.WriteFile("package.json", []byte(tc.packageJSON), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.bunLock != "" {
				if err := os.WriteFile("bun.lock", []byte(tc.bunLock), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := terraformScaffoldRenderResult(t, "terraform-entra", map[string]interface{}{
				"scaffold": map[string]interface{}{"refreshPackageMetadata": true},
			})
			if err == nil || !strings.Contains(err.Error(), "requires both package.json and bun.lock") {
				t.Fatalf("Render error = %v, want incomplete pair error", err)
			}
			for name, want := range map[string]string{"package.json": tc.packageJSON, "bun.lock": tc.bunLock} {
				if want == "" {
					if _, err := os.Stat(name); !os.IsNotExist(err) {
						t.Errorf("Render created missing %s (stat error: %v)", name, err)
					}
					continue
				}
				got, err := os.ReadFile(name) //nolint:gosec // name is a fixed package.json or bun.lock fixture in t.TempDir
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != want {
					t.Errorf("%s changed after refresh failed: got %q, want %q", name, got, want)
				}
			}
		})
	}
}

func TestTerraformScaffoldRefreshRejectsPackageSymlink(t *testing.T) {
	t.Chdir(t.TempDir())
	packageJSON := "{\"name\":\"mine\"}\n"
	if err := os.WriteFile("package-target.json", []byte(packageJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("package-target.json", "package.json"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("bun.lock", []byte("copied reference lock\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := terraformScaffoldRenderResult(t, "terraform-entra", map[string]interface{}{
		"scaffold": map[string]interface{}{"refreshPackageMetadata": true},
	})
	if err == nil || !strings.Contains(err.Error(), "cannot refresh package.json through a symlink") {
		t.Fatalf("Render error = %v, want symlink error", err)
	}
	got, err := os.ReadFile("package-target.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != packageJSON {
		t.Errorf("symlink target changed after refresh failed: %q", got)
	}
	if target, err := os.Readlink("package.json"); err != nil || target != "package-target.json" {
		t.Errorf("package.json symlink = %q, %v; want package-target.json", target, err)
	}
}

// A second render over the first changes nothing, so a lockfile bun or Renovate
// rewrote survives `build-configs generate`.
func TestTerraformScaffoldSecondRenderKeepsEdits(t *testing.T) {
	t.Chdir(t.TempDir())
	terraformScaffoldRender(t, TerraformName, "demo-infra")

	edited := "{\"edited\": true}\n"
	if err := os.WriteFile("bun.lock", []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	terraformScaffoldRender(t, TerraformName, "demo-infra")

	got, err := os.ReadFile("bun.lock")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != edited {
		t.Errorf("bun.lock = %q, want the edited %q", got, edited)
	}
}

// The name reaches package.json and bun.lock as a JSON string, so a quote or
// backslash cannot end it.
func TestTerraformScaffoldQuotesName(t *testing.T) {
	t.Chdir(t.TempDir())
	const name = `a"b\c`
	terraformScaffoldRender(t, TerraformName, name)

	var pkg terraformScaffoldPackage
	raw, err := os.ReadFile("package.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatalf("package.json is not JSON: %v\n%s", err, raw)
	}
	if pkg.Name != name {
		t.Errorf("package.json name = %q, want %q", pkg.Name, name)
	}
	if got := terraformScaffoldReadLock(t).Workspaces[""].Name; got != name {
		t.Errorf("bun.lock workspace name = %q, want %q", got, name)
	}
}

// A .bcignore entry opts a scaffolded file out like any other.
func TestTerraformScaffoldHonorsBcignore(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".bcignore", []byte("bun.lock\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	terraformScaffoldRender(t, TerraformName, "demo-infra")

	// The pair stays together, so ignoring one leaves the other unwritten too.
	for _, name := range []string{"bun.lock", "package.json"} {
		if _, err := os.Stat(name); err == nil {
			t.Errorf("%s was written although .bcignore lists bun.lock", name)
		}
	}
	if _, err := os.Stat("tsconfig.json"); err != nil {
		t.Errorf("tsconfig.json was not written: %v", err)
	}
}
