package config

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type privateModulesStep struct {
	ID   string                 `yaml:"id"`
	Uses string                 `yaml:"uses"`
	Run  string                 `yaml:"run"`
	With map[string]interface{} `yaml:"with"`
	Env  map[string]string      `yaml:"env"`
}

type privateModulesJob struct {
	RunsOn string               `yaml:"runs-on"`
	Steps  []privateModulesStep `yaml:"steps"`
}

type privateModulesWorkflow struct {
	Jobs map[string]privateModulesJob `yaml:"jobs"`
}

func TestTerraformPrivateModulesWorkflow(t *testing.T) {
	for _, template := range []string{TerraformName, "terraform-module"} {
		t.Run(template+" defaults", func(t *testing.T) {
			workflow := renderPrivateModulesWorkflow(t, fmt.Sprintf("name: example\ntemplate: %s\n", template))
			for jobName, job := range workflow.Jobs {
				for _, step := range job.Steps {
					if step.ID == "module-token" || hasPrivateModulesEnv(step.Env) {
						t.Fatalf("%s job unexpectedly has private-module credentials", jobName)
					}
					if template == "terraform-module" && step.Uses == "actions/checkout@v7" {
						if _, ok := step.With["persist-credentials"]; ok {
							t.Fatalf("%s checkout changed without privateModules", jobName)
						}
					}
				}
			}
		})
	}

	t.Run("terraform", func(t *testing.T) {
		workflow := renderPrivateModulesWorkflow(t, `name: example
template: terraform
parameters:
  github:
    appToken: true
    runsOn: default-runner
    privateModules: [module-one, module-two]
    jobs:
      plan:
        runsOn: plan-runner
`)
		for jobName, expectedRunner := range map[string]string{"plan": "plan-runner", "apply": "default-runner"} {
			job := workflow.Jobs[jobName]
			if job.RunsOn != expectedRunner {
				t.Errorf("%s runs-on = %q, want %q", jobName, job.RunsOn, expectedRunner)
			}
			assertPrivateModulesToken(t, job.Steps, "module-one,module-two")
			initCount := 0
			for _, step := range job.Steps {
				if strings.Contains(step.Run, "just init") {
					initCount++
					assertPrivateModulesEnv(t, step.Env)
				} else if hasPrivateModulesEnv(step.Env) {
					t.Errorf("%s received GIT_CONFIG_* outside init", jobName)
				}
				if step.ID == "generate-token" && step.Uses != "actions/create-github-app-token@v3" {
					t.Errorf("existing appToken action changed: %q", step.Uses)
				}
				if jobName == "apply" && strings.Contains(step.Run, "just apply") && step.Env["GITHUB_TOKEN"] != "${{ steps.generate-token.outputs.token }}" {
					t.Errorf("existing appToken was not retained for just apply")
				}
			}
			if initCount != 1 {
				t.Errorf("%s has %d init steps, want 1", jobName, initCount)
			}
		}
	})

	t.Run("terraform-module", func(t *testing.T) {
		workflow := renderPrivateModulesWorkflow(t, `name: example
template: terraform-module
parameters:
  github:
    runsOn: default-runner
    privateModules: [module-one, module-two]
    jobs:
      build:
        runsOn: build-runner
`)
		for jobName, expectedRunner := range map[string]string{"check": "default-runner", "build": "build-runner"} {
			job := workflow.Jobs[jobName]
			if job.RunsOn != expectedRunner {
				t.Errorf("%s runs-on = %q, want %q", jobName, job.RunsOn, expectedRunner)
			}
			for _, step := range job.Steps {
				if step.Uses == "actions/checkout@v7" {
					if jobName == "build" {
						if got := fmt.Sprint(step.With["persist-credentials"]); got != "false" {
							t.Errorf("build checkout persist-credentials = %q, want false", got)
						}
					} else if _, ok := step.With["persist-credentials"]; ok {
						t.Errorf("%s checkout changed for privateModules", jobName)
					}
				}
				if jobName == "build" && step.Run == "just build" {
					assertPrivateModulesEnv(t, step.Env)
				} else if hasPrivateModulesEnv(step.Env) {
					t.Errorf("%s received GIT_CONFIG_* outside build", jobName)
				}
				if jobName == "check" && step.ID == "module-token" {
					t.Errorf("check job unexpectedly creates a module token")
				}
			}
			if jobName == "build" {
				assertPrivateModulesToken(t, job.Steps, "module-one,module-two")
			}
		}
	})
}

func TestTerraformPrivateModulesValidation(t *testing.T) {
	for _, template := range []string{TerraformName, "terraform-module"} {
		for _, tc := range []struct {
			name  string
			value string
		}{
			{name: "empty list", value: "[]"},
			{name: "null list", value: "null"},
			{name: "owner path", value: "[owner/repo]"},
			{name: "URL", value: "[https://github.com/owner/repo]"},
			{name: "whitespace", value: `["bad name"]`},
			{name: "control character", value: `["bad\u0001name"]`},
			{name: "delimiter", value: `["one,two"]`},
		} {
			t.Run(template+"/"+tc.name, func(t *testing.T) {
				config := fmt.Sprintf("name: example\ntemplate: %s\nparameters:\n  github:\n    privateModules: %s\n", template, tc.value)
				if _, err := renderPrivateModulesWorkflowResult(t, config); err == nil {
					t.Fatal("expected invalid privateModules to fail")
				}
			})
		}
	}
}

func renderPrivateModulesWorkflow(t *testing.T, config string) privateModulesWorkflow {
	t.Helper()
	workflow, err := renderPrivateModulesWorkflowResult(t, config)
	if err != nil {
		t.Fatalf("render workflow: %v", err)
	}
	return workflow
}

func renderPrivateModulesWorkflowResult(t *testing.T, config string) (privateModulesWorkflow, error) {
	t.Helper()
	var cfg Config
	if err := yaml.Unmarshal([]byte(config), &cfg); err != nil {
		return privateModulesWorkflow{}, err
	}
	t.Chdir(t.TempDir())
	templater, err := cfg.GetTemplater()
	if err != nil {
		return privateModulesWorkflow{}, err
	}
	if err := templater.Render(); err != nil {
		return privateModulesWorkflow{}, err
	}
	data, err := os.ReadFile(".github/workflows/terraform.yaml")
	if err != nil {
		return privateModulesWorkflow{}, err
	}
	var workflow privateModulesWorkflow
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		return privateModulesWorkflow{}, err
	}
	return workflow, nil
}

func assertPrivateModulesToken(t *testing.T, steps []privateModulesStep, repositories string) {
	t.Helper()
	for _, step := range steps {
		if step.ID != "module-token" {
			continue
		}
		want := map[string]string{
			"client-id":           "${{ vars.ALTF4LLC_GITHUB_APP_CLIENT_ID }}",
			"owner":               "${{ github.repository_owner }}",
			"repositories":        repositories,
			"permission-contents": "read",
			"private-key":         "${{ secrets.ALTF4LLC_GITHUB_APP_PRIVATE_KEY }}",
		}
		if step.Uses != "actions/create-github-app-token@v3" {
			t.Errorf("module token action = %q", step.Uses)
		}
		for key, value := range want {
			if fmt.Sprint(step.With[key]) != value {
				t.Errorf("module token with.%s = %q, want %q", key, step.With[key], value)
			}
		}
		return
	}
	t.Error("missing module-token action")
}

func assertPrivateModulesEnv(t *testing.T, env map[string]string) {
	t.Helper()
	want := map[string]string{
		"GIT_CONFIG_COUNT":   "2",
		"GIT_CONFIG_KEY_0":   "url.https://x-access-token:${{ steps.module-token.outputs.token }}@github.com/.insteadOf",
		"GIT_CONFIG_VALUE_0": "git@github.com:",
		"GIT_CONFIG_KEY_1":   "url.https://x-access-token:${{ steps.module-token.outputs.token }}@github.com/.insteadOf",
		"GIT_CONFIG_VALUE_1": "ssh://git@github.com/",
	}
	for key, value := range want {
		if env[key] != value {
			t.Errorf("env.%s = %q, want %q", key, env[key], value)
		}
	}
}

func hasPrivateModulesEnv(env map[string]string) bool {
	for key := range env {
		if strings.HasPrefix(key, "GIT_CONFIG_") {
			return true
		}
	}
	return false
}
