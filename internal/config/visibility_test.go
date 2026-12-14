package config

import (
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// visibilityTemplates lists every registered template with the workflow it
// renders.
var visibilityTemplates = []struct {
	template string
	workflow string
}{
	{GoCobraCliName, ".github/workflows/ci.yaml"},
	{"go-lambda", ".github/workflows/ci.yaml"},
	{"go-library", ".github/workflows/ci.yaml"},
	{"go-service", ".github/workflows/ci.yaml"},
	{TerraformName, ".github/workflows/terraform.yaml"},
	{"terraform-module", ".github/workflows/terraform.yaml"},
	{TypeScriptFrontendName, ".github/workflows/ci.yaml"},
	{TypeScriptServiceName, ".github/workflows/ci.yaml"},
	{RustServiceName, ".github/workflows/ci.yaml"},
	{PythonServiceName, ".github/workflows/ci.yaml"},
}

type visibilityStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	With map[string]string `yaml:"with"`
	Env  map[string]string `yaml:"env"`
	Run  string            `yaml:"run"`
}

type visibilityJob struct {
	If             string            `yaml:"if"`
	Needs          any               `yaml:"needs"`
	Environment    any               `yaml:"environment"`
	Permissions    map[string]string `yaml:"permissions"`
	RunsOn         string            `yaml:"runs-on"`
	TimeoutMinutes int               `yaml:"timeout-minutes"`
	Steps          []visibilityStep  `yaml:"steps"`
}

type visibilityWorkflow struct {
	Jobs        map[string]visibilityJob `yaml:"jobs"`
	Concurrency any                      `yaml:"concurrency"`
}

// visibilityRender renders template in a temp dir and parses its workflow.
func visibilityRender(t *testing.T, cfg Config, workflow string) visibilityWorkflow {
	t.Helper()
	t.Chdir(t.TempDir())

	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}

	b, err := os.ReadFile(workflow) //nolint:gosec // reads a file the test rendered into its own temp dir
	if err != nil {
		t.Fatalf("reading rendered %s: %v", workflow, err)
	}
	var wf visibilityWorkflow
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatalf("%s does not parse as YAML: %v\n%s", workflow, err, b)
	}
	if len(wf.Jobs) == 0 {
		t.Fatalf("%s has no jobs", workflow)
	}
	return wf
}

// publicVisibilityTemplates is visibilityTemplates without the terraform
// template, which rejects public.
func publicVisibilityTemplates() []struct {
	template string
	workflow string
} {
	var out []struct {
		template string
		workflow string
	}
	for _, tc := range visibilityTemplates {
		if tc.template != TerraformName {
			out = append(out, tc)
		}
	}
	return out
}

func publicVisibilityConfig(template string) Config {
	cfg := Config{Name: "demo", Template: template, Visibility: VisibilityPublic}
	if template == TypeScriptServiceName {
		cfg.Parameters = map[string]any{"image": map[string]any{
			"repository": "demo/service",
			"roleArn":    typeScriptServicePublishRole,
		}}
	}
	return cfg
}

const (
	visibilitySetupAction = "ALT-F4-LLC/setup-vorpal-action@fd4e00be8a7914a7a6b02f9fae6c132929c08b16"
	visibilityRoleAction  = "aws-actions/configure-aws-credentials@v6"
	visibilityDemoRole    = "arn:aws:iam::677459762413:role/altf4llc-gha-demo-vorpal"
)

func assertGitHubCLIInstall(t *testing.T, name string, step visibilityStep) {
	t.Helper()
	if step.Name != "Install GitHub CLI" {
		t.Errorf("job %s CLI step name = %q, want Install GitHub CLI", name, step.Name)
	}
	if step.Env["GH_CLI_VERSION"] != githubCLIVersion {
		t.Errorf("job %s GH_CLI_VERSION = %q, want %q", name, step.Env["GH_CLI_VERSION"], githubCLIVersion)
	}
	for _, tc := range []struct{ key, want string }{
		{"GH_CLI_SHA256_X64", githubCLISHA256X64},
		{"GH_CLI_SHA256_ARM64", githubCLISHA256ARM64},
	} {
		if got := step.Env[tc.key]; got != tc.want {
			t.Errorf("job %s %s = %q, want %q", name, tc.key, got, tc.want)
		}
	}
	for _, want := range []string{"X64) arch=amd64", "ARM64) arch=arm64", "sha256sum --check -"} {
		if !strings.Contains(step.Run, want) {
			t.Errorf("job %s CLI install script does not contain %q", name, want)
		}
	}
}

func assertSetupAction(t *testing.T, name string, setup visibilityStep) {
	t.Helper()
	if setup.Uses != visibilitySetupAction {
		t.Errorf("job %s setup step uses %q, want %q", name, setup.Uses, visibilitySetupAction)
	}
	for key, want := range map[string]string{
		"version":                    "0.6.0",
		"registry-backend":           "s3",
		"registry-backend-s3-bucket": "altf4llc-vorpal-registry",
	} {
		if got := setup.With[key]; got != want {
			t.Errorf("job %s setup with.%s = %q, want %q", name, key, got, want)
		}
	}
}

func assertNoGitHubCLIInstall(t *testing.T, name string, job visibilityJob) {
	t.Helper()
	if slices.ContainsFunc(job.Steps, func(step visibilityStep) bool {
		return step.Name == "Install GitHub CLI"
	}) {
		t.Errorf("job %s installs GitHub CLI on %s, which already provides it", name, job.RunsOn)
	}
}

// assertVorpalSetup checks an OIDC role session followed by setup-vorpal-action,
// with the checksum-pinned fallback between them on a custom runner.
func assertVorpalSetup(t *testing.T, name string, job visibilityJob, wantCLI bool) {
	t.Helper()
	setupIndex := 1
	if wantCLI {
		setupIndex++
	}
	if len(job.Steps) <= setupIndex {
		t.Fatalf("job %s has %d steps, want Vorpal setup at index %d", name, len(job.Steps), setupIndex)
	}
	role, setup := job.Steps[0], job.Steps[setupIndex]
	if role.Uses != visibilityRoleAction {
		t.Errorf("job %s first step uses %q, want %q", name, role.Uses, visibilityRoleAction)
	}
	for key, want := range map[string]string{
		"audience":       "sts.amazonaws.com",
		"aws-region":     "us-west-2",
		"role-to-assume": visibilityDemoRole,
	} {
		if got := role.With[key]; got != want {
			t.Errorf("job %s role with.%s = %q, want %q", name, key, got, want)
		}
	}
	if wantCLI {
		assertGitHubCLIInstall(t, name, job.Steps[1])
	} else {
		assertNoGitHubCLIInstall(t, name, job)
	}
	assertSetupAction(t, name, setup)
	if len(setup.Env) != 0 {
		t.Errorf("job %s setup step sets env %v; its AWS credentials come from the role step", name, setup.Env)
	}
	if job.Permissions["id-token"] != "write" {
		t.Errorf("job %s permissions = %v, want id-token: write for the OIDC token", name, job.Permissions)
	}
}

func assertPodIdentityVorpalSetup(t *testing.T, name string, job visibilityJob) {
	t.Helper()
	if len(job.Steps) == 0 {
		t.Fatalf("job %s has no steps, want the Vorpal setup step first", name)
	}
	setup := job.Steps[0]
	assertNoGitHubCLIInstall(t, name, job)
	assertSetupAction(t, name, setup)
	if len(setup.Env) != 1 || setup.Env["AWS_REGION"] != hostedVorpalRegion {
		t.Errorf("job %s setup env = %v, want AWS_REGION=%s", name, setup.Env, hostedVorpalRegion)
	}
}

// Private visibility defaults to the in-cluster runner and bootstraps Vorpal
// through Pod Identity on every job.
func TestVisibilityDefaultsToPrivateRunnerOnEveryTemplate(t *testing.T) {
	for _, visibility := range []string{"", VisibilityPrivate} {
		for _, tc := range visibilityTemplates {
			t.Run(tc.template+"/"+visibility, func(t *testing.T) {
				wf := visibilityRender(t, Config{Name: "demo", Template: tc.template, Visibility: visibility}, tc.workflow)

				for name, job := range wf.Jobs {
					if job.RunsOn != PrivateKubernetesRunner {
						t.Errorf("job %s runs-on = %q, want %q", name, job.RunsOn, PrivateKubernetesRunner)
					}
					assertPodIdentityVorpalSetup(t, name, job)
					if slices.Contains([]string{"check", "build", "test"}, name) && job.Permissions["id-token"] == "write" {
						t.Errorf("job %s grants id-token: write only for Vorpal setup", name)
					}
				}
			})
		}
	}
}

func TestRunnerOverridePrecedenceAcrossTemplates(t *testing.T) {
	for _, tc := range visibilityTemplates {
		t.Run(tc.template, func(t *testing.T) {
			repoOverride := Config{
				Name:     "demo",
				Template: tc.template,
				Parameters: map[string]any{
					"github": map[string]any{"runsOn": PrivateRunner},
				},
			}
			wf := visibilityRender(t, repoOverride, tc.workflow)
			for name, job := range wf.Jobs {
				if job.RunsOn != PrivateRunner {
					t.Errorf("repository override job %s runs-on = %q, want %q", name, job.RunsOn, PrivateRunner)
				}
				if slices.ContainsFunc(job.Steps, func(step visibilityStep) bool {
					return step.Uses == visibilitySetupAction || step.Name == "Install GitHub CLI"
				}) {
					t.Errorf("repository override job %s unexpectedly installs Vorpal tooling", name)
				}
			}

			jobOverride := Config{
				Name:     "demo",
				Template: tc.template,
				Parameters: map[string]any{
					"github": map[string]any{
						"runsOn": PrivateRunner,
						"jobs": map[string]any{
							"check": map[string]any{"runsOn": PrivateKubernetesARM64Runner},
						},
					},
				},
			}
			wf = visibilityRender(t, jobOverride, tc.workflow)
			for name, job := range wf.Jobs {
				want := PrivateRunner
				if name == "check" {
					want = PrivateKubernetesARM64Runner
					assertPodIdentityVorpalSetup(t, name, job)
					if job.Permissions["id-token"] == "write" {
						t.Errorf("job %s grants id-token: write only for Pod Identity Vorpal setup", name)
					}
				} else if slices.ContainsFunc(job.Steps, func(step visibilityStep) bool {
					return step.Uses == visibilitySetupAction || step.Name == "Install GitHub CLI"
				}) {
					t.Errorf("job %s inherited repository override but unexpectedly installs Vorpal tooling", name)
				}
				if job.RunsOn != want {
					t.Errorf("job %s runs-on = %q, want %q", name, job.RunsOn, want)
				}
			}
		})
	}
}

// A public repository runs on a GitHub-hosted runner, which has no Vorpal, so
// every job installs it before any step that runs through the Vorpal shell.
func TestPublicVisibilityUsesHostedRunnerWithVorpalSetupOnEveryTemplate(t *testing.T) {
	for _, tc := range publicVisibilityTemplates() {
		t.Run(tc.template, func(t *testing.T) {
			wf := visibilityRender(t, publicVisibilityConfig(tc.template), tc.workflow)

			for name, job := range wf.Jobs {
				wantRunner := PublicRunner
				if tc.template == TypeScriptServiceName && (name == "build-arm64" || name == "push-arm64") {
					wantRunner = PublicARM64Runner
				}
				if job.RunsOn != wantRunner {
					t.Errorf("job %s runs-on = %q, want %s", name, job.RunsOn, wantRunner)
				}
				assertVorpalSetup(t, name, job, false)
			}
		})
	}
}

// Options add jobs the default render lacks: go-lambda adds a deploy job per
// environment, and go-service adds a push job with an image. Each job runs on
// the runner and installs Vorpal first, and the go-lambda deploy job reads the
// runner from outside its range scope.
func TestPublicVisibilityCoversJobsAddedByOptions(t *testing.T) {
	for _, tc := range []struct {
		name     string
		template string
		params   map[string]any
		wantJobs []string
	}{
		{
			"go-lambda deploy environments",
			"go-lambda",
			map[string]any{
				"lambdas": []any{"api"},
				"deploy": []any{
					map[string]any{"environment": "dev", "region": "us-west-2", "roleArn": "arn:aws:iam::111111111111:role/dev"},
					map[string]any{"environment": "prod", "region": "us-west-2", "roleArn": "arn:aws:iam::111111111111:role/prod", "githubEnvironment": "prod"},
				},
			},
			[]string{"build", "check", "deploy-dev", "deploy-prod"},
		},
		{
			"go-service image push",
			"go-service",
			map[string]any{
				"image": map[string]any{"repository": "demo", "roleArn": "arn:aws:iam::111111111111:role/push"},
			},
			[]string{"build", "check", "push"},
		},
		{
			"go-lambda private modules",
			"go-lambda",
			map[string]any{"lambdas": []any{"api"}, "privateModules": "github.com/ALT-F4-LLC/quirk-service-kit"},
			[]string{"build", "check"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wf := visibilityRender(t, Config{Name: "demo", Template: tc.template, Visibility: VisibilityPublic, Parameters: tc.params}, ".github/workflows/ci.yaml")

			var got []string
			for name, job := range wf.Jobs {
				got = append(got, name)
				if job.RunsOn != PublicRunner {
					t.Errorf("job %s runs-on = %q, want %q", name, job.RunsOn, PublicRunner)
				}
				assertVorpalSetup(t, name, job, false)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.wantJobs) {
				t.Errorf("jobs = %q, want %q", got, tc.wantJobs)
			}
		})
	}
}

// The terraform plan artifact holds cleartext variable and state values, and a
// public repository's artifacts are open to any signed-in GitHub user, so the
// template refuses public. The other templates keep accepting it.
func TestTerraformRejectsPublicVisibility(t *testing.T) {
	_, err := Config{Name: "demo", Template: TerraformName, Visibility: VisibilityPublic}.GetTemplater()
	if err == nil {
		t.Fatal("terraform accepted visibility public")
	}
	for _, want := range []string{"terraform", "public", "cleartext"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	for _, tc := range publicVisibilityTemplates() {
		if _, err := (Config{Name: "demo", Template: tc.template, Visibility: VisibilityPublic}).GetTemplater(); err != nil {
			t.Errorf("%s rejected visibility public: %v", tc.template, err)
		}
	}
}

func TestVisibilityRejectsUnknownValue(t *testing.T) {
	for _, tc := range visibilityTemplates {
		_, err := Config{Name: "demo", Template: tc.template, Visibility: "internal"}.GetTemplater()
		if err == nil {
			t.Errorf("%s accepted visibility internal", tc.template)
		}
	}
}

// The parameter unmarshal promotes embedded Config fields, so a visibility
// under parameters would silently override the top-level key.
func TestVisibilityRejectsParameterSpelling(t *testing.T) {
	for _, key := range []string{"visibility", "Visibility", "VISIBILITY"} {
		cfg := Config{
			Name:       "demo",
			Template:   TerraformName,
			Visibility: VisibilityPrivate,
			Parameters: map[string]any{key: VisibilityPublic},
		}
		if _, err := cfg.GetTemplater(); err == nil {
			t.Errorf("GetTemplater accepted parameters.%s", key)
		}
	}
}

func TestVisibilityLoadsFromYAML(t *testing.T) {
	var cfg Config
	if err := yaml.Unmarshal([]byte("name: demo\ntemplate: go-library\nvisibility: public\n"), &cfg); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if cfg.Visibility != VisibilityPublic {
		t.Errorf("Visibility = %q, want %q", cfg.Visibility, VisibilityPublic)
	}
	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	if got := tpl.(GoLibraryConfig).Runner(); got != PublicRunner {
		t.Errorf("Runner() = %q, want %q", got, PublicRunner)
	}
}

// Terraform's legacy github.runsOn overrides visibility for every job. Setup
// follows the resolved runner and uses Pod Identity for the in-cluster default.
func TestTerraformRunsOnOverridesVisibility(t *testing.T) {
	for _, tc := range []struct {
		name       string
		visibility string
		runsOn     string
		wantRunner string
		wantSetup  bool
		wantCLI    bool
	}{
		{"private hosted runner override", VisibilityPrivate, PublicRunner, PublicRunner, true, false},
		{"private custom self-hosted runner", VisibilityPrivate, "custom-runner", "custom-runner", true, true},
		{"private pinned to altf4llc", VisibilityPrivate, PrivateRunner, PrivateRunner, false, false},
		{"private default", VisibilityPrivate, "", PrivateKubernetesRunner, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := map[string]any{}
			if tc.runsOn != "" {
				params["github"] = map[string]any{"runsOn": tc.runsOn}
			}
			wf := visibilityRender(t, Config{Name: "demo", Template: TerraformName, Visibility: tc.visibility, Parameters: params}, ".github/workflows/terraform.yaml")

			for name, job := range wf.Jobs {
				if job.RunsOn != tc.wantRunner {
					t.Errorf("job %s runs-on = %q, want %q", name, job.RunsOn, tc.wantRunner)
				}
				hasSetup := slices.ContainsFunc(job.Steps, func(s visibilityStep) bool {
					return s.Uses == visibilitySetupAction
				})
				if hasSetup != tc.wantSetup {
					t.Errorf("job %s has setup step = %v, want %v", name, hasSetup, tc.wantSetup)
				}
				if tc.wantSetup {
					if runnerUsesPodIdentity(tc.wantRunner) {
						assertPodIdentityVorpalSetup(t, name, job)
					} else {
						assertVorpalSetup(t, name, job, tc.wantCLI)
					}
				}
			}
		})
	}
}
