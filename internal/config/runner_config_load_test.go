package config

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRunnerOverridesLoadFromYAMLAndJSONAcrossTemplates(t *testing.T) {
	tests := []struct {
		template    string
		workflow    string
		mixedJob    string
		parameters  map[string]any
		extraJob    string
		extraRunner string
		extraSetup  bool
		awsCLIJobs  []string
	}{
		{template: GoCobraCliName, workflow: ".github/workflows/ci.yaml", mixedJob: "build"},
		{template: GoLambdaName, workflow: ".github/workflows/ci.yaml", mixedJob: "build",
			parameters: map[string]any{
				"lambdas": []any{"api"},
				"deploy": []any{map[string]any{
					"environment": "prod",
					"if":          "github.ref == 'refs/heads/main'",
					"roleArn":     "arn:aws:iam::677459762413:role/deploy",
					"region":      "us-west-2",
				}},
			},
			extraJob: "deploy-prod", extraRunner: PrivateKubernetesARM64Runner, extraSetup: true,
		},
		{template: GoLibraryName, workflow: ".github/workflows/ci.yaml", mixedJob: "test"},
		{template: GoServiceName, workflow: ".github/workflows/ci.yaml", mixedJob: "build",
			parameters: map[string]any{"image": map[string]any{
				"repository": "quirk/runner-overrides",
				"roleArn":    "arn:aws:iam::677459762413:role/push",
			}},
			extraJob: "push", extraRunner: PrivateRunner,
		},
		{template: TypeScriptServiceName, workflow: ".github/workflows/ci.yaml", mixedJob: "build-arm64",
			parameters: map[string]any{"image": map[string]any{
				"repository": "demo/service",
				"roleArn":    "arn:aws:iam::677459762413:role/publish",
			}},
			extraJob: "push-arm64", extraRunner: PrivateRunner,
		},
		{template: TerraformName, workflow: ".github/workflows/terraform.yaml", mixedJob: "plan",
			extraJob: "apply", extraRunner: PrivateRunner,
		},
		{template: TerraformModuleName, workflow: ".github/workflows/terraform.yaml", mixedJob: "build"},
		{template: TypeScriptFrontendName, workflow: ".github/workflows/ci.yaml", mixedJob: "build",
			parameters: map[string]any{"workflow": map[string]any{
				"artifactName": "site",
				"deployments": []any{map[string]any{
					"name": "prod",
					"deploy": map[string]any{
						"if":                "github.ref == 'refs/heads/main'",
						"environment":       "prod",
						"githubEnvironment": "prod",
						"roleArn":           "arn:aws:iam::677459762413:role/deploy",
						"region":            "us-west-2",
					},
					"url":            "https://example.com",
					"bucket":         "s3://runner-overrides/",
					"distributionID": "ABC123",
				}},
			}},
			extraJob: "deploy-prod", extraRunner: PrivateKubernetesARM64Runner, awsCLIJobs: []string{"deploy-prod"},
		},
	}

	loaders := []struct {
		name    string
		marshal func(any) ([]byte, error)
		load    func([]byte) (Config, error)
	}{
		{name: "yaml", marshal: yaml.Marshal, load: loadConfigYaml},
		{name: "json", marshal: json.Marshal, load: loadConfigJSON},
	}

	for _, tc := range tests {
		for _, loader := range loaders {
			t.Run(tc.template+"/"+loader.name, func(t *testing.T) {
				jobs := map[string]any{
					"check":     map[string]any{"runsOn": PrivateKubernetesARM64Runner},
					tc.mixedJob: map[string]any{"runsOn": PrivateKubernetesRunner},
				}
				if tc.extraJob != "" {
					jobs[tc.extraJob] = map[string]any{"runsOn": tc.extraRunner}
				}
				parameters := make(map[string]any, len(tc.parameters)+1)
				for key, value := range tc.parameters {
					parameters[key] = value
				}
				parameters["github"] = map[string]any{
					"runsOn": PrivateRunner,
					"jobs":   jobs,
				}
				input := map[string]any{
					"name":       "runner-overrides",
					"template":   tc.template,
					"visibility": VisibilityPrivate,
					"parameters": parameters,
				}
				data, err := loader.marshal(input)
				if err != nil {
					t.Fatalf("marshal %s config: %v", loader.name, err)
				}
				cfg, err := loader.load(data)
				if err != nil {
					t.Fatalf("load %s config: %v", loader.name, err)
				}
				wf := visibilityRender(t, cfg, tc.workflow)

				for name, job := range wf.Jobs {
					wantRunner := PrivateRunner
					wantSetup := false
					switch name {
					case "check":
						wantRunner, wantSetup = PrivateKubernetesARM64Runner, true
					case tc.mixedJob:
						wantRunner, wantSetup = PrivateKubernetesRunner, true
					case tc.extraJob:
						wantRunner, wantSetup = tc.extraRunner, tc.extraSetup
					}
					if job.RunsOn != wantRunner {
						t.Errorf("job %s runs-on = %q, want %q", name, job.RunsOn, wantRunner)
					}
					hasSetup := false
					for _, step := range job.Steps {
						if step.Uses == visibilitySetupAction || step.Name == "Install GitHub CLI" {
							hasSetup = true
						}
					}
					if hasSetup != wantSetup {
						t.Errorf("job %s has Vorpal setup = %v, want %v", name, hasSetup, wantSetup)
					}
					hasAWSCLI := false
					for _, step := range job.Steps {
						if step.Name == "Install AWS CLI" {
							hasAWSCLI = true
							if step.Env["AWS_CLI_VERSION"] != awsCLIVersion || step.Env["AWS_CLI_SHA256_X64"] != awsCLISHA256X64 || step.Env["AWS_CLI_SHA256_ARM64"] != awsCLISHA256ARM64 || !strings.Contains(step.Run, "awscli.amazonaws.com") {
								t.Errorf("job %s AWS CLI bootstrap has unexpected version, checksums, or download URL", name)
							}
						}
					}
					wantAWSCLI := slices.Contains(tc.awsCLIJobs, name) && runnerUsesPodIdentity(wantRunner)
					if hasAWSCLI != wantAWSCLI {
						t.Errorf("job %s has AWS CLI setup = %v, want %v", name, hasAWSCLI, wantAWSCLI)
					}
					if name == "check" || name == tc.mixedJob || (name == tc.extraJob && tc.extraSetup) {
						assertPodIdentityVorpalSetup(t, name, job)
					}
				}
			})
		}
	}
}
