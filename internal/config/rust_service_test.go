package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestRustServiceSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
	}{
		{name: "default"},
		{
			name: "image",
			yaml: "parameters:\n  binary: service-bin\n  vorpal:\n    includes: [proto]\n  image:\n    repository: example/service\n    roleArn: arn:aws:iam::000000000000:role/publish\n",
		},
		{
			name: "workspace-lambda",
			yaml: `parameters:
  programs:
    - {name: worker, package: worker-app}
    - {name: subscriber, package: subscriber-app}
  packages: [shared-lib]
  vorpal:
    includes: [apps, lib]
  image:
    repository: example/workspace
    roleArn: arn:aws:iam::000000000000:role/publish
    platforms: [aarch64-linux]
  deploy:
    - environment: staging
      githubEnvironment: lambda-staging
      roleArn: arn:aws:iam::000000000000:role/deploy
      functions: [example-worker, example-subscriber]
`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			golden, err := filepath.Abs(filepath.Join("testdata", "rust-service-"+tc.name+".golden"))
			if err != nil {
				t.Fatal(err)
			}
			var cfg Config
			if err := yaml.Unmarshal([]byte("name: example-service\ntemplate: rust-service\n"+tc.yaml), &cfg); err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			out := filepath.Join(root, "out")
			if err := os.Mkdir(out, 0o750); err != nil {
				t.Fatal(err)
			}
			t.Chdir(out)
			tpl, err := cfg.GetTemplater()
			if err != nil {
				t.Fatal(err)
			}
			if err := tpl.Render(); err != nil {
				t.Fatal(err)
			}
			terraformModuleCompareGolden(t, golden, terraformModuleSnapshot(t, root))
		})
	}
}

func TestRustServiceProofPublishGates(t *testing.T) {
	fixture, err := os.ReadFile("../../examples/rust-service-proof/build-configs.yaml")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := os.ReadFile("../../.github/workflows/rust-service-proof.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := yaml.Unmarshal(fixture, &cfg); err != nil {
		t.Fatal(err)
	}
	var proof visibilityWorkflow
	if err := yaml.Unmarshal(workflow, &proof); err != nil {
		t.Fatal(err)
	}

	// The isolated proof must activate the same environment as generated CI.
	var isolatedCheck bool
	for _, step := range proof.Jobs["package-image"].Steps {
		if strings.Contains(step.Run, "vorpal build --path "+cfg.DevEnvironment()) &&
			strings.Contains(step.Run, "docker run") &&
			strings.Contains(step.Run, "just build test lint") {
			isolatedCheck = true
		}
	}
	if !isolatedCheck {
		t.Fatal("expected a container check using the generated Rust dev environment")
	}

	generated := visibilityRender(t, cfg, ".github/workflows/ci.yaml")
	assertServiceConcurrency(t, generated, RustServiceName)
	const mainOnly = "${{ (github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository) && (github.event_name == 'push' && github.ref == 'refs/heads/main') }}"
	for _, name := range []string{"push-amd64", "push-arm64", "merge"} {
		job := generated.Jobs[name]
		if job.If != mainOnly || proof.Jobs[name].If != job.If {
			t.Errorf("%s publish gate must match the generated main-only gate: generated %q, proof %q", name, job.If, proof.Jobs[name].If)
		}
		if job.Permissions["id-token"] != "write" {
			t.Errorf("%s needs OIDC permissions for ECR", name)
		}
	}
	for job, runner := range map[string]string{
		"build-amd64": PublicRunner,
		"build-arm64": PublicARM64Runner,
	} {
		if got := generated.Jobs[job].RunsOn; got != runner {
			t.Errorf("%s runner = %q, want %q", job, got, runner)
		}
	}
	cfg.Visibility = VisibilityPrivate
	private := visibilityRender(t, cfg, ".github/workflows/ci.yaml")
	for job, runner := range map[string]string{
		"check":       PrivateKubernetesRunner,
		"build-amd64": PrivateKubernetesRunner,
		"build-arm64": PrivateKubernetesARM64Runner,
	} {
		if got := private.Jobs[job].RunsOn; got != runner {
			t.Errorf("%s runner = %q, want %q", job, got, runner)
		}
		if got := private.Jobs[job].Permissions["id-token"]; got != "" {
			t.Errorf("%s grants id-token: %s", job, got)
		}
	}
}

func TestRustServiceLambdaDeployRequiresCheckAndPublish(t *testing.T) {
	for _, tc := range []struct {
		name, platforms, platform, publish string
	}{
		{name: "single-amd64", platforms: "x86_64-linux", publish: "push-amd64"},
		{name: "single-arm64", platforms: "aarch64-linux", publish: "push-arm64"},
		{name: "multi-platform", platforms: "x86_64-linux, aarch64-linux", platform: "      platform: aarch64-linux\n", publish: "merge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg Config
			input := `name: example
template: rust-service
parameters:
  image:
    repository: example/service
    roleArn: arn:aws:iam::000000000000:role/publish
    platforms: [` + tc.platforms + `]
  deploy:
    - environment: staging
      roleArn: arn:aws:iam::000000000000:role/deploy
      functions: [example-worker]
      if: ${{ always() || github.actor == 'example' }}
` + tc.platform
			if err := yaml.Unmarshal([]byte(input), &cfg); err != nil {
				t.Fatal(err)
			}
			workflow := visibilityRender(t, cfg, ".github/workflows/ci.yaml")
			job := workflow.Jobs["deploy-staging"]
			needs, ok := job.Needs.([]any)
			if !ok || len(needs) != 2 || needs[0] != "check" || needs[1] != tc.publish {
				t.Fatalf("deploy needs = %v, want [check, %s]", job.Needs, tc.publish)
			}
			want := "${{ (github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository) && (github.event_name == 'push' && github.ref == 'refs/heads/main' && !cancelled() && needs.check.result == 'success' && needs." + tc.publish + ".result == 'success' && (always() || github.actor == 'example')) }}"
			if job.If != want {
				t.Fatalf("deploy condition = %q, want %q", job.If, want)
			}
		})
	}
}

func TestRustServiceLambdaDeployWaitsForUpdate(t *testing.T) {
	if _, err := exec.LookPath("just"); err != nil {
		t.Skip("just is required to run the generated recipe")
	}
	root := t.TempDir()
	t.Chdir(root)
	cfg := NewRustServiceConfig(Config{Name: "example"})
	cfg.Image.Repository = "example/service"
	cfg.Image.RoleARN = "arn:aws:iam::000000000000:role/publish"
	cfg.Image.Platforms = []string{"aarch64-linux"}
	cfg.Deploy = []rustServiceDeployment{{
		DeployConfig: DeployConfig{Environment: "staging", RoleARN: cfg.Image.RoleARN, Region: cfg.Image.Region},
		Functions:    []string{"example-worker"},
	}}
	if err := cfg.Render(); err != nil {
		t.Fatal(err)
	}

	writeVorpalShellTestExecutable(t, filepath.Join(root, "aws"), `#!/bin/sh
printf '%s\n' "$*" >> "$AWS_CALLS"
case "$2" in
  update-function-code|wait) test "$2" != "$FAIL_OPERATION" ;;
  *) exit 2 ;;
esac
`)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	const image = "example.invalid/service:abcdef0-arm64"
	const function = "-worker"
	const update = "lambda update-function-code --function-name=" + function + " --image-uri " + image + " --query CodeSha256 --output text"
	const wait = "lambda wait function-updated --function-name=" + function
	for _, tc := range []struct {
		name, fail, want string
	}{
		{"success", "", update + "\n" + wait},
		{"update fails", "update-function-code", update},
		{"wait fails", "wait", update + "\n" + wait},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAIL_OPERATION", tc.fail)
			log := filepath.Join(t.TempDir(), "aws-calls")
			t.Setenv("AWS_CALLS", log)
			out, runErr := exec.Command("just", "--", "deploy", function, image).CombinedOutput()
			if (runErr != nil) != (tc.fail != "") {
				t.Fatalf("deploy error = %v for failing operation %q:\n%s", runErr, tc.fail, out)
			}
			calls, err := os.ReadFile(log) //nolint:gosec // the AWS stub writes this test-local log
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(string(calls)); got != tc.want {
				t.Errorf("AWS calls = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRustServiceRejectsInvalidWorkspaceOrDeploy(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*RustServiceConfig)
		want string
	}{
		{"empty programs", func(c *RustServiceConfig) { c.Programs = []rustServiceProgram{} }, "at least one program"},
		{"packages only", func(c *RustServiceConfig) { c.Packages = []string{"shared"} }, "at least one program"},
		{"invalid package", func(c *RustServiceConfig) { c.Programs = []rustServiceProgram{{Name: "worker", Package: "../app"}} }, "package"},
		{"duplicate program", func(c *RustServiceConfig) {
			c.Programs = []rustServiceProgram{{Name: "worker", Package: "app"}, {Name: "worker", Package: "another"}}
		}, "duplicate binary"},
		{"deploy without image", func(c *RustServiceConfig) {
			c.Deploy = []rustServiceDeployment{{DeployConfig: DeployConfig{Environment: "staging"}}}
		}, "requires image.repository"},
		{"deploy without functions", func(c *RustServiceConfig) {
			c.Image.Repository, c.Image.RoleARN = "example/service", "arn:aws:iam::000000000000:role/publish"
			c.Image.Platforms = []string{"aarch64-linux"}
			c.Deploy = []rustServiceDeployment{{DeployConfig: DeployConfig{Environment: "staging", RoleARN: c.Image.RoleARN, Region: c.Image.Region}}}
		}, "at least one Lambda function"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewRustServiceConfig(Config{Name: "example"})
			tc.edit(&cfg)
			if err := cfg.validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validate() = %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestRustServiceLambdaFunctionNames(t *testing.T) {
	for _, tc := range []struct {
		name  string
		valid bool
	}{
		{"worker", true},
		{"2fa-worker", true},
		{"_worker", true},
		{"-worker", true},
		{"Worker", true},
		{strings.Repeat("x", 64), true},
		{strings.Repeat("x", 65), false},
		{"", false},
		{"worker/name", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewRustServiceConfig(Config{Name: "example"})
			cfg.Image.Repository = "example/service"
			cfg.Image.RoleARN = "arn:aws:iam::000000000000:role/publish"
			cfg.Image.Platforms = []string{"aarch64-linux"}
			cfg.Deploy = []rustServiceDeployment{{
				DeployConfig: DeployConfig{Environment: "staging", RoleARN: cfg.Image.RoleARN, Region: cfg.Image.Region},
				Functions:    []string{tc.name},
			}}
			err := cfg.validate()
			if tc.valid && err != nil {
				t.Fatalf("valid Lambda function name rejected: %v", err)
			}
			if !tc.valid && (err == nil || !strings.Contains(err.Error(), "invalid Lambda function name")) {
				t.Fatalf("expected invalid Lambda function name error, got %v", err)
			}
		})
	}
}

func TestRustServiceRejectsInvalidBinary(t *testing.T) {
	for _, binary := range []string{"../outside", "bad'command", "example-dev", "example-image"} {
		t.Run(binary, func(t *testing.T) {
			cfg := NewRustServiceConfig(Config{Name: "example"})
			cfg.Binary = binary
			cfg.Image.Repository = "example/service"
			cfg.Image.RoleARN = "arn:aws:iam::000000000000:role/publish"
			if err := cfg.validate(); err == nil {
				t.Errorf("accepted invalid binary %q", binary)
			}
		})
	}
}

func TestRustServiceRejectsNonRelativeIncludes(t *testing.T) {
	for _, include := range []string{"", ".", "/proto", "./proto", "src/../proto", "../proto"} {
		cfg := NewRustServiceConfig(Config{Name: "example"})
		cfg.Vorpal.Includes = []string{include}
		if err := cfg.validate(); err == nil {
			t.Errorf("accepted invalid vorpal.includes entry %q", include)
		}
	}
}
