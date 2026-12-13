package config

import (
	"errors"
	"go/parser"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoCobraCliHarnessSnapshot(t *testing.T) {
	golden, err := filepath.Abs(filepath.Join("testdata", "go-cobra-cli-harness.golden"))
	if err != nil {
		t.Fatalf("resolve golden path: %v", err)
	}

	t.Chdir(t.TempDir())
	if err := os.WriteFile("build-configs.yaml", []byte(`name: harness
template: go-cobra-cli
visibility: private
parameters:
  github:
    runsOn: altf4llc
  ci:
    checkCommand: make check-fast
    mainPushCheckCommand: make check-full
    timeoutMinutes: 30
  vorpal:
    tools: [golangci-lint:2.11.4]
    excludeTools: [golangci-lint]
    exactReleaseToolchain: true
`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.WriteFile(".bcignore", []byte(".golangci.yaml\n.editorconfig\n.github/renovate.json\n"), 0o600); err != nil {
		t.Fatalf("write .bcignore: %v", err)
	}

	cfg, err := New("build-configs.yaml")
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	goCobraCliParseProgram(t)
	terraformModuleCompareGolden(t, golden, terraformModuleSnapshot(t, "."))
}

func TestGoCobraCliExactReleaseToolchainWithPrivateModules(t *testing.T) {
	goCobraCliRenderTemp(t, map[string]interface{}{
		"privateModules": "github.com/example/*",
		"vorpal":         map[string]bool{"exactReleaseToolchain": true},
	})
	goCobraCliParseProgram(t)
	src := goCobraCliReadFile(t, "cmd/vorpal/main.go")
	_, cliBuild, ok := strings.Cut(src, `language.NewGo("demo", config.SYSTEMS).`)
	if !ok {
		t.Fatal("Vorpal program has no CLI artifact build")
	}
	hooks := "WithSourceScript(sandbox.scriptFor(\"demo\")).\n\t\tWithSourceScript(releaseToolchainScript).\n\t\tBuild(ctx)"
	if !strings.Contains(cliBuild, hooks) || strings.Count(src, "WithSourceScript(") != 2 {
		t.Fatalf("expected both source hooks on the CLI build:\n%s", src)
	}
}

func TestGoCobraCliExactReleaseToolchainScript(t *testing.T) {
	const buildDir = "tools/demo/cmd/demo"
	goCobraCliRenderTemp(t, map[string]interface{}{
		"vorpal": map[string]any{"exactReleaseToolchain": true, "buildDirectory": buildDir},
	})
	src := goCobraCliReadFile(t, "cmd/vorpal/main.go")
	_, after, ok := strings.Cut(src, "const releaseToolchainScript = ")
	expression, _, closed := strings.Cut(after, "\n`")
	if !ok || !closed {
		t.Fatal("generated releaseToolchainScript is missing")
	}
	parsed, err := parser.ParseExpr(expression + "\n`")
	if err != nil {
		t.Fatalf("parse releaseToolchainScript: %v", err)
	}
	script := strings.Join(goCobraCliStrings(t, parsed), "")

	bin := t.TempDir()
	writeVorpalShellTestExecutable(t, filepath.Join(bin, "go"), `#!/bin/sh
[ "$*" = "-C tools/demo/cmd/demo env GOVERSION" ] || exit 2
if [ -z "$TEST_COMPILER" ]; then
    printf '%s\n' "$GOTOOLCHAIN"
else
    printf '%s\n' "$TEST_COMPILER"
fi
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, tc := range []struct {
		name      string
		goMod     string
		cliGoMod  string
		noRootMod bool
		compiler  string
		version   string
		wantErr   string
	}{
		{name: "go directive", goMod: "go 1.27.4\n", version: "go1.27.4"},
		{name: "default toolchain", goMod: "go 1.27.4\ntoolchain default\n", version: "go1.27.4"},
		{name: "toolchain precedence", goMod: "go 1.27.4\ntoolchain go1.27.5\n", version: "go1.27.5"},
		{name: "nested module", goMod: "go 1.27.4\n", cliGoMod: "go 1.27.4\ntoolchain go1.27.5\n", version: "go1.27.5"},
		{name: "module outside source root", noRootMod: true, wantErr: "no go.mod found within the source root"},
		{name: "missing pin", wantErr: "release requires an exact Go patch version"},
		{name: "minor version", goMod: "go 1.27\n", wantErr: "release requires an exact Go patch version"},
		{name: "automatic fallback", goMod: "go 1.27.4\ntoolchain go1.27.4+auto\n", wantErr: "release requires an exact Go patch version"},
		{name: "compiler mismatch", goMod: "go 1.27.4\n", compiler: "go1.27.5", wantErr: "release compiler does not match go.mod"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			root := filepath.Join(parent, "source")
			if err := os.MkdirAll(filepath.Join(root, buildDir), 0o750); err != nil {
				t.Fatalf("create build directory: %v", err)
			}
			output := t.TempDir()
			t.Setenv("TEST_COMPILER", tc.compiler)
			t.Setenv("VORPAL_OUTPUT", output)
			moduleDir, goMod := root, tc.goMod
			if tc.noRootMod {
				moduleDir, goMod = parent, "go 1.27.6\n"
			}
			if err := os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte(goMod), 0o600); err != nil {
				t.Fatalf("write go.mod: %v", err)
			}
			if tc.cliGoMod != "" {
				if err := os.WriteFile(filepath.Join(root, "tools/demo/go.mod"), []byte(tc.cliGoMod), 0o600); err != nil {
					t.Fatalf("write CLI module go.mod: %v", err)
				}
			}

			cmd := exec.Command("bash", "-euo", "pipefail", "-c", script+"\nprintf '%s\\n' \"$GOTOOLCHAIN\"") //nolint:gosec // runs the rendered fixture with a stub compiler
			cmd.Dir = root
			log, err := cmd.CombinedOutput()
			record, readErr := fs.ReadFile(os.DirFS(output), "go-version.txt")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(string(log), tc.wantErr) {
					t.Fatalf("want failure containing %q, got %v:\n%s", tc.wantErr, err, log)
				}
				if !errors.Is(readErr, fs.ErrNotExist) {
					t.Errorf("compiler record should be absent, got %q, err %v", record, readErr)
				}
				return
			}
			if err != nil || string(log) != tc.version+"\n" {
				t.Fatalf("want exported toolchain %s, got %v:\n%s", tc.version, err, log)
			}
			if readErr != nil || string(record) != tc.version+"\n" {
				t.Errorf("want compiler record %s, got %q, err %v", tc.version, record, readErr)
			}
		})
	}
}
