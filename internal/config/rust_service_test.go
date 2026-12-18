package config

import (
	"os"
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
			strings.Contains(step.Run, "just check") {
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
