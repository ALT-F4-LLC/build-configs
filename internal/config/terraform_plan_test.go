package config

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	terraformPlanChecksPassed = "needs.check.result == 'success'"
	terraformPlanGroup        = "${{ github.event_name == 'pull_request' && format('tf-plan-{0}', github.event.pull_request.number) || 'tf-lock' }}"
	terraformPlanRun          = "just plan ${{ github.event_name == 'pull_request' && '-lock=false' || '' }}"
	terraformApplyInitRun     = `TF_CLI_ARGS_init="${TF_CLI_ARGS_init:-} -lockfile=readonly" just init`
)

type terraformPlanJob struct {
	Env         map[string]string `yaml:"env"`
	Concurrency struct {
		Group            string `yaml:"group"`
		CancelInProgress bool   `yaml:"cancel-in-progress"`
	} `yaml:"concurrency"`
	Steps []terraformPlanStep `yaml:"steps"`
}

type terraformPlanStep struct {
	Env   map[string]string `yaml:"env"`
	ID    string            `yaml:"id"`
	If    string            `yaml:"if"`
	Name  string            `yaml:"name"`
	Run   string            `yaml:"run"`
	Shell string            `yaml:"shell"`
	Uses  string            `yaml:"uses"`
	With  map[string]string `yaml:"with"`
}

func terraformPlanRender(t *testing.T, params map[string]any) map[string]terraformPlanJob {
	t.Helper()
	terraformVorpalRender(t, params)

	var wf struct {
		Jobs map[string]terraformPlanJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(terraformVorpalReadFile(t, terraformCIWorkflowPath)), &wf); err != nil {
		t.Fatalf("workflow does not parse as YAML: %v", err)
	}
	return wf.Jobs
}

func terraformPlanFindStep(job terraformPlanJob, pred func(terraformPlanStep) bool) (int, terraformPlanStep) {
	for i, s := range job.Steps {
		if pred(s) {
			return i, s
		}
	}
	return -1, terraformPlanStep{}
}

// Plans on pull requests take one lock group per pull request, so they never
// queue behind another plan or an apply. Pushes and manual runs, and every
// apply, share tf-lock.
func TestTerraformConcurrencyIsolatesPullRequestPlans(t *testing.T) {
	jobs := terraformPlanRender(t, nil)

	if got := jobs["plan"].Concurrency.Group; got != terraformPlanGroup {
		t.Errorf("plan concurrency group =\n  %q\nwant\n  %q", got, terraformPlanGroup)
	}
	if got := jobs["apply"].Concurrency.Group; got != "tf-lock" {
		t.Errorf("apply concurrency group = %q, want tf-lock", got)
	}
	for name, job := range jobs {
		if job.Concurrency.CancelInProgress {
			t.Errorf("job %s cancels in-progress runs, which could interrupt a state lock", name)
		}
	}
}

func TestTerraformSerializePlansKeepsFailedChecksOutOfStateLock(t *testing.T) {
	jobs := terraformPlanRender(t, map[string]any{
		"github": map[string]any{"serializePlans": true},
	})

	want := "${{ github.event_name == 'pull_request' && needs.check.result == 'failure' && format('tf-plan-{0}', github.event.pull_request.number) || 'tf-lock' }}"
	if got := jobs["plan"].Concurrency.Group; got != want {
		t.Errorf("plan concurrency group =\n  %q\nwant\n  %q", got, want)
	}
	if got := jobs["apply"].Concurrency.Group; got != "tf-lock" {
		t.Errorf("apply concurrency group = %q, want tf-lock", got)
	}
	_, plan := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Run, "just plan")
	})
	if got := plan.Run; got != "just plan" {
		t.Errorf("plan step run = %q, want just plan without disabling the state lock", got)
	}
}

func TestTerraformWorkflowMergesJobEnvAndRendersCustomSteps(t *testing.T) {
	jobs := terraformPlanRender(t, map[string]any{
		"github": map[string]any{
			"env": map[string]any{
				"ARM_CLIENT_ID": "shared-client",
				"ARM_TENANT_ID": "tenant",
			},
			"plan": map[string]any{
				"env": map[string]any{
					"ARM_CLIENT_ID":       "plan-client",
					"DOPPLER_IDENTITY_ID": "plan-doppler",
				},
				"steps": []any{map[string]any{"name": "Doppler login (plan)", "run": "just doppler-login"}},
			},
			"apply": map[string]any{
				"env": map[string]any{
					"ARM_CLIENT_ID":       "apply-client",
					"DOPPLER_IDENTITY_ID": "apply-doppler",
				},
				"steps": []any{map[string]any{"name": "Doppler login (apply)", "run": "just doppler-login"}},
			},
		},
	})

	if got := jobs["plan"].Env["ARM_CLIENT_ID"]; got != "plan-client" {
		t.Errorf("plan ARM_CLIENT_ID = %q, want plan-client", got)
	}
	if got := jobs["apply"].Env["ARM_CLIENT_ID"]; got != "apply-client" {
		t.Errorf("apply ARM_CLIENT_ID = %q, want apply-client", got)
	}
	for _, name := range []string{"plan", "apply"} {
		job := jobs[name]
		if got := job.Env["ARM_TENANT_ID"]; got != "tenant" {
			t.Errorf("%s ARM_TENANT_ID = %q, want shared tenant; env=%#v", name, got, job.Env)
		}
	}

	planStepIndex, planStep := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return s.Name == "Doppler login (plan)"
	})
	planInitIndex, _ := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return s.Run == "just init"
	})
	if planStepIndex < 0 || planInitIndex < 0 || planStepIndex >= planInitIndex || planStep.Run != "just doppler-login" {
		t.Errorf("plan custom step order/run = (%d, %d, %q), want login before init", planStepIndex, planInitIndex, planStep.Run)
	}
	applyStepIndex, applyStep := terraformPlanFindStep(jobs["apply"], func(s terraformPlanStep) bool {
		return s.Name == "Doppler login (apply)"
	})
	applyInitIndex, _ := terraformPlanFindStep(jobs["apply"], func(s terraformPlanStep) bool {
		return s.Run == terraformApplyInitRun
	})
	if applyStepIndex < 0 || applyInitIndex < 0 || applyStepIndex >= applyInitIndex || applyStep.Run != "just doppler-login" {
		t.Errorf("apply custom step order/run = (%d, %d, %q), want login before init", applyStepIndex, applyInitIndex, applyStep.Run)
	}

	workflow := terraformVorpalReadFile(t, terraformCIWorkflowPath)
	if got := strings.Count(workflow, "ARM_CLIENT_ID:"); got != 2 {
		t.Errorf("workflow contains %d ARM_CLIENT_ID keys, want one in each job\n%s", got, workflow)
	}
}

func TestTerraformJobAndStepEnvValuesRoundTripAsSafeStrings(t *testing.T) {
	jobValues := map[string]any{
		"BOOLEAN":   "true",
		"COLON":     "prefix: suffix",
		"HASH":      "prefix # suffix",
		"MULTILINE": "first\nsecond",
	}
	stepValues := map[string]any{
		"STEP_BOOLEAN":   "false",
		"STEP_COLON":     "prefix: suffix",
		"STEP_HASH":      "prefix # suffix",
		"STEP_MULTILINE": "first\nsecond",
	}
	applyValues := map[string]any{
		"APPLY_BOOLEAN":   "false",
		"APPLY_COLON":     "apply: suffix",
		"APPLY_HASH":      "apply # suffix",
		"APPLY_MULTILINE": "apply first\napply second",
	}
	jobs := terraformPlanRender(t, map[string]any{
		"github": map[string]any{
			"env":   map[string]any{"SHARED_NOTE": "shared-note"},
			"plan":  map[string]any{"env": jobValues, "steps": []any{map[string]any{"name": "env check", "run": "true", "env": stepValues}}},
			"apply": map[string]any{"env": applyValues, "steps": []any{map[string]any{"name": "env check", "run": "true", "env": stepValues}}},
		},
	})

	for key, want := range jobValues {
		if got := jobs["plan"].Env[key]; got != want {
			t.Errorf("plan env %s = %q, want %q", key, got, want)
		}
	}
	if got := jobs["plan"].Env["SHARED_NOTE"]; got != "shared-note" {
		t.Errorf("shared overlay env = %q, want original string", got)
	}
	for key, want := range applyValues {
		if got := jobs["apply"].Env[key]; got != want {
			t.Errorf("apply env %s = %q, want %q", key, got, want)
		}
	}
	_, step := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool { return s.Name == "env check" })
	for key, want := range stepValues {
		if got := step.Env[key]; got != want {
			t.Errorf("step env %s = %q, want %q", key, got, want)
		}
	}
	_, step = terraformPlanFindStep(jobs["apply"], func(s terraformPlanStep) bool { return s.Name == "env check" })
	for key, want := range stepValues {
		if got := step.Env[key]; got != want {
			t.Errorf("apply step env %s = %q, want %q", key, got, want)
		}
	}

	workflow := terraformVorpalReadFile(t, terraformCIWorkflowPath)
	for _, want := range []string{
		`COLON: "prefix: suffix"`,
		`HASH: "prefix # suffix"`,
		`MULTILINE: "first\nsecond"`,
		`BOOLEAN: "true"`,
		`STEP_MULTILINE: "first\nsecond"`,
		`APPLY_COLON: "apply: suffix"`,
		`APPLY_MULTILINE: "apply first\napply second"`,
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("workflow does not quote unsafe environment value %s", want)
		}
	}
}

func TestTerraformSharedEnvYAMLQuotingSurvivesUnrelatedJobOverlays(t *testing.T) {
	const sharedValue = "\"" + "$" + "{{ vars.ENTRA_OWNERS }}" + "\""
	const expectedValue = "$" + "{{ vars.ENTRA_OWNERS }}"
	jobs := terraformPlanRender(t, map[string]any{
		"github": map[string]any{
			"env":   map[string]any{"TF_VAR_owners": sharedValue},
			"plan":  map[string]any{"env": map[string]any{"PLAN_ONLY": "plan-value"}},
			"apply": map[string]any{"env": map[string]any{"APPLY_ONLY": "apply-value"}},
		},
	})

	for _, name := range []string{"plan", "apply"} {
		if got := jobs[name].Env["TF_VAR_owners"]; got != expectedValue {
			t.Errorf("%s shared TF_VAR_owners = %q, want %q", name, got, expectedValue)
		}
	}
	workflow := terraformVorpalReadFile(t, terraformCIWorkflowPath)
	expectedRendered := "TF_VAR_owners: \"" + "$" + "{{ vars.ENTRA_OWNERS }}" + "\""
	if got := strings.Count(workflow, expectedRendered); got != 2 {
		t.Errorf("workflow contains %d shared TF_VAR_owners values, want one per job:\n%s", got, workflow)
	}
}

func TestTerraformJustfileAddsCustomChecksAndPrerequisites(t *testing.T) {
	requireTerraformTestCommands(t, "just", "bash")

	terraformVorpalRender(t, map[string]any{
		"justfile": map[string]any{
			"checkRecipes":       []any{"fmt-check", "test"},
			"planPrerequisites":  []any{"require-owners"},
			"applyPrerequisites": []any{"require-owners"},
			"extraRecipes":       "fmt-check:\n    printf 'fmt-check\\n' >> \"$CHECK_LOG\"\n\ntest:\n    bash tests/doppler-login.sh\n\nrequire-owners:\n    test -n \"$TF_VAR_owners\"\n\ndoppler-login:\n    echo login\n",
		},
	})

	justfile := terraformVorpalReadFile(t, "justfile")
	for _, want := range []string{
		"check: fmt-check test",
		"plan *ARGS: require-owners",
		"apply: require-owners",
		"bash tests/doppler-login.sh",
		"require-owners:",
		"doppler-login:",
	} {
		if !strings.Contains(justfile, want) {
			t.Errorf("generated justfile missing %q:\n%s", want, justfile)
		}
	}

	t.Setenv("CHECK_LOG", "check.log")
	if err := os.Mkdir("tests", 0o750); err != nil {
		t.Fatalf("create mocked tests directory: %v", err)
	}
	if err := os.WriteFile("tests/doppler-login.sh", []byte("printf 'test\\n' >> \"$CHECK_LOG\"\n"), 0o600); err != nil {
		t.Fatalf("write mocked helper test: %v", err)
	}
	cmd := exec.Command("just", "check")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("just check failed: %v\n%s", err, output)
	}
	got, err := os.ReadFile("check.log")
	if err != nil {
		t.Fatalf("read mocked check log: %v", err)
	}
	if string(got) != "fmt-check\ntest\n" {
		t.Errorf("check prerequisites ran %q, want fmt-check then test", got)
	}
}

func TestTerraformPlanSkipsStateLockOnPullRequestsOnly(t *testing.T) {
	jobs := terraformPlanRender(t, nil)

	_, plan := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Run, "just plan")
	})
	if plan.Run != terraformPlanRun {
		t.Errorf("plan step run = %q, want %q", plan.Run, terraformPlanRun)
	}
	if plan.Shell != terraformCIVorpalShell {
		t.Errorf("plan step shell = %q, want %q", plan.Shell, terraformCIVorpalShell)
	}
	_, apply := terraformPlanFindStep(jobs["apply"], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Run, "just apply")
	})
	if apply.Run != "just apply" {
		t.Errorf("apply step run = %q, want just apply (the apply always locks)", apply.Run)
	}
}

func TestTerraformJustfilePlanForwardsArguments(t *testing.T) {
	terraformVorpalRender(t, nil)

	got := terraformVorpalReadFile(t, "justfile")
	want := "plan *ARGS:\n    terraform plan -out \"terraform.tfplan\" {{ ARGS }}\n"
	if !strings.Contains(got, want) {
		t.Errorf("justfile lacks the plan recipe\n%s\nin:\n%s", want, got)
	}
}

func TestTerraformPlanArtifactTransfersLockForReadOnlyApply(t *testing.T) {
	jobs := terraformPlanRender(t, nil)

	uploadIndex, upload := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/upload-artifact@") && s.With["name"] == "tf-plan"
	})
	if uploadIndex < 0 {
		t.Fatal("plan job has no tf-plan artifact upload")
	}
	if upload.If != terraformPlanChecksPassed {
		t.Errorf("default plan artifact if = %q, want %q", upload.If, terraformPlanChecksPassed)
	}
	if _, ok := upload.With["retention-days"]; ok {
		t.Errorf("default plan artifact has retention-days %q, want repository default", upload.With["retention-days"])
	}
	for _, file := range []string{"terraform.tfplan", ".terraform.lock.hcl"} {
		if !strings.Contains(upload.With["path"], file) {
			t.Errorf("tf-plan artifact path %q does not include %q", upload.With["path"], file)
		}
	}
	if got := upload.With["include-hidden-files"]; got != "true" {
		t.Errorf("include-hidden-files = %q, want true", got)
	}

	downloadIndex, _ := terraformPlanFindStep(jobs["apply"], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/download-artifact@") && s.With["name"] == "tf-plan"
	})
	initIndex, init := terraformPlanFindStep(jobs["apply"], func(s terraformPlanStep) bool {
		return s.Run == terraformApplyInitRun
	})
	applyIndex, _ := terraformPlanFindStep(jobs["apply"], func(s terraformPlanStep) bool {
		return s.Run == "just apply"
	})
	if downloadIndex < 0 || initIndex < 0 || applyIndex < 0 || downloadIndex >= initIndex || initIndex >= applyIndex {
		t.Fatalf("apply order: download %d, init %d, apply %d; want download < init < apply", downloadIndex, initIndex, applyIndex)
	}
	if init.Shell != terraformCIVorpalShell {
		t.Errorf("apply init shell = %q, want %q", init.Shell, terraformCIVorpalShell)
	}
	if _, ok := init.Env["TF_CLI_ARGS_init"]; ok {
		t.Errorf("apply init step overrides inherited TF_CLI_ARGS_init with %q", init.Env["TF_CLI_ARGS_init"])
	}
	if _, ok := jobs["apply"].Env["TF_CLI_ARGS_init"]; ok {
		t.Errorf("default apply job unexpectedly configures TF_CLI_ARGS_init = %q", jobs["apply"].Env["TF_CLI_ARGS_init"])
	}
	planInitIndex, planInit := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return s.Run == "just init"
	})
	if planInitIndex < 0 {
		t.Fatal("plan job has no init step")
	}
	if _, ok := planInit.Env["TF_CLI_ARGS_init"]; ok {
		t.Errorf("plan init unexpectedly has TF_CLI_ARGS_init = %q", planInit.Env["TF_CLI_ARGS_init"])
	}

	justfile := terraformVorpalReadFile(t, "justfile")
	if !strings.Contains(justfile, "init:\n    terraform init\n") || strings.Contains(justfile, "init-readonly:") {
		t.Errorf("justfile must retain the existing init recipe without adding init-readonly:\n%s", justfile)
	}
}

func TestTerraformPlanArtifactConditionAndRetention(t *testing.T) {
	jobs := terraformPlanRender(t, map[string]any{
		"github": map[string]any{
			"planArtifact": map[string]any{
				"if":            "github.ref == 'refs/heads/main'",
				"retentionDays": 1,
			},
		},
	})

	_, upload := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/upload-artifact@") && s.With["name"] == "tf-plan"
	})
	if upload.Uses == "" {
		t.Fatal("plan job has no tf-plan artifact upload")
	}
	if want := terraformPlanChecksPassed + " && (github.ref == 'refs/heads/main')"; upload.If != want {
		t.Errorf("plan artifact if = %q, want %q", upload.If, want)
	}
	if upload.With["retention-days"] != "1" {
		t.Errorf("plan artifact retention-days = %q, want 1", upload.With["retention-days"])
	}
}

func TestTerraformPlanArtifactRejectsInvalidRetentionDays(t *testing.T) {
	for _, days := range []int{-1, 0, 91} {
		t.Run(strconv.Itoa(days), func(t *testing.T) {
			t.Chdir(t.TempDir())
			cfg := NewTerraformConfig(Config{Name: "demo", Template: TerraformName})
			cfg.GitHub.PlanArtifact.RetentionDays = &days
			err := cfg.Render()
			if err == nil || !strings.Contains(err.Error(), "retentionDays must be between 1 and 90") {
				t.Fatalf("Render error = %v, want invalid retention error", err)
			}
			entries, err := os.ReadDir(".")
			if err != nil {
				t.Fatalf("read render directory: %v", err)
			}
			if len(entries) != 0 {
				t.Errorf("invalid config wrote files: %v", entries)
			}
		})
	}
}

func TestTerraformApplyInitPreservesConfiguredArgs(t *testing.T) {
	configured := "-backend-config='backend config/custom.hcl' -lockfile=write"
	jobs := terraformPlanRender(t, map[string]any{
		"github": map[string]any{
			"env": map[string]any{"TF_CLI_ARGS_init": configured},
		},
	})

	if got := jobs["apply"].Env["TF_CLI_ARGS_init"]; got != configured {
		t.Errorf("apply job TF_CLI_ARGS_init = %q, want %q", got, configured)
	}
	_, init := terraformPlanFindStep(jobs["apply"], func(s terraformPlanStep) bool {
		return s.Run == terraformApplyInitRun
	})
	if init.Run == "" {
		t.Fatal("apply init step does not append readonly to inherited arguments")
	}
	if _, ok := init.Env["TF_CLI_ARGS_init"]; ok {
		t.Errorf("apply init step overrides inherited TF_CLI_ARGS_init with %q", init.Env["TF_CLI_ARGS_init"])
	}
}

// The plan job posts the summary and the full plan on pull requests only, with
// jq (a default tool) rather than gawk, which no development environment has.
func TestTerraformPlanCommentsOnPullRequests(t *testing.T) {
	jobs := terraformPlanRender(t, nil)
	plan := jobs["plan"]

	render, renderStep := terraformPlanFindStep(plan, func(s terraformPlanStep) bool {
		return strings.Contains(s.Run, "terraform show -no-color terraform.tfplan > terraform-plan.txt")
	})
	comment, commentStep := terraformPlanFindStep(plan, func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/github-script@")
	})
	planRun, _ := terraformPlanFindStep(plan, func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Run, "just plan")
	})
	upload, _ := terraformPlanFindStep(plan, func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/upload-artifact@")
	})
	if render < 0 || comment < 0 || planRun < 0 || upload < 0 {
		t.Fatalf("plan job lacks a step: plan %d render %d comment %d upload %d", planRun, render, comment, upload)
	}
	if planRun >= render || render >= comment {
		t.Errorf("plan job order: plan %d, render %d, comment %d, want plan < render < comment", planRun, render, comment)
	}

	if renderStep.If != "github.event_name == 'pull_request' && "+terraformPlanChecksPassed {
		t.Errorf("render step must require a pull request and successful checks, got %q", renderStep.If)
	}
	if commentStep.If != "github.event_name == 'pull_request' && !cancelled()" {
		t.Errorf("comment step must also run on failed pull request runs, got %q", commentStep.If)
	}
	wantOutcome := "${{ steps." + renderStep.ID + ".outcome == 'success' }}"
	if renderStep.ID == "" || commentStep.Env["PLAN_SUMMARY_RENDERED"] != wantOutcome {
		t.Errorf("comment step must use the render outcome, got %q", commentStep.Env["PLAN_SUMMARY_RENDERED"])
	}
	if renderStep.Shell != terraformCIVorpalShell {
		t.Errorf("render step shell = %q, want %q", renderStep.Shell, terraformCIVorpalShell)
	}
	if !strings.Contains(renderStep.Run, "jq -r") {
		t.Errorf("render step does not use jq:\n%s", renderStep.Run)
	}
	if strings.Contains(renderStep.Run, "awk") {
		t.Errorf("render step uses awk, which the development environment lacks:\n%s", renderStep.Run)
	}

	for _, want := range []string{"set -o pipefail", "command -v jq"} {
		if !strings.Contains(renderStep.Run, want) {
			t.Errorf("render step lacks %q:\n%s", want, renderStep.Run)
		}
	}

	script := commentStep.With["script"]
	for _, want := range []string{"<!-- terraform-plan-summary -->", "listComments", "updateComment", "createComment", "paginate", "60000"} {
		if !strings.Contains(script, want) {
			t.Errorf("comment script lacks %q:\n%s", want, script)
		}
	}
	if hasEmoji := regexp.MustCompile(`[\x{1F300}-\x{1FAFF}\x{2600}-\x{27BF}]`); hasEmoji.MatchString(renderStep.Run + script) {
		t.Error("plan comment contains emoji")
	}
}

func TestTerraformPlanFailedChecksOnlyAllowComment(t *testing.T) {
	jobs := terraformPlanRender(t, map[string]any{
		"github": map[string]any{
			"runsOn":         "ubuntu-latest",
			"appToken":       true,
			"privateModules": []string{"private-module"},
			"plan": map[string]any{
				"steps": []map[string]string{{"name": "Plan setup", "run": "just prepare"}},
			},
			"planArtifact": map[string]any{"if": "${{ always() || github.ref == 'refs/heads/main' }}"},
		},
	})
	for _, step := range jobs["plan"].Steps {
		switch {
		case strings.HasPrefix(step.Uses, "actions/github-script@"):
			if step.If != "github.event_name == 'pull_request' && !cancelled()" {
				t.Errorf("comment step will not run on a failed check: %q", step.If)
			}
		case strings.HasPrefix(step.Uses, "actions/upload-artifact@"):
			want := terraformPlanChecksPassed + " && (always() || github.ref == 'refs/heads/main')"
			if step.If != want {
				t.Errorf("artifact step if = %q, want %q", step.If, want)
			}
		case step.ID == "render-plan-summary":
			if step.If != "github.event_name == 'pull_request' && "+terraformPlanChecksPassed {
				t.Errorf("render step will not skip on failed checks: %q", step.If)
			}
		default:
			if step.If != terraformPlanChecksPassed {
				t.Errorf("step %q / %q / %.60q will not skip on failed checks: %q", step.Name, step.Uses, step.Run, step.If)
			}
		}
	}
}

func TestTerraformPlanCommentMatcherBehavior(t *testing.T) {
	matcher := terraformPlanCommentMatcherJS(t)
	program := matcher + `
const comments = JSON.parse(require("fs").readFileSync(0, "utf8"));
const existing = findExistingPlanComment(comments);
process.stdout.write(existing ? existing.id : "none");
`
	comment := func(id, login, body string) map[string]any {
		return map[string]any{
			"id":   id,
			"user": map[string]any{"type": "Bot", "login": login},
			"body": body,
		}
	}
	cases := []struct {
		name     string
		comments []map[string]any
		want     string
	}{
		{
			name: "marked comment takes priority",
			comments: []map[string]any{
				comment("legacy", "github-actions[bot]", "## 📋 Terraform Plan Summary\n\nold plan"),
				comment("marked", "github-actions[bot]", "<!-- terraform-plan-summary -->\n## Terraform Plan Summary"),
			},
			want: "marked",
		},
		{
			name: "legacy GitHub Actions heading is matched",
			comments: []map[string]any{
				comment("legacy", "github-actions[bot]", "## 📋 Terraform Plan Summary\n\nold plan"),
			},
			want: "legacy",
		},
		{
			name: "unrelated bot quoting the title is ignored",
			comments: []map[string]any{
				comment("other", "other-bot[bot]", "This bot quoted ## 📋 Terraform Plan Summary"),
			},
			want: "none",
		},
		{
			name: "GitHub Actions bot quoting the title is ignored",
			comments: []map[string]any{
				comment("quote", "github-actions[bot]", "This comment quotes ## 📋 Terraform Plan Summary"),
			},
			want: "none",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input, err := json.Marshal(tc.comments)
			if err != nil {
				t.Fatalf("marshal comments: %v", err)
			}
			cmd := exec.Command("bun", "-e", program) //nolint:gosec // evaluates the matcher rendered by this test
			cmd.Stdin = bytes.NewReader(input)
			got, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("evaluate rendered matcher: %v\n%s", err, got)
			}
			if string(got) != tc.want {
				t.Errorf("matched comment = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTerraformPlanCommentRunStatus(t *testing.T) {
	jobs := terraformPlanRender(t, nil)
	_, step := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/github-script@")
	})
	program := `
const input = JSON.parse(require('fs').readFileSync(0, 'utf8'));
const context = {
  repo: {owner: 'example', repo: 'infra'},
  issue: {number: 42},
  payload: {pull_request: {head: {sha: input.head}}},
  serverUrl: 'https://github.com',
  runId: 1000,
};
let result = null;
const github = {
  paginate: async () => input.existing
    ? [{id: 43, body: input.existing, user: {type: 'Bot', login: 'github-actions[bot]'}}]
    : [],
  rest: {
    pulls: {get: async () => ({data: {head: {sha: input.liveHead}}})},
    issues: {
      listComments: () => {},
      createComment: async ({issue_number, body}) => { result = {id: issue_number, body}; },
      updateComment: async ({comment_id, body}) => { result = {id: comment_id, body}; },
    },
  },
};
await (async () => {
` + step.With["script"] + `
})();
process.stdout.write(JSON.stringify(result));
`
	const head = "0123456789abcdef0123456789abcdef01234567"
	const old = "<!-- terraform-plan-summary -->\n## Terraform Plan Summary\n\nNo changes."
	const versioned = "<!-- terraform-plan-summary -->\n<!-- terraform-plan-run: "
	for _, tc := range []struct {
		name, existing, liveHead, wantStatus, run, attempt string
		rendered, oversized                                bool
		wantID                                             int
	}{
		{name: "first success", rendered: true, run: "10", attempt: "1", wantStatus: "No changes.", wantID: 42},
		{name: "failed run replaces plan", existing: old, run: "11", attempt: "1", wantStatus: "**Stale plan.**", wantID: 43},
		{name: "first run fails", run: "10", attempt: "1", wantStatus: "**No current plan.**", wantID: 42},
		{name: "rerun recovers stale comment", existing: versioned + "11/1 -->\n**Stale plan.**", rendered: true, run: "11", attempt: "2", wantStatus: "No changes.", wantID: 43},
		{name: "older run cannot replace later comment", existing: versioned + "11/1 -->\n", run: "10", attempt: "2"},
		{name: "earlier attempt cannot replace later comment", existing: versioned + "11/2 -->\n", run: "11", attempt: "1"},
		{name: "obsolete head cannot replace legacy comment", existing: old, liveHead: strings.Repeat("f", 40), run: "11", attempt: "1"},
		{name: "preserves header when truncating large plan", rendered: true, oversized: true, run: "12", attempt: "1", wantStatus: "plan truncated", wantID: 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			liveHead := tc.liveHead
			if liveHead == "" {
				liveHead = head
			}
			input, err := json.Marshal(map[string]string{"head": head, "liveHead": liveHead, "existing": tc.existing})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bun", "-e", program) //nolint:gosec // evaluates the rendered comment script with mocked GitHub
			cmd.Dir = t.TempDir()
			cmd.Stdin = bytes.NewReader(input)
			cmd.Env = append(cmd.Environ(), "PLAN_SUMMARY_RENDERED="+strconv.FormatBool(tc.rendered), "GITHUB_RUN_NUMBER="+tc.run, "GITHUB_RUN_ATTEMPT="+tc.attempt)
			if tc.rendered {
				summary, plan := "No resource changes.", "No changes."
				if tc.oversized {
					summary, plan = strings.Repeat("s", 30000), strings.Repeat("p", 70000)
				}
				if err := os.WriteFile(cmd.Dir+"/plan-summary.md", []byte(summary), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cmd.Dir+"/terraform-plan.txt", []byte(plan), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("evaluate rendered comment: %v\n%s", err, got)
			}
			var result struct {
				ID   int    `json:"id"`
				Body string `json:"body"`
			}
			if err := json.Unmarshal(got, &result); err != nil {
				t.Fatalf("parse comment result: %v\n%s", err, got)
			}
			if result.ID != tc.wantID {
				t.Fatalf("comment target = %d, want %d", result.ID, tc.wantID)
			}
			if tc.wantID == 0 {
				return
			}
			for _, want := range []string{versioned + tc.run + "/" + tc.attempt + " -->", head, "https://github.com/example/infra/actions/runs/1000/attempts/" + tc.attempt, tc.wantStatus} {
				if !strings.Contains(result.Body, want) {
					t.Errorf("comment lacks %q", want)
				}
			}
			if !tc.rendered && (strings.Contains(result.Body, "No changes.") || strings.Contains(result.Body, "Full plan output")) {
				t.Error("failed run includes stale plan output")
			}
			if length := utf8.RuneCountInString(result.Body); length > 60000 {
				t.Errorf("comment body length = %d characters, want at most 60000", length)
			}
		})
	}
}

func terraformPlanCommentMatcherJS(t *testing.T) string {
	t.Helper()
	jobs := terraformPlanRender(t, nil)
	_, comment := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/github-script@")
	})
	script := comment.With["script"]
	startMarker := "const findExistingPlanComment = (comments) =>"
	start := strings.Index(script, startMarker)
	if start < 0 {
		t.Fatalf("comment script lacks matcher:\n%s", script)
	}
	endMarker := "\nconst existing = findExistingPlanComment(comments);"
	end := strings.Index(script[start:], endMarker)
	if end < 0 {
		t.Fatalf("comment script lacks matcher call:\n%s", script)
	}
	return script[start : start+end]
}

func TestTerraformPlanSummaryReportsAddressMoves(t *testing.T) {
	cases := []struct {
		name            string
		address         string
		previousAddress string
		actions         []string
		want            string
	}{
		{
			name:            "address-only move",
			address:         "module.new.aws_s3_bucket.example",
			previousAddress: "aws_s3_bucket.example",
			actions:         []string{"no-op"},
			want: strings.Join([]string{
				"| Action | Resource |",
				"| --- | --- |",
				"| Move | `aws_s3_bucket.example` → `module.new.aws_s3_bucket.example` |",
				"",
				"- Create: 0",
				"- Update: 0",
				"- Replace: 0",
				"- Destroy: 0",
				"- Move: 1",
			}, "\n"),
		},
		{
			name:            "move with an update",
			address:         "module.new.aws_s3_bucket.example",
			previousAddress: "aws_s3_bucket.example",
			actions:         []string{"update"},
			want: strings.Join([]string{
				"| Action | Resource |",
				"| --- | --- |",
				"| Update | `aws_s3_bucket.example` → `module.new.aws_s3_bucket.example` |",
				"",
				"- Create: 0",
				"- Update: 1",
				"- Replace: 0",
				"- Destroy: 0",
				"- Move: 0",
			}, "\n"),
		},
		{
			name:    "no-op without address change remains empty",
			address: "aws_s3_bucket.example",
			actions: []string{"no-op"},
			want:    "No resource changes.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			change := map[string]any{
				"address": tc.address,
				"change":  map[string]any{"actions": tc.actions},
			}
			if tc.previousAddress != "" {
				change["previous_address"] = tc.previousAddress
			}
			plan, err := json.Marshal(map[string]any{"resource_changes": []any{change}})
			if err != nil {
				t.Fatalf("marshal plan: %v", err)
			}
			cmd := exec.Command("jq", "-r", terraformPlanSummaryJQ(t)) //nolint:gosec // evaluates the jq program rendered by this test
			cmd.Stdin = bytes.NewReader(plan)
			got, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("evaluate rendered plan summary: %v\n%s", err, got)
			}
			if strings.TrimSuffix(string(got), "\n") != tc.want {
				t.Errorf("summary =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

func terraformPlanSummaryJQ(t *testing.T) string {
	t.Helper()
	jobs := terraformPlanRender(t, nil)
	_, render := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return strings.Contains(s.Run, "terraform show -no-color terraform.tfplan > terraform-plan.txt")
	})
	startMarker := "terraform show -json terraform.tfplan | jq -r '"
	start := strings.Index(render.Run, startMarker)
	if start < 0 {
		t.Fatalf("render step lacks jq summary program:\n%s", render.Run)
	}
	start += len(startMarker)
	end := strings.Index(render.Run[start:], "'")
	if end < 0 {
		t.Fatalf("jq summary program has no closing quote:\n%s", render.Run)
	}
	return render.Run[start : start+end]
}

// pull-requests: write belongs to the plan job alone.
func TestTerraformApplyCannotWritePullRequests(t *testing.T) {
	terraformVorpalRender(t, nil)

	var wf struct {
		Jobs map[string]struct {
			Permissions map[string]string `yaml:"permissions"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(terraformVorpalReadFile(t, terraformCIWorkflowPath)), &wf); err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, name := range []string{"check", "apply"} {
		if got := wf.Jobs[name].Permissions["pull-requests"]; got != "" {
			t.Errorf("job %s pull-requests permission = %q, want none", name, got)
		}
	}
}

func TestTerraformAppTokenIsOffByDefault(t *testing.T) {
	jobs := terraformPlanRender(t, nil)

	src := terraformVorpalReadFile(t, terraformCIWorkflowPath)
	for _, unwanted := range []string{"create-github-app-token", "ALTF4LLC_GITHUB_APP", "GITHUB_TOKEN"} {
		if strings.Contains(src, unwanted) {
			t.Errorf("default workflow contains %q", unwanted)
		}
	}
	if len(jobs) != 3 {
		t.Errorf("jobs = %d, want 3", len(jobs))
	}
}

// The token step runs in the plan and apply jobs, after the role is assumed
// and before checkout. Only the apply step receives the token: a plan runs the
// pull request's own code, so it never sees an owner-wide token.
func TestTerraformAppTokenStepInPlanAndApply(t *testing.T) {
	jobs := terraformPlanRender(t, map[string]any{"github": map[string]any{"appToken": true}})

	for _, name := range []string{"plan", "apply"} {
		job := jobs[name]
		token, step := terraformPlanFindStep(job, func(s terraformPlanStep) bool {
			return strings.HasPrefix(s.Uses, "actions/create-github-app-token@")
		})
		if token < 0 {
			t.Errorf("job %s has no create-github-app-token step", name)
			continue
		}
		if step.ID != "generate-token" {
			t.Errorf("job %s token step id = %q, want generate-token", name, step.ID)
		}
		want := map[string]string{
			"client-id":   "${{ vars.ALTF4LLC_GITHUB_APP_CLIENT_ID }}",
			"owner":       "${{ github.repository_owner }}",
			"private-key": "${{ secrets.ALTF4LLC_GITHUB_APP_PRIVATE_KEY }}",
		}
		for k, v := range want {
			if step.With[k] != v {
				t.Errorf("job %s token step with.%s = %q, want %q", name, k, step.With[k], v)
			}
		}
		role, _ := terraformPlanFindStep(job, func(s terraformPlanStep) bool {
			return strings.HasPrefix(s.Uses, "aws-actions/configure-aws-credentials@")
		})
		checkout, _ := terraformPlanFindStep(job, func(s terraformPlanStep) bool {
			return strings.HasPrefix(s.Uses, "actions/checkout@")
		})
		if role >= token || token >= checkout {
			t.Errorf("job %s order: role %d, token %d, checkout %d, want role < token < checkout", name, role, token, checkout)
		}
	}

	_, apply := terraformPlanFindStep(jobs["apply"], func(s terraformPlanStep) bool { return s.Run == "just apply" })
	if got := apply.Env["GITHUB_TOKEN"]; got != "${{ steps.generate-token.outputs.token }}" {
		t.Errorf("apply step GITHUB_TOKEN = %q, want the generated token", got)
	}
	for i, step := range jobs["plan"].Steps {
		if _, ok := step.Env["GITHUB_TOKEN"]; ok {
			t.Errorf("plan step %d (%q) receives GITHUB_TOKEN", i, step.Run)
		}
	}
}
