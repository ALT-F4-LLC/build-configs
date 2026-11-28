package config

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRustWorkspaceSnapshot(t *testing.T) {
	golden, err := filepath.Abs(filepath.Join("testdata", "rust-workspace-default.golden"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	out := filepath.Join(root, "out")
	if err := os.Mkdir(out, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Chdir(out)
	if err := NewRustWorkspaceConfig(Config{Name: "example", Template: RustWorkspaceName}).Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	terraformModuleCompareGolden(t, golden, terraformModuleSnapshot(t, root))
}

func TestRustWorkspaceGenerationIsIdempotent(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "out")
	if err := os.Mkdir(out, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Chdir(out)
	cfg := NewRustWorkspaceConfig(Config{Name: "example", Template: RustWorkspaceName})
	if err := cfg.Render(); err != nil {
		t.Fatalf("first Render: %v", err)
	}
	first := terraformModuleSnapshot(t, root)
	if err := cfg.Render(); err != nil {
		t.Fatalf("second Render: %v", err)
	}
	if second := terraformModuleSnapshot(t, root); !bytes.Equal(first, second) {
		t.Fatal("repeat Rust workspace generation changed the rendered snapshot")
	}
}

func TestRustWorkspaceExampleRenders(t *testing.T) {
	example, err := filepath.Abs(filepath.Join("..", "..", "examples", RustWorkspaceName, "build-configs.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(example) //nolint:gosec // reads an example from this repository
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("build-configs.yaml", src, 0o600); err != nil { //nolint:gosec // writes the example into the test's own temp dir
		t.Fatal(err)
	}
	cfg, err := New("build-configs.yaml")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	rw, ok := tpl.(RustWorkspaceConfig)
	if !ok {
		t.Fatalf("templater is %T, want RustWorkspaceConfig", tpl)
	}
	if rw.Binary != "arcstream" || rw.WebPath != "web" {
		t.Errorf("binary/webPath = %q/%q, want arcstream/web", rw.Binary, rw.WebPath)
	}
	if slices.Contains(rw.RustSourceIncludes(), "web/src") || slices.Contains(rw.RustSourceIncludes(), "bun.lock") {
		t.Errorf("Cargo source includes contain frontend or config-program files: %q", rw.RustSourceIncludes())
	}
	for _, want := range []string{"k6:0.54.0", "process-compose:1.34.0", "libpq:16.4", "pkg-config:0.29.2"} {
		if !slices.Contains(rw.DevTools(), want) {
			t.Errorf("dev tools %q missing %q", rw.DevTools(), want)
		}
	}
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, file := range []string{
		".envrc", ".github/renovate.json", ".github/vorpal-shell.sh",
		".github/workflows/ci.yaml", "Vorpal.toml", "bun.lock", "package.json",
		"tsconfig.json", "justfile", rustWorkspaceVorpalProgram,
	} {
		if _, err := os.Stat(file); err != nil {
			t.Errorf("%s was not rendered: %v", file, err)
		}
	}
	justfile, err := os.ReadFile("justfile") //nolint:gosec // reads a file rendered in the test's temp dir
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"pnpm --dir web install --frozen-lockfile",
		"vorpal build --path arcstream-web",
	} {
		if !strings.Contains(string(justfile), want) {
			t.Errorf("justfile does not contain %q", want)
		}
	}
	arcstreamRecipes, err := os.ReadFile(filepath.Join(filepath.Dir(example), "arcstream.justfile")) //nolint:gosec // reads the example recipe from this repository
	if err != nil {
		t.Fatalf("read Arcstream example recipes: %v", err)
	}
	for _, want := range []string{
		"cargo install diesel_cli --no-default-features -F postgres",
		"diesel migration run --database-url postgres://arcstream:arcstream@localhost:5432/arcstream",
		"docker compose up --detach",
		"process-compose up chat --detached",
		"k6 run services/chat/test/k6/chat-scale.js",
	} {
		if !strings.Contains(string(arcstreamRecipes), want) {
			t.Errorf("Arcstream example recipes do not contain %q", want)
		}
	}
	info, err := os.Stat(vorpalShell)
	if err != nil {
		t.Fatalf("stat %s: %v", vorpalShell, err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Errorf("%s mode = %#o, want %#o", vorpalShell, got, 0o755)
	}
}

func TestRustWorkspaceValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  RustWorkspaceConfig
	}{
		{name: "binary", cfg: RustWorkspaceConfig{Config: Config{Name: "demo"}, Binary: "../arcstream", WebPath: "web"}},
		{name: "web path", cfg: RustWorkspaceConfig{Config: Config{Name: "demo"}, Binary: "demo", WebPath: "../web"}},
		{name: "source include", cfg: RustWorkspaceConfig{Config: Config{Name: "demo"}, Binary: "demo", WebPath: "web", Vorpal: RustWorkspaceVorpalConfig{Includes: []string{"../../secret"}}}},
		{name: "name", cfg: RustWorkspaceConfig{Config: Config{Name: "not valid"}, Binary: "demo", WebPath: "web"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.validate(); err == nil {
				t.Fatal("validate succeeded, want error")
			}
		})
	}
}
