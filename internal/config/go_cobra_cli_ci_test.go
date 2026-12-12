package config

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	goCobraCliWorkflowPath    = ".github/workflows/ci.yaml"
	goCobraCliVorpalShellPath = ".github/vorpal-shell.sh"
	goCobraCliStepShell       = "bash " + goCobraCliVorpalShellPath + " {0}"
	goCobraCliForkGuard       = "github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository"
)

type goCobraCliWorkflow struct {
	On   map[string]goCobraCliWorkflowTrigger `yaml:"on"`
	Jobs map[string]goCobraCliWorkflowJob     `yaml:"jobs"`
}

type goCobraCliWorkflowTrigger struct {
	Branches []string `yaml:"branches"`
	Types    []string `yaml:"types"`
}

type goCobraCliWorkflowJob struct {
	If             string                   `yaml:"if"`
	Permissions    map[string]string        `yaml:"permissions"`
	RunsOn         string                   `yaml:"runs-on"`
	TimeoutMinutes *int                     `yaml:"timeout-minutes"`
	Steps          []goCobraCliWorkflowStep `yaml:"steps"`
}

type goCobraCliWorkflowStep struct {
	Name  string `yaml:"name"`
	If    string `yaml:"if"`
	Run   string `yaml:"run"`
	Shell string `yaml:"shell"`
	Uses  string `yaml:"uses"`
}

// goCobraCliIsCredentialCleanup reports whether step is a post-job cleanup of
// a credential file, which runs on the runner's default shell.
func (s goCobraCliWorkflowStep) goCobraCliIsCredentialCleanup() bool {
	return s.If == "always()" && strings.HasPrefix(s.Run, "rm -f ")
}

// goCobraCliPrivateModules is the parameter set that renders the private-module
// netrc steps.
var goCobraCliPrivateModules = map[string]interface{}{"privateModules": "github.com/ALT-F4-LLC/*"}

func goCobraCliParseWorkflow(t *testing.T) goCobraCliWorkflow {
	t.Helper()
	src := goCobraCliReadFile(t, goCobraCliWorkflowPath)
	var wf goCobraCliWorkflow
	if err := yaml.Unmarshal([]byte(src), &wf); err != nil {
		t.Fatalf("%s does not parse as YAML: %v\n%s", goCobraCliWorkflowPath, err, src)
	}
	return wf
}

func TestGoCobraCliRendersCIWorkflowInPlaceOfFlakeWorkflow(t *testing.T) {
	goCobraCliRenderTemp(t, nil)

	if _, err := os.Stat(goCobraCliWorkflowPath); err != nil {
		t.Errorf("%s was not written: %v", goCobraCliWorkflowPath, err)
	}
	if _, err := os.Stat(".github/workflows/flake.yaml"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".github/workflows/flake.yaml stat error = %v, want it absent", err)
	}
}

func TestGoCobraCliRendersExecutableVorpalShellForDevEnvironment(t *testing.T) {
	goCobraCliRenderTemp(t, nil)

	info, err := os.Stat(goCobraCliVorpalShellPath)
	if err != nil {
		t.Fatalf("%s was not written: %v", goCobraCliVorpalShellPath, err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Errorf("%s mode = %#o, want %#o", goCobraCliVorpalShellPath, got, 0o755)
	}

	got := goCobraCliReadFile(t, goCobraCliVorpalShellPath)
	for _, want := range []string{"environment_path=$(vorpal build --path 'demo-dev')", `exec "$environment_path/bin/activate"`, `bash -e "$1"`} {
		if !strings.Contains(got, want) {
			t.Errorf("%s does not contain %s:\n%s", goCobraCliVorpalShellPath, want, got)
		}
	}
}

func TestGoCobraCliVorpalShellHonorsBcignore(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".bcignore", []byte(goCobraCliVorpalShellPath+"\n"), 0o600); err != nil {
		t.Fatalf("write .bcignore: %v", err)
	}

	tpl, err := Config{Name: "demo", Template: GoCobraCliName}.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render with %s ignored: %v", goCobraCliVorpalShellPath, err)
	}

	if _, err := os.Stat(goCobraCliVorpalShellPath); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s stat error = %v, want it absent", goCobraCliVorpalShellPath, err)
	}
}

func TestGoCobraCliHarnessCIGeneratesIdempotently(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	const manifest = `name: harness
template: go-cobra-cli
visibility: private
parameters:
  ci:
    checkCommand: make check-fast
    mainPushCheckCommand: make check-full
    timeoutMinutes: 30
`
	const programPath = "cmd/vorpal/main.go"
	const program = "package main\n\nfunc main() {}\n"
	const shell = `#!/usr/bin/env bash
set -euo pipefail
environment_path=$(vorpal build --path harness-shell)
exec "$environment_path/bin/activate" bash -e "$1"
`
	for _, dir := range []string{".github", "cmd/vorpal"} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		"build-configs.yaml":      manifest,
		".bcignore":               goCobraCliVorpalShellPath + "\n" + programPath + "\n",
		goCobraCliVorpalShellPath: shell,
		programPath:               program,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write fixture %s: %v", path, err)
		}
	}

	generate := func() {
		t.Helper()
		cfg, err := New("build-configs.yaml")
		if err != nil {
			t.Fatal(err)
		}
		tpl, err := cfg.GetTemplater()
		if err != nil {
			t.Fatal(err)
		}
		if err := tpl.Render(); err != nil {
			t.Fatal(err)
		}
	}
	generate()

	wf := goCobraCliParseWorkflow(t)
	pr, ok := wf.On["pull_request"]
	if !ok || pr.Branches != nil || pr.Types != nil ||
		!slices.Equal(wf.On["push"].Branches, []string{"main"}) {
		t.Errorf("workflow triggers = %+v, want default PR events for any branch and pushes to main", wf.On)
	}
	check := wf.Jobs["check"]
	fast := goCobraCliWorkflowStep{Run: "make check-fast", Shell: goCobraCliStepShell}
	full := goCobraCliWorkflowStep{
		If:    "${{ github.event_name == 'push' && github.ref == 'refs/heads/main' }}",
		Run:   "make check-full",
		Shell: goCobraCliStepShell,
	}
	fastIndex, fullIndex := slices.Index(check.Steps, fast), slices.Index(check.Steps, full)
	if fastIndex < 0 || fullIndex <= fastIndex {
		t.Errorf("check steps = %+v, want fast then main-push-only full in Vorpal", check.Steps)
	}
	if slices.ContainsFunc(check.Steps, func(step goCobraCliWorkflowStep) bool { return step.Run == "just check" }) ||
		!slices.Contains(wf.Jobs["build"].Steps, goCobraCliWorkflowStep{Run: "just package", Shell: goCobraCliStepShell}) {
		t.Error("want the primary check replaced and the package step preserved")
	}

	var setup visibilityWorkflow
	if err := yaml.Unmarshal([]byte(goCobraCliReadFile(t, goCobraCliWorkflowPath)), &setup); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"check", "build"} {
		if timeout := wf.Jobs[name].TimeoutMinutes; timeout == nil || *timeout != 30 {
			t.Errorf("job %s should have a 30-minute timeout", name)
		}
		job := setup.Jobs[name]
		if job.RunsOn != PrivateKubernetesRunner || job.If != "${{ "+goCobraCliForkGuard+" }}" {
			t.Errorf("job %s runner and guard = %q, %q", name, job.RunsOn, job.If)
		}
		assertPodIdentityVorpalSetup(t, name, job)
	}

	first := terraformModuleSnapshot(t, root)
	generate()
	if !bytes.Equal(first, terraformModuleSnapshot(t, root)) {
		t.Error("second generation changed the fixture")
	}
	if goCobraCliReadFile(t, goCobraCliVorpalShellPath) != shell || goCobraCliReadFile(t, programPath) != program {
		t.Error("generation changed a custom Vorpal file listed in .bcignore")
	}
	info, err := os.Stat(goCobraCliVorpalShellPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("custom Vorpal shell mode = %#o, want 0600", info.Mode().Perm())
	}
}

func TestGoCobraCliCIOptionsWorkIndependently(t *testing.T) {
	// A command with YAML punctuation and shell quoting must round-trip intact.
	const command = `printf '%s\n' '# check: ok'`
	for _, tc := range []struct {
		key          string
		value        any
		primary      string
		mainPushOnly string
		timeout      int
	}{
		{key: "checkCommand", value: command, primary: command},
		{key: "mainPushCheckCommand", value: command, primary: "just check", mainPushOnly: command},
		{key: "timeoutMinutes", value: 42, primary: "just check", timeout: 42},
	} {
		t.Run(tc.key, func(t *testing.T) {
			goCobraCliRenderTemp(t, map[string]any{"ci": map[string]any{tc.key: tc.value}})
			wf := goCobraCliParseWorkflow(t)
			check := wf.Jobs["check"]
			pr, ok := wf.On["pull_request"]
			if !ok || pr.Branches != nil || pr.Types != nil {
				t.Errorf("pull request trigger = %+v (present: %t), want default PR events for any branch", pr, ok)
			}
			for _, name := range []string{"check", "build"} {
				got := wf.Jobs[name].TimeoutMinutes
				if tc.timeout == 0 && got != nil {
					t.Errorf("job %s timeout = %d, want it omitted", name, *got)
				}
				if tc.timeout != 0 && (got == nil || *got != tc.timeout) {
					t.Errorf("job %s should have a %d-minute timeout", name, tc.timeout)
				}
			}
			if !slices.Contains(check.Steps, goCobraCliWorkflowStep{Run: tc.primary, Shell: goCobraCliStepShell}) {
				t.Errorf("missing primary check %q", tc.primary)
			}
			i := slices.IndexFunc(check.Steps, func(step goCobraCliWorkflowStep) bool {
				return step.If == "${{ github.event_name == 'push' && github.ref == 'refs/heads/main' }}"
			})
			if tc.mainPushOnly == "" && i != -1 || tc.mainPushOnly != "" && (i == -1 || check.Steps[i].Run != tc.mainPushOnly) {
				t.Errorf("unexpected main-push check for %s, want %q", tc.key, tc.mainPushOnly)
			}
		})
	}
}

func TestGoCobraCliCIRejectsNonpositiveTimeout(t *testing.T) {
	for _, timeout := range []int{0, -1} {
		_, err := (Config{
			Name:       "demo",
			Template:   GoCobraCliName,
			Parameters: map[string]any{"ci": map[string]any{"timeoutMinutes": timeout}},
		}).GetTemplater()
		if err == nil || !strings.Contains(err.Error(), "ci.timeoutMinutes") {
			t.Errorf("timeout %d: got %v, want a ci.timeoutMinutes error", timeout, err)
		}
	}
}

func TestGoCobraCliWorkflowJobsRunOnPrivateKubernetesThroughVorpalShell(t *testing.T) {
	for name, parameters := range map[string]map[string]interface{}{
		"default":         nil,
		"private modules": goCobraCliPrivateModules,
	} {
		t.Run(name, func(t *testing.T) {
			goCobraCliRenderTemp(t, parameters)
			wf := goCobraCliParseWorkflow(t)

			if got := slices.Sorted(maps.Keys(wf.Jobs)); !slices.Equal(got, []string{"build", "check"}) {
				t.Fatalf("jobs = %q, want [build check]", got)
			}
			wantIf := "${{ " + goCobraCliForkGuard + " }}"
			for jobName, job := range wf.Jobs {
				if job.RunsOn != PrivateKubernetesRunner {
					t.Errorf("job %s runs-on = %q, want %q", jobName, job.RunsOn, PrivateKubernetesRunner)
				}
				if job.If != wantIf {
					t.Errorf("job %s if = %q, want %q", jobName, job.If, wantIf)
				}
				if !maps.Equal(job.Permissions, map[string]string{"contents": "read"}) {
					t.Errorf("job %s permissions = %v, want only contents: read", jobName, job.Permissions)
				}

				checkedOut, runs := false, 0
				for _, step := range job.Steps {
					if step.Uses == "actions/checkout@v7" {
						checkedOut = true
					}
					if step.Run == "" {
						continue
					}
					if step.Name == "Install GitHub CLI" {
						continue
					}
					runs++
					if step.goCobraCliIsCredentialCleanup() {
						if step.Shell != "" {
							t.Errorf("job %s cleanup %q shell = %q, want the runner default", jobName, step.Run, step.Shell)
						}
						continue
					}
					if step.Shell != goCobraCliStepShell {
						t.Errorf("job %s step %q shell = %q, want %q", jobName, step.Run, step.Shell, goCobraCliStepShell)
					}
					if !checkedOut {
						t.Errorf("job %s step %q uses %s before actions/checkout@v7", jobName, step.Run, goCobraCliVorpalShellPath)
					}
				}
				if runs == 0 {
					t.Errorf("job %s runs no command", jobName)
				}
			}

			for jobName, want := range map[string]string{"check": "just check", "build": "just package"} {
				if !slices.ContainsFunc(wf.Jobs[jobName].Steps, func(s goCobraCliWorkflowStep) bool { return s.Run == want }) {
					t.Errorf("job %s does not run %q: %+v", jobName, want, wf.Jobs[jobName].Steps)
				}
			}
		})
	}
}

func TestGoCobraCliWorkflowCleansUpEachCredentialFileItWrites(t *testing.T) {
	goCobraCliRenderTemp(t, goCobraCliPrivateModules)
	steps := goCobraCliParseWorkflow(t).Jobs["build"].Steps

	writers := map[string]func(goCobraCliWorkflowStep) bool{
		"~/.netrc": func(s goCobraCliWorkflowStep) bool {
			return strings.HasPrefix(s.Uses, "extractions/netrc@")
		},
	}
	for file, writes := range writers {
		at := slices.IndexFunc(steps, writes)
		if at < 0 {
			t.Errorf("build job has no step writing %s: %+v", file, steps)
			continue
		}
		cleanup := goCobraCliWorkflowStep{If: "always()", Run: "rm -f " + file}
		if !slices.Contains(steps[at+1:], cleanup) {
			t.Errorf("step writing %s is not followed by %+v: %+v", file, cleanup, steps)
		}
	}

	cleanups := 0
	for _, step := range steps {
		if strings.Contains(step.Run, ".ssh") {
			t.Errorf("step %q touches ~/.ssh", step.Run)
		}
		if step.goCobraCliIsCredentialCleanup() {
			cleanups++
		}
	}
	if cleanups != len(writers) {
		t.Errorf("build job has %d credential cleanups, want %d: %+v", cleanups, len(writers), steps)
	}
}

func TestGoCobraCliCheckJobWritesNetrcAroundLintOnlyForPrivateModules(t *testing.T) {
	t.Run("private modules", func(t *testing.T) {
		goCobraCliRenderTemp(t, goCobraCliPrivateModules)
		steps := goCobraCliParseWorkflow(t).Jobs["check"].Steps
		netrc := slices.IndexFunc(steps, func(s goCobraCliWorkflowStep) bool { return strings.HasPrefix(s.Uses, "extractions/netrc@") })
		check := slices.IndexFunc(steps, func(s goCobraCliWorkflowStep) bool { return s.Run == "just check" })
		cleanup := slices.Index(steps, goCobraCliWorkflowStep{If: "always()", Run: "rm -f ~/.netrc"})
		if netrc < 0 || check < 0 || cleanup < 0 || netrc > check || check > cleanup {
			t.Errorf("check steps netrc=%d check=%d cleanup=%d, want netrc < check < cleanup: %+v", netrc, check, cleanup, steps)
		}
	})
	t.Run("none", func(t *testing.T) {
		goCobraCliRenderTemp(t, nil)
		for _, s := range goCobraCliParseWorkflow(t).Jobs["check"].Steps {
			if strings.Contains(s.Uses, "netrc") || strings.Contains(s.Uses, "create-github-app-token") || strings.Contains(s.Run, "netrc") {
				t.Errorf("check job without private modules has credential step %+v", s)
			}
		}
	})
}

func TestGoCobraCliWorkflowDoesNotCopyNetrcToTmp(t *testing.T) {
	goCobraCliRenderTemp(t, goCobraCliPrivateModules)

	got := goCobraCliReadFile(t, goCobraCliWorkflowPath)
	for _, banned := range []string{"/tmp/.netrc", "no-preserve"} {
		if strings.Contains(got, banned) {
			t.Errorf("%s contains %q:\n%s", goCobraCliWorkflowPath, banned, got)
		}
	}
}

func TestGoCobraCliWorkflowRendersNoNetrcStepsWithoutPrivateModules(t *testing.T) {
	goCobraCliRenderTemp(t, nil)

	if got := goCobraCliReadFile(t, goCobraCliWorkflowPath); strings.Contains(got, "netrc") {
		t.Errorf("%s renders netrc steps without privateModules:\n%s", goCobraCliWorkflowPath, got)
	}
}

func TestGoCobraCliCIOmitsNixCachixFlake(t *testing.T) {
	for name, parameters := range map[string]map[string]interface{}{
		"default":         nil,
		"private modules": goCobraCliPrivateModules,
	} {
		t.Run(name, func(t *testing.T) {
			goCobraCliRenderTemp(t, parameters)

			got := strings.ToLower(goCobraCliReadFile(t, goCobraCliWorkflowPath))
			for _, banned := range []string{"nix", "cachix", "flake"} {
				if strings.Contains(got, banned) {
					t.Errorf("%s contains %q:\n%s", goCobraCliWorkflowPath, banned, got)
				}
			}
		})
	}
}
