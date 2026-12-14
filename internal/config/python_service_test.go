package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestPythonServiceSnapshots(t *testing.T) {
	for _, name := range []string{"default", "image"} {
		t.Run(name, func(t *testing.T) {
			fixture, err := filepath.Abs(filepath.Join("testdata", "python-service-"+name))
			if err != nil {
				t.Fatal(err)
			}
			input, err := os.ReadFile(fixture + ".yaml") //nolint:gosec // fixed test fixture
			if err != nil {
				t.Fatal(err)
			}
			var cfg Config
			if err := yaml.Unmarshal(input, &cfg); err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			out := filepath.Join(root, "out")
			if err := os.Mkdir(out, 0o750); err != nil {
				t.Fatal(err)
			}
			if name == "default" {
				if err := os.CopyFS(out, os.DirFS(filepath.Join(filepath.Dir(fixture), "python-service-package"))); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(out)
			tpl, err := cfg.GetTemplater()
			if err != nil {
				t.Fatal(err)
			}
			if err := tpl.Render(); err != nil {
				t.Fatal(err)
			}
			terraformModuleCompareGolden(t, fixture+".golden", terraformModuleSnapshot(t, root))
		})
	}
}

func TestPythonServiceOptInChecks(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := NewPythonServiceConfig(Config{Name: "example"})
	cfg.Checks.DetectSecretsBaseline = true
	cfg.Checks.RequireMigrationTests = true
	if err := cfg.Render(); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile("justfile")
	if err != nil {
		t.Fatal(err)
	}
	justfile := string(content)
	for _, want := range []string{
		"gitleaks git --no-banner --redact --exit-code 1 --log-opts=HEAD .",
		"uv run --no-sync detect-secrets scan",
		"--slurpfile baseline .secrets.baseline",
		"uv run --no-sync pytest -m pg -v -n 0\n",
	} {
		if !strings.Contains(justfile, want) {
			t.Errorf("opt-in checks must generate %q", want)
		}
	}
}

func TestPythonServiceMediaSnapshot(t *testing.T) {
	cfg, err := New("testdata/python-service-media.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatal(err)
	}
	golden, err := filepath.Abs("testdata/python-service-media.golden")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Chdir(root)
	const recipe = "transcode:\n    ffmpeg -version\n"
	if err := os.WriteFile("justfile", []byte(recipe), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tpl.Render(); err == nil {
		t.Fatal("expected missing justfile.local to fail before overwriting recipes")
	}
	if err := os.Rename("justfile", "justfile.local"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := tpl.Render(); err != nil {
			t.Fatal(err)
		}
		terraformModuleCompareGolden(t, golden, terraformModuleSnapshot(t, root))
	}
	if _, err := exec.LookPath("just"); err != nil {
		t.Skip("recipe discovery requires just")
	}
	output, err := exec.Command("just", "--summary").CombinedOutput()
	if err != nil {
		t.Fatalf("just --summary: %v: %s", err, output)
	}
	for _, name := range []string{"check", "test", "transcode"} {
		if !slices.Contains(strings.Fields(string(output)), name) {
			t.Errorf("missing recipe %s in %s", name, output)
		}
	}
}

func TestPythonServiceMakeWithoutPostgres(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := NewPythonServiceConfig(Config{Name: "example"})
	cfg.Checks.UseMake = true
	cfg.Checks.Postgres = false
	if err := cfg.Render(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"justfile", ".github/workflows/ci.yaml"} {
		data, err := os.ReadFile(path) //nolint:gosec // fixed generated files
		if err != nil {
			t.Fatal(err)
		}
		content := string(data)
		if !strings.Contains(content, "make test\n") || strings.Contains(content, "test-migrate") ||
			strings.Contains(content, "postgres") || strings.Contains(content, "PG_TEST_DSN") {
			t.Errorf("expected regular Make tests without Postgres in %s", path)
		}
	}
}

func TestPythonServiceValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*PythonServiceConfig)
	}{
		{"command", func(c *PythonServiceConfig) { c.Python.Command = "bad command" }},
		{"untagged-tool", func(c *PythonServiceConfig) { c.Vorpal.ExtraTools = []string{"ffmpeg"} }},
		{"invalid-tool", func(c *PythonServiceConfig) { c.Vorpal.ExtraTools = []string{"a/b/c:1"} }},
		{"required-migrations-without-postgres", func(c *PythonServiceConfig) {
			c.Checks.Postgres = false
			c.Checks.RequireMigrationTests = true
		}},
		{"module", func(c *PythonServiceConfig) { c.Python.Module = "service; echo nope" }},
		{"runtime-file", func(c *PythonServiceConfig) { c.Python.RuntimeFiles = []string{"../service.toml"} }},
		{"missing-image-repository", func(c *PythonServiceConfig) { c.Image.Repository = "" }},
		{"unpinned-rootfs", func(c *PythonServiceConfig) { c.Python.RootfsImage = "docker.io/library/postgres:18" }},
		{"check-role", func(c *PythonServiceConfig) { c.Checks.RoleARN = "publish" }},
		{"make-with-baseline", func(c *PythonServiceConfig) {
			c.Checks.UseMake = true
			c.Checks.DetectSecretsBaseline = true
		}},
		{"make-with-required-migrations", func(c *PythonServiceConfig) {
			c.Checks.UseMake = true
			c.Checks.RequireMigrationTests = true
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewPythonServiceConfig(Config{Name: "example"})
			cfg.Image.Repository = "example/worker"
			cfg.Image.RoleARN = "arn:aws:iam::677459762413:role/publish"
			cfg.Python.RootfsImage = "docker.io/library/postgres@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328"
			tc.change(&cfg)
			if err := cfg.validate(); err == nil {
				t.Fatal("invalid configuration was accepted")
			}
		})
	}
}
