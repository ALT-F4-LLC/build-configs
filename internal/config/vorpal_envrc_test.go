package config

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

func TestVorpalEnvrcWatchesDeclaredSourceInputs(t *testing.T) {
	goLambda := NewGoLambdaConfig(Config{Name: "example"})
	goLambdaWithOpenAPI := goLambda
	goLambdaWithOpenAPI.OpenAPI.Module = "github.com/example/project/generated"
	goLambdaWithOpenAPI.OpenAPI.Output = "generated/client"

	for _, tc := range []struct {
		name   string
		config any
		want   []string
	}{
		{name: "go lambda", config: goLambda, want: []string{"cmd/vorpal", "go.mod", "go.sum", "internal/vorpal"}},
		{name: "go lambda optional output", config: goLambdaWithOpenAPI, want: []string{"cmd/vorpal", "generated/client", "go.mod", "go.sum", "internal/vorpal"}},
		{name: "go service", config: NewGoServiceConfig(Config{Name: "example"}), want: []string{"cmd/vorpal", "go.mod", "go.sum", "internal/vorpal"}},
		{name: "go library", config: NewGoLibraryConfig(Config{Name: "example"}), want: []string{"cmd/vorpal", "go.mod", "go.sum"}},
		{name: "go cobra cli", config: NewGoCobraCliConfig(Config{Name: "example"}), want: []string{"cmd/vorpal", "go.mod", "go.sum"}},
		{name: "terraform", config: NewTerraformConfig(Config{Name: "example"}), want: []string{"bun.lock", "bunfig.toml", "package.json", "src/vorpal.ts", "tsconfig.json"}},
		{name: "terraform module", config: NewTerraformModuleConfig(Config{Name: "example"}), want: []string{"bun.lock", "bunfig.toml", "package.json", "src/vorpal.ts", "tsconfig.json"}},
		{name: "typescript frontend", config: NewTypeScriptFrontendConfig(Config{Name: "example"}), want: []string{"bun.lock", "bunfig.toml", "package.json", "src/vorpal.ts", "tsconfig.json"}},
		{name: "typescript service", config: NewTypeScriptServiceConfig(Config{Name: "example"}), want: []string{"bun.lock", "package.json", "src", "tsconfig.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := templates.RenderTemplate(templates.VorpalCommonTemplates, ".envrc", tc.config)
			if err != nil {
				t.Fatalf("render .envrc: %v", err)
			}
			for _, input := range append([]string{"Vorpal.toml", "Vorpal.lock"}, tc.want...) {
				want := "watch_vorpal_input " + (Config{}).ShellQuotedPath(input)
				if !strings.Contains(got, want) {
					t.Errorf(".envrc does not watch %q:\n%s", input, got)
				}
			}
		})
	}
}

func TestVorpalEnvrcUsesRetainedManifestIncludes(t *testing.T) {
	t.Chdir(t.TempDir())
	manifest := "language = \"typescript\"\n\n[source]\nincludes = [\"custom file.ts\", \"custom/generated\"]\n"
	if err := os.WriteFile(".bcignore", []byte("Vorpal.toml\n"), 0o600); err != nil {
		t.Fatalf("write .bcignore: %v", err)
	}
	if err := os.WriteFile("Vorpal.toml", []byte(manifest), 0o600); err != nil {
		t.Fatalf("write retained Vorpal.toml: %v", err)
	}

	cfg := NewTerraformConfig(Config{Name: "example"})
	files, err := templates.RenderTemplates(cfg.renderMap(), cfg)
	if err != nil {
		t.Fatalf("render templates: %v", err)
	}
	if err := templates.WriteFiles(files); err != nil {
		t.Fatalf("write templates: %v", err)
	}
	envrc, err := os.ReadFile(".envrc")
	if err != nil {
		t.Fatalf("read .envrc: %v", err)
	}
	for _, input := range []string{"custom file.ts", "custom/generated", "Vorpal.toml", "Vorpal.lock"} {
		watch := "watch_vorpal_input " + cfg.ShellQuotedPath(input)
		if !strings.Contains(string(envrc), watch) {
			t.Errorf(".envrc does not watch retained manifest input %q:\n%s", input, envrc)
		}
	}
	if strings.Contains(string(envrc), "watch_vorpal_input 'bun.lock'") {
		t.Errorf(".envrc kept template inputs instead of retained manifest inputs:\n%s", envrc)
	}
	gotManifest, err := os.ReadFile("Vorpal.toml")
	if err != nil {
		t.Fatalf("read retained Vorpal.toml: %v", err)
	}
	if string(gotManifest) != manifest {
		t.Errorf("retained Vorpal.toml changed:\n%s", gotManifest)
	}
}

func TestVorpalEnvrcUsesGeneratedManifestInputsByDefault(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("Vorpal.toml", []byte("not valid TOML = ["), 0o600); err != nil {
		t.Fatalf("write existing Vorpal.toml: %v", err)
	}

	cfg := NewTerraformConfig(Config{Name: "example"})
	files, err := templates.RenderTemplates(cfg.renderMap(), cfg)
	if err != nil {
		t.Fatalf("render generated manifest: %v", err)
	}
	envrc := files["./.envrc"]
	for _, input := range []string{"bun.lock", "bunfig.toml", "package.json", "src/vorpal.ts", "tsconfig.json"} {
		watch := "watch_vorpal_input " + cfg.ShellQuotedPath(input)
		if !strings.Contains(envrc, watch) {
			t.Errorf(".envrc does not watch generated input %q:\n%s", input, envrc)
		}
	}
	if !strings.Contains(files["./Vorpal.toml"], "\"bun.lock\"") {
		t.Errorf("generated Vorpal.toml changed its default source inputs:\n%s", files["./Vorpal.toml"])
	}
}

func TestVorpalEnvrcRejectsMalformedRetainedManifest(t *testing.T) {
	for _, tc := range []struct {
		name     string
		manifest string
		wantErr  string
	}{
		{name: "invalid TOML", manifest: "[source\nincludes = [", wantErr: "failed to parse retained Vorpal.toml"},
		{name: "missing includes", manifest: "[source]\n", wantErr: "must define [source].includes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile(".bcignore", []byte("Vorpal.toml\n"), 0o600); err != nil {
				t.Fatalf("write .bcignore: %v", err)
			}
			if err := os.WriteFile("Vorpal.toml", []byte(tc.manifest), 0o600); err != nil {
				t.Fatalf("write retained Vorpal.toml: %v", err)
			}

			cfg := NewTerraformConfig(Config{Name: "example"})
			_, err := templates.RenderTemplates(cfg.renderMap(), cfg)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("render error = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestVorpalEnvrcWatchesDirectoryContentsAndMissingInputs(t *testing.T) {
	root := t.TempDir()
	newlinePath := "src/line\nbreak.go"
	for path, content := range map[string]string{
		"Vorpal.toml":        "language = \"go\"\n",
		"Vorpal.lock":        "lock\n",
		"src/nested/main.go": "package main\n",
		newlinePath:          "package main\n",
	} {
		full := root + "/" + path
		if err := os.MkdirAll(full[:strings.LastIndex(full, "/")], 0o750); err != nil {
			t.Fatalf("create parent for %s: %v", path, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	cfg := NewGoLibraryConfig(Config{Name: "example"})
	cfg.Vorpal.SourceIncludes = []string{"src", "optional/nested/generated.go"}
	envrc, err := templates.RenderTemplate(templates.VorpalCommonTemplates, ".envrc", cfg)
	if err != nil {
		t.Fatalf("render .envrc: %v", err)
	}
	watchSetup, ok := strings.CutSuffix(envrc, "use vorpal\n")
	if !ok {
		t.Fatalf(".envrc has no final use vorpal call:\n%s", envrc)
	}
	cmd := exec.Command("bash", "-c", "watch_file() { printf '%s\\0' \"$@\"; }\n"+watchSetup) //nolint:gosec // evaluates the watcher setup rendered by this test
	cmd.Dir = root
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("evaluate watcher setup: %v\n%s", err, output)
	}
	watched := map[string]bool{}
	for _, path := range bytes.Split(output, []byte{0}) {
		if len(path) > 0 {
			watched[string(path)] = true
		}
	}
	for _, path := range []string{"Vorpal.toml", "Vorpal.lock", "src", "src/nested", "src/nested/main.go", newlinePath, "optional/nested/generated.go"} {
		if !watched[path] {
			t.Errorf("watcher did not register %q; got %v", path, watched)
		}
	}
	if watched["."] {
		t.Error("watcher registered the repository root for a missing input")
	}
}
