package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// servicePublishingConfig supplies the data used by the common image jobs.
type servicePublishingConfig struct {
	Config
	Image serviceImageConfig `json:"image,omitempty" yaml:"image,omitempty"`
}

type serviceImageConfig struct {
	Repository        string   `json:"repository,omitempty" yaml:"repository,omitempty"`
	RoleARN           string   `json:"roleArn,omitempty" yaml:"roleArn,omitempty"`
	Rootfs            string   `json:"rootfs,omitempty" yaml:"rootfs,omitempty"`
	Account           string   `json:"account,omitempty" yaml:"account,omitempty"`
	Region            string   `json:"region,omitempty" yaml:"region,omitempty"`
	GithubEnvironment string   `json:"githubEnvironment,omitempty" yaml:"githubEnvironment,omitempty"`
	Platforms         []string `json:"platforms,omitempty" yaml:"platforms,omitempty"`
	SmokeTest         []string `json:"smokeTest,omitempty" yaml:"smokeTest,omitempty"`
}

func (c serviceImageConfig) SmokeTestArgvBase64() string {
	argv, _ := json.Marshal(c.SmokeTest)
	return base64.StdEncoding.EncodeToString(argv)
}

type serviceImageTarget struct {
	System        string
	Arch          string
	ImageArtifact string
	BuildJob      string
	PushJob       string
}

const serviceDefaultRootfs = "linux-vorpal:latest"

func newServicePublishingConfig(c Config) servicePublishingConfig {
	return servicePublishingConfig{
		Config: c,
		Image: serviceImageConfig{
			Rootfs:    serviceDefaultRootfs,
			Account:   DefaultAccount,
			Region:    DefaultRegion,
			Platforms: []string{"x86_64-linux", "aarch64-linux"},
		},
	}
}

func (c servicePublishingConfig) Registry() string {
	return c.Image.Account + ".dkr.ecr." + c.Image.Region + ".amazonaws.com"
}

func (c servicePublishingConfig) ImageTargets() []serviceImageTarget {
	if !c.HasImage() {
		return nil
	}
	targets := make([]serviceImageTarget, 0, len(c.Image.Platforms))
	for _, system := range []string{"x86_64-linux", "aarch64-linux"} {
		if !slices.Contains(c.Image.Platforms, system) {
			continue
		}
		arch := "amd64"
		if system == "aarch64-linux" {
			arch = "arm64"
		}
		targets = append(targets, serviceImageTarget{
			System:        system,
			Arch:          arch,
			ImageArtifact: c.ImageArtifact(),
			BuildJob:      "build-" + arch,
			PushJob:       "push-" + arch,
		})
	}
	return targets
}

func (c servicePublishingConfig) HasImage() bool                { return c.Image.Repository != "" }
func (c servicePublishingConfig) HasMultipleImageTargets() bool { return len(c.ImageTargets()) > 1 }

func (c servicePublishingConfig) ImageArtifact() string { return c.Name + "-image" }

// RunnerForPlatform preserves job and repository overrides before selecting
// the native runner for this Vorpal system and repository visibility.
func (c servicePublishingConfig) RunnerForPlatform(job, system string) string {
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

func (c servicePublishingConfig) NeedsVorpalOIDCForPlatform(job, system string) bool {
	runner := c.RunnerForPlatform(job, system)
	return runner != PrivateRunner && !runnerUsesPodIdentity(runner)
}

func (c servicePublishingConfig) VorpalSetupStepForJob(job string, indent int) string {
	runner := c.RunnerForJob(job)
	if runner == PrivateRunner {
		return ""
	}
	return vorpalSetupStep(indent, c.VorpalRoleARN(), runnerUsesPodIdentity(runner))
}

func (c servicePublishingConfig) VorpalSetupStepForPlatform(job, system string, indent int) string {
	runner := c.RunnerForPlatform(job, system)
	if runner == PrivateRunner {
		return ""
	}
	return vorpalSetupStep(indent, c.VorpalRoleARN(), runnerUsesPodIdentity(runner))
}

func (c servicePublishingConfig) ForkGuardedIf(condition string) string {
	return GoLambdaConfig{}.ForkGuardedIf(condition)
}

func (c servicePublishingConfig) BuildJobIf() string {
	return c.ForkGuardedIf("")
}

// SuccessfulNeeds requires direct prerequisites to pass. An explicit status
// check keeps GitHub from applying its implicit success() to skipped ancestors.
func (c servicePublishingConfig) SuccessfulNeeds(jobs ...string) string {
	conditions := []string{"!cancelled()"}
	for _, job := range jobs {
		conditions = append(conditions, "needs."+job+".result == 'success'")
	}
	return strings.Join(conditions, " && ")
}

func (c servicePublishingConfig) PushJobs() []string {
	targets := c.ImageTargets()
	jobs := make([]string, 0, len(targets))
	for _, target := range targets {
		jobs = append(jobs, target.PushJob)
	}
	return jobs
}

func (c servicePublishingConfig) SuccessfulPushJobs() string {
	return c.SuccessfulNeeds(c.PushJobs()...)
}

func (c serviceImageConfig) validate() error {
	if !goServiceAliasPattern.MatchString(c.Rootfs) {
		return fmt.Errorf("image.rootfs %q must be a Vorpal alias of the form <name>:<version>", c.Rootfs)
	}
	if len(c.Platforms) == 0 {
		return errors.New("image.platforms is empty; choose x86_64-linux, aarch64-linux, or both")
	}
	seenPlatforms := map[string]bool{}
	for _, platform := range c.Platforms {
		if platform != "x86_64-linux" && platform != "aarch64-linux" {
			return fmt.Errorf("image.platforms contains unsupported platform %q; supported platforms are x86_64-linux and aarch64-linux", platform)
		}
		if seenPlatforms[platform] {
			return fmt.Errorf("image.platforms contains duplicate platform %q", platform)
		}
		seenPlatforms[platform] = true
	}
	if c.SmokeTest != nil && len(c.SmokeTest) == 0 {
		return errors.New("image.smokeTest must be a non-empty argv array")
	}
	if len(c.SmokeTest) > 0 {
		if c.SmokeTest[0] == "" {
			return errors.New("image.smokeTest must start with a non-empty executable")
		}
		for i, arg := range c.SmokeTest {
			if !utf8.ValidString(arg) {
				return fmt.Errorf("image.smokeTest argument %d is not valid UTF-8", i)
			}
			if strings.ContainsRune(arg, '\x00') {
				return fmt.Errorf("image.smokeTest argument %d contains a NUL byte", i)
			}
		}
	}

	if c.Repository == "" {
		if len(c.SmokeTest) > 0 {
			return errors.New("image.smokeTest requires image.repository")
		}
		if c.RoleARN != "" || c.GithubEnvironment != "" {
			return errors.New("image.roleArn and image.githubEnvironment take effect only with image.repository; set it or remove them")
		}
		return nil
	}
	if !goServiceRepositoryPattern.MatchString(c.Repository) {
		return fmt.Errorf("image.repository %q must be a lowercase registry path such as org/service", c.Repository)
	}
	if !goServiceRoleARNPattern.MatchString(c.RoleARN) {
		return fmt.Errorf("image.roleArn %q must be an IAM role ARN; it is required with image.repository", c.RoleARN)
	}
	if !goServiceAccountPattern.MatchString(c.Account) {
		return fmt.Errorf("image.account %q must be a 12-digit AWS account ID", c.Account)
	}
	if !goServiceRegionPattern.MatchString(c.Region) {
		return fmt.Errorf("image.region %q must be an AWS region such as us-west-2", c.Region)
	}
	if c.GithubEnvironment != "" && !goServiceEnvironmentPattern.MatchString(c.GithubEnvironment) {
		return fmt.Errorf("image.githubEnvironment %q must start with a letter and hold only letters, digits, _ and -", c.GithubEnvironment)
	}
	return nil
}
