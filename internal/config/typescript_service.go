package config

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const TypeScriptServiceName = "typescript-service"

const (
	typeScriptServiceVorpalProgram    = "src/vorpal.ts"
	typeScriptServiceDefaultRootfs    = "linux-vorpal:latest"
	typeScriptServicePublishCondition = "github.event_name == 'push' && (github.ref == 'refs/heads/main' || startsWith(github.ref, 'refs/tags/'))"
)

var (
	typeScriptServiceEntrypointPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*\.ts$`)
)

// TypeScriptServiceConfig renders a TypeScript service repository and, when
// image.repository is set, native-architecture OCI builds and ECR publishing.
type TypeScriptServiceConfig struct {
	Config
	Services   []string                     `json:"services,omitempty" yaml:"services,omitempty"`
	Entrypoint string                       `json:"entrypoint,omitempty" yaml:"entrypoint,omitempty"`
	Image      TypeScriptServiceImageConfig `json:"image,omitempty" yaml:"image,omitempty"`
}

type TypeScriptServiceImageConfig struct {
	Repository        string   `json:"repository,omitempty" yaml:"repository,omitempty"`
	RoleARN           string   `json:"roleArn,omitempty" yaml:"roleArn,omitempty"`
	Rootfs            string   `json:"rootfs,omitempty" yaml:"rootfs,omitempty"`
	Account           string   `json:"account,omitempty" yaml:"account,omitempty"`
	Region            string   `json:"region,omitempty" yaml:"region,omitempty"`
	GithubEnvironment string   `json:"githubEnvironment,omitempty" yaml:"githubEnvironment,omitempty"`
	Platforms         []string `json:"platforms,omitempty" yaml:"platforms,omitempty"`
}

type TypeScriptServiceImageTarget struct {
	System        string
	Arch          string
	ImageArtifact string
	BuildJob      string
	PushJob       string
}

func NewTypeScriptServiceConfig(c Config) TypeScriptServiceConfig {
	return TypeScriptServiceConfig{
		Config:     c,
		Services:   []string{c.Name},
		Entrypoint: "src/main.ts",
		Image: TypeScriptServiceImageConfig{
			Rootfs:    typeScriptServiceDefaultRootfs,
			Account:   DefaultAccount,
			Region:    DefaultRegion,
			Platforms: []string{"x86_64-linux", "aarch64-linux"},
		},
	}
}

func (c TypeScriptServiceConfig) DevEnvironment() string { return c.Name + "-shell" }

func (c TypeScriptServiceConfig) SourceIncludes() []string {
	includes := []string{"bun.lock", "package.json", "src", "tsconfig.json"}
	entrypointDir := path.Dir(c.Entrypoint)
	if entrypointDir == "." {
		includes = append(includes, c.Entrypoint)
	} else if entrypointDir != "src" && !strings.HasPrefix(entrypointDir, "src/") {
		includes = append(includes, entrypointDir)
	}
	return includes
}

func (c TypeScriptServiceConfig) VorpalSourceIncludes() []string {
	return c.SourceIncludes()
}

func (c TypeScriptServiceConfig) Registry() string {
	return c.Image.Account + ".dkr.ecr." + c.Image.Region + ".amazonaws.com"
}

func (c TypeScriptServiceConfig) ImageTargets() []TypeScriptServiceImageTarget {
	if c.Image.Repository == "" {
		return nil
	}
	targets := make([]TypeScriptServiceImageTarget, 0, len(c.Image.Platforms))
	for _, system := range []string{"x86_64-linux", "aarch64-linux"} {
		if !slices.Contains(c.Image.Platforms, system) {
			continue
		}
		arch := "amd64"
		if system == "aarch64-linux" {
			arch = "arm64"
		}
		targets = append(targets, TypeScriptServiceImageTarget{
			System:        system,
			Arch:          arch,
			ImageArtifact: c.Name + "-image",
			BuildJob:      "build-" + arch,
			PushJob:       "push-" + arch,
		})
	}
	return targets
}

func (c TypeScriptServiceConfig) HasImage() bool                { return c.Image.Repository != "" }
func (c TypeScriptServiceConfig) HasMultipleImageTargets() bool { return len(c.ImageTargets()) > 1 }

func (c TypeScriptServiceConfig) ImageArtifact() string { return c.Name + "-image" }

func (c TypeScriptServiceConfig) RunnerForJob(job string) string {
	if runner := c.GitHub.Jobs[job].RunsOn; runner != "" {
		return runner
	}
	if c.GitHub.RunsOn != "" {
		return c.GitHub.RunsOn
	}
	if c.Visibility == VisibilityPublic {
		return PublicRunner
	}
	return PrivateKubernetesRunner
}

func (c TypeScriptServiceConfig) NeedsVorpalOIDCForJob(job string) bool {
	runner := c.RunnerForJob(job)
	return runner != PrivateRunner && !runnerUsesPodIdentity(runner)
}

// RunnerForPlatform preserves job and repository overrides before selecting
// the native runner for this Vorpal system and repository visibility.
func (c TypeScriptServiceConfig) RunnerForPlatform(job, system string) string {
	if runner := c.GitHub.Jobs[job].RunsOn; runner != "" {
		return runner
	}
	if c.GitHub.RunsOn != "" {
		return c.GitHub.RunsOn
	}
	if c.Visibility == VisibilityPublic {
		if system == "aarch64-linux" {
			return PublicARM64Runner
		}
		return PublicRunner
	}
	if system == "aarch64-linux" {
		return PrivateKubernetesARM64Runner
	}
	return PrivateKubernetesRunner
}

func (c TypeScriptServiceConfig) NeedsVorpalOIDCForPlatform(job, system string) bool {
	runner := c.RunnerForPlatform(job, system)
	return runner != PrivateRunner && !runnerUsesPodIdentity(runner)
}

func (c TypeScriptServiceConfig) VorpalSetupStepForJob(job string, indent int) string {
	runner := c.RunnerForJob(job)
	if runner == PrivateRunner {
		return ""
	}
	return vorpalSetupStep(indent, c.VorpalRoleARN(), runnerUsesPodIdentity(runner))
}

func (c TypeScriptServiceConfig) VorpalSetupStepForPlatform(job, system string, indent int) string {
	runner := c.RunnerForPlatform(job, system)
	if runner == PrivateRunner {
		return ""
	}
	return vorpalSetupStep(indent, c.VorpalRoleARN(), runnerUsesPodIdentity(runner))
}

func (c TypeScriptServiceConfig) ForkGuardedIf(condition string) string {
	return GoLambdaConfig{}.ForkGuardedIf(condition)
}

func (c TypeScriptServiceConfig) PublishIf() string {
	return "${{ " + typeScriptServicePublishCondition + " }}"
}

func (c TypeScriptServiceConfig) PublishJobIf() string {
	return c.ForkGuardedIf(typeScriptServicePublishCondition)
}

func (c TypeScriptServiceConfig) validate() error {
	if !goServiceNamePattern.MatchString(c.Name) {
		return fmt.Errorf("name %q must be lowercase letters, digits, _ and -, starting with a letter or digit", c.Name)
	}
	if len(c.Services) == 0 {
		return errors.New("services is empty; a typescript-service project builds at least one service")
	}
	if !typeScriptServiceEntrypointPattern.MatchString(c.Entrypoint) || path.IsAbs(c.Entrypoint) || slices.Contains(strings.Split(c.Entrypoint, "/"), "..") || path.Clean(c.Entrypoint) != c.Entrypoint {
		return fmt.Errorf("entrypoint %q must be a relative TypeScript path without . or .. segments", c.Entrypoint)
	}

	claimed := map[string]string{}
	claim := func(name, kind string) error {
		if previous, ok := claimed[name]; ok {
			return fmt.Errorf("%q is both %s and %s; Vorpal artifact names must be unique", name, previous, kind)
		}
		claimed[name] = kind
		return nil
	}
	if err := claim(c.DevEnvironment(), "the development environment"); err != nil {
		return err
	}
	for _, service := range c.Services {
		if !goServiceNamePattern.MatchString(service) {
			return fmt.Errorf("service %q must be lowercase letters, digits, _ and -, starting with a letter or digit", service)
		}
		if err := claim(service, "a service"); err != nil {
			return err
		}
	}
	if !goServiceAliasPattern.MatchString(c.Image.Rootfs) {
		return fmt.Errorf("image.rootfs %q must be a Vorpal alias of the form <name>:<version>", c.Image.Rootfs)
	}
	if len(c.Image.Platforms) == 0 {
		return errors.New("image.platforms is empty; choose x86_64-linux, aarch64-linux, or both")
	}
	seenPlatforms := map[string]bool{}
	for _, platform := range c.Image.Platforms {
		if platform != "x86_64-linux" && platform != "aarch64-linux" {
			return fmt.Errorf("image.platforms contains unsupported platform %q; supported platforms are x86_64-linux and aarch64-linux", platform)
		}
		if seenPlatforms[platform] {
			return fmt.Errorf("image.platforms contains duplicate platform %q", platform)
		}
		seenPlatforms[platform] = true
	}

	if c.Image.Repository == "" {
		if c.Image.RoleARN != "" || c.Image.GithubEnvironment != "" {
			return errors.New("image.roleArn and image.githubEnvironment take effect only with image.repository; set it or remove them")
		}
		return nil
	}
	if !goServiceRepositoryPattern.MatchString(c.Image.Repository) {
		return fmt.Errorf("image.repository %q must be a lowercase registry path such as org/service", c.Image.Repository)
	}
	if !goServiceRoleARNPattern.MatchString(c.Image.RoleARN) {
		return fmt.Errorf("image.roleArn %q must be an IAM role ARN; it is required with image.repository", c.Image.RoleARN)
	}
	if !goServiceAccountPattern.MatchString(c.Image.Account) {
		return fmt.Errorf("image.account %q must be a 12-digit AWS account ID", c.Image.Account)
	}
	if !goServiceRegionPattern.MatchString(c.Image.Region) {
		return fmt.Errorf("image.region %q must be an AWS region such as us-west-2", c.Image.Region)
	}
	if c.Image.GithubEnvironment != "" && !goServiceEnvironmentPattern.MatchString(c.Image.GithubEnvironment) {
		return fmt.Errorf("image.githubEnvironment %q must start with a letter and hold only letters, digits, _ and -", c.Image.GithubEnvironment)
	}
	if err := claim(c.ImageArtifact(), "the image"); err != nil {
		return err
	}
	return nil
}

func (c TypeScriptServiceConfig) renderMap() templates.RenderMap {
	return templates.RenderMap{
		templates.AllCommonTemplates: {
			".github/renovate.json",
		},
		templates.VorpalCommonTemplates: vorpalCommonFiles(),
		templates.TypeScriptServiceTemplates: {
			".github/workflows/ci.yaml",
			"justfile",
			"Vorpal.toml",
		},
		templates.ImagePublisherTemplates: {
			".github/scripts/publish-image.sh",
		},
	}
}

func (c TypeScriptServiceConfig) Render() error {
	if err := c.validate(); err != nil {
		return err
	}
	files, err := templates.RenderTemplates(c.renderMap(), c)
	if err != nil {
		return err
	}
	program, err := templates.RenderTemplate(templates.TypeScriptServiceTemplates, typeScriptServiceVorpalProgram+".tmpl", c)
	if err != nil {
		return err
	}
	files["./"+typeScriptServiceVorpalProgram] = program
	if err := templates.WriteFiles(files); err != nil {
		return err
	}
	return makeVorpalShellExecutable()
}
