package config

import (
	"strings"
	"testing"
)

func TestGoCobraCliRendersVorpalEnvrc(t *testing.T) {
	goCobraCliRenderTemp(t, nil)

	got := goCobraCliReadFile(t, ".envrc")
	if !strings.HasPrefix(got, hashNoticeLines) {
		t.Errorf(".envrc does not start with the generated notice:\n%s", got)
	}
	for _, want := range []string{
		`source "$(vorpal build --path 'demo-dev')/bin/activate"`,
		"watch_vorpal_input 'Vorpal.toml'",
		"watch_vorpal_input 'Vorpal.lock'",
		"watch_vorpal_input 'cmd/vorpal'",
		"use vorpal",
	} {
		if !strings.Contains(got, want) {
			t.Errorf(".envrc missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "flake") {
		t.Errorf(".envrc mentions flake:\n%s", got)
	}
}

func TestGoCobraCliEnvrcQuotesNameForTheShell(t *testing.T) {
	t.Chdir(t.TempDir())

	tpl, err := Config{Name: `a'$(id)'b`, Template: GoCobraCliName}.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}

	want := `vorpal build --path 'a'\''$(id)'\''b-dev'`
	if got := goCobraCliReadFile(t, ".envrc"); !strings.Contains(got, want) {
		t.Errorf(".envrc does not single-quote the dev environment name, want %s in:\n%s", want, got)
	}
}
