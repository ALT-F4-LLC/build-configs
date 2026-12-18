package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const TerraformName = "terraform"

// GitHubConfig holds Terraform workflow options. RunsOn overrides the runner
// the repository's visibility picks; Plan and Apply add job-specific settings,
// PostPlanSteps run after the plan is saved, PlanArtifact configures the plan
// upload, PlanInApply keeps the plan in the protected apply job, and
// SerializePlans places every plan in the shared tf-lock group.
type GitHubConfig struct {
	GitHubRunnerConfig
	AppToken              bool                     `json:"appToken,omitempty" yaml:"appToken,omitempty"`
	PrivateModules        []string                 `json:"privateModules,omitempty" yaml:"privateModules,omitempty"`
	Env                   map[string]string        `json:"env,omitempty" yaml:"env,omitempty"`
	Plan                  GitHubJobConfig          `json:"plan,omitempty" yaml:"plan,omitempty"`
	PostPlanSteps         []GitHubRunStep          `json:"postPlanSteps,omitempty" yaml:"postPlanSteps,omitempty"`
	Apply                 GitHubJobConfig          `json:"apply,omitempty" yaml:"apply,omitempty"`
	PlanArtifact          GitHubPlanArtifactConfig `json:"planArtifact,omitempty" yaml:"planArtifact,omitempty"`
	PlanInApply           bool                     `json:"planInApply,omitempty" yaml:"planInApply,omitempty"`
	SerializePlans        bool                     `json:"serializePlans,omitempty" yaml:"serializePlans,omitempty"`
	privateModulesPresent bool
}

// GitHubJobConfig adds environment variables and run steps to a Terraform job.
type GitHubJobConfig struct {
	Env   map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
	Steps []GitHubRunStep   `json:"steps,omitempty" yaml:"steps,omitempty"`
}

// GitHubPlanArtifactConfig customizes the generated plan artifact upload.
type GitHubPlanArtifactConfig struct {
	If            string `json:"if,omitempty" yaml:"if,omitempty"`
	RetentionDays *int   `json:"retentionDays,omitempty" yaml:"retentionDays,omitempty"`
}

func (c GitHubPlanArtifactConfig) HasRetentionDays() bool {
	return c.RetentionDays != nil
}

func (c GitHubPlanArtifactConfig) RetentionDaysValue() int {
	if c.RetentionDays == nil {
		return 0
	}
	return *c.RetentionDays
}

// AfterChecks prevents a custom status condition from enabling artifact upload
// when the plan job runs solely to report failed checks.
func (c GitHubPlanArtifactConfig) AfterChecks(checksPassed string) string {
	condition := strings.TrimSpace(c.If)
	if strings.HasPrefix(condition, "${{") && strings.HasSuffix(condition, "}}") {
		condition = strings.TrimSpace(condition[3 : len(condition)-2])
	}
	return checksPassed + " && (" + condition + ")"
}

func (c GitHubPlanArtifactConfig) Validate() error {
	if c.RetentionDays != nil && (*c.RetentionDays < 1 || *c.RetentionDays > 90) {
		return fmt.Errorf("github.planArtifact.retentionDays must be between 1 and 90; omit it to use repository retention settings")
	}
	return nil
}

// GitHubRunStep is a named command step added to a Terraform job.
type GitHubRunStep struct {
	Name string            `json:"name,omitempty" yaml:"name,omitempty"`
	Run  string            `json:"run" yaml:"run"`
	Env  map[string]string `json:"env,omitempty" yaml:"env,omitempty"`
}

type TerraformConfigRole struct {
	PlanARN  string `json:"planArn,omitempty" yaml:"planArn,omitempty"`
	ApplyARN string `json:"applyArn,omitempty" yaml:"applyArn,omitempty"`
	Region   string `json:"region,omitempty" yaml:"region,omitempty"`
}

type TerraformConfig struct {
	Config
	GitHub   GitHubConfig            `json:"github,omitempty" yaml:"github,omitempty"`
	Justfile TerraformJustfileConfig `json:"justfile,omitempty" yaml:"justfile,omitempty"`
	Role     TerraformConfigRole     `json:"role,omitempty" yaml:"role,omitempty"`
	Scaffold TerraformScaffoldConfig `json:"scaffold,omitempty" yaml:"scaffold,omitempty"`
	Schedule *string                 `json:"schedule,omitempty" yaml:"schedule,omitempty"`
	Vorpal   TerraformVorpalConfig   `json:"vorpal,omitempty" yaml:"vorpal,omitempty"`
	// SchedulePlanOnly skips scheduled applies and fails scheduled plans with changes.
	SchedulePlanOnly bool `json:"schedulePlanOnly,omitempty" yaml:"schedulePlanOnly,omitempty"`
	// RenovateEKSAddons renders a separate repository config for self-hosted Renovate.
	RenovateEKSAddons bool `json:"renovateEksAddons,omitempty" yaml:"renovateEksAddons,omitempty"`
}

// TerraformJustfileConfig customizes generated Terraform Just recipes.
type TerraformJustfileConfig struct {
	CheckRecipes       []string `json:"checkRecipes,omitempty" yaml:"checkRecipes,omitempty"`
	PlanPrerequisites  []string `json:"planPrerequisites,omitempty" yaml:"planPrerequisites,omitempty"`
	ApplyPrerequisites []string `json:"applyPrerequisites,omitempty" yaml:"applyPrerequisites,omitempty"`
	ExtraRecipes       string   `json:"extraRecipes,omitempty" yaml:"extraRecipes,omitempty"`
}

// TerraformScaffoldConfig controls opt-in package metadata refreshes.
type TerraformScaffoldConfig struct {
	RefreshPackageMetadata bool `json:"refreshPackageMetadata,omitempty" yaml:"refreshPackageMetadata,omitempty"`
}

// terraformVorpalProgram is the TypeScript Vorpal config program the terraform
// and terraform-module templates render.
const terraformVorpalProgram = "src/vorpal.ts"

// TerraformVorpalConfig drives the generated Vorpal.toml and src/vorpal.ts
// program. Tools adds Vorpal artifact aliases to the default list;
// ExcludeTools removes defaults by name or full alias. The Vorpal CLI reads a
// script only for a Go config program, so there is no script option.
type TerraformVorpalConfig struct {
	TerraformVersion string   `json:"terraformVersion,omitempty" yaml:"terraformVersion,omitempty"`
	Tools            []string `json:"tools,omitempty" yaml:"tools,omitempty"`
	ExcludeTools     []string `json:"excludeTools,omitempty" yaml:"excludeTools,omitempty"`
}

// DevTools returns the Vorpal artifact aliases the development environment
// fetches: the defaults and terraform at TerraformVersion, plus Tools, minus
// ExcludeTools.
func (c TerraformConfig) DevTools() []string {
	defaults := append(slices.Clone(terraformDefaultTools), "terraform:"+c.Vorpal.TerraformVersion)
	return resolveTools(defaults, c.Vorpal.Tools, c.Vorpal.ExcludeTools)
}

// PlanAllowed gates plan, post-plan hooks and saved plan uploads together.
func (TerraformConfig) PlanAllowed() string {
	return "needs.check.result == 'success' && (github.ref != 'refs/heads/main' || github.event_name == 'schedule' || steps.before-plan.outputs.result == 'true')"
}

// PlanCommand renders the plan flags for lock-free plans and scheduled drift checks.
func (c TerraformConfig) PlanCommand(lockFreeCondition string) string {
	command := "just plan"
	if !c.GitHub.SerializePlans {
		command += " ${{ " + lockFreeCondition + " && '-lock=false' || '' }}"
	}
	if c.SchedulePlanOnly {
		command += " ${{ github.event_name == 'schedule' && '-detailed-exitcode' || '' }}"
	}
	return command
}

// YAMLQuote safely renders a value as a double-quoted YAML string.
func (c TerraformConfig) YAMLQuote(value string) string {
	return strconv.Quote(value)
}

// PlanJobEnv merges shared and plan-specific environment variables.
func (c GitHubConfig) PlanJobEnv() map[string]string {
	return mergeTerraformEnv(c.Env, c.Plan.Env)
}

// ApplyJobEnv merges shared and apply-specific environment variables.
func (c GitHubConfig) ApplyJobEnv() map[string]string {
	return mergeTerraformEnv(c.Env, c.Apply.Env)
}

func (c GitHubJobConfig) HasEnvOverride(key string) bool {
	_, ok := c.Env[key]
	return ok
}

func mergeTerraformEnv(shared, overlay map[string]string) map[string]string {
	if len(shared) == 0 && len(overlay) == 0 {
		return nil
	}

	merged := make(map[string]string, len(shared)+len(overlay))
	for key, value := range shared {
		merged[key] = value
	}
	for key, value := range overlay {
		merged[key] = value
	}
	return merged
}

// CheckRecipeBlock returns the generated check recipe and its default command.
func (c TerraformJustfileConfig) CheckRecipeBlock() string {
	if len(c.CheckRecipes) == 0 {
		return "check:\n    terraform fmt -check"
	}
	return "check: " + strings.Join(c.CheckRecipes, " ")
}

// PlanRecipeHeader returns the generated plan recipe header.
func (c TerraformJustfileConfig) PlanRecipeHeader() string {
	return "plan *ARGS" + terraformJustPrerequisites(c.PlanPrerequisites)
}

// ApplyRecipeHeader returns the generated apply recipe header.
func (c TerraformJustfileConfig) ApplyRecipeHeader() string {
	return "apply" + terraformJustPrerequisites(c.ApplyPrerequisites)
}

func terraformJustPrerequisites(prerequisites []string) string {
	if len(prerequisites) == 0 {
		return ":"
	}
	return ": " + strings.Join(prerequisites, " ")
}

// ExtraRecipesBlock returns configured recipes for appending to the justfile.
func (c TerraformJustfileConfig) ExtraRecipesBlock() string {
	recipes := strings.TrimSpace(c.ExtraRecipes)
	if recipes == "" {
		return ""
	}
	return "\n" + recipes
}

// VorpalSourceIncludes returns the inputs used to build the generated Vorpal program.
func (TerraformConfig) VorpalSourceIncludes() []string {
	return terraformVorpalSourceIncludes()
}

func NewGitHubConfig() GitHubConfig {
	return GitHubConfig{
		Env: map[string]string{},
	}
}

// Runner returns the configured repository runner or visibility default.
func (c TerraformConfig) Runner() string {
	return c.RunnerForJob("")
}

func (c TerraformConfig) RunnerForJob(job string) string {
	return resolveRunner(c.Visibility, c.GitHub.Jobs[job].RunsOn, c.GitHub.RunsOn)
}

// NeedsVorpalSetup reports whether the repository runner needs Vorpal setup.
func (c TerraformConfig) NeedsVorpalSetup() bool {
	return c.NeedsVorpalSetupForJob("")
}

func (c TerraformConfig) NeedsVorpalSetupForJob(job string) bool {
	return c.RunnerForJob(job) != PrivateRunner
}

func (c TerraformConfig) NeedsVorpalOIDCForJob(job string) bool {
	runner := c.RunnerForJob(job)
	return runner != PrivateRunner && !runnerUsesPodIdentity(runner)
}

func (c TerraformConfig) VorpalSetupStepForJob(job string, indent int, conditions ...string) string {
	runner := c.RunnerForJob(job)
	return vorpalSetupStep(indent, c.VorpalRoleARN(), runner, conditions...)
}

func NewTerraformConfigRole(name string) TerraformConfigRole {
	return TerraformConfigRole{
		ApplyARN: fmt.Sprintf("arn:aws:iam::677459762413:role/altf4llc-gha-%s-apply", name),
		PlanARN:  fmt.Sprintf("arn:aws:iam::677459762413:role/altf4llc-gha-%s-plan", name),
		Region:   "us-west-2",
	}
}

func NewTerraformConfig(c Config) TerraformConfig {
	return TerraformConfig{
		Config:   c,
		GitHub:   NewGitHubConfig(),
		Role:     NewTerraformConfigRole(c.Name),
		Schedule: nil,
		Vorpal: TerraformVorpalConfig{
			TerraformVersion: "1.13.1",
		},
	}
}

func (c TerraformConfig) renderMap() templates.RenderMap {
	files := templates.RenderMap{
		templates.AllCommonTemplates: {
			".github/renovate.json",
		},
		templates.VorpalCommonTemplates: vorpalCommonFiles(),
		templates.TerraformCommonTemplates: {
			".gitignore",
			"Vorpal.toml",
		},
		templates.TerraformTemplates: {
			".github/workflows/terraform.yaml",
			"justfile",
		},
	}
	if c.RenovateEKSAddons {
		files[templates.TerraformTemplates] = append(files[templates.TerraformTemplates], ".github/renovate-eks.json")
	}
	return files
}

func (c TerraformConfig) Render() error {
	if err := validateTerraformPrivateModules(c.GitHub.PrivateModules, c.GitHub.privateModulesPresent || c.GitHub.PrivateModules != nil); err != nil {
		return err
	}
	if err := c.GitHub.PlanArtifact.Validate(); err != nil {
		return err
	}
	if c.GitHub.PlanInApply && len(c.GitHub.PostPlanSteps) > 0 {
		return fmt.Errorf("parameters.github.planInApply cannot be combined with parameters.github.postPlanSteps")
	}

	files, err := templates.RenderTemplates(c.renderMap(), c)
	if err != nil {
		return err
	}

	vorpalProgram, err := templates.RenderTemplate(templates.TerraformTemplates, terraformVorpalProgram+".tmpl", c)
	if err != nil {
		return err
	}
	files["./"+terraformVorpalProgram] = vorpalProgram

	if err := addVorpalBunScaffold(files, c, c.Scaffold.RefreshPackageMetadata); err != nil {
		return err
	}

	if err := templates.WriteFiles(files); err != nil {
		return err
	}

	return makeVorpalShellExecutable()
}

// HasDevTool reports whether the development environment carries the named
// tool at any version.
func (c TerraformConfig) HasDevTool(name string) bool {
	return hasTool(c.DevTools(), name)
}
