package config

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestVorpalShellPreservesBuildFailure(t *testing.T) {
	shellPath := renderVorpalShellForTest(t)
	binDir := t.TempDir()
	writeVorpalShellTestExecutable(t, filepath.Join(binDir, "vorpal"), "#!/bin/sh\nprintf '%s\\n' 'Vorpal build failed' >&2\nexit 42\n")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	stepPath := filepath.Join(t.TempDir(), "step.sh")
	if err := os.WriteFile(stepPath, []byte("printf 'step ran\\n'\n"), 0o600); err != nil {
		t.Fatalf("write step script: %v", err)
	}

	var stdout, stderr bytes.Buffer
	cmd := exec.Command("bash", shellPath, stepPath) //nolint:gosec // executes the generated wrapper with test-controlled fixture paths
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("shell error = %v, want exit status 42 (stdout: %q, stderr: %q)", err, stdout.String(), stderr.String())
	}
	if got := exitErr.ExitCode(); got != 42 {
		t.Errorf("shell exit status = %d, want 42", got)
	}
	if got, want := stderr.String(), "Vorpal build failed\n"; got != want {
		t.Errorf("stderr = %q, want exactly %q", got, want)
	}
	if got := stdout.String(); got != "" {
		t.Errorf("stdout = %q, want empty output because activation and the step must not run", got)
	}
}

func TestVorpalShellRunsStepThroughActivationWithErrexit(t *testing.T) {
	shellPath := renderVorpalShellForTest(t)
	activationRoot := filepath.Join(t.TempDir(), "environment with spaces")
	writeVorpalShellTestExecutable(t, filepath.Join(activationRoot, "bin", "activate"), "#!/bin/sh\n[ \"$1\" = bash ] || exit 41\n[ \"$2\" = -e ] || exit 42\nexec \"$@\"\n")
	binDir := t.TempDir()
	writeVorpalShellTestExecutable(t, filepath.Join(binDir, "vorpal"), "#!/bin/sh\nprintf '%s\\n' \"$VORPAL_ACTIVATION_ROOT\"\n")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("VORPAL_ACTIVATION_ROOT", activationRoot)

	stepPath := filepath.Join(t.TempDir(), "step directory with spaces", "step script.sh")
	if err := os.MkdirAll(filepath.Dir(stepPath), 0o700); err != nil {
		t.Fatalf("create step directory: %v", err)
	}
	if err := os.WriteFile(stepPath, []byte("printf 'step ran\\n'\n(exit 23)\nprintf 'step continued\\n'\n"), 0o600); err != nil {
		t.Fatalf("write step script: %v", err)
	}

	var stdout, stderr bytes.Buffer
	cmd := exec.Command("bash", shellPath, stepPath) //nolint:gosec // executes the generated wrapper with test-controlled fixture paths
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("shell error = %v, want propagated exit status 23 (stdout: %q, stderr: %q)", err, stdout.String(), stderr.String())
	}
	if got := exitErr.ExitCode(); got != 23 {
		t.Errorf("shell exit status = %d, want 23", got)
	}
	if got, want := stdout.String(), "step ran\n"; got != want {
		t.Errorf("step output = %q, want %q; bash -e must stop after the failing command", got, want)
	}
	if got := stderr.String(); got != "" {
		t.Errorf("stderr = %q, want empty output", got)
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
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chmod(path, 0o700); err != nil { //nolint:gosec // test stubs must be executable
		t.Fatalf("make %s executable: %v", path, err)
	}
}
