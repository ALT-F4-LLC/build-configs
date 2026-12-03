package config

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestVorpalShellPreservesBuildFailure(t *testing.T) {
	shellPath := renderVorpalShellForTest(t)
	binDir := t.TempDir()
	writeVorpalShellTestExecutable(t, filepath.Join(binDir, "vorpal"), "#!/bin/sh\nprintf '%s\\n' 'Vorpal build failed' >&2\nexit 42\n")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var stderr bytes.Buffer
	cmd := exec.Command("bash", shellPath, filepath.Join(t.TempDir(), "step.sh"))
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("shell error = %v, want exit status 42", err)
	}
	if got := exitErr.ExitCode(); got != 42 {
		t.Errorf("shell exit status = %d, want 42 (stderr: %s)", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), "Vorpal build failed") {
		t.Errorf("stderr = %q, want the Vorpal diagnostic", stderr.String())
	}
}

func TestVorpalShellRunsStepThroughActivation(t *testing.T) {
	shellPath := renderVorpalShellForTest(t)
	activationRoot := filepath.Join(t.TempDir(), "dev")
	writeVorpalShellTestExecutable(t, filepath.Join(activationRoot, "bin", "activate"), "#!/bin/sh\n[ \"$1\" = bash ] || exit 41\n[ \"$2\" = -e ] || exit 42\nexec \"$@\"\n")
	binDir := t.TempDir()
	writeVorpalShellTestExecutable(t, filepath.Join(binDir, "vorpal"), "#!/bin/sh\nprintf '%s\\n' \"$VORPAL_ACTIVATION_ROOT\"\n")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("VORPAL_ACTIVATION_ROOT", activationRoot)

	stepPath := filepath.Join(t.TempDir(), "step.sh")
	if err := os.WriteFile(stepPath, []byte("printf 'step ran\\n'\n"), 0o600); err != nil {
		t.Fatalf("write step script: %v", err)
	}

	var stdout bytes.Buffer
	cmd := exec.Command("bash", shellPath, stepPath)
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		t.Fatalf("run shell: %v (stdout: %q)", err, stdout.String())
	}
	if got, want := stdout.String(), "step ran\n"; got != want {
		t.Errorf("step output = %q, want %q", got, want)
	}
}

func renderVorpalShellForTest(t *testing.T) string {
	t.Helper()
	t.Chdir(t.TempDir())
	tpl, err := (Config{Name: "demo", Template: GoCobraCliName}).GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	return goCobraCliVorpalShellPath
}

func writeVorpalShellTestExecutable(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
