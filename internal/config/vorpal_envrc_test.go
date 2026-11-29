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
