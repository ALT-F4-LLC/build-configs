package config

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const RustServiceName = "rust-service"

const rustServicePublishCondition = "github.event_name == 'push' && github.ref == 'refs/heads/main'"

var rustServiceLambdaFunctionNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var rustServiceLambdaPayloadPathPattern = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)

// RustServiceConfig builds Cargo programs into a Vorpal artifact and can
// package them in one image for ECR.
type RustServiceConfig struct {
	servicePublishingConfig
	Binary   string                  `json:"binary,omitempty" yaml:"binary,omitempty"`
	Programs []rustServiceProgram    `json:"programs,omitempty" yaml:"programs,omitempty"`
	Packages []string                `json:"packages,omitempty" yaml:"packages,omitempty"`
	Deploy   []rustServiceDeployment `json:"deploy,omitempty" yaml:"deploy,omitempty"`
	Vorpal   struct {
		Includes []string `json:"includes,omitempty" yaml:"includes,omitempty"`
	} `json:"vorpal,omitempty" yaml:"vorpal,omitempty"`
}

type rustServiceProgram struct {
	Name    string `json:"name" yaml:"name"`
	Package string `json:"package" yaml:"package"`
}

type rustServiceDeployment struct {
	DeployConfig
	Functions        []string                 `json:"functions" yaml:"functions"`
	Platform         string                   `json:"platform,omitempty" yaml:"platform,omitempty"`
	PostDeployInvoke *rustServiceLambdaInvoke `json:"postDeployInvoke,omitempty" yaml:"postDeployInvoke,omitempty"`
}

type rustServiceLambdaInvoke struct {
	Function    string `json:"function" yaml:"function"`
	PayloadFile string `json:"payloadFile,omitempty" yaml:"payloadFile,omitempty"`
}

func (d *rustServiceDeployment) UnmarshalJSON(data []byte) error {
	type imageDeploy struct {
		Functions        []string                 `json:"functions"`
		Platform         string                   `json:"platform"`
		PostDeployInvoke *rustServiceLambdaInvoke `json:"postDeployInvoke"`
	}
	var image imageDeploy
	if err := json.Unmarshal(data, &image); err != nil {
		return err
	}
	d.Functions, d.Platform, d.PostDeployInvoke = image.Functions, image.Platform, image.PostDeployInvoke
	return json.Unmarshal(data, &d.DeployConfig)
}

func NewRustServiceConfig(c Config) RustServiceConfig {
	return RustServiceConfig{
		servicePublishingConfig: newServicePublishingConfig(c),
		Binary:                  c.Name,
	}
}

func (c RustServiceConfig) SourceIncludes() []string {
	return append([]string{"Cargo.lock", "Cargo.toml", "build.rs", "src"}, c.Vorpal.Includes...)
}

func (c RustServiceConfig) VorpalSourceIncludes() []string {
	return append(append(terraformVorpalSourceIncludes(), c.SourceIncludes()...), "tests")
}

func (c RustServiceConfig) PublishIf() string {
	return "${{ " + rustServicePublishCondition + " }}"
}

func (c RustServiceConfig) PublishJobIf(_ string) string {
	return c.ForkGuardedIf(rustServicePublishCondition)
}

func (c RustServiceConfig) ReleaseArtifact() string {
	if len(c.Programs) > 0 {
		return c.Name
	}
	return c.Binary
}

func (c RustServiceConfig) WorkspacePackages() []string {
	packages := slices.Clone(c.Packages)
	for _, program := range c.Programs {
		if !slices.Contains(packages, program.Package) {
			packages = append(packages, program.Package)
		}
	}
	return packages
}

func (c RustServiceConfig) DeployPublishJob() string {
	if c.HasMultipleImageTargets() {
		return "merge"
	}
	return c.ImageTargets()[0].PushJob
}

func (c RustServiceConfig) DeployJobIf(d rustServiceDeployment) string {
	condition := rustServicePublishCondition + " && " + c.SuccessfulNeeds("check", c.DeployPublishJob())
	extra := strings.TrimSpace(d.If)
	if strings.HasPrefix(extra, "${{") && strings.HasSuffix(extra, "}}") {
		extra = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(extra, "${{"), "}}"))
	}
	if extra != "" {
		condition += " && (" + extra + ")"
	}
	return c.ForkGuardedIf(condition)
}

func (c RustServiceConfig) DeployArch(d rustServiceDeployment) string {
	for _, target := range c.ImageTargets() {
		if d.Platform == target.System || d.Platform == "" && !c.HasMultipleImageTargets() {
			return target.Arch
		}
	}
	return ""
}

func (c RustServiceConfig) validate() error {
	if !goServiceNamePattern.MatchString(c.Name) {
		return fmt.Errorf("name %q must be lowercase letters, digits, _ and -, starting with a letter or digit", c.Name)
	}
	if !goServiceNamePattern.MatchString(c.Binary) {
		return fmt.Errorf("binary %q must be lowercase letters, digits, _ and -, starting with a letter or digit", c.Binary)
	}
	if c.ReleaseArtifact() == c.DevEnvironment() || c.HasImage() && c.ReleaseArtifact() == c.ImageArtifact() {
		return fmt.Errorf("binary %q conflicts with a generated Vorpal artifact name", c.Binary)
	}
	if len(c.Programs) > 0 && c.Binary != c.Name {
		return fmt.Errorf("binary and programs cannot be configured together")
	}
	if c.Programs != nil && len(c.Programs) == 0 || len(c.Packages) > 0 && len(c.Programs) == 0 {
		return fmt.Errorf("workspace configuration requires at least one program")
	}
	programs := map[string]bool{}
	for _, program := range c.Programs {
		if !goServiceNamePattern.MatchString(program.Name) || !goServiceNamePattern.MatchString(program.Package) {
			return fmt.Errorf("program name %q and package %q must be lowercase letters, digits, _ and -, starting with a letter or digit", program.Name, program.Package)
		}
		if programs[program.Name] {
			return fmt.Errorf("programs contains duplicate binary %q", program.Name)
		}
		programs[program.Name] = true
	}
	packages := map[string]bool{}
	for _, pkg := range c.Packages {
		if !goServiceNamePattern.MatchString(pkg) || packages[pkg] {
			return fmt.Errorf("packages contains invalid or duplicate package %q", pkg)
		}
		packages[pkg] = true
	}
	for _, include := range c.Vorpal.Includes {
		if include == "." || !fs.ValidPath(include) {
			return fmt.Errorf("vorpal.includes entry %q must be a repository-relative file or directory", include)
		}
	}
	if err := c.Image.validate(); err != nil {
		return err
	}
	if len(c.Deploy) > 0 && !c.HasImage() {
		return fmt.Errorf("deploy requires image.repository")
	}
	environments := map[string]bool{}
	for _, d := range c.Deploy {
		if !goServiceEnvironmentPattern.MatchString(d.Environment) || environments[d.Environment] {
			return fmt.Errorf("deploy contains invalid or duplicate environment %q", d.Environment)
		}
		environments[d.Environment] = true
		if !goServiceRoleARNPattern.MatchString(d.RoleARN) {
			return fmt.Errorf("deploy %q requires an IAM role ARN", d.Environment)
		}
		if d.Region != c.Image.Region {
			return fmt.Errorf("deploy %q must use the image's AWS region %q", d.Environment, c.Image.Region)
		}
		if c.DeployArch(d) == "" {
			return fmt.Errorf("deploy %q must select one of the configured image platforms", d.Environment)
		}
		if len(d.Functions) == 0 {
			return fmt.Errorf("deploy %q requires at least one Lambda function", d.Environment)
		}
		for _, name := range d.Functions {
			if !rustServiceLambdaFunctionNamePattern.MatchString(name) {
				return fmt.Errorf("deploy %q contains invalid Lambda function name %q", d.Environment, name)
			}
		}
		if hook := d.PostDeployInvoke; hook != nil {
			if !rustServiceLambdaFunctionNamePattern.MatchString(hook.Function) {
				return fmt.Errorf("deploy %q postDeployInvoke contains invalid Lambda function name %q", d.Environment, hook.Function)
			}
			if path := hook.PayloadFile; path != "" && (path == "." || !fs.ValidPath(path) || !rustServiceLambdaPayloadPathPattern.MatchString(path)) {
				return fmt.Errorf("deploy %q postDeployInvoke.payloadFile %q must be a repository-relative path using letters, digits, dots, underscores, hyphens and slashes", d.Environment, path)
			}
		}
	}
	return nil
}

func (c RustServiceConfig) Render() error {
	if err := c.validate(); err != nil {
		return err
	}
	renderMap := templates.RenderMap{
		templates.AllCommonTemplates:    {".github/renovate.json"},
		templates.VorpalCommonTemplates: vorpalCommonFiles(),
		templates.RustServiceTemplates: {
			".github/workflows/ci.yaml",
			"justfile",
			"Vorpal.toml",
			"src/vorpal.ts",
		},
	}
	if c.HasImage() {
		renderMap[templates.ImagePublisherTemplates] = []string{".github/scripts/publish-image.sh"}
		if len(c.Image.SmokeTest) > 0 {
			renderMap[templates.ImagePublisherTemplates] = append(renderMap[templates.ImagePublisherTemplates], ".github/scripts/smoke-image.sh")
		}
	}
	files, err := templates.RenderTemplates(renderMap, c)
	if err != nil {
		return err
	}
	if err := addVorpalBunScaffold(files, c, false); err != nil {
		return err
	}
	if err := templates.WriteFiles(files); err != nil {
		return err
	}
	return makeVorpalShellExecutable()
}
