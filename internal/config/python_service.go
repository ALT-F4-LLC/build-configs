package config

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const PythonServiceName = "python-service"

var (
	pythonModulePattern          = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)
	pythonToolAliasPattern       = regexp.MustCompile(`^([A-Za-z0-9._+-]+/)?[A-Za-z0-9._+-]+:[A-Za-z0-9._+-]+$`)
	pythonRuntimeFilePattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	pythonVulnerabilityIDPattern = regexp.MustCompile(`^(CVE-[0-9]{4}-[0-9]{4,}|GHSA-[23456789cfghjmpqrvwx]{4}-[23456789cfghjmpqrvwx]{4}-[23456789cfghjmpqrvwx]{4}|PYSEC-[0-9]{4}-[0-9]+)$`)
	pinnedRootfsPattern          = regexp.MustCompile(`^[a-z0-9][a-z0-9./:_-]*@sha256:[0-9a-f]{64}$`)
)

type PythonVulnerabilityException struct {
	ID     string `json:"id" yaml:"id"`
	Until  string `json:"until" yaml:"until"`
	Reason string `json:"reason" yaml:"reason"`
}

func (e *PythonVulnerabilityException) UnmarshalJSON(data []byte) error {
	type exception PythonVulnerabilityException
	if err := json.Unmarshal(data, (*exception)(e)); err != nil {
		return err
	}
	e.Until = strings.TrimSuffix(e.Until, "T00:00:00Z")
	return nil
}

func (e PythonVulnerabilityException) JustReason() string {
	return strings.ReplaceAll(fmt.Sprintf("%q", e.Reason), "{{", "{{{{")
}

type PythonServiceConfig struct {
	servicePublishingConfig
	Python struct {
		Command      string   `json:"command,omitempty" yaml:"command,omitempty"`
		Module       string   `json:"module,omitempty" yaml:"module,omitempty"`
		RuntimeFiles []string `json:"runtimeFiles,omitempty" yaml:"runtimeFiles,omitempty"`
		RootfsImage  string   `json:"rootfsImage,omitempty" yaml:"rootfsImage,omitempty"`
	} `json:"python,omitempty" yaml:"python,omitempty"`
	Checks struct {
		Postgres              bool                           `json:"postgres" yaml:"postgres"`
		UseMake               bool                           `json:"useMake,omitempty" yaml:"useMake,omitempty"`
		RoleARN               string                         `json:"roleArn,omitempty" yaml:"roleArn,omitempty"`
		DetectSecretsBaseline bool                           `json:"detectSecretsBaseline,omitempty" yaml:"detectSecretsBaseline,omitempty"`
		RequireMigrationTests bool                           `json:"requireMigrationTests,omitempty" yaml:"requireMigrationTests,omitempty"`
		IgnoreVulns           []PythonVulnerabilityException `json:"ignoreVulns,omitempty" yaml:"ignoreVulns,omitempty"`
	} `json:"checks,omitempty" yaml:"checks,omitempty"`
	Vorpal struct {
		ExtraTools []string `json:"extraTools,omitempty" yaml:"extraTools,omitempty"`
	} `json:"vorpal,omitempty" yaml:"vorpal,omitempty"`
	Just struct {
		ImportLocal bool `json:"importLocal,omitempty" yaml:"importLocal,omitempty"`
	} `json:"just,omitempty" yaml:"just,omitempty"`
}

func NewPythonServiceConfig(c Config) PythonServiceConfig {
	cfg := PythonServiceConfig{servicePublishingConfig: newServicePublishingConfig(c)}
	cfg.Checks.Postgres = true
	cfg.Python.Command = c.Name
	cfg.Python.Module = strings.ReplaceAll(c.Name, "-", "_")
	return cfg
}

func (c PythonServiceConfig) RuntimeArtifact() string { return c.Name + "-runtime" }

func (c PythonServiceConfig) SourceIncludes() []string {
	return append([]string{"pyproject.toml", "src", "uv.lock"}, c.Python.RuntimeFiles...)
}

func (c PythonServiceConfig) VorpalSourceIncludes() []string {
	return append(terraformVorpalSourceIncludes(), c.SourceIncludes()...)
}

func (c PythonServiceConfig) PublishIf() string {
	return "${{ " + typeScriptServicePublishCondition + " }}"
}

func (c PythonServiceConfig) BuildJobIf() string {
	return c.ForkGuardedIf(c.SuccessfulNeeds("check"))
}

func (c PythonServiceConfig) PublishJobIf(prerequisites string) string {
	return c.ForkGuardedIf(prerequisites + " && " + typeScriptServicePublishCondition)
}

func (c PythonServiceConfig) CheckNeedsOIDC(job string) bool {
	return c.Checks.RoleARN != "" || c.NeedsVorpalOIDCForJob(job)
}

func (c PythonServiceConfig) CheckSetupSteps(job string, indent int) string {
	if c.Checks.RoleARN == "" {
		return c.VorpalSetupStepForJob(job, indent)
	}
	runner := c.RunnerForJob(job)
	if runner != PrivateRunner && !runnerUsesPodIdentity(runner) {
		return vorpalSetupStep(indent, c.Checks.RoleARN, runner)
	}
	pad := strings.Repeat(" ", indent)
	role := fmt.Sprintf("%s- uses: %s\n%s  with:\n%s    audience: sts.amazonaws.com\n%s    aws-region: %s\n%s    role-to-assume: %s\n",
		pad, configureAWSAction, pad, pad, pad, hostedVorpalRegion, pad, c.Checks.RoleARN)
	return c.VorpalSetupStepForJob(job, indent) + role
}

func (c PythonServiceConfig) validate() error {
	if !goServiceNamePattern.MatchString(c.Name) || !goServiceNamePattern.MatchString(c.Python.Command) {
		return fmt.Errorf("name and python.command must contain lowercase letters, digits, _ or -, starting with a letter or digit")
	}
	if !pythonModulePattern.MatchString(c.Python.Module) {
		return fmt.Errorf("python.module %q must be a Python import name", c.Python.Module)
	}
	for _, file := range c.Python.RuntimeFiles {
		if !pythonRuntimeFilePattern.MatchString(file) {
			return fmt.Errorf("python.runtimeFiles entry %q must be a file at the repository root", file)
		}
	}
	if c.Python.RootfsImage != "" && (!c.HasImage() || !pinnedRootfsPattern.MatchString(c.Python.RootfsImage)) {
		return fmt.Errorf("python.rootfsImage requires image.repository and a digest-pinned OCI image reference")
	}
	if c.Checks.RoleARN != "" && !goServiceRoleARNPattern.MatchString(c.Checks.RoleARN) {
		return fmt.Errorf("checks.roleArn %q must be an IAM role ARN", c.Checks.RoleARN)
	}
	if c.Checks.UseMake && (c.Checks.DetectSecretsBaseline || c.Checks.RequireMigrationTests) {
		return fmt.Errorf("checks.detectSecretsBaseline and checks.requireMigrationTests require the generated checks (checks.useMake must be false)")
	}
	if c.Checks.UseMake && len(c.Checks.IgnoreVulns) > 0 {
		return fmt.Errorf("checks.ignoreVulns requires the generated checks (checks.useMake must be false)")
	}
	for i, entry := range c.Checks.IgnoreVulns {
		if !pythonVulnerabilityIDPattern.MatchString(entry.ID) {
			return fmt.Errorf("checks.ignoreVulns[%d].id must be a CVE, GHSA, or PYSEC ID", i)
		}
		until, err := time.Parse(time.DateOnly, entry.Until)
		if err != nil || until.Year() == 0 || until.Format(time.DateOnly) != entry.Until {
			return fmt.Errorf("checks.ignoreVulns[%d].until must be a YYYY-MM-DD calendar date", i)
		}
		if strings.TrimSpace(entry.Reason) == "" {
			return fmt.Errorf("checks.ignoreVulns[%d].reason must not be empty", i)
		}
	}
	if !c.Checks.Postgres && c.Checks.RequireMigrationTests {
		return fmt.Errorf("checks.requireMigrationTests requires checks.postgres")
	}
	for _, alias := range c.Vorpal.ExtraTools {
		if len(alias) > 255 || !pythonToolAliasPattern.MatchString(alias) {
			return fmt.Errorf("vorpal.extraTools entry %q must be a tagged Vorpal alias such as ffmpeg:8.0.1", alias)
		}
	}
	if c.Just.ImportLocal {
		ignored, err := templates.GetIgnoredFiles(".")
		if err != nil {
			return fmt.Errorf("read .bcignore: %w", err)
		}
		if slices.Contains(ignored, "justfile") {
			return fmt.Errorf("just.importLocal requires removing justfile from .bcignore")
		}
		info, err := os.Stat("justfile.local")
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("just.importLocal requires a regular justfile.local file with the repository recipes")
		}
		output, err := os.Stat("justfile")
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("inspect justfile: %w", err)
		}
		if err == nil && os.SameFile(output, info) {
			return fmt.Errorf("just.importLocal requires justfile and justfile.local to be separate files")
		}
	}
	return c.Image.validate()
}

func (c PythonServiceConfig) Render() error {
	if err := c.validate(); err != nil {
		return err
	}
	renderMap := templates.RenderMap{
		templates.AllCommonTemplates:     {".github/renovate.json"},
		templates.VorpalCommonTemplates:  vorpalCommonFiles(),
		templates.PythonServiceTemplates: {".github/workflows/ci.yaml", "justfile", "Vorpal.toml", "src/vorpal.ts"},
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
	if c.HasImage() {
		lock, ok, err := renderPythonCACertLock()
		if err != nil {
			return err
		}
		if ok {
			files["./"+vorpalLock] = lock
		}
	}
	if err := templates.WriteFiles(files); err != nil {
		return err
	}
	return makeVorpalShellExecutable()
}
