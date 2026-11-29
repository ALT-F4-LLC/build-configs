package config

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestTypeScriptFrontendDeploymentWorkflowPolicy(t *testing.T) {
	typeScriptFrontendRender(t, typeScriptFrontendDeploymentTestConfig())
	wf := typeScriptFrontendReadWorkflow(t)

	push, ok := wf.On["push"].(map[string]any)
	if !ok {
		t.Fatalf("push trigger = %#v", wf.On["push"])
	}
	branches, ok := push["branches"].([]any)
	if !ok || len(branches) != 1 || branches[0] != "main" {
		t.Errorf("push branches = %#v, want [main]", push["branches"])
	}
	tags, ok := push["tags"].([]any)
	if !ok || len(tags) != 1 || tags[0] != "*" {
		t.Errorf("push tags = %#v, want [*]", push["tags"])
	}

	for _, name := range []string{"dev", "prod"} {
		job := wf.Jobs["deploy-"+name]
		if job.Concurrency.Group != "deploy-"+name || job.Concurrency.CancelInProgress || job.Concurrency.Queue != "max" {
			t.Errorf("deploy-%s concurrency = %+v", name, job.Concurrency)
		}
	}
	dev := wf.Jobs["deploy-dev"]
	if !strings.Contains(dev.If, "github.event_name == 'push'") || !strings.Contains(dev.If, typeScriptFrontendMainDeploymentCondition) {
		t.Errorf("deploy-dev if = %q", dev.If)
	}
	var checkout *scanJobsStep
	for i := range dev.Steps {
		if dev.Steps[i].ID == "main-head" {
			checkout = &dev.Steps[i]
			break
		}
	}
	if checkout == nil || checkout.Uses != "actions/checkout@v7" || checkout.With["ref"] != "main" || checkout.With["path"] != ".main-head" {
		t.Fatalf("main-head checkout = %+v", checkout)
	}
	for _, step := range dev.Steps {
		if step.Uses == "aws-actions/configure-aws-credentials@v6" || strings.HasPrefix(step.Run, "aws s3 sync") || strings.HasPrefix(step.Run, "aws cloudfront") {
			if step.If != "steps.main-head.outputs.commit == github.sha" {
				t.Errorf("main deployment step %q condition = %q", step.Uses+step.Run, step.If)
			}
		}
	}
	prod := wf.Jobs["deploy-prod"]
	if !strings.Contains(prod.If, typeScriptFrontendTagDeploymentCondition) || !strings.Contains(prod.If, "github.event_name == 'push'") {
		t.Errorf("deploy-prod if = %q", prod.If)
	}
	for _, step := range prod.Steps {
		if step.Uses == "actions/checkout@v7" || step.Uses == "aws-actions/configure-aws-credentials@v6" || strings.HasPrefix(step.Run, "aws s3 sync") || strings.HasPrefix(step.Run, "aws cloudfront") {
			if step.If != "" {
				t.Errorf("tag deployment step unexpectedly has freshness condition: %+v", step)
			}
		}
	}

	for _, tc := range []struct {
		runSHA, mainSHA string
		wantCurrent     bool
	}{
		{runSHA: "commit-b", mainSHA: "commit-b", wantCurrent: true},
		{runSHA: "commit-a", mainSHA: "commit-b", wantCurrent: false},
	} {
		if got := tc.runSHA == tc.mainSHA; got != tc.wantCurrent {
			t.Errorf("freshness metadata run=%q main=%q: got %t, want %t", tc.runSHA, tc.mainSHA, got, tc.wantCurrent)
		}
	}
}

func TestTypeScriptFrontendMainDeploymentFreshnessAssertion(t *testing.T) {
	typeScriptFrontendRender(t, typeScriptFrontendDeploymentTestConfig())
	wf := typeScriptFrontendReadWorkflow(t)
	dev := wf.Jobs["deploy-dev"]
	checkoutIndex, assertionIndex, cleanupIndex := -1, -1, -1
	var assertion scanJobsStep
	for i, step := range dev.Steps {
		if step.ID == "main-head" {
			checkoutIndex = i
		}
		if step.Name == "Assert main deployment freshness" {
			assertionIndex = i
			assertion = step
		}
		if step.Name == "Clean deployment artifact destination" {
			cleanupIndex = i
		}
	}
	if checkoutIndex < 0 || assertionIndex <= checkoutIndex || cleanupIndex <= assertionIndex || assertion.If != "" {
		t.Fatalf("main freshness step order/condition: checkout=%d assertion=%d cleanup=%d if=%q", checkoutIndex, assertionIndex, cleanupIndex, assertion.If)
	}
	if got := assertion.Env["MAIN_HEAD_SHA"]; got != "${{ steps.main-head.outputs.commit }}" {
		t.Fatalf("MAIN_HEAD_SHA env = %v", got)
	}
	for _, step := range wf.Jobs["deploy-prod"].Steps {
		if step.Name == "Assert main deployment freshness" {
			t.Fatal("tag deployment unexpectedly has a main freshness assertion")
		}
	}

	for _, tc := range []struct {
		name          string
		runSHA        string
		mainSHA       string
		missingMain   bool
		wantError     bool
		wantErrorText string
	}{
		{name: "matching SHA", runSHA: "commit-b", mainSHA: "commit-b"},
		{name: "stale SHA", runSHA: "commit-a", mainSHA: "commit-b", wantError: true, wantErrorText: "run SHA 'commit-a' does not match current main SHA 'commit-b'"},
		{name: "missing main SHA", runSHA: "commit-a", missingMain: true, wantError: true, wantErrorText: "current main SHA output is missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("bash", "-euo", "pipefail", "-c", assertion.Run) //nolint:gosec // generated assertion is fixed by the template
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GITHUB_SHA=" + tc.runSHA}
			if !tc.missingMain {
				cmd.Env = append(cmd.Env, "MAIN_HEAD_SHA="+tc.mainSHA)
			}
			output, err := cmd.CombinedOutput()
			if tc.wantError {
				if err == nil {
					t.Fatalf("freshness assertion succeeded; want failure (%s)", tc.wantErrorText)
				}
				if !strings.Contains(string(output), tc.wantErrorText) {
					t.Fatalf("freshness assertion output = %q; want %q", output, tc.wantErrorText)
				}
				return
			}
			if err != nil {
				t.Fatalf("freshness assertion: %v\n%s", err, output)
			}
		})
	}
}
