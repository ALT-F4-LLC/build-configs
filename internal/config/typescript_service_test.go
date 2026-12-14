package config

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const typeScriptServicePublishRole = "arn:aws:iam::677459762413:role/altf4llc-gha-agentic-mcp-services"

func typeScriptServiceImageConfig() TypeScriptServiceConfig {
	cfg := NewTypeScriptServiceConfig(Config{Name: "agentic-mcp-services", Template: TypeScriptServiceName})
	cfg.Services = []string{"agent-mcp"}
	cfg.Image.Repository = "agentic-mcp-services/agent-mcp"
	cfg.Image.RoleARN = typeScriptServicePublishRole
	return cfg
}

func typeScriptServiceRender(t *testing.T, cfg TypeScriptServiceConfig) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := cfg.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
}

func TestTypeScriptServiceArrayLiteralsRespectBiomeLineWidth(t *testing.T) {
	if got, want := typeScriptStringArrayLiteral("const services = ", []string{"api", "constructor"}), `["api", "constructor"]`; got != want {
		t.Errorf("compact services = %q, want %q", got, want)
	}

	longService := strings.Repeat("a", 90)
	if got, want := typeScriptStringArrayLiteral("const services = ", []string{longService, "another"}), "[\n  \""+longService+"\",\n  \"another\",\n]"; got != want {
		t.Errorf("expanded services = %q, want %q", got, want)
	}

	if got := typeScriptArrayLiteral("const imageTargets: ImageTarget[] = ", nil); got != "[]" {
		t.Errorf("empty image targets = %q, want []", got)
	}
}

func TestTypeScriptServiceDefaultsAndConfigLoad(t *testing.T) {
	cfg := NewTypeScriptServiceConfig(Config{Name: "agentic-mcp-services", Template: TypeScriptServiceName})
	if !slices.Equal(cfg.Services, []string{"agentic-mcp-services"}) {
		t.Errorf("services = %q, want [name]", cfg.Services)
	}
	if cfg.Entrypoint != "src/main.ts" {
		t.Errorf("entrypoint = %q, want src/main.ts", cfg.Entrypoint)
	}
	if cfg.Image.Rootfs != serviceDefaultRootfs {
		t.Errorf("image.rootfs = %q, want %q", cfg.Image.Rootfs, serviceDefaultRootfs)
	}
	if !slices.Equal(cfg.Image.Platforms, []string{"x86_64-linux", "aarch64-linux"}) {
		t.Errorf("image.platforms = %q, want both Linux systems", cfg.Image.Platforms)
	}
	if cfg.Image.Account != DefaultAccount || cfg.Image.Region != DefaultRegion {
		t.Errorf("image defaults = %s/%s, want %s/%s", cfg.Image.Account, cfg.Image.Region, DefaultAccount, DefaultRegion)
	}

	t.Chdir(t.TempDir())
	contents := `name: agentic-mcp-services
template: typescript-service
parameters:
  services: [agent-mcp]
  entrypoint: src/main.ts
  entrypoints:
    agent-mcp: src/agent-mcp.ts
  image:
    repository: agentic-mcp-services/agent-mcp
    roleArn: arn:aws:iam::677459762413:role/agentic-mcp-services-publish
`
	if err := os.WriteFile("build-configs.yaml", []byte(contents), 0o600); err != nil {
		t.Fatalf("write build-configs.yaml: %v", err)
	}
	loaded, err := New("build-configs.yaml")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	templater, err := loaded.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	service, ok := templater.(TypeScriptServiceConfig)
	if !ok {
		t.Fatalf("templater is %T, want TypeScriptServiceConfig", templater)
	}
	if !slices.Equal(service.Services, []string{"agent-mcp"}) || service.Entrypoint != "src/main.ts" || service.Entrypoints["agent-mcp"] != "src/agent-mcp.ts" {
		t.Errorf("loaded services/entrypoints = %q/%q/%q", service.Services, service.Entrypoint, service.Entrypoints["agent-mcp"])
	}
	if !slices.Equal(service.Image.Platforms, []string{"x86_64-linux", "aarch64-linux"}) {
		t.Errorf("omitted platforms = %q, want both native targets", service.Image.Platforms)
	}
}

func TestTypeScriptServiceEntrypointsArePerService(t *testing.T) {
	cfg := NewTypeScriptServiceConfig(Config{Name: "demo", Template: TypeScriptServiceName})
	cfg.Services = []string{"api", "constructor"}
	cfg.Entrypoints = map[string]string{"api": "api/main.ts"}
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if got := cfg.entrypointForService("api"); got != "api/main.ts" {
		t.Errorf("api entrypoint = %q, want api/main.ts", got)
	}
	if got := cfg.entrypointForService("constructor"); got != "src/main.ts" {
		t.Errorf("constructor fallback entrypoint = %q, want src/main.ts", got)
	}
	if !slices.Contains(cfg.SourceIncludes(), "api") {
		t.Errorf("source includes %q omit api entrypoint directory", cfg.SourceIncludes())
	}

	typeScriptServiceRender(t, cfg)
	program, err := os.ReadFile("src/vorpal.ts")
	if err != nil {
		t.Fatalf("read generated program: %v", err)
	}
	for _, want := range []string{
		`"api": "api/main.ts"`,
		"entrypointForService(target)",
		"entrypointForService(service)",
		"Object.hasOwn(entrypoints, service) ? entrypoints[service] : undefined",
	} {
		if !strings.Contains(string(program), want) {
			t.Errorf("generated program omits %q", want)
		}
	}

	programText := string(program)
	resolverStart := strings.Index(programText, "const entrypoint = ")
	resolverEnd := strings.Index(programText, "const sourceIncludes = ")
	if resolverStart < 0 || resolverEnd < resolverStart {
		t.Fatal("generated program does not contain the entrypoint resolver")
	}
	resolver := programText[resolverStart:resolverEnd] + `
console.log(JSON.stringify([
  entrypointForService("constructor"),
  entrypointForService("api"),
]));
`
	resolverPath := filepath.Join(t.TempDir(), "entrypoint-resolver.ts")
	if err := os.WriteFile(resolverPath, []byte(resolver), 0o600); err != nil { //nolint:gosec // Test-local output path is under t.TempDir.
		t.Fatalf("write rendered resolver: %v", err)
	}
	cmd := exec.Command("bun", resolverPath) //nolint:gosec // Executes the temporary resolver generated by this test.
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("evaluate rendered resolver: %v\n%s", err, output)
	}
	if got, want := strings.TrimSpace(string(output)), `["src/main.ts","api/main.ts"]`; got != want {
		t.Errorf("rendered resolver output = %s, want %s", got, want)
	}

	justfile, err := os.ReadFile("justfile")
	if err != nil {
		t.Fatalf("read generated justfile: %v", err)
	}
	for _, want := range []string{
		`"api") entrypoint="api/main.ts" ;;`,
		`bun build --compile "$entrypoint" --outfile "dist/$service/$service"`,
	} {
		if !strings.Contains(string(justfile), want) {
			t.Errorf("generated justfile omits %q", want)
		}
	}
}

func TestTypeScriptServiceJustRecipesInstallAndPackageNatively(t *testing.T) {
	typeScriptServiceRender(t, typeScriptServiceImageConfig())
	justfile, err := os.ReadFile("justfile")
	if err != nil {
		t.Fatalf("read generated justfile: %v", err)
	}
	contents := string(justfile)
	for _, want := range []string{
		"check: install lint typecheck",
		"build service: install",
		"package-image:",
		"rumdl check --no-cache --deny-config-warnings --exclude \"node_modules\" .",
	} {
		if !strings.Contains(contents, want) {
			t.Errorf("generated justfile omits %q", want)
		}
	}
	for _, unwanted := range []string{"package-image system=", "target_system", "arch="} {
		if strings.Contains(contents, unwanted) {
			t.Errorf("generated justfile unexpectedly contains %q", unwanted)
		}
	}
}

func TestTypeScriptServiceRunnerDefaultsAndOverrides(t *testing.T) {
	for _, tc := range []struct {
		name       string
		visibility string
		system     string
		want       string
	}{
		{"private amd64", VisibilityPrivate, "x86_64-linux", PrivateKubernetesRunner},
		{"private arm64", VisibilityPrivate, "aarch64-linux", PrivateKubernetesARM64Runner},
		{"public amd64", VisibilityPublic, "x86_64-linux", PublicRunner},
		{"public arm64", VisibilityPublic, "aarch64-linux", PublicARM64Runner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewTypeScriptServiceConfig(Config{Name: "demo", Visibility: tc.visibility})
			wantJobRunner := PrivateKubernetesRunner
			if tc.visibility == VisibilityPublic {
				wantJobRunner = PublicRunner
			}
			for _, job := range []string{"check", "build", "merge"} {
				if got := cfg.RunnerForJob(job); got != wantJobRunner {
					t.Errorf("RunnerForJob(%s) = %q, want %q", job, got, wantJobRunner)
				}
			}
			if got := cfg.RunnerForPlatform("build-"+tc.system, tc.system); got != tc.want {
				t.Errorf("RunnerForPlatform = %q, want %q", got, tc.want)
			}
		})
	}

	cfg := NewTypeScriptServiceConfig(Config{Name: "demo", Visibility: VisibilityPublic})
	cfg.GitHub.RunsOn = "custom-runner"
	if got := cfg.RunnerForPlatform("build-arm64", "aarch64-linux"); got != "custom-runner" {
		t.Errorf("repository override = %q, want custom-runner", got)
	}
	cfg.GitHub.Jobs = map[string]GitHubJobRunnerConfig{"build-arm64": {RunsOn: "job-runner"}}
	if got := cfg.RunnerForPlatform("build-arm64", "aarch64-linux"); got != "job-runner" {
		t.Errorf("job override = %q, want job-runner", got)
	}
	cfg.GitHub.Jobs = map[string]GitHubJobRunnerConfig{"merge": {RunsOn: "merge-runner"}}
	if got := cfg.RunnerForJob("merge"); got != "merge-runner" {
		t.Errorf("non-architecture job override = %q, want merge-runner", got)
	}
	cfg.GitHub.RunsOn = PrivateRunner
	cfg.GitHub.Jobs = nil
	if got := cfg.VorpalSetupStepForJob("check", 6); got != "" {
		t.Errorf("legacy private runner setup = %q, want no setup", got)
	}
}

func TestTypeScriptServiceValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*TypeScriptServiceConfig)
		want   string
	}{
		{"empty services", func(c *TypeScriptServiceConfig) { c.Services = nil }, "services is empty"},
		{"invalid service", func(c *TypeScriptServiceConfig) { c.Services = []string{"Agent MCP"} }, "service"},
		{"duplicate service", func(c *TypeScriptServiceConfig) { c.Services = []string{"agent-mcp", "agent-mcp"} }, "unique"},
		{"unsafe entrypoint", func(c *TypeScriptServiceConfig) { c.Entrypoint = "../main.ts" }, "entrypoint"},
		{"wrong entrypoint extension", func(c *TypeScriptServiceConfig) { c.Entrypoint = "src/main.js" }, "entrypoint"},
		{"root-level entrypoint", func(c *TypeScriptServiceConfig) { c.Entrypoint = "main.ts" }, "entrypoint must be inside a directory such as src/"},
		{"reserved generated entrypoint", func(c *TypeScriptServiceConfig) { c.Entrypoint = "src/vorpal.ts" }, "reserved for the generated Vorpal program"},
		{"unsafe service entrypoint", func(c *TypeScriptServiceConfig) { c.Entrypoints = map[string]string{"agent-mcp": "../main.ts"} }, "entrypoints"},
		{"wrong service entrypoint extension", func(c *TypeScriptServiceConfig) { c.Entrypoints = map[string]string{"agent-mcp": "src/main.js"} }, "entrypoints"},
		{"root-level service entrypoint", func(c *TypeScriptServiceConfig) { c.Entrypoints = map[string]string{"agent-mcp": "api.ts"} }, "entrypoint must be inside a directory such as src/"},
		{"reserved generated service entrypoint", func(c *TypeScriptServiceConfig) { c.Entrypoints = map[string]string{"agent-mcp": "src/vorpal.ts"} }, "reserved for the generated Vorpal program"},
		{"entrypoint map names unknown service", func(c *TypeScriptServiceConfig) { c.Entrypoints = map[string]string{"other": "src/other.ts"} }, "not listed in services"},
		{"duplicate fallback entrypoint", func(c *TypeScriptServiceConfig) { c.Services = []string{"api", "worker"} }, "same entrypoint"},
		{"duplicate resolved entrypoint", func(c *TypeScriptServiceConfig) {
			c.Services = []string{"api", "worker"}
			c.Entrypoints = map[string]string{"api": "src/shared.ts", "worker": "src/shared.ts"}
		}, "same entrypoint"},
		{"invalid rootfs", func(c *TypeScriptServiceConfig) { c.Image.Rootfs = "not-an-alias" }, "image.rootfs"},
		{"platform list empty", func(c *TypeScriptServiceConfig) { c.Image.Platforms = nil }, "image.platforms is empty"},
		{"unsupported platform", func(c *TypeScriptServiceConfig) { c.Image.Platforms = []string{"aarch64-darwin"} }, "unsupported platform"},
		{"duplicate platform", func(c *TypeScriptServiceConfig) { c.Image.Platforms = []string{"aarch64-linux", "aarch64-linux"} }, "duplicate platform"},
		{"invalid image repository", func(c *TypeScriptServiceConfig) { c.Image.Repository = "Org/Bad" }, "image.repository"},
		{"missing image role", func(c *TypeScriptServiceConfig) { c.Image.RoleARN = "" }, "image.roleArn"},
		{"invalid environment", func(c *TypeScriptServiceConfig) { c.Image.GithubEnvironment = "prod/environment" }, "githubEnvironment"},
		{"smoke test requires image repository", func(c *TypeScriptServiceConfig) {
			c.Image.Repository = ""
			c.Image.SmokeTest = []string{"agent-mcp", "--help"}
		}, "image.smokeTest requires image.repository"},
		{"smoke test requires executable", func(c *TypeScriptServiceConfig) {
			c.Image.SmokeTest = []string{"", "--help"}
		}, "non-empty executable"},
		{"smoke test rejects NUL", func(c *TypeScriptServiceConfig) {
			c.Image.SmokeTest = []string{"agent-mcp", "bad\x00arg"}
		}, "NUL byte"},
		{"smoke test rejects invalid UTF-8", func(c *TypeScriptServiceConfig) {
			c.Image.SmokeTest = []string{"agent-mcp", string([]byte{0xff})}
		}, "valid UTF-8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := typeScriptServiceImageConfig()
			tc.mutate(&cfg)
			err := cfg.validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validate error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestTypeScriptServiceSmokeTestOmissionAndEmptyYAML(t *testing.T) {
	for _, tc := range []struct {
		name           string
		smokeTestYAML  string
		wantSmokeIsNil bool
	}{
		{name: "omitted", wantSmokeIsNil: true},
		{name: "explicit empty", smokeTestYAML: "    smokeTest: []\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configYAML := "name: demo\n" +
				"template: " + TypeScriptServiceName + "\n" +
				"parameters:\n" +
				"  image:\n" +
				"    repository: example/service\n" +
				"    roleArn: " + typeScriptServicePublishRole + "\n" +
				tc.smokeTestYAML
			var config Config
			if err := yaml.Unmarshal([]byte(configYAML), &config); err != nil {
				t.Fatalf("parse config YAML: %v", err)
			}
			templater, err := config.GetTemplater()
			if err != nil {
				t.Fatalf("GetTemplater: %v", err)
			}
			service, ok := templater.(TypeScriptServiceConfig)
			if !ok {
				t.Fatalf("templater is %T, want TypeScriptServiceConfig", templater)
			}
			if gotNil := service.Image.SmokeTest == nil; gotNil != tc.wantSmokeIsNil {
				t.Fatalf("image.smokeTest nil = %t, want %t", gotNil, tc.wantSmokeIsNil)
			}
			err = service.validate()
			if tc.wantSmokeIsNil {
				if err != nil {
					t.Fatalf("omitted smokeTest should validate: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "non-empty argv array") {
				t.Fatalf("explicit empty smokeTest validation error = %v, want non-empty argv array", err)
			}
		})
	}
}

func TestTypeScriptServiceImageTargetsUseStableSystemAndArchNames(t *testing.T) {
	cfg := typeScriptServiceImageConfig()
	cfg.Image.Platforms = []string{"aarch64-linux", "x86_64-linux"}
	targets := cfg.ImageTargets()
	if len(targets) != 2 {
		t.Fatalf("ImageTargets returned %d entries, want 2", len(targets))
	}
	if targets[0].System != "x86_64-linux" || targets[0].Arch != "amd64" || targets[0].BuildJob != "build-amd64" {
		t.Errorf("amd64 target = %+v", targets[0])
	}
	if targets[0].ImageArtifact != "agentic-mcp-services-image" {
		t.Errorf("amd64 image artifact = %q, want stable service image name", targets[0].ImageArtifact)
	}
	if targets[1].System != "aarch64-linux" || targets[1].Arch != "arm64" || targets[1].BuildJob != "build-arm64" {
		t.Errorf("arm64 target = %+v", targets[1])
	}
	if targets[1].ImageArtifact != targets[0].ImageArtifact {
		t.Errorf("architecture image artifacts differ: %q vs %q", targets[0].ImageArtifact, targets[1].ImageArtifact)
	}
}

func roleAssumptions(job visibilityJob) []string {
	var roles []string
	for _, step := range job.Steps {
		if step.Uses == visibilityRoleAction {
			roles = append(roles, step.With["role-to-assume"])
		}
	}
	return roles
}

func TestTypeScriptServiceWorkflowPermissionsAndPublishGate(t *testing.T) {
	parameters := map[string]any{"image": map[string]any{
		"repository": "demo/service",
		"roleArn":    typeScriptServicePublishRole,
	}}
	wf := visibilityRender(t, Config{Name: "demo", Template: TypeScriptServiceName, Parameters: parameters}, ".github/workflows/ci.yaml")
	checkRuns := scanJobsCheckRuns(scanJobsRender(t, TypeScriptServiceName, ".github/workflows/ci.yaml", parameters))
	if !slices.Contains(checkRuns, "just check") {
		t.Errorf("check workflow runs %q, want just check", checkRuns)
	}
	for _, name := range []string{"check", "build-amd64", "build-arm64"} {
		job, ok := wf.Jobs[name]
		if !ok {
			t.Fatalf("missing job %s", name)
		}
		if job.Permissions["id-token"] == "write" {
			t.Errorf("private %s requests GitHub OIDC", name)
		}
		if slices.Contains(roleAssumptions(job), typeScriptServicePublishRole) {
			t.Errorf("private %s assumes the ECR push role", name)
		}
	}
	if wf.Jobs["build-amd64"].RunsOn != PrivateKubernetesRunner || wf.Jobs["build-arm64"].RunsOn != PrivateKubernetesARM64Runner {
		t.Errorf("private build runners = %q/%q", wf.Jobs["build-amd64"].RunsOn, wf.Jobs["build-arm64"].RunsOn)
	}
	if wf.Jobs["check"].RunsOn != PrivateKubernetesRunner || wf.Jobs["merge"].RunsOn != PrivateKubernetesRunner {
		t.Errorf("private check/merge runners = %q/%q", wf.Jobs["check"].RunsOn, wf.Jobs["merge"].RunsOn)
	}
	checkLockUploaded := false
	for _, step := range wf.Jobs["check"].Steps {
		checkLockUploaded = checkLockUploaded || step.With["name"] == "vorpal-lock-check"
	}
	if !checkLockUploaded {
		t.Error("check job does not upload its Vorpal.lock artifact")
	}
	for _, name := range []string{"push-amd64", "push-arm64", "merge"} {
		job, ok := wf.Jobs[name]
		if !ok {
			t.Fatalf("missing publish job %s", name)
		}
		if job.Permissions["id-token"] != "write" || !slices.Contains(roleAssumptions(job), typeScriptServicePublishRole) {
			t.Errorf("%s does not request the ECR role only in the publish stage: %+v", name, roleAssumptions(job))
		}
		if !strings.Contains(job.If, "github.event_name == 'push'") || (!strings.Contains(job.If, "refs/heads/main") && !strings.Contains(job.If, "refs/tags/")) {
			t.Errorf("%s publish condition = %q, want main and tag pushes only", name, job.If)
		}
	}
	for name, job := range wf.Jobs {
		for _, step := range job.Steps {
			if strings.Contains(step.Run, "${{") {
				t.Errorf("job %s run step contains a GitHub expression: %q", name, step.Run)
			}
		}
	}
	concurrency, ok := wf.Concurrency.(map[string]any)
	group, _ := concurrency["group"].(string)
	cancelInProgress, _ := concurrency["cancel-in-progress"].(bool)
	if !ok || !strings.Contains(group, "github.ref") || cancelInProgress {
		t.Errorf("workflow concurrency = %+v, want same-ref serialization without cancellation", wf.Concurrency)
	}
}

func TestTypeScriptServicePublicWorkflowUsesRegistryOIDCAndNativeARM64(t *testing.T) {
	wf := visibilityRender(t, publicVisibilityConfig(TypeScriptServiceName), ".github/workflows/ci.yaml")
	for _, name := range []string{"check", "build-amd64", "build-arm64"} {
		job := wf.Jobs[name]
		if job.Permissions["id-token"] != "write" {
			t.Errorf("public %s does not request registry-only OIDC", name)
		}
		if !slices.Contains(roleAssumptions(job), visibilityDemoRole) {
			t.Errorf("public %s does not assume the Vorpal registry role", name)
		}
		if slices.Contains(roleAssumptions(job), typeScriptServicePublishRole) {
			t.Errorf("public %s assumes the ECR push role", name)
		}
	}
	if got := wf.Jobs["build-arm64"].RunsOn; got != PublicARM64Runner {
		t.Errorf("public ARM64 build runs on %q, want %q", got, PublicARM64Runner)
	}
	if wf.Jobs["check"].RunsOn != PublicRunner || wf.Jobs["merge"].RunsOn != PublicRunner {
		t.Errorf("public check/merge runners = %q/%q", wf.Jobs["check"].RunsOn, wf.Jobs["merge"].RunsOn)
	}
}

func TestTypeScriptServiceWithoutImageStillBuildsServices(t *testing.T) {
	wf := visibilityRender(t, Config{Name: "demo", Template: TypeScriptServiceName}, ".github/workflows/ci.yaml")
	for _, name := range []string{"check", "build"} {
		if _, ok := wf.Jobs[name]; !ok {
			t.Fatalf("missing no-image job %s", name)
		}
	}
	for _, name := range []string{"push-amd64", "push-arm64", "merge"} {
		if _, ok := wf.Jobs[name]; ok {
			t.Errorf("no-image workflow unexpectedly includes %s", name)
		}
	}
	if wf.Jobs["build"].RunsOn != PrivateKubernetesRunner {
		t.Errorf("no-image build runner = %q, want %q", wf.Jobs["build"].RunsOn, PrivateKubernetesRunner)
	}
	foundPackageAll := false
	for _, step := range wf.Jobs["build"].Steps {
		foundPackageAll = foundPackageAll || step.Run == "just package-all"
	}
	if !foundPackageAll {
		t.Errorf("no-image build steps do not package services: %+v", wf.Jobs["build"].Steps)
	}
}

func TestTypeScriptServiceSinglePlatformPublishesUnqualifiedTagWithoutMerge(t *testing.T) {
	cfg := typeScriptServiceImageConfig()
	cfg.Image.Platforms = []string{"aarch64-linux"}
	wf := visibilityRender(t, Config{
		Name: TypeScriptServiceName, Template: TypeScriptServiceName,
		Parameters: map[string]any{"services": []any{"agent-mcp"}, "image": map[string]any{
			"repository": cfg.Image.Repository,
			"roleArn":    cfg.Image.RoleARN,
			"platforms":  []any{"aarch64-linux"},
		}},
	}, ".github/workflows/ci.yaml")
	if _, ok := wf.Jobs["build-arm64"]; !ok {
		t.Fatal("single-platform workflow lacks ARM64 build")
	}
	if _, ok := wf.Jobs["build-amd64"]; ok {
		t.Fatal("single-platform workflow renders an amd64 build")
	}
	if _, ok := wf.Jobs["merge"]; ok {
		t.Fatal("single-platform workflow renders a merge job")
	}
	push := wf.Jobs["push-arm64"]
	promoteStep := slices.IndexFunc(push.Steps, func(step visibilityStep) bool {
		return step.Env["PROMOTE_SINGLE"] != ""
	})
	if promoteStep < 0 || push.Steps[promoteStep].Env["PROMOTE_SINGLE"] != "true" {
		t.Errorf("single-platform push does not promote its digest to the unqualified tag: %+v", push.Steps)
	}
}

func TestTypeScriptServiceImageTagValidation(t *testing.T) {
	cfg := NewTypeScriptServiceConfig(Config{Name: "demo", Template: TypeScriptServiceName})
	typeScriptServiceRender(t, cfg)
	script := filepath.Join(".github", "scripts", "publish-image.sh")
	run := func(ref, sha string) (string, error) {
		cmd := exec.Command("bash", script, "validate") //nolint:gosec // script is rendered from the template under test
		cmd.Env = append(os.Environ(), "GITHUB_REF="+ref, "GITHUB_SHA="+sha, "RUNNER_TEMP="+t.TempDir())
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	const sha = "abc123456789abcd"
	if out, err := run("refs/heads/main", sha); err != nil || !strings.Contains(out, "validated image tag: abc1234") {
		t.Errorf("main tag validation = %q, %v", out, err)
	}
	if out, err := run("refs/tags/abc1234", sha); err == nil || !strings.Contains(out, "reserved for 7-character commit SHA image tags") {
		t.Errorf("SHA-shaped release tag validation = %q, %v", out, err)
	}
	for _, tag := range []string{"0.1.0", "v1.2.3", "abc123", "abc12345", "ABC1234"} {
		if out, err := run("refs/tags/"+tag, sha); err != nil || strings.TrimSpace(out) != "validated image tag: "+tag {
			t.Errorf("release tag %q validation = %q, %v", tag, out, err)
		}
	}
	for _, ref := range []string{"refs/tags/v1.2.3-amd64", "refs/tags/v1.2.3-arm64"} {
		if out, err := run(ref, "abcdef0123456789"); err == nil || !strings.Contains(out, "reserved architecture suffix") {
			t.Errorf("architecture-suffixed release tag %q was accepted: %q", ref, out)
		}
	}
	for _, ref := range []string{"refs/tags/release/foo", "refs/tags/-bad", "refs/tags/" + strings.Repeat("a", 123)} {
		if out, err := run(ref, "abcdef0123456789"); err == nil || !strings.Contains(out, "invalid Docker tag") {
			t.Errorf("invalid ref %q was accepted: %q", ref, out)
		}
	}
	if out, err := run("refs/tags/"+strings.Repeat("a", 122), "abcdef0123456789"); err != nil || !strings.Contains(out, "validated image tag:") {
		t.Errorf("maximum suffixed tag length rejected: %q, %v", out, err)
	}
}

func TestTypeScriptServicePublisherMergesCurrentRunDigests(t *testing.T) {
	cfg := typeScriptServiceImageConfig()
	typeScriptServiceRender(t, cfg)
	script, err := os.ReadFile(filepath.Join(".github", "scripts", "publish-image.sh"))
	if err != nil {
		t.Fatalf("read publisher: %v", err)
	}
	for _, want := range []string{"docker buildx imagetools create", `"$image@$digest"`, `RUNNER_TEMP/digests/$arch`, "-gt 122"} {
		if !strings.Contains(string(script), want) {
			t.Errorf("publisher does not contain %q", want)
		}
	}
	if strings.Contains(string(script), "imagetools create --tag \"$image:$tag\" \"$image:$tag-amd64\"") {
		t.Fatal("publisher merges mutable architecture tags instead of this-run digests")
	}
}

func TestTypeScriptServicePublisherPushesAndMergesCapturedDigests(t *testing.T) {
	cfg := typeScriptServiceImageConfig()
	typeScriptServiceRender(t, cfg)
	root := t.TempDir()
	stubFiles, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("open stub directory: %v", err)
	}
	t.Cleanup(func() {
		if err := stubFiles.Close(); err != nil {
			t.Errorf("close stub directory: %v", err)
		}
	})
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatalf("mkdir fake bin: %v", err)
	}
	calls := filepath.Join(root, "docker-calls")
	const registry = "registry.example"
	const imageArtifact = "agentic-mcp-services-image"
	const amdDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const armDigest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const finalDigest = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	for name, body := range map[string]string{
		"docker": `printf '%s\n' "$*" >> "$DOCKER_CALLS"
[[ "$1 $2" == "buildx imagetools" ]]
`,
		"crane": `case "$1" in
  digest)
    case "${MODE:-}" in
      existing)
        case "$2" in
          "$IMAGE:abcdef0-amd64") echo ` + amdDigest + ` ;;
          "$IMAGE:abcdef0-arm64") echo ` + armDigest + ` ;;
          "$IMAGE:abcdef0") echo ` + finalDigest + ` ;;
          *) exit 2 ;;
        esac
        ;;
      denied) echo 'UNAUTHORIZED: authentication required' >&2; exit 1 ;;
      *) echo 'MANIFEST_UNKNOWN: manifest unknown' >&2; exit 1 ;;
    esac
    exit 0
    ;;
  tag)
    [[ "$MODE" == promote && "$2" == "$IMAGE@` + amdDigest + `" && "$3" == abcdef0 ]]
    printf '%s\n' "$IMAGE:$3" >> "$STUB_DIR/promoted"
    exit 0
    ;;
  push)
    [[ "$MODE" != existing && "$MODE" != denied ]]
    shift
    ;;
  *) exit 2 ;;
esac
[[ "$1" == --image-refs ]]
[[ $# == 4 ]]
arch=$(cat "$3")
case "$arch" in
  amd64) digest=` + amdDigest + ` ;;
  arm64) digest=` + armDigest + ` ;;
  *) exit 1 ;;
esac
[[ "$4" == "$IMAGE:abcdef0-$arch" ]]
if [[ "$MODE" == concurrent ]]; then
  touch "$STUB_DIR/reached-$arch"
  # Neither push can finish until both have reached the shared stub.
  while [[ ! -f "$STUB_DIR/reached-amd64" || ! -f "$STUB_DIR/reached-arm64" ]]; do
    if (( SECONDS >= 10 )); then
      printf 'timed out waiting for both publishers\n' >&2
      exit 1
    fi
    sleep 0.01
  done
fi
if [[ "$MODE" == invalid-ref ]]; then
  printf '%s' "wrong.example/repo@$digest" > "$2"
else
  printf '%s' "$IMAGE@$digest" > "$2"
fi
if [[ "$MODE" == fail ]]; then exit 42; fi
`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/usr/bin/env bash\nset -euo pipefail\n"+body), 0o700); err != nil { //nolint:gosec // test-local stubs must be executable
			t.Fatalf("write %s stub: %v", name, err)
		}
	}
	runnerTemp := filepath.Join(root, "runner-temp")
	if err := os.Mkdir(runnerTemp, 0o700); err != nil {
		t.Fatalf("mkdir runner temp: %v", err)
	}
	if err := os.WriteFile(calls, nil, 0o600); err != nil {
		t.Fatalf("create shared daemon log: %v", err)
	}
	baseEnv := append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"DOCKER_CALLS="+calls, "GITHUB_REF=refs/heads/main", "GITHUB_SHA=abcdef0123456789",
		"STUB_DIR="+root, "IMAGE="+registry+"/"+cfg.Image.Repository)
	script, err := filepath.Abs(filepath.Join(".github", "scripts", "publish-image.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		imageDir := filepath.Join(root, arch, "dist", imageArtifact)
		if err := os.MkdirAll(imageDir, 0o700); err != nil {
			t.Fatalf("mkdir image artifact: %v", err)
		}
		if err := os.WriteFile(filepath.Join(imageDir, "image.tar"), []byte(arch), 0o600); err != nil {
			t.Fatalf("write image tar fixture: %v", err)
		}
	}
	push := func(arch, mode, temp, promote string) (string, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", script, "push", registry, cfg.Image.Repository, arch, imageArtifact, promote) //nolint:gosec // script and arguments are controlled by this test
		cmd.Dir = filepath.Join(root, arch)
		cmd.Env = append(slices.Clone(baseEnv), "RUNNER_TEMP="+temp, "MODE="+mode)
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	assertTemp := func(temp string, want ...string) {
		t.Helper()
		entries, err := os.ReadDir(temp)
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		if !slices.Equal(names, want) {
			t.Fatalf("runner temp entries = %q, want %q", names, want)
		}
	}
	results := make(chan error, 2)
	for _, arch := range []string{"amd64", "arm64"} {
		go func() {
			out, err := push(arch, "concurrent", runnerTemp, "false")
			if err != nil {
				err = fmt.Errorf("push %s: %w\n%s", arch, err, out)
			}
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	assertTemp(runnerTemp, "digests")
	digestDir := filepath.Join(runnerTemp, "digests")
	for arch, digest := range map[string]string{"amd64": amdDigest, "arm64": armDigest} {
		got, err := os.ReadFile(filepath.Join(digestDir, arch)) //nolint:gosec // reads the digest file created under t.TempDir
		if err != nil || string(got) != digest+"\n" {
			t.Fatalf("captured %s digest = %q, %v; want %q", arch, got, err, digest)
		}
	}

	for _, mode := range []string{"fail", "invalid-ref"} {
		temp := t.TempDir()
		if err := os.Mkdir(filepath.Join(temp, "image-push-amd64.unowned"), 0o700); err != nil {
			t.Fatal(err)
		}
		out, err := push("amd64", mode, temp, "false")
		var exitErr *exec.ExitError
		if mode == "fail" && (!errors.As(err, &exitErr) || exitErr.ExitCode() != 42) {
			t.Errorf("push failure lost exit status 42: %v\n%s", err, out)
		}
		if mode == "invalid-ref" && (err == nil || !strings.Contains(out, "could not read pushed image digest")) {
			t.Errorf("push accepted a digest for another repository: %v\n%s", err, out)
		}
		assertTemp(temp, "image-push-amd64.unowned")
	}
	promotionTemp := t.TempDir()
	if out, err := push("amd64", "promote", promotionTemp, "true"); err != nil {
		t.Fatalf("single-platform promotion failed: %v\n%s", err, out)
	}
	if got, err := stubFiles.ReadFile("promoted"); err != nil || string(got) != registry+"/"+cfg.Image.Repository+":abcdef0\n" {
		t.Fatalf("promotion destination = %q, %v", got, err)
	}
	assertTemp(promotionTemp, "digests")
	if got, err := stubFiles.ReadFile("docker-calls"); err != nil || len(got) != 0 {
		t.Fatalf("push touched the shared Docker daemon: %q, %v", got, err)
	}

	rerunTemp := t.TempDir()
	if out, err := push("amd64", "existing", rerunTemp, "true"); err != nil ||
		strings.Count(out, "leaving it unchanged") != 2 {
		t.Fatalf("single-platform rerun did not preserve both tags: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(rerunTemp, "digests", "amd64")) //nolint:gosec // reads a test output under t.TempDir
	if err != nil || string(got) != finalDigest+"\n" {
		t.Fatalf("single-platform rerun digest = %q, %v; want existing final tag digest %q", got, err, finalDigest)
	}
	if out, err := push("amd64", "denied", t.TempDir(), "false"); err == nil || !strings.Contains(out, "UNAUTHORIZED") {
		t.Fatalf("push did not fail on registry lookup error: %v\n%s", err, out)
	}

	cmd := exec.Command("bash", script, "merge", registry, cfg.Image.Repository, digestDir, "amd64", "arm64") //nolint:gosec // script and arguments are controlled by this test
	cmd.Env = baseEnv
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("merge command failed: %v\n%s", err, output)
	}
	callLog, err := stubFiles.ReadFile("docker-calls")
	if err != nil {
		t.Fatalf("read docker call log: %v", err)
	}
	image := registry + "/" + cfg.Image.Repository
	if !strings.Contains(string(callLog), "imagetools create --tag "+image+":abcdef0 "+image+"@"+amdDigest+" "+image+"@"+armDigest+"\n") {
		t.Errorf("merge did not use captured digests:\n%s", callLog)
	}
	rerun := exec.Command("bash", script, "merge", registry, cfg.Image.Repository, digestDir, "amd64", "arm64") //nolint:gosec // script and arguments are controlled by this test
	rerun.Env = append(slices.Clone(baseEnv), "MODE=existing")
	if out, err := rerun.CombinedOutput(); err != nil || !strings.Contains(string(out), "leaving it unchanged") {
		t.Fatalf("multi-platform rerun did not preserve the index tag: %v\n%s", err, out)
	}
	if got, err := stubFiles.ReadFile("docker-calls"); err != nil || !slices.Equal(got, callLog) {
		t.Fatalf("merge rerun called Docker again: %q, %v", got, err)
	}

	missingDir := filepath.Join(root, "missing-digests")
	if err := os.Mkdir(missingDir, 0o700); err != nil {
		t.Fatalf("mkdir missing digest dir: %v", err)
	}
	cmd = exec.Command("bash", script, "merge", "registry.example", cfg.Image.Repository, missingDir, "amd64", "arm64") //nolint:gosec // script and arguments are controlled by this test
	cmd.Env = baseEnv
	if output, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(output), "missing amd64 image digest file") {
		t.Errorf("merge accepted missing digest file: %v\n%s", err, output)
	}
	if err := os.WriteFile(filepath.Join(missingDir, "amd64"), []byte("not-a-digest\n"), 0o600); err != nil {
		t.Fatalf("write invalid digest: %v", err)
	}
	cmd = exec.Command("bash", script, "merge", "registry.example", cfg.Image.Repository, missingDir, "amd64", "arm64") //nolint:gosec // script and arguments are controlled by this test
	cmd.Env = baseEnv
	if output, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(output), "invalid amd64 image digest") {
		t.Errorf("merge accepted invalid digest: %v\n%s", err, output)
	}
}
