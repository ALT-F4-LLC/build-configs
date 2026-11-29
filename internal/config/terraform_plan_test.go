package config

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	terraformPlanGroup    = "${{ github.event_name == 'pull_request' && format('tf-plan-{0}', github.event.pull_request.number) || 'tf-lock' }}"
	terraformPlanRun      = "just plan ${{ github.event_name == 'pull_request' && '-lock=false' || '' }}"
	terraformApplyInitRun = `TF_CLI_ARGS_init="${TF_CLI_ARGS_init:-} -lockfile=readonly" just init`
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

	for _, step := range []terraformPlanStep{renderStep, commentStep} {
		if step.If != "github.event_name == 'pull_request'" {
			t.Errorf("step %q if = %q, want it limited to pull requests", step.Name, step.If)
		}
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

	for _, want := range []string{"Terraform Plan Summary", "<!-- terraform-plan-summary -->", "set -o pipefail", "command -v jq"} {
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
