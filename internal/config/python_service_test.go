package config

import (
	"os"
	"path/filepath"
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

func TestPythonServiceValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*PythonServiceConfig)
	}{
		{"command", func(c *PythonServiceConfig) { c.Python.Command = "bad command" }},
		{"module", func(c *PythonServiceConfig) { c.Python.Module = "service; echo nope" }},
		{"runtime-file", func(c *PythonServiceConfig) { c.Python.RuntimeFiles = []string{"../service.toml"} }},
		{"missing-image-repository", func(c *PythonServiceConfig) { c.Image.Repository = "" }},
		{"unpinned-rootfs", func(c *PythonServiceConfig) { c.Python.RootfsImage = "docker.io/library/postgres:18" }},
		{"check-role", func(c *PythonServiceConfig) { c.Checks.RoleARN = "publish" }},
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
