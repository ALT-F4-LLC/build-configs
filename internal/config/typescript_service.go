package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const TypeScriptServiceName = "typescript-service"

const (
	typeScriptServiceVorpalProgram    = "src/vorpal.ts"
	typeScriptServiceDefaultRootfs    = "linux-vorpal:latest"
	typeScriptServicePublishCondition = "github.event_name == 'push' && (github.ref == 'refs/heads/main' || startsWith(github.ref, 'refs/tags/'))"
	typeScriptServiceBiomeLineWidth   = 100
)

var (
	typeScriptServiceEntrypointPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*\.ts$`)
)

// TypeScriptServiceConfig renders a TypeScript service repository and, when
// image.repository is set, native-architecture OCI builds and ECR publishing.
type TypeScriptServiceConfig struct {
	Config
	Services    []string                     `json:"services,omitempty" yaml:"services,omitempty"`
	Entrypoint  string                       `json:"entrypoint,omitempty" yaml:"entrypoint,omitempty"`
	Entrypoints map[string]string            `json:"entrypoints,omitempty" yaml:"entrypoints,omitempty"`
	Image       TypeScriptServiceImageConfig `json:"image,omitempty" yaml:"image,omitempty"`
}

type TypeScriptServiceImageConfig struct {
	Repository        string   `json:"repository,omitempty" yaml:"repository,omitempty"`
	RoleARN           string   `json:"roleArn,omitempty" yaml:"roleArn,omitempty"`
	Rootfs            string   `json:"rootfs,omitempty" yaml:"rootfs,omitempty"`
	Account           string   `json:"account,omitempty" yaml:"account,omitempty"`
	Region            string   `json:"region,omitempty" yaml:"region,omitempty"`
	GithubEnvironment string   `json:"githubEnvironment,omitempty" yaml:"githubEnvironment,omitempty"`
	Platforms         []string `json:"platforms,omitempty" yaml:"platforms,omitempty"`
	SmokeTest         []string `json:"smokeTest,omitempty" yaml:"smokeTest,omitempty"`
}

func (c TypeScriptServiceImageConfig) SmokeTestArgvBase64() string {
	argv, _ := json.Marshal(c.SmokeTest)
	return base64.StdEncoding.EncodeToString(argv)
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

func (c TypeScriptServiceConfig) DevEnvironment() string { return c.Name + "-dev" }

func (c TypeScriptServiceConfig) SourceIncludes() []string {
	includes := []string{"bun.lock", "package.json", "src", "tsconfig.json"}
	for _, service := range c.Services {
		entrypoint := c.entrypointForService(service)
		entrypointDir := path.Dir(entrypoint)
		include := ""
		if entrypointDir == "." {
			include = entrypoint
		} else if entrypointDir != "src" && !strings.HasPrefix(entrypointDir, "src/") {
			include = entrypointDir
		}
		if include != "" && !slices.Contains(includes, include) {
			includes = append(includes, include)
		}
	}
	return includes
}

func (c TypeScriptServiceConfig) entrypointForService(service string) string {
	if entrypoint, ok := c.Entrypoints[service]; ok {
		return entrypoint
	}
	return c.Entrypoint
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

func (c TypeScriptServiceConfig) ServicesLiteral() string {
	return typeScriptStringArrayLiteral("const services = ", c.Services)
}

func (c TypeScriptServiceConfig) EntrypointsLiteral() string {
	if len(c.Entrypoints) == 0 {
		return "{}"
	}
	services := make([]string, 0, len(c.Entrypoints))
	for service := range c.Entrypoints {
		services = append(services, service)
	}
	sort.Strings(services)
	properties := make([]string, 0, len(services))
	for _, service := range services {
		properties = append(properties, fmt.Sprintf("%q: %q", service, c.Entrypoints[service]))
	}
	return "{\n  " + strings.Join(properties, ",\n  ") + ",\n}"
}

func (c TypeScriptServiceConfig) SourceIncludesLiteral() string {
	return typeScriptStringArrayLiteral("const sourceIncludes = ", c.SourceIncludes())
}

func (c TypeScriptServiceConfig) ImageTargetsLiteral() string {
	targets := c.ImageTargets()
	elements := make([]string, 0, len(targets))
	for _, target := range targets {
		elements = append(elements, typeScriptImageTargetLiteral(target))
	}
	return typeScriptArrayLiteral("const imageTargets: ImageTarget[] = ", elements)
}

func typeScriptStringArrayLiteral(prefix string, values []string) string {
	elements := make([]string, 0, len(values))
	for _, value := range values {
		elements = append(elements, fmt.Sprintf("%q", value))
	}
	return typeScriptArrayLiteral(prefix, elements)
}

func typeScriptImageTargetLiteral(target TypeScriptServiceImageTarget) string {
	compact := fmt.Sprintf("{ artifact: %q, system: %q }", target.ImageArtifact, target.System)
	if len("  "+compact+",") <= typeScriptServiceBiomeLineWidth {
		return compact
	}
	return fmt.Sprintf("{\n    artifact: %q,\n    system: %q,\n  }", target.ImageArtifact, target.System)
}

func typeScriptArrayLiteral(prefix string, elements []string) string {
	compact := "[" + strings.Join(elements, ", ") + "]"
	if !strings.Contains(compact, "\n") && len(prefix+compact+";") <= typeScriptServiceBiomeLineWidth {
		return compact
	}
	lines := make([]string, 0, len(elements))
	for _, element := range elements {
		lines = append(lines, "  "+element+",")
	}
	return "[\n" + strings.Join(lines, "\n") + "\n]"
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
	if err := validateTypeScriptServiceEntrypoint("entrypoint", c.Entrypoint); err != nil {
		return err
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
	services := make(map[string]struct{}, len(c.Services))
	for _, service := range c.Services {
		services[service] = struct{}{}
	}
	for service, entrypoint := range c.Entrypoints {
		if _, ok := services[service]; !ok {
			return fmt.Errorf("entrypoints service %q is not listed in services", service)
		}
		if err := validateTypeScriptServiceEntrypoint("entrypoints."+service, entrypoint); err != nil {
			return err
		}
	}
	resolvedEntrypoints := make(map[string]string, len(c.Services))
	for _, service := range c.Services {
		entrypoint := c.entrypointForService(service)
		if previous, ok := resolvedEntrypoints[entrypoint]; ok {
			return fmt.Errorf("services %q and %q resolve to the same entrypoint %q", previous, service, entrypoint)
		}
		resolvedEntrypoints[entrypoint] = service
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
	if c.Image.SmokeTest != nil && len(c.Image.SmokeTest) == 0 {
		return errors.New("image.smokeTest must be a non-empty argv array")
	}
	if len(c.Image.SmokeTest) > 0 {
		if c.Image.SmokeTest[0] == "" {
			return errors.New("image.smokeTest must start with a non-empty executable")
		}
		for i, arg := range c.Image.SmokeTest {
			if !utf8.ValidString(arg) {
				return fmt.Errorf("image.smokeTest argument %d is not valid UTF-8", i)
			}
			if strings.ContainsRune(arg, '\x00') {
				return fmt.Errorf("image.smokeTest argument %d contains a NUL byte", i)
			}
		}
	}

	if c.Image.Repository == "" {
		if len(c.Image.SmokeTest) > 0 {
			return errors.New("image.smokeTest requires image.repository")
		}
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

func validateTypeScriptServiceEntrypoint(field, entrypoint string) error {
	if !typeScriptServiceEntrypointPattern.MatchString(entrypoint) || path.IsAbs(entrypoint) || slices.Contains(strings.Split(entrypoint, "/"), "..") || path.Clean(entrypoint) != entrypoint {
		return fmt.Errorf("%s %q must be a relative TypeScript path without . or .. segments", field, entrypoint)
	}
	if path.Dir(entrypoint) == "." {
		return errors.New("entrypoint must be inside a directory such as src/")
	}
	if entrypoint == typeScriptServiceVorpalProgram {
		return fmt.Errorf("%s %q is reserved for the generated Vorpal program", field, entrypoint)
	}
	return nil
}

func (c TypeScriptServiceConfig) renderMap() templates.RenderMap {
	renderMap := templates.RenderMap{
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
	if len(c.Image.SmokeTest) > 0 {
		renderMap[templates.ImagePublisherTemplates] = append(renderMap[templates.ImagePublisherTemplates], ".github/scripts/smoke-image.sh")
	}
	return renderMap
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
