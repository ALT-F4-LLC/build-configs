package config

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The terraform snapshots pin every rendered file. They reuse the -update flag
// and the snapshot helpers from terraform_module_snapshot_test.go.
func TestTerraformSnapshot(t *testing.T) {
	schedule := "0 6 * * 1"

	for _, tc := range []struct {
		name   string
		golden string
		config func() TerraformConfig
	}{
		{
			name:   "default",
			golden: "terraform-default.golden",
			config: func() TerraformConfig {
				return NewTerraformConfig(Config{Name: "example", Template: TerraformName})
			},
		},
		{
			name:   "protected plan and apply",
			golden: "terraform-plan-in-apply.golden",
			config: func() TerraformConfig {
				cfg := NewTerraformConfig(Config{Name: "example", Template: TerraformName})
				cfg.GitHub.PlanInApply = true
				cfg.GitHub.SerializePlans = true
				return cfg
			},
		},
		{
			name:   "schedule env",
			golden: "terraform-full.golden",
			config: func() TerraformConfig {
				cfg := NewTerraformConfig(Config{Name: "example", Template: TerraformName})
				cfg.Schedule = &schedule
				cfg.GitHub.Env = map[string]string{"TF_VAR_example": "value"}
				return cfg
			},
		},
		{
			name:   "terraform-aws-gha-iam",
			golden: "terraform-aws-gha-iam.golden",
			config: func() TerraformConfig {
				cfg := NewTerraformConfig(Config{Name: "terraform-aws-gha-iam", Template: TerraformName})
				cfg.GitHub.AppToken = true
				cfg.GitHub.RunsOn = "altf4llc"
				return cfg
			},
		},
		{
			name:   "private modules",
			golden: "terraform-private-modules.golden",
			config: func() TerraformConfig {
				cfg := NewTerraformConfig(Config{Name: "example", Template: TerraformName})
				cfg.GitHub.PrivateModules = []string{"module-one", "module-two"}
				return cfg
			},
		},
		{
			name:   "custom OIDC and secrets",
			golden: "terraform-custom-config.golden",
			config: func() TerraformConfig {
				cfg := NewTerraformConfig(Config{Name: "terraform-custom-config", Template: TerraformName})
				cfg.GitHub.RunsOn = "altf4llc"
				cfg.GitHub.Env = map[string]string{
					"TF_VAR_deployment_token": "${{ secrets.DEPLOYMENT_TOKEN }}", // #nosec G101 -- GitHub secret expression, not a literal credential
					"TF_VAR_region":           "us-east-1",
				}
				cfg.Role.PlanARN = "arn:aws:iam::111122223333:role/custom-plan"
				cfg.Role.ApplyARN = "arn:aws:iam::111122223333:role/custom-apply"
				cfg.Role.Region = "eu-west-1"
				cfg.Vorpal.Tools = []string{"terraform-docs:0.20.0"}
				return cfg
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			golden, err := filepath.Abs(filepath.Join("testdata", tc.golden))
			if err != nil {
				t.Fatalf("resolve golden path: %v", err)
			}

			root := t.TempDir()
			out := filepath.Join(root, "out")
			if err := os.Mkdir(out, 0o750); err != nil {
				t.Fatalf("create render dir: %v", err)
			}
			t.Chdir(out)

			if err := tc.config().Render(); err != nil {
				t.Fatalf("Render: %v", err)
			}
			if _, err := os.Stat("package.json"); err != nil {
				t.Fatalf("Render did not write default package.json in %s: %v", out, err)
			}

			terraformModuleCompareGolden(t, golden, terraformModuleSnapshot(t, root))
		})
	}
}

func TestTerraformEKSAddonRenovateConfig(t *testing.T) {
	config := Config{
		Name:       "example",
		Template:   TerraformName,
		Parameters: map[string]any{"renovateEksAddons": true},
	}
	templater, err := config.GetTemplater()
	if err != nil {
		t.Fatalf("load Terraform options: %v", err)
	}
	t.Chdir(t.TempDir())
	if err := templater.Render(); err != nil {
		t.Fatalf("render Terraform configs: %v", err)
	}

	standard := terraformVorpalReadFile(t, ".github/renovate.json")
	eks := terraformVorpalReadFile(t, ".github/renovate-eks.json")
	if strings.Contains(standard, "aws-eks-addon") || !strings.Contains(eks, `"datasourceTemplate": "aws-eks-addon"`) {
		t.Error("the EKS addon datasource must only be present in the separate Renovate config")
	}

	var renovate struct {
		CustomManagers []struct {
			MatchStrings []string `json:"matchStrings"`
		} `json:"customManagers"`
	}
	if err := json.Unmarshal([]byte(eks), &renovate); err != nil {
		t.Fatalf("parse generated EKS Renovate config: %v", err)
	}
	if len(renovate.CustomManagers) != 1 || len(renovate.CustomManagers[0].MatchStrings) != 1 {
		t.Fatal("expected one EKS add-on regex manager with one pattern")
	}
	pattern, err := regexp.Compile(renovate.CustomManagers[0].MatchStrings[0])
	if err != nil {
		t.Fatalf("compile EKS add-on pattern: %v", err)
	}
	depNameIndex := pattern.SubexpIndex("depName")
	if depNameIndex < 0 {
		t.Fatal("pattern must capture depName")
	}
	pins := `# renovate: eksAddonsFilter={"kubernetesVersion":"1.36","addonName":"aws-ebs-csi-driver"}
addon_version = "v1.68.1-eksbuild.1"
# renovate: eksAddonsFilter={"addonName": "cert-manager", "kubernetesVersion": "1.36"}
addon_version = "v1.21.3-eksbuild.1"`
	var names []string
	for _, match := range pattern.FindAllStringSubmatch(pins, -1) {
		names = append(names, match[depNameIndex])
	}
	if want := []string{"aws-ebs-csi-driver", "cert-manager"}; !slices.Equal(names, want) {
		t.Errorf("dependency names = %q, want %q", names, want)
	}
}

func TestTerraformEntraExampleSnapshot(t *testing.T) {
	tf := terraformEntraExampleConfig(t)

	golden, err := filepath.Abs(filepath.Join("testdata", "terraform-entra.golden"))
	if err != nil {
		t.Fatalf("resolve golden path: %v", err)
	}
	root := t.TempDir()
	out := filepath.Join(root, "out")
	if err := os.Mkdir(out, 0o750); err != nil {
		t.Fatalf("create render dir: %v", err)
	}
	t.Chdir(out)
	if err := tf.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	var workflow struct {
		Jobs map[string]terraformPlanJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(terraformVorpalReadFile(t, terraformCIWorkflowPath)), &workflow); err != nil {
		t.Fatalf("parse Entra example workflow: %v", err)
	}
	_, upload := terraformPlanFindStep(workflow.Jobs["plan"], func(s terraformPlanStep) bool {
		return strings.HasPrefix(s.Uses, "actions/upload-artifact@") && s.With["name"] == "tf-plan"
	})
	if want := terraformPlanChecksPassed + " && (github.ref == 'refs/heads/main')"; upload.If != want {
		t.Errorf("Entra plan artifact if = %q, want %q", upload.If, want)
	}
	if upload.With["retention-days"] != "1" {
		t.Errorf("Entra plan artifact retention-days = %q, want 1", upload.With["retention-days"])
	}
	terraformModuleCompareGolden(t, golden, terraformModuleSnapshot(t, root))
}

func TestTerraformEntraExampleJustfileParsesAndPassesDopplerHelperChecks(t *testing.T) {
	requireTerraformTestCommands(t, "just", "bash", "jq")

	tf := terraformEntraExampleConfig(t)
	helperTest, err := os.ReadFile(filepath.Join("testdata", "terraform-entra-doppler-login.sh"))
	if err != nil {
		t.Fatalf("read copied Doppler helper test: %v", err)
	}

	root := t.TempDir()
	t.Chdir(root)
	if err := tf.Render(); err != nil {
		t.Fatalf("Render Entra example: %v", err)
	}

	cmd := exec.Command("just", "--list")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("just could not parse the generated justfile: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "doppler-login") {
		t.Fatalf("generated justfile does not list doppler-login:\n%s", output)
	}

	testsDir := filepath.Join(root, "tests")
	if err := os.Mkdir(testsDir, 0o750); err != nil {
		t.Fatalf("create isolated tests directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(testsDir, "doppler-login.sh"), helperTest, 0o600); err != nil { //nolint:gosec // writes the helper into this test's isolated temp directory
		t.Fatalf("copy Doppler helper test: %v", err)
	}
	cmd = exec.Command("bash", "tests/doppler-login.sh")
	output, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Doppler helper test failed against the generated justfile: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "Doppler login checks passed") {
		t.Fatalf("Doppler helper test did not report success:\n%s", output)
	}
}

func TestTerraformEntraOwnerGuardBlocksPlanAndApply(t *testing.T) {
	requireTerraformTestCommands(t, "just", "jq")

	tf := terraformEntraExampleConfig(t)
	root := t.TempDir()
	t.Chdir(root)
	if err := tf.Render(); err != nil {
		t.Fatalf("Render Entra example: %v", err)
	}

	binDir := filepath.Join(root, "bin")
	if err := os.Mkdir(binDir, 0o750); err != nil {
		t.Fatalf("create mock bin directory: %v", err)
	}
	terraform := filepath.Join(binDir, "terraform")
	if err := os.WriteFile(terraform, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$TERRAFORM_CALL_LOG\"\n"), 0o700); err != nil { //nolint:gosec // the fake terraform command must be executable for the guard test
		t.Fatalf("write mock terraform: %v", err)
	}

	for _, recipe := range []string{"plan", "apply"} {
		logPath := filepath.Join(root, recipe+".terraform.log")
		cmd := exec.Command("just", recipe) //nolint:gosec // recipe is selected from the fixed plan/apply list above
		cmd.Dir = root
		cmd.Env = []string{
			"PATH=" + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
			"GITHUB_ACTIONS=true",
			"TF_VAR_owners=[]",
			"TERRAFORM_CALL_LOG=" + logPath,
		}
		output, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("just %s succeeded with an empty owners list:\n%s", recipe, output)
		}
		if !strings.Contains(string(output), "TF_VAR_owners must be a non-empty JSON list") {
			t.Fatalf("just %s failed without the owners guard message:\n%s", recipe, output)
		}
		if _, err := os.Stat(logPath); !os.IsNotExist(err) {
			t.Fatalf("just %s invoked Terraform despite the failed owners guard (stat error: %v)", recipe, err)
		}
	}
}

func requireTerraformTestCommands(t *testing.T, commands ...string) {
	t.Helper()
	for _, command := range commands {
		if _, err := exec.LookPath(command); err != nil {
			t.Skipf("Terraform test requires %s on PATH: %v", command, err)
		}
	}
}

func terraformEntraExampleConfig(t *testing.T) TerraformConfig {
	t.Helper()
	manifest, err := os.ReadFile(filepath.Join("..", "..", "examples", "terraform-entra", "build-configs.yaml"))
	if err != nil {
		t.Fatalf("read Entra example: %v", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(manifest, &cfg); err != nil {
		t.Fatalf("parse Entra example: %v", err)
	}
	templater, err := cfg.GetTemplater()
	if err != nil {
		t.Fatalf("get Entra templater: %v", err)
	}
	tf, ok := templater.(TerraformConfig)
	if !ok {
		t.Fatalf("Entra templater = %T, want TerraformConfig", templater)
	}
	return tf
}
