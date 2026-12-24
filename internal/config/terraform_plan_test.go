package config

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

const (
	terraformPlanAllowed      = "needs.check.result == 'success' && (github.ref != 'refs/heads/main' || github.event_name == 'schedule' || steps.before-plan.outputs.result == 'true')"
	terraformPlanChecksPassed = "needs.check.result == 'success'"
	terraformPRPlanGroup      = "github.event_name == 'pull_request' && format('tf-plan-{0}', github.event.pull_request.number)"
	terraformDispatchGroup    = "github.event_name == 'workflow_dispatch' && github.ref != 'refs/heads/main' && format('tf-dispatch-{0}', github.ref)"
	terraformPlanGroup        = "${{ " + terraformPRPlanGroup + " || " + terraformDispatchGroup + " || 'tf-lock' }}"
	terraformLockFreePlan     = "(github.event_name == 'pull_request' || (github.event_name == 'workflow_dispatch' && github.ref != 'refs/heads/main'))"
	terraformPlanRun          = "just plan ${{ " + terraformLockFreePlan + " && '-lock=false' || '' }}"
	terraformPlanQueue        = "${{ " + terraformLockFreePlan + " && 'single' || 'max' }}"
	terraformApplyInitRun     = `TF_CLI_ARGS_init="${TF_CLI_ARGS_init:-} -lockfile=readonly" just init`
)

type terraformPlanConcurrency struct {
	Group            string `yaml:"group"`
	CancelInProgress bool   `yaml:"cancel-in-progress"`
	Queue            string `yaml:"queue"`
}

type terraformPlanWorkflow struct {
	Concurrency terraformPlanConcurrency    `yaml:"concurrency"`
	Jobs        map[string]terraformPlanJob `yaml:"jobs"`
}

type terraformPlanJob struct {
	Env         map[string]string        `yaml:"env"`
	If          string                   `yaml:"if"`
	Needs       yaml.Node                `yaml:"needs"`
	Outputs     map[string]string        `yaml:"outputs"`
	Permissions map[string]string        `yaml:"permissions"`
	RunsOn      string                   `yaml:"runs-on"`
	Concurrency terraformPlanConcurrency `yaml:"concurrency"`
	Steps       []terraformPlanStep      `yaml:"steps"`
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
	return terraformPlanRenderWorkflow(t, params).Jobs
}

func terraformPlanRenderWorkflow(t *testing.T, params map[string]any) terraformPlanWorkflow {
	t.Helper()
	terraformVorpalRender(t, params)

	var wf terraformPlanWorkflow
	if err := yaml.Unmarshal([]byte(terraformVorpalReadFile(t, terraformCIWorkflowPath)), &wf); err != nil {
		t.Fatalf("workflow does not parse as YAML: %v", err)
	}
	return wf
}

func terraformPlanFindStep(job terraformPlanJob, pred func(terraformPlanStep) bool) (int, terraformPlanStep) {
	for i, s := range job.Steps {
		if pred(s) {
			return i, s
		}
	}
	return -1, terraformPlanStep{}
}

func TestTerraformWorkflowQueuesMainThroughApply(t *testing.T) {
	const mainRef = "github.ref == 'refs/heads/main'"
	const production = "${{ " + mainRef + " && 'tf-production'"
	const queue = "${{ " + mainRef + " && 'max' || 'single' }}"
	const perRun = " || format('tf-run-{0}', github.run_id) }}"
	for _, tc := range []struct {
		name       string
		serialized bool
		group      string
	}{
		{"default", false, production + perRun},
		{"serialized", true, production + " || " + terraformPRPlanGroup + " || " + terraformDispatchGroup + perRun},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wf := terraformPlanRenderWorkflow(t, map[string]any{"github": map[string]any{"serializePlans": tc.serialized}})
			if want := (terraformPlanConcurrency{Group: tc.group, Queue: queue}); wf.Concurrency != want {
				t.Errorf("workflow concurrency = %+v, want %+v", wf.Concurrency, want)
			}
			if got := wf.Jobs["apply"].Needs.Value; got != "plan" {
				t.Errorf("apply needs %q, want plan", got)
			}
		})
	}
}

func TestTerraformSerializePlansKeepsFailedChecksOutOfStateLock(t *testing.T) {
	jobs := terraformPlanRender(t, map[string]any{
		"github": map[string]any{
			"serializePlans": true,
			"jobs":           map[string]any{"plan": map[string]any{"runsOn": "custom-plan-runner"}},
			"planArtifact":   map[string]any{"if": "${{ github.ref == 'refs/heads/main' }}"},
		},
	})

	planJob := jobs["plan"]
	if want := "${{ !cancelled() && (" + terraformCIForkGuard + ") && " + terraformPlanChecksPassed + " }}"; planJob.If != want {
		t.Errorf("serialized plan must only run after passing checks: got %q, want %q", planJob.If, want)
	}
	planArtifact, deploy := terraformPlanFindStep(planJob, func(s terraformPlanStep) bool {
		return s.With["name"] == "tf-plan"
	})
	if want := terraformPlanAllowed + " && (github.ref == 'refs/heads/main')"; deploy.If != want {
		t.Errorf("deployment artifact condition = %q, want %q", deploy.If, want)
	}
	summaryArtifact, upload := terraformPlanFindStep(planJob, func(s terraformPlanStep) bool {
		return s.ID == "upload-comment-summary"
	})
	if planArtifact < 0 || summaryArtifact <= planArtifact ||
		upload.With["path"] != "plan-summary.md\nterraform-plan.txt\n" ||
		upload.If != "${{ !cancelled() && steps.render-plan-summary.outcome == 'success' }}" {
		t.Errorf("comment handoff must follow the deployment artifact and carry only successfully rendered text: %+v", upload)
	}
	if i, _ := terraformPlanFindStep(planJob, func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/github-script@") && s.ID != "before-plan" && s.ID != "after-plan"
	}); i >= 0 {
		t.Error("serialized plan still writes comments under tf-lock")
	}
}

func TestTerraformSerializedPlanCommentPublisher(t *testing.T) {
	jobs := terraformPlanRender(t, map[string]any{
		"github": map[string]any{
			"serializePlans": true,
			"jobs":           map[string]any{"plan": map[string]any{"runsOn": "custom-plan-runner"}},
		},
	})
	plan, comment := jobs["plan"], jobs["plan-comment"]
	const commentGroup = "${{ format('tf-plan-comment-{0}', github.event.pull_request.number) }}"
	if comment.Concurrency.Group != commentGroup || comment.Concurrency.CancelInProgress || comment.Concurrency.Queue != "max" {
		t.Errorf("comment job must queue all writers for one PR: %+v", comment.Concurrency)
	}
	wantIf := "${{ !cancelled() && github.event_name == 'pull_request' && " +
		"github.event.pull_request.head.repo.full_name == github.repository && " +
		"(needs.check.result == 'failure' || needs.plan.result == 'success' || needs.plan.result == 'failure') }}"
	var needs []string
	if err := comment.Needs.Decode(&needs); err != nil {
		t.Fatalf("decode comment job dependencies: %v", err)
	}
	if comment.If != wantIf || !slices.Equal(needs, []string{"check", "plan"}) {
		t.Errorf("comment job must handle same-repo PR plans and failed checks: if=%q needs=%v", comment.If, needs)
	}
	if comment.RunsOn != "custom-plan-runner" || !maps.Equal(comment.Permissions, map[string]string{"pull-requests": "write"}) {
		t.Errorf("comment job must inherit the plan runner and only have PR-write permission: runner=%q permissions=%v", comment.RunsOn, comment.Permissions)
	}
	if !maps.Equal(plan.Permissions, map[string]string{"contents": "read", "id-token": "write"}) {
		t.Errorf("plan permissions = %v, want only the existing checkout and role-assumption permissions", plan.Permissions)
	}
	if !maps.Equal(plan.Outputs, map[string]string{
		"current":             "${{ steps.after-plan.outputs.result }}",
		"summary-artifact-id": "${{ steps.upload-comment-summary.outputs.artifact-id }}",
		"summary-rendered":    "${{ steps.render-plan-summary.outcome == 'success' }}",
		"summary-attempt":     "${{ github.run_attempt }}",
	}) {
		t.Errorf("plan outputs do not identify the rendered result: %v", plan.Outputs)
	}
	if len(comment.Steps) != 2 {
		t.Fatalf("comment job steps = %d, want only download and publish", len(comment.Steps))
	}
	download, publish := comment.Steps[0], comment.Steps[1]
	if !strings.HasPrefix(download.Uses, "actions/download-artifact@") ||
		download.If != "needs.plan.outputs.summary-artifact-id != ''" ||
		download.With["artifact-ids"] != "${{ needs.plan.outputs.summary-artifact-id }}" ||
		download.With["github-token"] != "" || download.With["run-id"] != "" {
		t.Errorf("plan comment must download the exact same-run artifact with the runtime token: %+v", download)
	}
	if !strings.HasPrefix(publish.Uses, "actions/github-script@") ||
		publish.If != "github.event_name == 'pull_request' && !cancelled()" ||
		!maps.Equal(publish.Env, map[string]string{
			"PLAN_SUMMARY_RENDERED":    "${{ steps.download-comment-summary.outcome == 'success' }}",
			"PLAN_SUMMARY_UNAVAILABLE": "${{ needs.plan.outputs.summary-rendered == 'true' && steps.download-comment-summary.outcome != 'success' }}",
			"PLAN_SUMMARY_ATTEMPT":     "${{ needs.plan.outputs.summary-attempt }}",
			"PLAN_SUMMARY_DIR":         "${{ steps.download-comment-summary.outputs.download-path }}",
		}) {
		t.Errorf("publisher must handle download failures and retain the producing attempt: if=%q env=%v", publish.If, publish.Env)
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

func TestTerraformPostPlanSteps(t *testing.T) {
	for _, serializePlans := range []bool{false, true} {
		t.Run("serializePlans="+strconv.FormatBool(serializePlans), func(t *testing.T) {
			jobs := terraformPlanRender(t, map[string]any{
				"github": map[string]any{
					"serializePlans": serializePlans,
					"postPlanSteps": []map[string]any{
						{"name": "Guard: no destroys", "run": "just no-destroy"},
						{
							"name": "Inspect saved plan",
							"run":  "just inspect-plan",
							"env":  map[string]string{"PLAN_FILE": "terraform.tfplan"},
						},
					},
				},
			})

			planCommand := terraformPlanRun
			if serializePlans {
				planCommand = "just plan"
			}
			plan := jobs["plan"]
			planIndex, _ := terraformPlanFindStep(plan, func(s terraformPlanStep) bool { return s.Run == planCommand })
			summaryIndex, _ := terraformPlanFindStep(plan, func(s terraformPlanStep) bool { return s.ID == "render-plan-summary" })
			if planIndex < 0 || summaryIndex != planIndex+3 {
				t.Fatalf("plan and summary positions = (%d, %d), want two steps between them", planIndex, summaryIndex)
			}
			steps := plan.Steps[planIndex+1 : summaryIndex]
			for _, step := range steps {
				if step.If != terraformPlanAllowed || step.Shell != "bash .github/vorpal-shell.sh {0}" {
					t.Errorf("post-plan step %q must require successful checks and use the Vorpal shell: %+v", step.Name, step)
				}
			}
			if steps[0].Name != "Guard: no destroys" || steps[0].Run != "just no-destroy" {
				t.Errorf("first post-plan step = %+v, want the destroy guard", steps[0])
			}
			if steps[1].Name != "Inspect saved plan" || steps[1].Run != "just inspect-plan" || steps[1].Env["PLAN_FILE"] != "terraform.tfplan" {
				t.Errorf("second post-plan step = %+v, want the inspector and its environment", steps[1])
			}
			artifactIndex, _ := terraformPlanFindStep(plan, func(s terraformPlanStep) bool { return s.With["name"] == "tf-plan" })
			if artifactIndex <= summaryIndex {
				t.Errorf("plan artifact position = %d, want after the post-plan steps and summary", artifactIndex)
			}
			for _, step := range jobs["apply"].Steps {
				if step.Run == "just no-destroy" || step.Run == "just inspect-plan" {
					t.Errorf("apply job includes post-plan step %q", step.Name)
				}
			}
		})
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

func TestTerraformStateLockStaysInTFLockQueue(t *testing.T) {
	stateCommand := regexp.MustCompile(`(?m)^[\t ]*(just|terraform) (plan|apply)\b`)
	for _, tc := range []struct {
		name       string
		serialized bool
	}{
		{"default", false},
		{"serialized", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jobs := terraformPlanRender(t, map[string]any{"github": map[string]any{"serializePlans": tc.serialized}})
			checked := map[string]bool{}
			for name, job := range jobs {
				for _, step := range job.Steps {
					if !stateCommand.MatchString(step.Run) {
						continue
					}
					want := terraformPlanConcurrency{Group: "tf-lock", Queue: "max"}
					if !tc.serialized && name == "plan" {
						// Lock-free plans bypass tf-lock and keep a single pending slot.
						want.Group = terraformPlanGroup
						want.Queue = terraformPlanQueue
						if step.Run != terraformPlanRun {
							t.Errorf("default plan command = %q, want %q", step.Run, terraformPlanRun)
						}
					}
					if job.Concurrency != want {
						t.Errorf("job %s runs %q with concurrency %+v, want %+v", name, step.Run, job.Concurrency, want)
					}
					checked[name] = true
				}
			}
			if !checked["plan"] || !checked["apply"] {
				t.Fatalf("expected to check the plan and apply commands, checked %v", checked)
			}
			_, plan := terraformPlanFindStep(jobs["plan"], func(step terraformPlanStep) bool {
				return stateCommand.MatchString(step.Run)
			})
			if plan.Shell != terraformCIVorpalShell {
				t.Errorf("plan step shell = %q, want %q", plan.Shell, terraformCIVorpalShell)
			}
			if tc.serialized && plan.Run != "just plan" {
				t.Errorf("serialized plan command = %q, want just plan", plan.Run)
			}
			_, apply := terraformPlanFindStep(jobs["apply"], func(step terraformPlanStep) bool {
				return stateCommand.MatchString(step.Run)
			})
			if apply.Run != "just apply" {
				t.Errorf("apply command = %q, want just apply", apply.Run)
			}
		})
	}
}

func TestTerraformScheduledPlanOnly(t *testing.T) {
	const schedule = "17 6 1 * *"
	const driftFlag = " ${{ github.event_name == 'schedule' && '-detailed-exitcode' || '' }}"
	for _, tc := range []struct {
		name           string
		serializePlans bool
		wantPlan       string
		wantGroup      string
	}{
		{"separate PR plans", false, terraformPlanRun + driftFlag, terraformPlanGroup},
		{"serialized plans", true, "just plan" + driftFlag, "tf-lock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jobs := terraformPlanRender(t, map[string]any{
				"schedule":         schedule,
				"schedulePlanOnly": true,
				"github":           map[string]any{"serializePlans": tc.serializePlans},
			})

			workflow := terraformVorpalReadFile(t, terraformCIWorkflowPath)
			if !strings.Contains(workflow, "  schedule:\n    - cron: \""+schedule+"\"\n  workflow_dispatch:\n") {
				t.Error("expected the configured schedule and the existing manual dispatch trigger")
			}
			_, plan := terraformPlanFindStep(jobs["plan"], func(step terraformPlanStep) bool {
				return strings.HasPrefix(step.Run, "just plan")
			})
			if plan.Run != tc.wantPlan {
				t.Errorf("plan command = %q, want %q", plan.Run, tc.wantPlan)
			}
			if plan.If != terraformPlanAllowed || plan.Shell != terraformCIVorpalShell {
				t.Errorf("plan must keep the check condition and Vorpal shell: %+v", plan)
			}
			if got := jobs["plan"].Concurrency.Group; got != tc.wantGroup {
				t.Errorf("plan concurrency group = %q, want %q", got, tc.wantGroup)
			}
			wantApply := "${{ (" + terraformCIForkGuard + ") && (github.ref == 'refs/heads/main') && github.event_name != 'schedule' && needs.plan.outputs.current == 'true' }}"
			if got := jobs["apply"].If; got != wantApply {
				t.Errorf("apply condition = %q, want %q", got, wantApply)
			}
		})
	}
}

func TestTerraformDetailedPlanExitCodes(t *testing.T) {
	just, err := exec.LookPath("just")
	if err != nil {
		t.Skip("just is not installed")
	}
	terraformVorpalRender(t, map[string]any{"schedulePlanOnly": true, "schedule": "17 6 1 * *"})
	bin := t.TempDir()
	fakeTerraform := `#!/bin/sh
test "$#" -eq 4 && test "$1" = plan && test "$2" = -out &&
  test "$3" = terraform.tfplan && test "$4" = -detailed-exitcode || exit 99
exit "$MOCK_TERRAFORM_EXIT"
`
	if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte(fakeTerraform), 0o700); err != nil { //nolint:gosec // the test-local Terraform stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, code := range []int{0, 1, 2} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			t.Setenv("MOCK_TERRAFORM_EXIT", strconv.Itoa(code))
			cmd := exec.Command(just, "plan", "-detailed-exitcode")
			output, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
				t.Fatalf("want exit code %d, got %v\n%s", code, err, output)
			}
		})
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
	if upload.If != terraformPlanAllowed {
		t.Errorf("default plan artifact if = %q, want %q", upload.If, terraformPlanAllowed)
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

func TestTerraformPlanInApply(t *testing.T) {
	for _, serialize := range []bool{false, true} {
		t.Run("serializePlans="+strconv.FormatBool(serialize), func(t *testing.T) {
			for _, scheduleOnly := range []bool{false, true} {
				t.Run("schedulePlanOnly="+strconv.FormatBool(scheduleOnly), func(t *testing.T) {
					testTerraformPlanInApply(t, serialize, scheduleOnly)
				})
			}
		})
	}
}

func testTerraformPlanInApply(t *testing.T, serialize, scheduleOnly bool) {
	t.Helper()
	const prodInputRef = "${{ secrets.PROD_INPUT }}"
	github := map[string]any{
		"serializePlans": serialize,
		"appToken":       true,
		"privateModules": []string{"example-module"},
		"apply": map[string]any{
			"env":   map[string]any{"TF_VAR_prod_input": prodInputRef},
			"steps": []any{map[string]any{"name": "Prepare prod", "run": "just prepare-prod"}},
		},
		"jobs": map[string]any{"apply": map[string]any{"runsOn": "custom-apply-runner"}},
	}
	params := map[string]any{
		"github": github, "schedule": "0 6 * * 1", "schedulePlanOnly": scheduleOnly,
	}
	legacy := terraformPlanRender(t, params)
	github["planInApply"] = true
	jobs := terraformPlanRender(t, params)

	prodCondition := "github.event_name != 'pull_request' && github.ref == 'refs/heads/main'"
	if scheduleOnly {
		prodCondition += " && github.event_name != 'schedule'"
	}
	wantPreview := legacy["plan"]
	wantPreview.If = strings.TrimSuffix(wantPreview.If, " }}") + " && !(" + prodCondition + ") }}"
	wantPreview.Steps = slices.DeleteFunc(wantPreview.Steps, func(s terraformPlanStep) bool {
		return s.With["name"] == "tf-plan" || s.ID == "after-plan"
	})
	wantPreview.Outputs = maps.Clone(wantPreview.Outputs)
	wantPreview.Outputs["current"] = "${{ steps.before-plan.outputs.result }}"
	gotPreview := jobs["plan"]
	var gotNeeds, wantNeeds []string
	if err := gotPreview.Needs.Decode(&gotNeeds); err != nil {
		t.Fatalf("decode plan needs: %v", err)
	}
	if err := wantPreview.Needs.Decode(&wantNeeds); err != nil {
		t.Fatalf("decode legacy plan needs: %v", err)
	}
	// yaml.Node records source positions, which the check job's lookup shifts.
	gotPreview.Needs, wantPreview.Needs = yaml.Node{}, yaml.Node{}
	if !slices.Equal(gotNeeds, wantNeeds) || !reflect.DeepEqual(gotPreview, wantPreview) ||
		!reflect.DeepEqual(jobs["plan-comment"].Steps, legacy["plan-comment"].Steps) {
		t.Error("expected existing preview and PR comment behavior apart from production routing and tf-plan transfer")
	}
	for job, spec := range jobs {
		for _, step := range spec.Steps {
			if step.With["name"] == "tf-plan" {
				t.Errorf("job %s still transfers the tf-plan artifact (%s)", job, step.Uses)
			}
		}
	}

	apply := jobs["apply"]
	environment := terraformCIParseWorkflow(t).Jobs["apply"].Environment.Name
	stillHead := "(github.event_name == 'schedule' || needs.check.outputs.current == 'true')"
	if scheduleOnly {
		stillHead = "needs.check.outputs.current == 'true'"
	}
	wantApplyIf := "${{ " + prodCondition + " && " + terraformPlanChecksPassed + " && " + stillHead + " }}"
	if apply.If != wantApplyIf || apply.Needs.Value != "check" || environment != "prod" {
		t.Errorf("apply routing = %q, needs %q, environment %q; want %q after check in prod",
			apply.If, apply.Needs.Value, environment, wantApplyIf)
	}
	if apply.RunsOn != "custom-apply-runner" || apply.Concurrency != legacy["apply"].Concurrency ||
		!maps.Equal(apply.Permissions, legacy["apply"].Permissions) || apply.Env["TF_VAR_prod_input"] != prodInputRef {
		t.Error("apply changed the runner, concurrency, permissions or environment inputs")
	}
	role, _ := terraformPlanFindStep(apply, func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "aws-actions/configure-aws-credentials@") &&
			strings.HasSuffix(s.With["role-to-assume"], "-demo-apply")
	})
	last := role
	if role < 0 {
		t.Fatal("production job is missing the apply role")
	}
	for _, command := range []string{"just prepare-prod", "just init", "just validate", "just plan", "just apply", "rm -f -- terraform.tfplan"} {
		index, step := terraformPlanFindStep(apply, func(s terraformPlanStep) bool { return s.Run == command })
		if index <= last {
			t.Fatalf("apply step %q has index %d, expected after %d", command, index, last)
		}
		last = index
		switch command {
		case "just init":
			if !strings.Contains(step.Env["GIT_CONFIG_KEY_0"], "steps.module-token.outputs.token") {
				t.Error("protected init is missing private module authentication")
			}
		case "just plan", "just apply":
			guard := "prepare-apply"
			if command == "just apply" {
				guard = "before-apply"
			}
			if step.If != "github.event_name == 'schedule' || steps."+guard+".outputs.result == 'true'" || step.Shell != terraformCIVorpalShell ||
				step.Env["GITHUB_TOKEN"] != "${{ steps.generate-token.outputs.token }}" {
				t.Errorf("protected %q should require prior success and use the apply GitHub token and Vorpal shell: %+v", command, step)
			}
		case "rm -f -- terraform.tfplan":
			if step.If != "always()" || step.Shell != "bash" {
				t.Errorf("cleanup must use Bash and run even after failure: %+v", step)
			}
		}
	}
}

func TestTerraformPlanInApplyRejectsPostPlanSteps(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := Config{Name: "demo", Template: TerraformName, Parameters: map[string]any{
		"github": map[string]any{
			"planInApply":   true,
			"postPlanSteps": []any{map[string]any{"name": "Guard", "run": "just no-destroy"}},
		},
	}}
	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatal(err)
	}
	const want = "parameters.github.planInApply cannot be combined with parameters.github.postPlanSteps"
	if err := tpl.Render(); err == nil || err.Error() != want {
		t.Fatalf("Render error = %v, want %q", err, want)
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("invalid config wrote files: %v", entries)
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
	if want := terraformPlanAllowed + " && (github.ref == 'refs/heads/main')"; upload.If != want {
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
		return strings.HasPrefix(s.Uses, "actions/github-script@") && s.ID != "before-plan"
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
		case step.ID == "after-plan":
			if step.If != "github.ref == 'refs/heads/main' && github.event_name != 'schedule' && steps.before-plan.outputs.result == 'true'" {
				t.Errorf("skipped plan must keep apply closed even if main returns to the run SHA: %q", step.If)
			}
		case step.ID == "before-plan":
			if step.If != "github.ref == 'refs/heads/main' && github.event_name != 'schedule'" {
				t.Errorf("unexpected main guard: %q", step.If)
			}
		case strings.HasPrefix(step.Run, "just plan"):
			if step.If != terraformPlanAllowed {
				t.Errorf("unexpected plan gate: %q", step.If)
			}
		case strings.HasPrefix(step.Uses, "actions/github-script@"):
			if step.If != "github.event_name == 'pull_request' && !cancelled()" {
				t.Errorf("comment step will not run on a failed check: %q", step.If)
			}
		case strings.HasPrefix(step.Uses, "actions/upload-artifact@"):
			want := terraformPlanAllowed + " && (always() || github.ref == 'refs/heads/main')"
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
	t.Run("inline", func(t *testing.T) { testTerraformPlanCommentRunStatus(t, false) })
	t.Run("serialized", func(t *testing.T) { testTerraformPlanCommentRunStatus(t, true) })
}

func testTerraformPlanCommentRunStatus(t *testing.T, serialized bool) {
	t.Helper()
	jobs := terraformPlanRender(t, map[string]any{"github": map[string]any{"serializePlans": serialized}})
	commentJob := "plan"
	if serialized {
		commentJob = "plan-comment"
	}
	_, step := terraformPlanFindStep(jobs[commentJob], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/github-script@") && s.ID != "before-plan"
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
	type statusCase struct {
		name, existing, liveHead, wantStatus, run, attempt string
		summaryAttempt                                     string
		rendered, oversized, artifactUnavailable           bool
		wantID                                             int
	}
	cases := []statusCase{
		{name: "first success", rendered: true, run: "10", attempt: "1", wantStatus: "No changes.", wantID: 42},
		{name: "failed run replaces plan", existing: old, run: "11", attempt: "1", wantStatus: "**Stale plan.**", wantID: 43},
		{name: "first run fails", run: "10", attempt: "1", wantStatus: "**No current plan.**", wantID: 42},
		{name: "rerun recovers stale comment", existing: versioned + "11/1 -->\n**Stale plan.**", rendered: true, run: "11", attempt: "2", wantStatus: "No changes.", wantID: 43},
		{name: "older run cannot replace later comment", existing: versioned + "11/1 -->\n", run: "10", attempt: "2"},
		{name: "earlier attempt cannot replace later comment", existing: versioned + "11/2 -->\n", run: "11", attempt: "1"},
		{name: "obsolete head cannot replace legacy comment", existing: old, liveHead: strings.Repeat("f", 40), run: "11", attempt: "1"},
		{name: "preserves header when truncating large plan", rendered: true, oversized: true, run: "12", attempt: "1", wantStatus: "plan truncated", wantID: 42},
	}
	if serialized {
		cases = append(cases,
			statusCase{name: "publisher-only retry links the original plan attempt", existing: old, rendered: true, run: "11", attempt: "2", summaryAttempt: "1", wantStatus: "No changes.", wantID: 43},
			statusCase{name: "missing artifact replaces the stale rendered plan", existing: old, artifactUnavailable: true, run: "11", attempt: "2", wantStatus: "The rendered plan could not be retrieved.", wantID: 43},
		)
	}
	for _, tc := range cases {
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
			resultAttempt, summaryDir := tc.attempt, cmd.Dir
			if serialized {
				summaryDir = filepath.Join(cmd.Dir, "download")
				if err := os.Mkdir(summaryDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if tc.summaryAttempt != "" {
					resultAttempt = tc.summaryAttempt
				}
				cmd.Env = append(cmd.Env, "PLAN_SUMMARY_ATTEMPT="+resultAttempt, "PLAN_SUMMARY_DIR="+summaryDir,
					"PLAN_SUMMARY_UNAVAILABLE="+strconv.FormatBool(tc.artifactUnavailable))
			}
			if tc.rendered {
				summary, plan := "No resource changes.", "No changes."
				if tc.oversized {
					summary, plan = strings.Repeat("s", 30000), strings.Repeat("p", 70000)
				}
				if err := os.WriteFile(filepath.Join(summaryDir, "plan-summary.md"), []byte(summary), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(summaryDir, "terraform-plan.txt"), []byte(plan), 0o600); err != nil {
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
			for _, want := range []string{versioned + tc.run + "/" + tc.attempt + " -->", head, "https://github.com/example/infra/actions/runs/1000/attempts/" + resultAttempt, tc.wantStatus} {
				if !strings.Contains(result.Body, want) {
					t.Errorf("comment lacks %q", want)
				}
			}
			if !tc.rendered && (strings.Contains(result.Body, "No changes.") || strings.Contains(result.Body, "Full plan output")) {
				t.Error("failed run includes stale plan output")
			}
			if tc.artifactUnavailable && !strings.Contains(result.Body, "**Stale plan.**") {
				t.Error("missing artifact must mark the previous result stale")
			}
			if length := utf8.RuneCountInString(result.Body); length > 60000 {
				t.Errorf("comment body length = %d characters, want at most 60000", length)
			}
		})
	}
}

func TestTerraformSerializedPlanCommentKeepsNewestOverlappingRun(t *testing.T) {
	jobs := terraformPlanRender(t, map[string]any{"github": map[string]any{"serializePlans": true}})
	writer := jobs["plan-comment"]
	if _, ok := jobs["plan-comment"]; !ok {
		// Exercise the original writer too, so this test reproduces the race on main.
		writer = jobs["plan"]
	}
	_, step := terraformPlanFindStep(writer, func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/github-script@") && s.ID != "before-plan"
	})
	if step.With["script"] == "" {
		t.Fatal("missing Terraform plan comment script")
	}
	input, err := json.Marshal(map[string]string{
		"group":  writer.Concurrency.Group,
		"script": step.With["script"],
	})
	if err != nil {
		t.Fatal(err)
	}

	const program = `
const assert = require('node:assert/strict');
const input = JSON.parse(require('fs').readFileSync(0, 'utf8'));
const publish = new Function('context', 'github', 'process', 'require', 'return (async () => {\n' + input.script + '\n})();');
const context = {
  repo: {owner: 'example', repo: 'infra'},
  issue: {number: 42},
  payload: {pull_request: {head: {sha: 'same-head'}}},
  serverUrl: 'https://github.com',
  runId: 1000,
};
const groupFor = checks => {
  const github = {event_name: 'pull_request', event: {pull_request: {number: context.issue.number}}};
  const needs = {check: {result: checks}};
  const format = (pattern, pr) => pattern.replace('{0}', pr);
  const expression = input.group.match(/^\${{\s*(.*?)\s*}}$/);
  return expression ? new Function('github', 'needs', 'format', 'return ' + expression[1])(github, needs, format) : input.group;
};
const bot = {type: 'Bot', login: 'github-actions[bot]'};
const summaryMarker = '<!-- terraform-plan-summary -->';
const runMarker = '<!-- terraform-plan-run: ';
const groupsMatch = groupFor('success') !== '' && groupFor('success') === groupFor('failure');
for (const existing of [true, false]) {
  for (const olderPlanSucceeded of [true, false]) {
    for (const order of [[11, 10], [10, 11]]) {
      const label = JSON.stringify({existing, olderPlanSucceeded, order});
      const comments = existing ? [{id: 1, user: bot, body: summaryMarker + '\n' + runMarker + '9/1 -->\n'}] : [];
      const invoke = (run, gate) => {
        const rendered = run === 10 ? olderPlanSucceeded : !olderPlanSucceeded;
        const github = {
          // Take a snapshot so an in-flight reader can't see a later mutation.
          paginate: async () => comments.map(comment => ({...comment})),
          rest: {
            pulls: {get: async () => {
              await gate;
              return {data: {head: {sha: 'same-head'}}};
            }},
            issues: {
              listComments: () => {},
              createComment: async ({body}) => { comments.push({id: comments.length + 1, user: bot, body}); },
              updateComment: async ({comment_id, body}) => { comments.find(comment => comment.id === comment_id).body = body; },
            },
          },
        };
        const env = {GITHUB_RUN_NUMBER: run, GITHUB_RUN_ATTEMPT: 1, PLAN_SUMMARY_RENDERED: String(rendered),
          PLAN_SUMMARY_ATTEMPT: 1, PLAN_SUMMARY_DIR: '/download'};
        return publish(context, github, {env}, name =>
          name === 'fs' ? {readFileSync: () => 'Rendered plan'} : require(name));
      };
      // Model job concurrency from the rendered group. In different groups both
      // snapshots are taken before either write, and gates pick the write order.
      if (groupsMatch) {
        await invoke(order[0]);
        await invoke(order[1]);
      } else {
        let releaseSecond;
        const gate = new Promise(resolve => { releaseSecond = resolve; });
        const first = invoke(order[0]);
        const second = invoke(order[1], gate);
        await first;
        releaseSecond();
        await second;
      }
      assert.equal(comments.length, 1, label + ' should have exactly one comment');
      assert.ok(comments[0].body.includes(runMarker + '11/1 -->'), label + ' should keep the newer run');
      assert.ok(comments[0].body.includes(olderPlanSucceeded ? 'failed before rendering' : 'Rendered plan'),
        label + ' should keep the newer result');
    }
  }
}
`
	cmd := exec.Command("bun", "-e", program) //nolint:gosec // evaluates the rendered comment script with mocked GitHub
	cmd.Stdin = bytes.NewReader(input)
	if got, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("evaluate overlapping plan comment writes: %v\n%s", err, got)
	}
}

func terraformPlanCommentMatcherJS(t *testing.T) string {
	t.Helper()
	jobs := terraformPlanRender(t, nil)
	_, comment := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/github-script@") && s.ID != "before-plan"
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

func TestTerraformPlanSummaryEscapesPipes(t *testing.T) {
	golden, err := filepath.Abs(filepath.Join("testdata", "terraform-plan-summary-pipes.md.golden"))
	if err != nil {
		t.Fatalf("resolve golden path: %v", err)
	}
	const plan = `{
	  "resource_changes": [
	    {
	      "previous_address": "unifi_dns_record.this[\"*.bulbasaur.altf4.domains|A|192.168.0.241\"]",
	      "address": "unifi_dns_record.this[\"*.bulbasaur.altf4.domains|A|0\"]",
	      "change": {"actions": ["no-op"]}
	    },
	    {
	      "address": "unifi_dns_record.this[\"example.altf4.domains|A|0\"]",
	      "change": {"actions": ["create"]}
	    }
	  ]
	}`
	cmd := exec.Command("jq", "-r", terraformPlanSummaryJQ(t)) //nolint:gosec // evaluates the jq program rendered by this test
	cmd.Stdin = strings.NewReader(plan)
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("evaluate rendered plan summary: %v\n%s", err, got)
	}
	terraformModuleCompareGolden(t, golden, got)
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

func TestTerraformMainHeadLookup(t *testing.T) {
	jobs := terraformPlanRender(t, nil)
	_, guard := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool {
		return s.ID == "before-plan"
	})
	if guard.With["script"] == "" {
		t.Fatal("missing main head lookup")
	}
	program := `
const assert = require("node:assert/strict");
const context = {repo: {owner: "example", repo: "infra"}, sha: "a".repeat(40)};
async function check(sha) {
  const getRef = async args => {
    assert.deepEqual(args, {...context.repo, ref: "heads/main"});
    if (sha === null) throw Error("unavailable");
    return {data: {object: {sha}}};
  };
  const github = {rest: {git: {getRef}}};
  const core = {notice: message => assert.match(message, /superseded/)};
  ` + guard.With["script"] + `
}
assert.equal(await check(context.sha), true);
assert.equal(await check("b".repeat(40)), false);
await assert.rejects(check(null), /unavailable/);
await assert.rejects(check(""));
`
	cmd := exec.Command("bun", "-")
	cmd.Stdin = strings.NewReader(program)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("main head lookup: %v: %s", err, out)
	}
}

func TestTerraformApplyRechecksMain(t *testing.T) {
	for _, inline := range []bool{false, true} {
		t.Run("planInApply="+strconv.FormatBool(inline), func(t *testing.T) {
			jobs := terraformPlanRender(t, map[string]any{"github": map[string]any{"planInApply": inline}})
			apply := jobs["apply"]
			_, lookup := terraformPlanFindStep(jobs["plan"], func(s terraformPlanStep) bool { return s.ID == "before-plan" })
			const mainOnly = "github.ref == 'refs/heads/main' && github.event_name != 'schedule'"
			gateJob, gateID := "plan", "after-plan"
			if inline {
				gateJob, gateID = "check", "after-check"
			}
			gate := jobs[gateJob]
			last := gate.Steps[len(gate.Steps)-1]
			gateCondition := mainOnly
			if !inline {
				gateCondition += " && steps.before-plan.outputs.result == 'true'"
			}
			if last.ID != gateID || last.If != gateCondition || last.With["script"] != lookup.With["script"] {
				t.Errorf("job %s must end with the main lookup, got %+v", gateJob, last)
			}
			if got, want := gate.Outputs["current"], "${{ steps."+gateID+".outputs.result }}"; got != want {
				t.Errorf("job %s output current = %q, want %q", gateJob, got, want)
			}
			if apply.Needs.Value != gateJob || !strings.Contains(apply.If, "needs."+gateJob+".outputs.current == 'true'") {
				t.Errorf("superseded revision must skip the apply job: needs %q, if %q", apply.Needs.Value, apply.If)
			}
			for _, id := range []string{"prepare-apply", "before-apply"} {
				index, guard := terraformPlanFindStep(apply, func(s terraformPlanStep) bool { return s.ID == id })
				want := mainOnly
				if id == "before-apply" {
					want += " && steps.prepare-apply.outputs.result == 'true'"
				}
				if index < 0 || index+1 >= len(apply.Steps) || guard.If != want || guard.With["script"] != lookup.With["script"] {
					t.Fatalf("expected independent lookup for %s, got %+v", id, guard)
				}
				next := apply.Steps[index+1]
				if next.If != "github.event_name == 'schedule' || steps."+id+".outputs.result == 'true'" {
					t.Errorf("%s must gate the next step: %q", id, next.If)
				}
				switch {
				case id == "before-apply":
					if next.Run != "just apply" {
						t.Error("missing final lookup immediately before apply")
					}
				case inline:
					if next.Run != "just plan" {
						t.Error("missing lookup immediately before protected plan")
					}
				default:
					if next.With["name"] != "tf-plan" {
						t.Error("apply retry must check main before downloading the saved plan")
					}
				}
			}
		})
	}
}
