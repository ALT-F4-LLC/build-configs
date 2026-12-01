package config

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const TypeScriptFrontendName = "typescript-frontend"

// typeScriptFrontendVorpalProgram is the TypeScript Vorpal config program,
// the entrypoint Vorpal.toml names.
const typeScriptFrontendVorpalProgram = "src/vorpal.ts"

const (
	typeScriptFrontendMainDeploymentCondition = "github.ref == 'refs/heads/main'"
	typeScriptFrontendTagDeploymentCondition  = "startsWith(github.ref, 'refs/tags/')"
)

var (
	// typeScriptFrontendScriptPattern bounds a package.json script name, which
	// reaches justfile recipe bodies and the Vorpal program. It admits the
	// `build:tsc` style that npm and bun accept.
	typeScriptFrontendScriptPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:._-]*$`)

	// typeScriptFrontendOutputPattern bounds the build output directory, a
	// relative path that reaches shell words in the Vorpal build step.
	typeScriptFrontendOutputPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*$`)

	// typeScriptFrontendDefaultTools are the Vorpal aliases the development
	// environment fetches. Bun comes from the SDK's TypeScript development
	// environment, so it is not listed and cannot be excluded.
	typeScriptFrontendDefaultTools = []string{
		"gitleaks:8.30.1",
		"jq:1.8.1",
		"just:1.45.0",
		"rumdl:0.3.2",
	}

	// typeScriptFrontendDefaultSourceIncludes is the frontend source when
	// vorpal.includes is unset. Vorpal ignores .gitignore, uploads the source
	// to the registry and keeps a path only when an include equals it or one
	// of its leading directories, so the list names each file a Vite build
	// reads, in each common extension, while a local .env stays out. An entry
	// that matches nothing keeps nothing.
	typeScriptFrontendDefaultSourceIncludes = []string{
		"bun.lock",
		"bunfig.toml",
		"index.html",
		"package.json",
		"postcss.config.cjs",
		"postcss.config.js",
		"postcss.config.mjs",
		"postcss.config.ts",
		"public",
		"src",
		"tailwind.config.cjs",
		"tailwind.config.js",
		"tailwind.config.mjs",
		"tailwind.config.ts",
		"tsconfig.app.json",
		"tsconfig.json",
		"tsconfig.node.json",
		"vite.config.js",
		"vite.config.mjs",
		"vite.config.mts",
		"vite.config.ts",
	}

	// typeScriptFrontendAuditLevels are the severities `bun audit
	// --audit-level` accepts.
	typeScriptFrontendAuditLevels            = []string{"low", "moderate", "high", "critical"}
	typeScriptFrontendArtifactPattern        = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	typeScriptFrontendSecretPattern          = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	typeScriptFrontendDeployConditionPattern = regexp.MustCompile(`^(github\.ref == 'refs/heads/main'|startsWith\(github\.ref, 'refs/tags/'\))$`)
	typeScriptFrontendRoleARNPattern         = regexp.MustCompile(`^arn:aws:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@/_-]+$`)
	typeScriptFrontendRegionPattern          = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]+)*-[0-9]+$`)
	typeScriptFrontendBucketPattern          = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	typeScriptFrontendDistributionPattern    = regexp.MustCompile(`^[A-Z0-9]+$`)
	typeScriptFrontendEnvironmentPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// TypeScriptFrontendConfig renders a static TypeScript frontend repository:
// a bun project whose build script writes static files that Vorpal packages
// as one artifact. Static-site workflow behavior is opt-in.
type TypeScriptFrontendConfig struct {
	Config
	// Scripts names the package.json scripts the justfile runs.
	Scripts TypeScriptFrontendScripts `json:"scripts,omitempty" yaml:"scripts,omitempty"`
	// Commands override package scripts with shell commands for projects that
	// do not expose the conventional scripts.
	Commands TypeScriptFrontendCommands `json:"commands,omitempty" yaml:"commands,omitempty"`
	// Workflow opts into tag builds, static artifact handoff and deployments.
	Workflow TypeScriptFrontendWorkflow `json:"workflow,omitempty" yaml:"workflow,omitempty"`
	// Output is the directory the build script writes, relative to the
	// repository root. It defaults to dist.
	Output string `json:"output,omitempty" yaml:"output,omitempty"`
	// Generate lists shell lines for a `generate` justfile recipe that `check`
	// depends on, as in go-service.
	Generate []string `json:"generate,omitempty" yaml:"generate,omitempty"`
	// Audit tunes the `bun audit` run by `vuln-scan`.
	Audit  TypeScriptFrontendAuditConfig  `json:"audit,omitempty" yaml:"audit,omitempty"`
	Vorpal TypeScriptFrontendVorpalConfig `json:"vorpal,omitempty" yaml:"vorpal,omitempty"`
}

// TypeScriptFrontendAuditConfig maps to `bun audit` flags. Unset, every
// advisory in every locked dependency fails the scan.
type TypeScriptFrontendAuditConfig struct {
	// Level is the lowest severity that fails the scan: low, moderate, high or
	// critical.
	Level string `json:"level,omitempty" yaml:"level,omitempty"`
	// Production skips packages only devDependencies need.
	Production bool `json:"production,omitempty" yaml:"production,omitempty"`
}

// AuditArgs returns the `bun audit` flags, each preceded by a space, or the
// empty string.
func (c TypeScriptFrontendConfig) AuditArgs() string {
	var args []string
	if c.Audit.Level != "" {
		args = append(args, "--audit-level="+c.Audit.Level)
	}
	if c.Audit.Production {
		args = append(args, "--production")
	}
	if len(args) == 0 {
		return ""
	}
	return " " + strings.Join(args, " ")
}

// TypeScriptFrontendVorpalConfig takes go-lambda's vorpal options except
// extension, whose hook contract builds Go artifacts, and script, which the
// Vorpal CLI reads only for a Go config program.
type TypeScriptFrontendVorpalConfig struct {
	// Tools are Vorpal artifact aliases added to the default development
	// environment tools.
	Tools []string `json:"tools,omitempty" yaml:"tools,omitempty"`
	// PackageTools are additional artifact aliases included in the frontend
	// package build sandbox. Bun is included by default.
	PackageTools []string `json:"packageTools,omitempty" yaml:"packageTools,omitempty"`
	// ExcludeTools removes default tools by name (`jq`) or full alias
	// (`jq:1.8.1`).
	ExcludeTools []string `json:"excludeTools,omitempty" yaml:"excludeTools,omitempty"`
	// Includes replaces the frontend source allowlist with these paths,
	// relative to the project root. The output directory, node_modules and
	// the config program are excluded either way.
	Includes []string `json:"includes,omitempty" yaml:"includes,omitempty"`
}

// TypeScriptFrontendScripts names package.json scripts. An empty Test renders
// no test recipe and no CI test step.
type TypeScriptFrontendScripts struct {
	Build     string `json:"build,omitempty" yaml:"build,omitempty"`
	Lint      string `json:"lint,omitempty" yaml:"lint,omitempty"`
	Test      string `json:"test,omitempty" yaml:"test,omitempty"`
	Typecheck string `json:"typecheck,omitempty" yaml:"typecheck,omitempty"`
}

// TypeScriptFrontendCommands are optional local shell commands.
type TypeScriptFrontendCommands struct {
	Build   string `json:"build,omitempty" yaml:"build,omitempty"`
	Check   string `json:"check,omitempty" yaml:"check,omitempty"`
	Serve   string `json:"serve,omitempty" yaml:"serve,omitempty"`
	Preview string `json:"preview,omitempty" yaml:"preview,omitempty"`
	YouTube string `json:"youtube,omitempty" yaml:"youtube,omitempty"`
	GoCLI   string `json:"goCli,omitempty" yaml:"goCli,omitempty"`
}

// TypeScriptFrontendWorkflow opts a frontend into static-site workflow jobs.
type TypeScriptFrontendWorkflow struct {
	Tags                    []string                       `json:"tags,omitempty" yaml:"tags,omitempty"`
	BuildOnForkPullRequests bool                           `json:"buildOnForkPullRequests,omitempty" yaml:"buildOnForkPullRequests,omitempty"`
	ArtifactName            string                         `json:"artifactName,omitempty" yaml:"artifactName,omitempty"`
	YouTubeRefreshCommand   string                         `json:"youtubeRefreshCommand,omitempty" yaml:"youtubeRefreshCommand,omitempty"`
	YouTubeAPIKeySecret     string                         `json:"youtubeAPIKeySecret,omitempty" yaml:"youtubeAPIKeySecret,omitempty"`
	YouTubeChannelIDSecret  string                         `json:"youtubeChannelIDSecret,omitempty" yaml:"youtubeChannelIDSecret,omitempty"`
	Deployments             []TypeScriptFrontendDeployment `json:"deployments,omitempty" yaml:"deployments,omitempty"`
}

// TypeScriptFrontendDeployment describes one S3 and CloudFront target.
type TypeScriptFrontendDeployment struct {
	Name           string       `json:"name" yaml:"name"`
	Deploy         DeployConfig `json:"deploy" yaml:"deploy"`
	URL            string       `json:"url" yaml:"url"`
	Bucket         string       `json:"bucket" yaml:"bucket"`
	DistributionID string       `json:"distributionID" yaml:"distributionID"`
}

// CheckJobIf returns the check job's fork condition, respecting Pod Identity.
func (c TypeScriptFrontendConfig) CheckJobIf() string {
	if c.buildOnForkPullRequestsForJob("check") {
		return "!cancelled()"
	}
	return c.ForkGuardedIf("")
}

// BuildJobIf returns the build job's fork condition, respecting Pod Identity.
func (c TypeScriptFrontendConfig) BuildJobIf() string {
	if c.buildOnForkPullRequestsForJob("build") {
		return "!cancelled() && needs.check.result == 'success'"
	}
	return c.ForkGuardedIf("")
}

func (c TypeScriptFrontendConfig) buildOnForkPullRequestsForJob(job string) bool {
	return c.Workflow.BuildOnForkPullRequests && !runnerUsesPodIdentity(c.RunnerForJob(job))
}

// NeedsWorkflowVorpalSetup reports whether the selected workflow runner needs
// Vorpal installed before its generated shell can be used.
func (c TypeScriptFrontendConfig) NeedsWorkflowVorpalSetup() bool {
	return c.Runner() != PrivateRunner
}

func (c TypeScriptFrontendConfig) NeedsWorkflowVorpalSetupForJob(job string) bool {
	return c.NeedsVorpalSetupForJob(job)
}

// DeploymentJobIf adds a mandatory push-only guard around the configured ref condition.
func (c TypeScriptFrontendConfig) DeploymentJobIf(deployment TypeScriptFrontendDeployment) string {
	return "github.event_name == 'push' && (" + deployment.Deploy.If + ")"
}

// NeedsMainHeadCheck reports whether a deployment must still target the
// current main commit before it is allowed to publish.
func (c TypeScriptFrontendConfig) NeedsMainHeadCheck(deployment TypeScriptFrontendDeployment) bool {
	return deployment.Deploy.If == typeScriptFrontendMainDeploymentCondition
}

// YAMLQuote safely renders a string scalar as a double-quoted YAML value.
func (c TypeScriptFrontendConfig) YAMLQuote(value string) string {
	return strconv.Quote(value)
}

func NewTypeScriptFrontendConfig(c Config) TypeScriptFrontendConfig {
	return TypeScriptFrontendConfig{
		Config: c,
		Scripts: TypeScriptFrontendScripts{
			Build:     "build",
			Lint:      "lint",
			Typecheck: "typecheck",
		},
		Output: "dist",
	}
}

// DevTools returns the Vorpal artifact aliases the development environment
// fetches: the defaults plus Tools, minus ExcludeTools.
func (c TypeScriptFrontendConfig) DevTools() []string {
	return resolveTools(typeScriptFrontendDefaultTools, c.Vorpal.Tools, c.Vorpal.ExcludeTools)
}

// PackageTools returns additional Vorpal artifact aliases for the frontend
// package build sandbox. Bun remains included independently.
func (c TypeScriptFrontendConfig) PackageTools() []string {
	return c.Vorpal.PackageTools
}

// HasDevTool reports whether the development environment carries the named
// tool at any version.
func (c TypeScriptFrontendConfig) HasDevTool(name string) bool {
	return hasTool(c.DevTools(), name)
}

// ForkGuardedIf returns a job `if:` expression that requires the fork guard
// and, when condition is set, condition as well, as go-lambda's does.
func (c TypeScriptFrontendConfig) ForkGuardedIf(condition string) string {
	return GoLambdaConfig{}.ForkGuardedIf(condition)
}

// SourceIncludes returns the paths the frontend source keeps:
// vorpal.includes when set, else typeScriptFrontendDefaultSourceIncludes.
func (c TypeScriptFrontendConfig) SourceIncludes() []string {
	if len(c.Vorpal.Includes) > 0 {
		return c.Vorpal.Includes
	}
	return typeScriptFrontendDefaultSourceIncludes
}

// VorpalSourceIncludes returns the inputs used to build the generated Vorpal program.
func (TypeScriptFrontendConfig) VorpalSourceIncludes() []string {
	return terraformVorpalSourceIncludes()
}

// SourceExcludes returns the paths no frontend source keeps: the build
// output, so a local build never changes the artifact digest; node_modules,
// which the build step installs from the app lockfile; and the Vorpal config
// program, which the frontend build never reads.
func (c TypeScriptFrontendConfig) SourceExcludes() []string {
	excludes := []string{c.Output}
	for _, p := range []string{"node_modules", typeScriptFrontendVorpalProgram} {
		if p != c.Output {
			excludes = append(excludes, p)
		}
	}
	return excludes
}

// CheckDeps returns the recipes `just check` depends on, each preceded by a
// space.
func (c TypeScriptFrontendConfig) CheckDeps() string {
	deps := []string{"install"}
	if len(c.Generate) > 0 {
		deps = append(deps, "generate")
	}
	return " " + strings.Join(deps, " ")
}

func (c TypeScriptFrontendConfig) validate() error {
	if !goServiceNamePattern.MatchString(c.Name) {
		return fmt.Errorf("name %q must be lowercase letters, digits, _ and -, starting with a letter or digit", c.Name)
	}

	for _, s := range []struct {
		field, script string
		optional      bool
	}{
		{"scripts.build", c.Scripts.Build, c.Commands.Build != ""},
		{"scripts.lint", c.Scripts.Lint, c.Commands.Check != ""},
		{"scripts.typecheck", c.Scripts.Typecheck, c.Commands.Check != ""},
		{"scripts.test", c.Scripts.Test, true},
	} {
		if s.optional && s.script == "" {
			continue
		}
		if !typeScriptFrontendScriptPattern.MatchString(s.script) {
			return fmt.Errorf("%s %q must be a package.json script name: letters, digits, :, ., _ and -", s.field, s.script)
		}
	}

	if c.Audit.Level != "" && !slices.Contains(typeScriptFrontendAuditLevels, c.Audit.Level) {
		return fmt.Errorf("audit.level %q must be one of %s", c.Audit.Level, strings.Join(typeScriptFrontendAuditLevels, ", "))
	}

	if !typeScriptFrontendOutputPattern.MatchString(c.Output) || slices.Contains(strings.Split(c.Output, "/"), "..") {
		return fmt.Errorf("output %q must be a relative directory such as dist, with no leading ./ or /, and no .. segment", c.Output)
	}

	// Vorpal matches includes as path prefixes from the root: an empty entry
	// keeps every path and a ./ or / prefix keeps none.
	for _, include := range c.Vorpal.Includes {
		if include == "" || strings.HasPrefix(include, "/") || strings.HasPrefix(include, "./") || slices.Contains(strings.Split(include, "/"), "..") {
			return fmt.Errorf("vorpal.includes entry %q must be a non-empty relative path with no leading ./ or /, and no .. segment", include)
		}
	}

	for _, line := range c.Generate {
		if strings.ContainsAny(line, "\r\n") {
			return fmt.Errorf("generate line %q contains a newline; list one shell line per entry", line)
		}
	}
	for _, command := range []struct{ field, value string }{
		{"commands.build", c.Commands.Build}, {"commands.check", c.Commands.Check},
		{"commands.serve", c.Commands.Serve}, {"commands.preview", c.Commands.Preview},
		{"commands.youtube", c.Commands.YouTube},
		{"commands.goCli", c.Commands.GoCLI}, {"workflow.youtubeRefreshCommand", c.Workflow.YouTubeRefreshCommand},
	} {
		if strings.ContainsAny(command.value, "\r\n") {
			return fmt.Errorf("%s contains a newline; use one shell command per field", command.field)
		}
	}
	if (c.Workflow.YouTubeAPIKeySecret == "") != (c.Workflow.YouTubeChannelIDSecret == "") || (c.Workflow.YouTubeRefreshCommand != "" && c.Workflow.YouTubeAPIKeySecret == "") {
		return fmt.Errorf("workflow.youtubeRefreshCommand requires both YouTube secret names")
	}
	if c.Workflow.YouTubeRefreshCommand == "" && (c.Workflow.YouTubeAPIKeySecret != "" || c.Workflow.YouTubeChannelIDSecret != "") {
		return fmt.Errorf("workflow YouTube secret names require youtubeRefreshCommand")
	}
	for _, secret := range []struct{ field, value string }{
		{"workflow.youtubeAPIKeySecret", c.Workflow.YouTubeAPIKeySecret},
		{"workflow.youtubeChannelIDSecret", c.Workflow.YouTubeChannelIDSecret},
	} {
		if secret.value != "" && !typeScriptFrontendSecretPattern.MatchString(secret.value) {
			return fmt.Errorf("%s %q must be a GitHub secret identifier", secret.field, secret.value)
		}
	}
	if c.Workflow.ArtifactName != "" && !typeScriptFrontendArtifactPattern.MatchString(c.Workflow.ArtifactName) {
		return fmt.Errorf("workflow.artifactName %q must contain only letters, digits, dot, underscore or hyphen", c.Workflow.ArtifactName)
	}
	if len(c.Workflow.Deployments) > 0 && c.Workflow.ArtifactName == "" {
		return fmt.Errorf("workflow.artifactName is required when deployments are configured")
	}
	hasPositiveTagPattern := false
	for _, tag := range c.Workflow.Tags {
		if tag == "" || tag == "!" || strings.ContainsAny(tag, " \t\r\n\x00") {
			return fmt.Errorf("workflow.tags entries must be usable single-line patterns without whitespace")
		}
		if !strings.HasPrefix(tag, "!") {
			hasPositiveTagPattern = true
		}
	}
	if len(c.Workflow.Tags) > 0 && !hasPositiveTagPattern {
		return fmt.Errorf("workflow.tags requires at least one positive tag pattern")
	}
	names := make(map[string]struct{}, len(c.Workflow.Deployments))
	buckets := make(map[string]struct{}, len(c.Workflow.Deployments))
	distributions := make(map[string]struct{}, len(c.Workflow.Deployments))
	hasTagDeployment := false
	for _, deployment := range c.Workflow.Deployments {
		if !goServiceNamePattern.MatchString(deployment.Name) {
			return fmt.Errorf("workflow deployment name %q is invalid", deployment.Name)
		}
		if _, exists := names[deployment.Name]; exists {
			return fmt.Errorf("workflow deployment name %q is duplicated", deployment.Name)
		}
		names[deployment.Name] = struct{}{}
		if !typeScriptFrontendDeployConditionPattern.MatchString(deployment.Deploy.If) {
			return fmt.Errorf("workflow deployment %q if must constrain github.ref to a branch or tag push", deployment.Name)
		}
		if deployment.Deploy.If == typeScriptFrontendTagDeploymentCondition {
			hasTagDeployment = true
		}
		if !typeScriptFrontendEnvironmentPattern.MatchString(deployment.Deploy.Environment) || !typeScriptFrontendEnvironmentPattern.MatchString(deployment.Deploy.GithubEnvironment) {
			return fmt.Errorf("workflow deployment %q requires valid deploy and GitHub environment names", deployment.Name)
		}
		if !typeScriptFrontendRoleARNPattern.MatchString(deployment.Deploy.RoleARN) {
			return fmt.Errorf("workflow deployment %q roleArn is invalid", deployment.Name)
		}
		if !typeScriptFrontendRegionPattern.MatchString(deployment.Deploy.Region) {
			return fmt.Errorf("workflow deployment %q region is invalid", deployment.Name)
		}
		bucketURL, err := url.Parse(deployment.Bucket)
		if err != nil || bucketURL.Scheme != "s3" || !typeScriptFrontendBucketPattern.MatchString(bucketURL.Host) || bucketURL.Path != "/" && bucketURL.Path != "" || bucketURL.RawQuery != "" || bucketURL.Fragment != "" {
			return fmt.Errorf("workflow deployment %q bucket must identify only an S3 bucket", deployment.Name)
		}
		if !typeScriptFrontendDistributionPattern.MatchString(deployment.DistributionID) {
			return fmt.Errorf("workflow deployment %q distributionID is invalid", deployment.Name)
		}
		if _, exists := buckets[bucketURL.Host]; exists {
			return fmt.Errorf("workflow deployment bucket %q is duplicated", bucketURL.Host)
		}
		buckets[bucketURL.Host] = struct{}{}
		if _, exists := distributions[deployment.DistributionID]; exists {
			return fmt.Errorf("workflow deployment distributionID %q is duplicated", deployment.DistributionID)
		}
		distributions[deployment.DistributionID] = struct{}{}
		deployURL, err := url.Parse(deployment.URL)
		if err != nil || deployURL.Scheme != "https" || deployURL.Host == "" || deployURL.User != nil || deployURL.RawQuery != "" || deployURL.Fragment != "" {
			return fmt.Errorf("workflow deployment %q url must be an HTTPS URL without credentials, query or fragment", deployment.Name)
		}
	}
	if hasTagDeployment && !hasPositiveTagPattern {
		return fmt.Errorf("workflow tag deployments require workflow.tags with at least one positive tag pattern")
	}

	return nil
}

func (c TypeScriptFrontendConfig) renderMap() templates.RenderMap {
	return templates.RenderMap{
		templates.AllCommonTemplates: {
			".github/renovate.json",
		},
		templates.VorpalCommonTemplates: vorpalCommonFiles(),
		templates.TypeScriptFrontendTemplates: {
			".github/workflows/ci.yaml",
			"justfile",
			"Vorpal.toml",
		},
	}
}

func (c TypeScriptFrontendConfig) Render() error {
	if err := c.validate(); err != nil {
		return err
	}

	files, err := templates.RenderTemplates(c.renderMap(), c)
	if err != nil {
		return err
	}

	vorpalProgram, err := templates.RenderTemplate(templates.TypeScriptFrontendTemplates, typeScriptFrontendVorpalProgram+".tmpl", c)
	if err != nil {
		return err
	}
	files["./"+typeScriptFrontendVorpalProgram] = vorpalProgram

	if err := templates.WriteFiles(files); err != nil {
		return err
	}

	return makeVorpalShellExecutable()
}
