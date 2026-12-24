package config

import (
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
	terraformCIWorkflowPath = ".github/workflows/terraform.yaml"
	terraformCIForkGuard    = "github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository"
	terraformCIVorpalShell  = "bash " + vorpalShell + " {0}"
)

type terraformCIWorkflow struct {
	Jobs map[string]terraformCIWorkflowJob `yaml:"jobs"`
}

type terraformCIWorkflowJob struct {
	Env         map[string]string         `yaml:"env"`
	If          string                    `yaml:"if"`
	Permissions map[string]string         `yaml:"permissions"`
	RunsOn      string                    `yaml:"runs-on"`
	Steps       []terraformCIWorkflowStep `yaml:"steps"`
	Environment struct {
		Name string `yaml:"name"`
	} `yaml:"environment"`
}

type terraformCIWorkflowStep struct {
	Name  string            `yaml:"name"`
	Env   map[string]string `yaml:"env"`
	ID    string            `yaml:"id"`
	If    string            `yaml:"if"`
	Run   string            `yaml:"run"`
	Shell string            `yaml:"shell"`
	Uses  string            `yaml:"uses"`
	With  map[string]string `yaml:"with"`
}

func terraformCIParseWorkflow(t *testing.T) terraformCIWorkflow {
	t.Helper()
	src := terraformVorpalReadFile(t, terraformCIWorkflowPath)
	var wf terraformCIWorkflow
	if err := yaml.Unmarshal([]byte(src), &wf); err != nil {
		t.Fatalf("%s does not parse as YAML: %v\n%s", terraformCIWorkflowPath, err, src)
	}
	return wf
}

// terraformCIStepIndex returns the index of the first step in job that uses
// action (an owner/name ref without its version tag), or -1.
func terraformCIStepIndex(job terraformCIWorkflowJob, action string) int {
	return slices.IndexFunc(job.Steps, func(s terraformCIWorkflowStep) bool {
		return strings.HasPrefix(s.Uses, action+"@")
	})
}

var terraformCIRenders = []struct {
	name   string
	render func(t *testing.T)
}{
	{"default", func(t *testing.T) { terraformVorpalRender(t, nil) }},
}

// terraformCINormalizeRun reduces the two run steps whose text is an
// expression or a script to a short name, so a test can compare run lists.
func terraformCINormalizeRun(run string) string {
	switch {
	case strings.HasPrefix(run, "just plan "):
		return "just plan"
	case strings.Contains(run, "terraform show -no-color terraform.tfplan > terraform-plan.txt"):
		return "render plan summary"
	}
	return run
}

func TestTerraformDefaultRunnerIsPrivateKubernetes(t *testing.T) {
	cfg := NewTerraformConfig(Config{Name: "demo"})
	if cfg.GitHub.RunsOn != "" {
		t.Errorf("default github.runsOn = %q, want unset so visibility decides", cfg.GitHub.RunsOn)
	}
	if got := cfg.Runner(); got != PrivateKubernetesRunner {
		t.Errorf("default Runner() = %q, want %q", got, PrivateKubernetesRunner)
	}
}

func TestTerraformWorkflowJobsRunOnPrivateKubernetesRunner(t *testing.T) {
	terraformVorpalRender(t, nil)

	wf := terraformCIParseWorkflow(t)

	if got := slices.Sorted(maps.Keys(wf.Jobs)); !slices.Equal(got, []string{"apply", "check", "plan"}) {
		t.Fatalf("jobs = %q, want [apply check plan]", got)
	}
	for name, job := range wf.Jobs {
		if job.RunsOn != PrivateKubernetesRunner {
			t.Errorf("job %s runs-on = %q, want %q", name, job.RunsOn, PrivateKubernetesRunner)
		}
	}
}

func TestTerraformWorkflowJobsRunOnConfiguredRunner(t *testing.T) {
	terraformVorpalRender(t, map[string]interface{}{
		"github": map[string]interface{}{
			"env":    map[string]interface{}{"TF_VAR_stage": "prod"},
			"runsOn": "custom-runner",
		},
		"schedule": "0 6 * * 1",
	})

	wf := terraformCIParseWorkflow(t)

	if got := slices.Sorted(maps.Keys(wf.Jobs)); !slices.Equal(got, []string{"apply", "check", "plan"}) {
		t.Fatalf("jobs = %q, want [apply check plan]", got)
	}
	for name, job := range wf.Jobs {
		if job.RunsOn != "custom-runner" {
			t.Errorf("job %s runs-on = %q, want %q", name, job.RunsOn, "custom-runner")
		}
	}
	wantEnv := map[string]string{"TF_VAR_stage": "prod"}
	for _, name := range []string{"plan", "apply"} {
		if got := wf.Jobs[name].Env; !maps.Equal(got, wantEnv) {
			t.Errorf("job %s env = %v, want %v", name, got, wantEnv)
		}
	}
	if got, want := wf.Jobs["apply"].If, "${{ ("+terraformCIForkGuard+") && (github.ref == 'refs/heads/main') && (github.event_name == 'schedule' || needs.plan.outputs.current == 'true') }}"; got != want {
		t.Errorf("job apply if =\n  %q\nwant\n  %q", got, want)
	}
}

func TestTerraformWorkflowJobRunnerOverridesRepositoryRunner(t *testing.T) {
	terraformVorpalRender(t, map[string]interface{}{
		"github": map[string]interface{}{
			"runsOn": "altf4llc",
			"jobs": map[string]interface{}{
				"plan": map[string]interface{}{"runsOn": "custom-plan-runner"},
			},
		},
	})

	wf := terraformCIParseWorkflow(t)
	for name, job := range wf.Jobs {
		want := "altf4llc"
		if name == "plan" {
			want = "custom-plan-runner"
			if !slices.ContainsFunc(job.Steps, func(step terraformCIWorkflowStep) bool {
				return step.Uses == setupVorpalAction
			}) {
				t.Errorf("plan job lacks Vorpal setup for its runner override")
			}
		} else if slices.ContainsFunc(job.Steps, func(step terraformCIWorkflowStep) bool {
			return step.Uses == setupVorpalAction
		}) {
			t.Errorf("%s job unexpectedly sets up Vorpal on altf4llc", name)
		}
		if job.RunsOn != want {
			t.Errorf("job %s runs-on = %q, want %q", name, job.RunsOn, want)
		}
	}
}

func TestTerraformWorkflowJobConditionsCarryForkGuard(t *testing.T) {
	terraformVorpalRender(t, nil)

	wf := terraformCIParseWorkflow(t)

	want := map[string]string{
		"check": "${{ " + terraformCIForkGuard + " }}",
		"plan":  "${{ !cancelled() && (" + terraformCIForkGuard + ") && (" + terraformPlanChecksPassed + " || (github.event_name == 'pull_request' && needs.check.result == 'failure')) }}",
		"apply": "${{ (" + terraformCIForkGuard + ") && (github.ref == 'refs/heads/main') && (github.event_name == 'schedule' || needs.plan.outputs.current == 'true') }}",
	}
	for name, cond := range want {
		if got := wf.Jobs[name].If; got != cond {
			t.Errorf("job %s if =\n  %q\nwant\n  %q", name, got, cond)
		}
	}
}

func TestTerraformWorkflowJobPermissionsDoNotWiden(t *testing.T) {
	terraformVorpalRender(t, nil)

	wf := terraformCIParseWorkflow(t)

	readOnly := map[string]string{"contents": "read"}
	assumesRole := map[string]string{"contents": "read", "id-token": "write"}
	// Only the plan job comments on the pull request, so only it may write them.
	commentsOnPR := map[string]string{"contents": "read", "id-token": "write", "pull-requests": "write"}
	want := map[string]map[string]string{
		"check": readOnly,
		"plan":  commentsOnPR,
		"apply": assumesRole,
	}
	for name, perms := range want {
		if got := wf.Jobs[name].Permissions; !maps.Equal(got, perms) {
			t.Errorf("job %s permissions = %v, want %v", name, got, perms)
		}
	}
}

// Credential-cleanup steps run in the runner's default bash and are exempt
// from the Vorpal shell requirement.
func TestTerraformWorkflowRunsJustThroughVorpalShellAfterCheckout(t *testing.T) {
	for _, tc := range terraformCIRenders {
		t.Run(tc.name, func(t *testing.T) {
			tc.render(t)

			wf := terraformCIParseWorkflow(t)

			wantRuns := map[string][]string{
				"check": {"just secret-scan", "just check"},
				"plan":  {"aws sts get-caller-identity", "just init", "just validate", "just plan", "render plan summary"},
				"apply": {"aws sts get-caller-identity", terraformApplyInitRun, "just apply"},
			}
			for name, want := range wantRuns {
				job := wf.Jobs[name]
				checkout := terraformCIStepIndex(job, "actions/checkout")
				if checkout < 0 {
					t.Errorf("job %s has no actions/checkout step: %+v", name, job.Steps)
					continue
				}
				var runs []string
				for i, step := range job.Steps {
					if step.Run == "" {
						continue
					}
					if step.Name == "Install GitHub CLI" {
						continue
					}
					runs = append(runs, terraformCINormalizeRun(step.Run))
					if step.Shell != terraformCIVorpalShell {
						t.Errorf("job %s step %q shell = %q, want %q", name, step.Run, step.Shell, terraformCIVorpalShell)
					}
					if i < checkout {
						t.Errorf("job %s step %q runs before checkout", name, step.Run)
					}
				}
				if !slices.Equal(runs, want) {
					t.Errorf("job %s runs %q, want %q", name, runs, want)
				}
			}
		})
	}
}

// actions/checkout writes the job token into .git/config unless
// persist-credentials is false; on the persistent self-hosted runner that file
// outlives the job.
func TestTerraformWorkflowCheckoutDoesNotPersistToken(t *testing.T) {
	for _, tc := range terraformCIRenders {
		t.Run(tc.name, func(t *testing.T) {
			tc.render(t)

			wf := terraformCIParseWorkflow(t)

			for name, job := range wf.Jobs {
				for _, step := range job.Steps {
					if !strings.HasPrefix(step.Uses, "actions/checkout@") {
						continue
					}
					if got := step.With["persist-credentials"]; got != "false" {
						t.Errorf("job %s %s persist-credentials = %q, want %q", name, step.Uses, got, "false")
					}
				}
			}
		})
	}
}

func TestTerraformWorkflowKeepsCredentialAndArtifactSteps(t *testing.T) {
	terraformVorpalRender(t, nil)

	wf := terraformCIParseWorkflow(t)
	role := NewTerraformConfigRole("demo")

	for name, wantRole := range map[string]string{"plan": role.PlanARN, "apply": role.ApplyARN} {
		job := wf.Jobs[name]
		i := terraformCIStepIndex(job, "aws-actions/configure-aws-credentials")
		if i < 0 {
			t.Errorf("job %s has no configure-aws-credentials step", name)
			continue
		}
		want := map[string]string{
			"audience":       "sts.amazonaws.com",
			"aws-region":     role.Region,
			"role-to-assume": wantRole,
		}
		if got := job.Steps[i].With; !maps.Equal(got, want) {
			t.Errorf("job %s configure-aws-credentials with = %v, want %v", name, got, want)
		}
	}

	artifacts := map[string]string{"plan": "actions/upload-artifact", "apply": "actions/download-artifact"}
	for name, action := range artifacts {
		job := wf.Jobs[name]
		i := terraformCIStepIndex(job, action)
		if i < 0 {
			t.Errorf("job %s has no %s step", name, action)
			continue
		}
		if got := job.Steps[i].With["name"]; got != "tf-plan" {
			t.Errorf("job %s %s name = %q, want %q", name, action, got, "tf-plan")
		}
		if name == "plan" {
			if got := job.Steps[i].With["path"]; got != "terraform.tfplan\n.terraform.lock.hcl\n" {
				t.Errorf("plan %s path = %q, want plan and provider lock", action, got)
			}
		}
	}
}

func TestTerraformWorkflowUsesConfiguredRoleRegion(t *testing.T) {
	terraformVorpalRender(t, map[string]any{
		"role": map[string]any{"region": "eu-west-1"},
	})

	wf := terraformCIParseWorkflow(t)
	for _, name := range []string{"plan", "apply"} {
		i := terraformCIStepIndex(wf.Jobs[name], "aws-actions/configure-aws-credentials")
		if i < 0 {
			t.Errorf("job %s has no configure-aws-credentials step", name)
			continue
		}
		if got := wf.Jobs[name].Steps[i].With["aws-region"]; got != "eu-west-1" {
			t.Errorf("job %s AWS region = %q, want %q", name, got, "eu-west-1")
		}
	}
}

func TestTerraformWorkflowOmitsDeployKey(t *testing.T) {
	terraformVorpalRender(t, nil)

	src := terraformVorpalReadFile(t, terraformCIWorkflowPath)
	for _, unwanted := range []string{"ssh-key-action", ".ssh", "DEPLOY_KEY"} {
		if strings.Contains(src, unwanted) {
			t.Errorf("%s contains %q:\n%s", terraformCIWorkflowPath, unwanted, src)
		}
	}
}

func TestTerraformWorkflowOmitsNixCachixFlake(t *testing.T) {
	terraformVorpalRender(t, nil)

	got := strings.ToLower(terraformVorpalReadFile(t, terraformCIWorkflowPath))
	for _, banned := range []string{"nix", "cachix", "flake"} {
		if strings.Contains(got, banned) {
			t.Errorf("%s contains %q:\n%s", terraformCIWorkflowPath, banned, got)
		}
	}
}

func TestTerraformRendersExecutableVorpalShell(t *testing.T) {
	terraformVorpalRender(t, nil)

	info, err := os.Stat(vorpalShell)
	if err != nil {
		t.Fatalf("%s was not written: %v", vorpalShell, err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Errorf("%s mode = %#o, want %#o", vorpalShell, got, 0o755)
	}

	got := terraformVorpalReadFile(t, vorpalShell)
	for _, want := range []string{"vorpal build --path 'demo-dev'", "bin/activate"} {
		if !strings.Contains(got, want) {
			t.Errorf("%s does not contain %q:\n%s", vorpalShell, want, got)
		}
	}
}

func TestTerraformVorpalShellHonorsBcignore(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".bcignore", []byte(vorpalShell+"\n"), 0o600); err != nil {
		t.Fatalf("write .bcignore: %v", err)
	}

	tpl, err := Config{Name: "demo", Template: TerraformName}.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render with %s ignored: %v", vorpalShell, err)
	}

	if _, err := os.Stat(vorpalShell); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s stat error = %v, want it absent", vorpalShell, err)
	}
}
