package config

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

func assertTerraformModuleVorpalEnvrc(t *testing.T) {
	t.Helper()
	got := terraformModuleReadFile(t, ".envrc")
	for _, want := range []string{
		`source "$(vorpal build --path 'demo-module-dev')/bin/activate"`,
		"watch_vorpal_input 'Vorpal.toml'",
		"watch_vorpal_input 'Vorpal.lock'",
		"watch_vorpal_input 'bun.lock'",
		"use vorpal",
	} {
		if !strings.Contains(got, want) {
			t.Errorf(".envrc missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "flake") {
		t.Errorf(".envrc still references flake:\n%s", got)
	}
}

func TestTerraformModuleRendersVorpalEnvrc(t *testing.T) {
	terraformModuleRenderTemp(t, "demo-module", nil)

	assertTerraformModuleVorpalEnvrc(t)
}

func TestTerraformModuleRendersNoFlake(t *testing.T) {
	terraformModuleRenderTemp(t, "demo-module", nil)

	if _, err := os.Stat("flake.nix"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("flake.nix stat error = %v, want it absent", err)
	}
}

func TestTerraformModuleRendersConfigWithLegacyProvidersKey(t *testing.T) {
	terraformModuleRenderTemp(t, "demo-module", map[string]any{
		"providers": []any{"aws"},
	})

	assertTerraformModuleVorpalEnvrc(t)
	if _, err := os.Stat("flake.nix"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("flake.nix stat error with legacy providers key = %v, want it absent", err)
	}
}
