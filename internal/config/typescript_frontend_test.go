package config

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// typeScriptFrontendPortalGenerate is quirk-frontend-portal's client
// generation: openapi-generator-cli's typescript-axios generator over the
// tracked src/api/portal.json, into the gitignored src/client.
const typeScriptFrontendPortalGenerate = "openapi-generator-cli generate --input-spec src/api/portal.json --generator-name typescript-axios --output src/client"

// typeScriptFrontendPortalConfig describes quirk-frontend-portal: a static
// Vite SPA on bun whose typecheck script is `build:tsc`, which has no test
// script, whose Vite envDir is env/, and whose API client is generated with
// openapi-generator-cli, a Java tool.
// typeScriptFrontendPortalIncludes are the paths quirk-frontend-portal's Vite
// build reads, by exact name.
var typeScriptFrontendPortalIncludes = []string{"bun.lock", "env", "index.html", "package.json", "postcss.config.js", "src", "tailwind.config.js", "tsconfig.json", "tsconfig.node.json", "vite.config.ts"}

func typeScriptFrontendPortalConfig() TypeScriptFrontendConfig {
	cfg := NewTypeScriptFrontendConfig(Config{Name: "quirk-frontend-portal", Template: TypeScriptFrontendName})
	cfg.Scripts.Build = "build:prod"
	cfg.Scripts.Typecheck = "build:tsc"
	cfg.Generate = []string{typeScriptFrontendPortalGenerate}
	cfg.Vorpal.Tools = []string{"openapi-generator-cli:7.18.0", "openjdk:25.0.1"}
	cfg.Vorpal.Includes = typeScriptFrontendPortalIncludes
	return cfg
}

// typeScriptFrontendRender renders cfg into a fresh working directory.
func typeScriptFrontendRender(t *testing.T, cfg TypeScriptFrontendConfig) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := cfg.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
}

// The typescript-frontend snapshots pin every rendered file: the defaults,
// and the shape of quirk-frontend-portal.
func TestTypeScriptFrontendSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		golden string
		config func() TypeScriptFrontendConfig
	}{
		{
			name:   "default",
			golden: "typescript-frontend-default.golden",
			config: func() TypeScriptFrontendConfig {
				return NewTypeScriptFrontendConfig(Config{Name: "example", Template: TypeScriptFrontendName})
			},
		},
		{
			name:   "quirk-frontend-portal",
			golden: "typescript-frontend-portal.golden",
			config: typeScriptFrontendPortalConfig,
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

			terraformModuleCompareGolden(t, golden, terraformModuleSnapshot(t, root))
		})
	}
}

// The example configuration loads through New and GetTemplater and renders
// every file.
func TestTypeScriptFrontendExampleRenders(t *testing.T) {
	example, err := filepath.Abs(filepath.Join("..", "..", "examples", TypeScriptFrontendName, "build-configs.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(example) //nolint:gosec // reads an example from this repository
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("build-configs.yaml", src, 0o600); err != nil { //nolint:gosec // writes the example into the test's own temp dir
		t.Fatal(err)
	}
	cfg, err := New("build-configs.yaml")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	fe, ok := tpl.(TypeScriptFrontendConfig)
	if !ok {
		t.Fatalf("templater is %T, want TypeScriptFrontendConfig", tpl)
	}
	if fe.Scripts.Build != "build:prod" || fe.Scripts.Lint != "lint" || fe.Scripts.Typecheck != "build:tsc" || fe.Scripts.Test != "" {
		t.Errorf("scripts = %+v, want build:prod, typecheck build:tsc and no test", fe.Scripts)
	}
	if fe.Output != "dist" {
		t.Errorf("output = %q, want the dist default", fe.Output)
	}
	if want := typeScriptFrontendPortalConfig(); !slices.Equal(fe.SourceIncludes(), want.SourceIncludes()) ||
		!slices.Equal(fe.Generate, want.Generate) || !slices.Equal(fe.DevTools(), want.DevTools()) {
		t.Errorf("example includes, generate, tools = %q, %q, %q; want the portal config's %q, %q, %q",
			fe.SourceIncludes(), fe.Generate, fe.DevTools(), want.SourceIncludes(), want.Generate, want.DevTools())
	}
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	for _, file := range []string{
		".envrc", ".github/renovate.json", ".github/vorpal-shell.sh",
		".github/workflows/ci.yaml", "Vorpal.toml", "justfile", typeScriptFrontendVorpalProgram,
	} {
		if _, err := os.Stat(file); err != nil {
			t.Errorf("%s was not rendered: %v", file, err)
		}
	}
	for _, absent := range []string{".editorconfig", ".golangci.yaml"} {
		if _, err := os.Stat(absent); err == nil {
			t.Errorf("%s rendered; it belongs to the Go templates", absent)
		}
	}
	info, err := os.Stat(vorpalShell)
	if err != nil {
		t.Fatalf("stat %s: %v", vorpalShell, err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Errorf("%s mode = %#o, want %#o", vorpalShell, got, 0o755)
	}
}

func TestTypeScriptFrontendAltF4BlogGoldenAndIdempotence(t *testing.T) {
	example := filepath.Join("..", "..", "examples", "typescript-frontend-altf4blog", "build-configs.yaml")
	golden, err := filepath.Abs(filepath.Join("testdata", "typescript-frontend-altf4blog.golden"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := New(example)
	if err != nil {
		t.Fatalf("New blog example: %v", err)
	}
	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	frontend, ok := tpl.(TypeScriptFrontendConfig)
	if !ok {
		t.Fatalf("templater is %T, want TypeScriptFrontendConfig", tpl)
	}
	if frontend.Visibility != VisibilityPrivate || frontend.Runner() != PrivateKubernetesRunner || !frontend.NeedsWorkflowVorpalSetup() {
		t.Errorf("blog visibility/runner/setup = %q / %q / %t, want private / %s / true", frontend.Visibility, frontend.Runner(), frontend.NeedsWorkflowVorpalSetup(), PrivateKubernetesRunner)
	}
	if frontend.Commands.Build != "if ! node ./node_modules/.bin/astro check; then exit 1; fi; node ./node_modules/.bin/astro build" ||
		frontend.Commands.Check != "node ./node_modules/.bin/astro check" ||
		frontend.Commands.Serve != "node ./node_modules/.bin/astro dev" ||
		frontend.Commands.Preview != "node ./node_modules/.bin/astro preview" ||
		frontend.Commands.YouTube != "bun --bun scripts/youtube.cjs" || frontend.Commands.GoCLI == "" {
		t.Errorf("blog local commands are incomplete: %+v", frontend.Commands)
	}
	if frontend.Commands.GoCLI != "go -C notion build -o altf4-blog-notion ./cmd/altf4-blog-notion" {
		t.Errorf("blog Go CLI command = %q", frontend.Commands.GoCLI)
	}
	if !slices.Equal(frontend.PackageTools(), []string{"nodejs:26.13.1"}) {
		t.Errorf("blog package tools = %q, want nodejs:26.13.1", frontend.PackageTools())
	}
	if !slices.Contains(frontend.DevTools(), "nodejs:26.13.1") {
		t.Errorf("blog development tools omit nodejs:26.13.1: %q", frontend.DevTools())
	}
	for _, include := range []string{"src", "bun.lock", "package-lock.json", "astro.config.mjs", "postcss.config.cjs"} {
		if !slices.Contains(frontend.SourceIncludes(), include) {
			t.Errorf("source includes omit %q", include)
		}
	}
	for _, exclude := range []string{"dist", "node_modules", "src/vorpal.ts"} {
		if !slices.Contains(frontend.SourceExcludes(), exclude) {
			t.Errorf("source excludes omit %q", exclude)
		}
	}
	if frontend.Workflow.YouTubeRefreshCommand != "just update-youtube-json" || !frontend.Workflow.BuildOnForkPullRequests || frontend.Workflow.ArtifactName != "astro-dist" {
		t.Errorf("blog workflow settings are incomplete: %+v", frontend.Workflow)
	}

	root := t.TempDir()
	out := filepath.Join(root, "out")
	if err := os.Mkdir(out, 0o750); err != nil {
		t.Fatalf("create render dir: %v", err)
	}
	t.Chdir(out)
	if err := tpl.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	first := terraformModuleSnapshot(t, root)
	if err := tpl.Render(); err != nil {
		t.Fatalf("second Render: %v", err)
	}
	second := terraformModuleSnapshot(t, root)
	if !bytes.Equal(first, second) {
		t.Fatal("rendering the blog example twice changed generated output")
	}
	terraformModuleCompareGolden(t, golden, first)
	renovate, err := os.ReadFile(".github/renovate.json")
	if err != nil {
		t.Fatal(err)
	}
	var renovateConfig struct {
		LockFileMaintenance struct {
			Enabled bool     `yaml:"enabled"`
			Extends []string `yaml:"extends"`
		} `yaml:"lockFileMaintenance"`
	}
	if err := json.Unmarshal(renovate, &renovateConfig); err != nil {
		t.Fatalf("generated Renovate config is invalid JSON: %v", err)
	}
	if !renovateConfig.LockFileMaintenance.Enabled ||
		!slices.Contains(renovateConfig.LockFileMaintenance.Extends, "schedule:weekly") {
		t.Errorf("generated Renovate config omits weekly lock maintenance: %+v", renovateConfig)
	}
	workflow, err := os.ReadFile(".github/workflows/ci.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal(workflow, &parsed); err != nil {
		t.Fatalf("generated blog workflow is invalid YAML: %v", err)
	}
}

func TestTypeScriptFrontendOptInSiteWorkflow(t *testing.T) {
	cfg := NewTypeScriptFrontendConfig(Config{Name: "astro-blog", Template: TypeScriptFrontendName})
	cfg.Scripts.Build = ""
	cfg.Scripts.Lint = ""
	cfg.Scripts.Typecheck = ""
	cfg.Commands.Build = "if ! node ./node_modules/.bin/astro check; then exit 1; fi; node ./node_modules/.bin/astro build"
	cfg.Commands.Check = "node ./node_modules/.bin/astro check"
	cfg.Commands.Serve = "node ./node_modules/.bin/astro dev"
	cfg.Commands.Preview = "node ./node_modules/.bin/astro preview"
	cfg.Commands.YouTube = "bun --bun scripts/youtube.cjs"
	cfg.Commands.GoCLI = "go -C notion build -o altf4-blog-notion ./cmd/altf4-blog-notion"
	cfg.Vorpal.Tools = []string{"go:1.27.4", "nodejs:26.13.1"}
	cfg.Vorpal.PackageTools = []string{"nodejs:26.13.1"}
	cfg.Vorpal.Includes = []string{"package-lock.json", "bun.lock", "package.json", "astro.config.mjs", "postcss.config.cjs", "public", "src", "tailwind.config.cjs", "tsconfig.json"}
	cfg.Workflow = TypeScriptFrontendWorkflow{
		Tags:                    []string{"*"},
		BuildOnForkPullRequests: true,
		ArtifactName:            "astro-dist",
		YouTubeRefreshCommand:   "printf refresh-called",
		YouTubeAPIKeySecret:     "YOUTUBE_DATA_API_KEY", // #nosec G101 -- GitHub secret identifier, not a credential
		YouTubeChannelIDSecret:  "YOUTUBE_DATA_CHANNEL_ID",
		Deployments: []TypeScriptFrontendDeployment{
			{Name: "dev", Deploy: DeployConfig{If: "github.ref == 'refs/heads/main'", Environment: "dev", GithubEnvironment: "dev", RoleARN: "arn:aws:iam::677459762413:role/altf4llc-gha-blog-actions", Region: "us-west-2"}, URL: "https://blog.dev.cdn.aws.altf4.cloud", Bucket: "s3://altf4llc-dev-blog-cdn/", DistributionID: "E1F2VJLV7XTR56"},
			{Name: "prod", Deploy: DeployConfig{If: "startsWith(github.ref, 'refs/tags/')", Environment: "prod", GithubEnvironment: "prod", RoleARN: "arn:aws:iam::677459762413:role/altf4llc-gha-blog-actions", Region: "us-west-2"}, URL: "https://altf4.blog", Bucket: "s3://altf4llc-prod-blog-cdn/", DistributionID: "E1PSN19I6DHJXU"},
		},
	}
	typeScriptFrontendRender(t, cfg)

	workflow, err := os.ReadFile(".github/workflows/ci.yaml")
	if err != nil {
		t.Fatal(err)
	}
	justfile, err := os.ReadFile("justfile")
	if err != nil {
		t.Fatal(err)
	}
	vorpal, err := os.ReadFile("src/vorpal.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"branches: [main]", "tags:", "      - \"*\"", "github.event_name != 'pull_request'", "github.event.pull_request.head.repo.full_name == github.repository", "tracked JSON", "secrets.YOUTUBE_DATA_API_KEY", "runs-on: altf4llc-k8s",
		"name: \"astro-dist\"", "path: \"dist/\"", "- run: just export-site",
		"actions/upload-artifact@v7", "actions/download-artifact@v8", "aws-actions/configure-aws-credentials@v6",
		"- run: just build-notion-cli",
		"github.event_name == 'push'", "github.ref == 'refs/heads/main'", "startsWith(github.ref, 'refs/tags/')",
		"aws s3 sync dist/ \"s3://altf4llc-dev-blog-cdn/\" --delete --acl public-read",
		"--distribution-id \"E1PSN19I6DHJXU\" --paths \"/*\"",
	} {
		if !strings.Contains(string(workflow), want) {
			t.Errorf("workflow does not contain %q", want)
		}
	}
	if strings.Contains(string(workflow), "just package \"astro-blog\"") || strings.Contains(string(workflow), "rm -rf dist && just export-site") {
		t.Error("artifact workflow packages separately from the output it uploads")
	}
	for _, want := range []string{
		"node ./node_modules/.bin/astro check", "serve: install", "preview: build", "export-site:",
		"vorpal build --path 'astro-blog'", "cp -R \"$artifact/.\" 'dist/'", "update-youtube-json: install", "build-notion-cli:",
	} {
		if !strings.Contains(string(justfile), want) {
			t.Errorf("justfile does not contain %q", want)
		}
	}
	var parsed map[string]any
	if err := yaml.Unmarshal(workflow, &parsed); err != nil {
		t.Fatalf("generated workflow is invalid YAML: %v", err)
	}
	var forkConditions struct {
		Jobs map[string]struct {
			If string `yaml:"if"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(workflow, &forkConditions); err != nil {
		t.Fatalf("parse fork conditions: %v", err)
	}
	wantForkGuard := "${{ github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository }}"
	for _, job := range []string{"check", "build"} {
		if got := forkConditions.Jobs[job].If; got != wantForkGuard {
			t.Errorf("%s job fork condition = %q, want %q", job, got, wantForkGuard)
		}
	}
	if !strings.Contains(string(workflow), "github.event_name == 'push'") {
		t.Fatal("deployment condition is missing the non-PR push guard")
	}
	var refreshWorkflow struct {
		Jobs map[string]struct {
			Steps []struct {
				Name  string `yaml:"name"`
				Run   string `yaml:"run"`
				Shell string `yaml:"shell"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(workflow, &refreshWorkflow); err != nil {
		t.Fatalf("parse refresh step: %v", err)
	}
	var refreshScript string
	var refreshShell string
	for _, step := range refreshWorkflow.Jobs["build"].Steps {
		if step.Name == "Refresh YouTube data when credentials are available" {
			refreshScript = step.Run
			refreshShell = step.Shell
			break
		}
	}
	if refreshScript == "" {
		t.Fatal("YouTube refresh step not rendered")
	}
	if refreshShell != "bash .github/vorpal-shell.sh {0}" {
		t.Fatalf("YouTube refresh shell = %q, want the Vorpal environment", refreshShell)
	}
	for _, tc := range []struct {
		name, key, channel string
		wantRefresh        bool
	}{
		{name: "both secrets missing", wantRefresh: false},
		{name: "API key missing", channel: "dummy-channel", wantRefresh: false},
		{name: "channel ID missing", key: "dummy-key", wantRefresh: false},
		{name: "both dummy secrets", key: "dummy-key", channel: "dummy-channel", wantRefresh: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("bash", "-c", refreshScript) //nolint:gosec // runs the generated guard with an inert printf command
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "YOUTUBE_DATA_API_KEY=" + tc.key, "YOUTUBE_DATA_CHANNEL_ID=" + tc.channel}
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("refresh step: %v\n%s", err, output)
			}
			gotRefresh := strings.Contains(string(output), "refresh-called")
			if gotRefresh != tc.wantRefresh {
				t.Fatalf("refresh-called = %t, want %t; output: %s", gotRefresh, tc.wantRefresh, output)
			}
			if !tc.wantRefresh && !strings.Contains(string(output), "tracked JSON") {
				t.Fatalf("missing-secret path did not select tracked JSON: %s", output)
			}
		})
	}
	for _, want := range []string{"\"src\"", "withIncludes(sourceIncludes)", "cp -R \\\"dist/.\\\" \\\"$VORPAL_OUTPUT/\\\""} {
		if !strings.Contains(string(vorpal), want) {
			t.Errorf("Vorpal program does not contain %q", want)
		}
	}
}

func TestTypeScriptFrontendForkConditionsFollowEffectiveRunners(t *testing.T) {
	const forkGuard = "${{ github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository }}"
	const optedInCheck = "!cancelled()"
	const optedInBuild = "!cancelled() && needs.check.result == 'success'"
	tests := []struct {
		name        string
		visibility  string
		repoRunner  string
		checkRunner string
		buildRunner string
		wantCheck   string
		wantBuild   string
	}{
		{
			name:       "private default runner",
			visibility: VisibilityPrivate,
			wantCheck:  forkGuard,
			wantBuild:  forkGuard,
		},
		{
			name:       "arm64 repository runner override",
			visibility: VisibilityPrivate,
			repoRunner: PrivateKubernetesARM64Runner,
			wantCheck:  forkGuard,
			wantBuild:  forkGuard,
		},
		{
			name:        "Pod Identity check job override",
			visibility:  VisibilityPrivate,
			repoRunner:  PublicRunner,
			checkRunner: PrivateKubernetesRunner,
			wantCheck:   forkGuard,
			wantBuild:   optedInBuild,
		},
		{
			name:        "Pod Identity build job override",
			visibility:  VisibilityPrivate,
			repoRunner:  PublicRunner,
			buildRunner: PrivateKubernetesARM64Runner,
			wantCheck:   optedInCheck,
			wantBuild:   forkGuard,
		},
		{
			name:       "legacy runner opt-in",
			visibility: VisibilityPrivate,
			repoRunner: PrivateRunner,
			wantCheck:  optedInCheck,
			wantBuild:  optedInBuild,
		},
		{
			name:       "public runner opt-in",
			visibility: VisibilityPublic,
			wantCheck:  optedInCheck,
			wantBuild:  optedInBuild,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewTypeScriptFrontendConfig(Config{
				Visibility: tc.visibility,
				GitHub:     GitHubRunnerConfig{RunsOn: tc.repoRunner},
			})
			cfg.Workflow.BuildOnForkPullRequests = true
			if tc.checkRunner != "" || tc.buildRunner != "" {
				cfg.GitHub.Jobs = map[string]GitHubJobRunnerConfig{}
				if tc.checkRunner != "" {
					cfg.GitHub.Jobs["check"] = GitHubJobRunnerConfig{RunsOn: tc.checkRunner}
				}
				if tc.buildRunner != "" {
					cfg.GitHub.Jobs["build"] = GitHubJobRunnerConfig{RunsOn: tc.buildRunner}
				}
			}
			if got := cfg.CheckJobIf(); got != tc.wantCheck {
				t.Errorf("CheckJobIf() = %q, want %q", got, tc.wantCheck)
			}
			if got := cfg.BuildJobIf(); got != tc.wantBuild {
				t.Errorf("BuildJobIf() = %q, want %q", got, tc.wantBuild)
			}
		})
	}
}

func TestTypeScriptFrontendWorkflowValidation(t *testing.T) {
	validDeployment := TypeScriptFrontendDeployment{
		Name: "dev",
		Deploy: DeployConfig{
			If: "github.ref == 'refs/heads/main'", Environment: "dev", GithubEnvironment: "dev",
			RoleARN: "arn:aws:iam::123456789012:role/site", Region: "us-west-2",
		},
		URL: "https://site.example", Bucket: "s3://site-bucket/", DistributionID: "ABC123",
	}
	base := NewTypeScriptFrontendConfig(Config{Name: "site", Template: TypeScriptFrontendName})
	base.Workflow.ArtifactName = "site-dist"
	base.Workflow.Deployments = []TypeScriptFrontendDeployment{validDeployment}

	tests := []struct {
		name   string
		mutate func(*TypeScriptFrontendConfig)
		want   string
	}{
		{"invalid ref condition", func(c *TypeScriptFrontendConfig) { c.Workflow.Deployments[0].Deploy.If = "true" }, "if must constrain"},
		{"non-main branch condition", func(c *TypeScriptFrontendConfig) {
			c.Workflow.Deployments[0].Deploy.If = "github.ref == 'refs/heads/release'"
		}, "if must constrain"},
		{"tag condition without triggers", func(c *TypeScriptFrontendConfig) {
			c.Workflow.Deployments[0].Deploy.If = typeScriptFrontendTagDeploymentCondition
		}, "workflow.tags"},
		{"blank tag pattern", func(c *TypeScriptFrontendConfig) {
			c.Workflow.Deployments[0].Deploy.If = typeScriptFrontendTagDeploymentCondition
			c.Workflow.Tags = []string{"   "}
		}, "workflow.tags entries"},
		{"negative-only tag patterns", func(c *TypeScriptFrontendConfig) {
			c.Workflow.Deployments[0].Deploy.If = typeScriptFrontendTagDeploymentCondition
			c.Workflow.Tags = []string{"!v*"}
		}, "positive tag pattern"},
		{"invalid role ARN", func(c *TypeScriptFrontendConfig) { c.Workflow.Deployments[0].Deploy.RoleARN = "not-an-arn" }, "roleArn"},
		{"invalid HTTPS URL", func(c *TypeScriptFrontendConfig) { c.Workflow.Deployments[0].URL = "http://site.example" }, "HTTPS URL"},
		{"invalid bucket URI", func(c *TypeScriptFrontendConfig) { c.Workflow.Deployments[0].Bucket = "s3://site-bucket/path" }, "S3 bucket"},
		{"invalid distribution ID", func(c *TypeScriptFrontendConfig) { c.Workflow.Deployments[0].DistributionID = "bad-id" }, "distributionID"},
		{"duplicate job ID", func(c *TypeScriptFrontendConfig) {
			c.Workflow.Deployments = append(c.Workflow.Deployments, validDeployment)
		}, "name \"dev\" is duplicated"},
		{"duplicate distribution ID", func(c *TypeScriptFrontendConfig) {
			duplicate := validDeployment
			duplicate.Name = "prod"
			duplicate.Deploy.Environment = "prod"
			duplicate.Deploy.GithubEnvironment = "prod"
			duplicate.Bucket = "s3://other-bucket/"
			c.Workflow.Deployments = append(c.Workflow.Deployments, duplicate)
		}, "distributionID \"ABC123\" is duplicated"},
		{"invalid secret name", func(c *TypeScriptFrontendConfig) {
			c.Workflow.YouTubeRefreshCommand = "just update-youtube-json"
			c.Workflow.YouTubeAPIKeySecret = "BAD.NAME"
			c.Workflow.YouTubeChannelIDSecret = "CHANNEL_ID"
		}, "GitHub secret identifier"},
		{"invalid artifact name", func(c *TypeScriptFrontendConfig) { c.Workflow.ArtifactName = "../dist" }, "artifactName"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			cfg.Workflow.Deployments = slices.Clone(base.Workflow.Deployments)
			tc.mutate(&cfg)
			if err := cfg.validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validate() error = %v, want containing %q", err, tc.want)
			}
		})
	}
	t.Run("usable tag deployment", func(t *testing.T) {
		cfg := base
		cfg.Workflow.Deployments = slices.Clone(base.Workflow.Deployments)
		cfg.Workflow.Deployments[0].Deploy.If = typeScriptFrontendTagDeploymentCondition
		cfg.Workflow.Tags = []string{"v*", "!v0.*"}
		if err := cfg.validate(); err != nil {
			t.Fatalf("validate() error = %v", err)
		}
	})
}

// Render rejects a config whose names would break the generated shell, Go
// or YAML, and writes nothing.
func TestTypeScriptFrontendRenderRejectsInvalidConfig(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*TypeScriptFrontendConfig)
		want   string
	}{
		{"uppercase name", func(c *TypeScriptFrontendConfig) { c.Name = "Portal" }, "name"},
		{"name with quote", func(c *TypeScriptFrontendConfig) { c.Name = "p'; rm -rf /" }, "name"},
		{"build script with space", func(c *TypeScriptFrontendConfig) { c.Scripts.Build = "build && curl x" }, "scripts.build"},
		{"empty lint script", func(c *TypeScriptFrontendConfig) { c.Scripts.Lint = "" }, "scripts.lint"},
		{"typecheck with backtick", func(c *TypeScriptFrontendConfig) { c.Scripts.Typecheck = "tsc`id`" }, "scripts.typecheck"},
		{"test with semicolon", func(c *TypeScriptFrontendConfig) { c.Scripts.Test = "test;id" }, "scripts.test"},
		{"absolute output", func(c *TypeScriptFrontendConfig) { c.Output = "/tmp/out" }, "output"},
		{"dotted output", func(c *TypeScriptFrontendConfig) { c.Output = "./dist" }, "output"},
		{"parent output", func(c *TypeScriptFrontendConfig) { c.Output = "dist/../.." }, "output"},
		{"output with quote", func(c *TypeScriptFrontendConfig) { c.Output = `dist"` }, "output"},
		{"empty include", func(c *TypeScriptFrontendConfig) { c.Vorpal.Includes = []string{"src", ""} }, "vorpal.includes"},
		{"dotted include", func(c *TypeScriptFrontendConfig) { c.Vorpal.Includes = []string{"./src"} }, "vorpal.includes"},
		{"absolute include", func(c *TypeScriptFrontendConfig) { c.Vorpal.Includes = []string{"/etc"} }, "vorpal.includes"},
		{"parent include", func(c *TypeScriptFrontendConfig) { c.Vorpal.Includes = []string{"src/../.."} }, "vorpal.includes"},
		{"empty build script", func(c *TypeScriptFrontendConfig) { c.Scripts.Build = "" }, "scripts.build"},
		{"build script flag", func(c *TypeScriptFrontendConfig) { c.Scripts.Build = "-e" }, "scripts.build"},
		{"multi-line generate", func(c *TypeScriptFrontendConfig) { c.Generate = []string{"a\nb"} }, "generate"},
		{"unknown audit level", func(c *TypeScriptFrontendConfig) { c.Audit.Level = "severe" }, "audit.level"},
		{"audit level injection", func(c *TypeScriptFrontendConfig) { c.Audit.Level = "high; id" }, "audit.level"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewTypeScriptFrontendConfig(Config{Name: "demo", Template: TypeScriptFrontendName})
			tc.mutate(&cfg)
			t.Chdir(t.TempDir())
			err := cfg.Render()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Render = %v, want an error naming %q", err, tc.want)
			}
			if _, statErr := os.Stat("justfile"); statErr == nil {
				t.Errorf("Render wrote files before rejecting the config")
			}
		})
	}
}

// The Vorpal program builds the TypeScript development environment, bun, and
// one artifact that installs from bun.lock, runs the build script under bun,
// and copies the output directory.
func TestTypeScriptFrontendVorpalProgramBuildsFrontend(t *testing.T) {
	cfg := typeScriptFrontendPortalConfig()
	cfg.Output = "out"
	typeScriptFrontendRender(t, cfg)
	src := goLambdaReadFile(t, typeScriptFrontendVorpalProgram)

	if got, want := typeScriptFrontendArray(t, src, "tools"), []string{"gitleaks:8.30.1", "jq:1.8.1", "just:1.45.0", "rumdl:0.3.2", "openapi-generator-cli:7.18.0", "openjdk:25.0.1"}; !slices.Equal(got, want) {
		t.Errorf("tools = %q, want %q", got, want)
	}
	for _, want := range []string{
		`from "@altf4llc/vorpal-sdk";`,
		`const frontend = "quirk-frontend-portal";`,
		`const devEnvironment = "quirk-frontend-portal-dev";`,
		"new TypeScriptDevelopmentEnvironment(devEnvironment, SYSTEMS)",
		`const bunVersion = "1.4.4";`,
		"withAliases([`bun:${bunVersion}`])",
		"await shell(context, [bun], [], buildScript, [])",
		`"pushd \"./source/quirk-frontend-portal\"",`,
		`"bun install --frozen-lockfile",`,
		`"bun --bun run build:prod",`,
		`"test -d \"out\"",`,
		`"cp -R \"out/.\" \"$VORPAL_OUTPUT/\"",`,
		"await context.run();",
		"void main();",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("%s does not contain %q", typeScriptFrontendVorpalProgram, want)
		}
	}
	for _, absent := range []string{"<no value>", "OciImage", "withSecrets", "process.env", "require("} {
		if strings.Contains(src, absent) {
			t.Errorf("%s contains %q", typeScriptFrontendVorpalProgram, absent)
		}
	}
	if strings.Contains(src, "packageTools") {
		t.Error("default frontend package unexpectedly declares package tools")
	}
}

func TestTypeScriptFrontendPackageAliasesAreTargetAware(t *testing.T) {
	cfg := NewTypeScriptFrontendConfig(Config{Name: "demo", Template: TypeScriptFrontendName})
	cfg.Vorpal.PackageTools = []string{"missing:0.0.0"}
	typeScriptFrontendRender(t, cfg)
	src := goLambdaReadFile(t, typeScriptFrontendVorpalProgram)

	if got := typeScriptFrontendArray(t, src, "packageTools"); !slices.Equal(got, cfg.PackageTools()) {
		t.Errorf("packageTools = %q, want %q", got, cfg.PackageTools())
	}
	if slices.Contains(typeScriptFrontendArray(t, src, "tools"), "missing:0.0.0") {
		t.Error("unavailable package-only tool leaked into the development environment")
	}
	for _, want := range []string{
		"const packageToolDigests: string[] = [bun];",
		"packageToolDigests.push(await context.fetchArtifactAlias(alias));",
		"await shell(context, packageToolDigests, [], buildScript, [])",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("%s does not contain %q", typeScriptFrontendVorpalProgram, want)
		}
	}
	devTarget := strings.Index(src, "if (target === devEnvironment) {")
	packageTarget := strings.Index(src, "} else if (target === frontend) {")
	devAliasFetch := strings.Index(src, "toolDigests.push(await context.fetchArtifactAlias(alias));")
	packageAliasFetch := strings.Index(src, "packageToolDigests.push(await context.fetchArtifactAlias(alias));")
	contextRun := strings.Index(src, "await context.run();")
	if devTarget < 0 || devAliasFetch <= devTarget || devAliasFetch >= packageTarget {
		t.Errorf("development aliases are not resolved only in the development target branch:\n%s", src)
	}
	if packageTarget < 0 || packageAliasFetch <= packageTarget || packageAliasFetch >= contextRun {
		t.Errorf("package-only aliases are not resolved only in the package target branch:\n%s", src)
	}
}

func TestTypeScriptFrontendBunTargetBuildsOnlyBun(t *testing.T) {
	typeScriptFrontendRender(t, NewTypeScriptFrontendConfig(Config{Name: "demo", Template: TypeScriptFrontendName}))
	src := goLambdaReadFile(t, typeScriptFrontendVorpalProgram)

	bunTarget := strings.Index(src, "} else if (target === bunArtifact) {")
	if bunTarget < 0 {
		t.Fatalf("%s does not dispatch the direct Bun artifact target:\n%s", typeScriptFrontendVorpalProgram, src)
	}
	bunBranchEnd := strings.Index(src[bunTarget:], "} else {")
	if bunBranchEnd < 0 {
		t.Fatalf("%s does not close the Bun target branch:\n%s", typeScriptFrontendVorpalProgram, src)
	}
	bunBranch := src[bunTarget : bunTarget+bunBranchEnd]
	if !strings.Contains(bunBranch, "await buildBun(context);") {
		t.Error("Bun target does not build the Bun artifact")
	}
	if strings.Contains(bunBranch, "fetchArtifactAlias") || strings.Contains(bunBranch, "TypeScriptDevelopmentEnvironment") {
		t.Error("Bun target unexpectedly resolves development or package-only aliases")
	}
}

// Vorpal.toml names the TypeScript program and builds it from the lockfile,
// package.json and tsconfig.json alone.
func TestTypeScriptFrontendVorpalTomlUsesTypeScript(t *testing.T) {
	typeScriptFrontendRender(t, typeScriptFrontendPortalConfig())
	got := goLambdaReadFile(t, "Vorpal.toml")
	want := hashNoticeLines + `language = "typescript"

[source]
includes = [
    "bun.lock",
    "bunfig.toml",
    "package.json",
    "src/vorpal.ts",
    "tsconfig.json"
]

[source.typescript]
entrypoint = "src/vorpal.ts"
`
	if got != want {
		t.Errorf("Vorpal.toml =\n%s\nwant\n%s", got, want)
	}
	if _, err := os.Stat("cmd/vorpal/main.go"); err == nil {
		t.Error("cmd/vorpal/main.go rendered; the config program is TypeScript")
	}
}

// Every string the config reaches the program through is a JSON string
// literal, so a quote or backslash in a tool alias or include cannot end it.
func TestTypeScriptFrontendVorpalProgramQuotesValues(t *testing.T) {
	for name, mutate := range map[string]func(*TypeScriptFrontendConfig){
		"default": func(*TypeScriptFrontendConfig) {},
		"no tools": func(c *TypeScriptFrontendConfig) {
			c.Vorpal.ExcludeTools = []string{"gitleaks", "jq", "just", "rumdl"}
		},
		"odd values": func(c *TypeScriptFrontendConfig) {
			c.Vorpal.Tools = []string{`a"b:1`, `c\d:2`, "e`${f}`:3"}
			c.Vorpal.PackageTools = []string{`p"q:1`, `r\s:2`}
			c.Vorpal.Includes = []string{`src/"x"`, `back\slash`}
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := NewTypeScriptFrontendConfig(Config{Name: "demo", Template: TypeScriptFrontendName})
			mutate(&cfg)
			typeScriptFrontendRender(t, cfg)
			src := goLambdaReadFile(t, typeScriptFrontendVorpalProgram)
			if got := typeScriptFrontendArray(t, src, "tools"); !slices.Equal(got, cfg.DevTools()) {
				t.Errorf("tools = %q, want %q", got, cfg.DevTools())
			}
			if got := typeScriptFrontendArray(t, src, "sourceIncludes"); !slices.Equal(got, cfg.SourceIncludes()) {
				t.Errorf("sourceIncludes = %q, want %q", got, cfg.SourceIncludes())
			}
			if len(cfg.PackageTools()) > 0 {
				if got := typeScriptFrontendArray(t, src, "packageTools"); !slices.Equal(got, cfg.PackageTools()) {
					t.Errorf("packageTools = %q, want %q", got, cfg.PackageTools())
				}
			}
			if strings.Contains(src, "<no value>") {
				t.Errorf("%s has an unrendered value:\n%s", typeScriptFrontendVorpalProgram, src)
			}
		})
	}
}

// typeScriptFrontendArray decodes the string array the rendered program
// declares as `const <name>: string[] = [ ... ];`, one JSON string per line.
func typeScriptFrontendArray(t *testing.T, src, name string) []string {
	t.Helper()
	_, rest, found := strings.Cut(src, "const "+name+": string[] = [\n")
	if !found {
		t.Fatalf("no %s array in:\n%s", name, src)
	}
	body, _, found := strings.Cut(rest, "];\n")
	if !found {
		t.Fatalf("%s array is not closed", name)
	}
	values := []string{}
	for line := range strings.SplitSeq(strings.TrimSuffix(body, "\n"), "\n") {
		if line == "" {
			continue
		}
		var v string
		if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimSpace(line), ",")), &v); err != nil {
			t.Fatalf("%s entry %q is not a JSON string: %v", name, line, err)
		}
		values = append(values, v)
	}
	return values
}

// The frontend source keeps only the default allowlist, so a local .env
// never reaches the registry, and always drops the output, node_modules and
// the config program.
func TestTypeScriptFrontendVorpalSourceIsAllowlisted(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate   func(*TypeScriptFrontendConfig)
		includes []string
		excludes []string
	}{
		"default": {
			func(*TypeScriptFrontendConfig) {},
			typeScriptFrontendDefaultSourceIncludes,
			[]string{"dist", "node_modules", "src/vorpal.ts"},
		},
		"portal": {
			func(c *TypeScriptFrontendConfig) { *c = typeScriptFrontendPortalConfig() },
			typeScriptFrontendPortalIncludes,
			[]string{"dist", "node_modules", "src/vorpal.ts"},
		},
		"output": {
			func(c *TypeScriptFrontendConfig) { c.Output = "build/web" },
			typeScriptFrontendDefaultSourceIncludes,
			[]string{"build/web", "node_modules", "src/vorpal.ts"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := NewTypeScriptFrontendConfig(Config{Name: "demo", Template: TypeScriptFrontendName})
			tc.mutate(&cfg)
			typeScriptFrontendRender(t, cfg)
			src := goLambdaReadFile(t, typeScriptFrontendVorpalProgram)
			excludes, includes := typeScriptFrontendArray(t, src, "sourceExcludes"), typeScriptFrontendArray(t, src, "sourceIncludes")
			if !slices.Equal(includes, tc.includes) {
				t.Errorf("source includes = %q, want %q", includes, tc.includes)
			}
			if !slices.Equal(excludes, tc.excludes) {
				t.Errorf("source excludes = %q, want %q", excludes, tc.excludes)
			}
		})
	}
}

// The justfile runs the named package.json scripts under bun, renders test
// only with scripts.test, and runs generate before check when set.
func TestTypeScriptFrontendJustfileRecipes(t *testing.T) {
	typeScriptFrontendRender(t, typeScriptFrontendPortalConfig())
	src := goLambdaReadFile(t, "justfile")
	for _, want := range []string{
		"build: install\n    bun --bun run build:prod\n",
		"check: install generate\n    bun --bun run lint\n    bun --bun run build:tsc\n",
		"generate: install\n    #!/usr/bin/env bash\n    set -euxo pipefail\n    " + typeScriptFrontendPortalGenerate + "\n",
		"install:\n    bun install --frozen-lockfile\n",
		"package name=\"quirk-frontend-portal\":\n    vorpal build --path '{{ name }}'\n",
		"vuln-scan: install\n    bun audit\n",
		"secret-scan:\n    gitleaks git",
		"doc-validate:\n    rumdl check",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("justfile does not contain %q:\n%s", want, src)
		}
	}
	for _, absent := range []string{"test:", "npm run", "npx", "node "} {
		if strings.Contains(src, absent) {
			t.Errorf("portal justfile contains %q", absent)
		}
	}

	cfg := NewTypeScriptFrontendConfig(Config{Name: "demo", Template: TypeScriptFrontendName})
	typeScriptFrontendRender(t, cfg)
	src = goLambdaReadFile(t, "justfile")
	if !strings.Contains(src, "check: install\n") || strings.Contains(src, "generate:") {
		t.Errorf("default justfile check has extra dependencies or a generate recipe:\n%s", src)
	}

	cfg.Scripts.Test = "test:unit"
	cfg.Audit = TypeScriptFrontendAuditConfig{Level: "high", Production: true}
	typeScriptFrontendRender(t, cfg)
	src = goLambdaReadFile(t, "justfile")
	for _, want := range []string{
		"test: install\n    bun --bun run test:unit\n",
		"vuln-scan: install\n    bun audit --audit-level=high --production\n",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("justfile does not contain %q:\n%s", want, src)
		}
	}
}

type typeScriptFrontendWorkflow struct {
	On          map[string]any `yaml:"on"`
	Permissions map[string]any `yaml:"permissions"`
	Jobs        map[string]struct {
		If          string            `yaml:"if"`
		Needs       scanJobsNeeds     `yaml:"needs"`
		Permissions map[string]string `yaml:"permissions"`
		RunsOn      string            `yaml:"runs-on"`
		Environment any               `yaml:"environment"`
		Concurrency struct {
			Group            string `yaml:"group"`
			CancelInProgress bool   `yaml:"cancel-in-progress"`
			Queue            string `yaml:"queue"`
		} `yaml:"concurrency"`
		Steps []scanJobsStep `yaml:"steps"`
	} `yaml:"jobs"`
}

func typeScriptFrontendReadWorkflow(t *testing.T) typeScriptFrontendWorkflow {
	t.Helper()
	src := goLambdaReadFile(t, ".github/workflows/ci.yaml")
	var wf typeScriptFrontendWorkflow
	if err := yaml.Unmarshal([]byte(src), &wf); err != nil {
		t.Fatalf("workflow does not parse: %v\n%s", err, src)
	}
	return wf
}

// The workflow has exactly a check and a build job, each with the fork guard
// and `contents: read` only. Nothing requests an OIDC token or a secret, and
// no job deploys or publishes.
func TestTypeScriptFrontendWorkflowHardening(t *testing.T) {
	for name, cfg := range map[string]TypeScriptFrontendConfig{
		"default": NewTypeScriptFrontendConfig(Config{Name: "demo", Template: TypeScriptFrontendName}),
		"portal":  typeScriptFrontendPortalConfig(),
	} {
		t.Run(name, func(t *testing.T) {
			typeScriptFrontendRender(t, cfg)
			src := goLambdaReadFile(t, ".github/workflows/ci.yaml")
			wf := typeScriptFrontendReadWorkflow(t)

			if _, ok := wf.On["push"]; !ok {
				t.Errorf("workflow on = %v, want push", wf.On)
			}
			if _, ok := wf.On["pull_request"]; !ok {
				t.Errorf("workflow on = %v, want pull_request", wf.On)
			}
			if _, ok := wf.On["pull_request_target"]; ok {
				t.Errorf("workflow runs on pull_request_target")
			}
			if wf.Permissions != nil {
				t.Errorf("workflow-level permissions = %v, want none", wf.Permissions)
			}

			var jobs []string
			for job := range wf.Jobs {
				jobs = append(jobs, job)
			}
			slices.Sort(jobs)
			if !slices.Equal(jobs, []string{"build", "check"}) {
				t.Errorf("jobs = %q, want [build check]", jobs)
			}

			guard := GoLambdaConfig{}.ForkGuardedIf("")
			for name, job := range wf.Jobs {
				if job.If != guard {
					t.Errorf("job %s if = %q, want the fork guard %q", name, job.If, guard)
				}
				if len(job.Permissions) != 1 || job.Permissions["contents"] != "read" {
					t.Errorf("job %s permissions = %v, want contents: read only", name, job.Permissions)
				}
				if job.RunsOn != PrivateKubernetesRunner {
					t.Errorf("job %s runs-on = %q, want %q", name, job.RunsOn, PrivateKubernetesRunner)
				}
				if job.Environment != nil {
					t.Errorf("job %s runs in environment %v", name, job.Environment)
				}
			}
			for _, absent := range []string{"id-token", "secrets.", "configure-aws-credentials", "aws s3", "cloudfront", "netrc", "upload-artifact"} {
				if strings.Contains(src, absent) {
					t.Errorf("workflow contains %q", absent)
				}
			}
		})
	}
}

// The check job runs the scans, `just check` and `vuln-scan` in that order,
// with `test` last only when scripts.test is set; build uses Vorpal after
// generate, copying the package when an artifact upload is configured.
func TestTypeScriptFrontendWorkflowSteps(t *testing.T) {
	typeScriptFrontendRender(t, typeScriptFrontendPortalConfig())
	wf := scanJobsWorkflow{}
	if err := yaml.Unmarshal([]byte(goLambdaReadFile(t, ".github/workflows/ci.yaml")), &wf); err != nil {
		t.Fatal(err)
	}
	want := []string{"just secret-scan", "just doc-validate", "just check", "just vuln-scan"}
	if got := scanJobsCheckRuns(wf); !slices.Equal(got, want) {
		t.Errorf("portal check runs %q, want %q", got, want)
	}
	var build []string
	for _, s := range wf.Jobs["build"].Steps {
		if s.Run != "" && s.Name != "Install GitHub CLI" {
			build = append(build, s.Run)
		}
	}
	if want := []string{"just generate", `just package "quirk-frontend-portal"`}; !slices.Equal(build, want) {
		t.Errorf("portal build runs %q, want %q", build, want)
	}

	cfg := NewTypeScriptFrontendConfig(Config{Name: "demo", Template: TypeScriptFrontendName})
	cfg.Scripts.Test = "test"
	cfg.Generate = []string{"just gen"}
	typeScriptFrontendRender(t, cfg)
	wf = scanJobsWorkflow{}
	if err := yaml.Unmarshal([]byte(goLambdaReadFile(t, ".github/workflows/ci.yaml")), &wf); err != nil {
		t.Fatal(err)
	}
	want = []string{"just secret-scan", "just doc-validate", "just check", "just vuln-scan", "just test"}
	if got := scanJobsCheckRuns(wf); !slices.Equal(got, want) {
		t.Errorf("check runs %q, want %q", got, want)
	}
	build = nil
	for _, s := range wf.Jobs["build"].Steps {
		if s.Run != "" && s.Name != "Install GitHub CLI" {
			build = append(build, s.Run)
		}
	}
	if want := []string{"just generate", `just package "demo"`}; !slices.Equal(build, want) {
		t.Errorf("build runs %q, want %q", build, want)
	}
}
