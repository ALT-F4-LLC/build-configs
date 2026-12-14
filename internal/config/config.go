package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Name       string                 `json:"name" yaml:"name"`
	Template   string                 `json:"template" yaml:"template"`
	Visibility string                 `json:"visibility,omitempty" yaml:"visibility,omitempty"`
	Parameters map[string]interface{} `json:"parameters" yaml:"parameters"`
	GitHub     GitHubRunnerConfig     `json:"github,omitempty" yaml:"github,omitempty"`
}

type GitHubRunnerConfig struct {
	RunsOn string                           `json:"runsOn,omitempty" yaml:"runsOn,omitempty"`
	Jobs   map[string]GitHubJobRunnerConfig `json:"jobs,omitempty" yaml:"jobs,omitempty"`
}

type GitHubJobRunnerConfig struct {
	RunsOn string `json:"runsOn,omitempty" yaml:"runsOn,omitempty"`
}

// Repository visibility values for the top-level visibility key. An unset key
// means private.
const (
	VisibilityPrivate = "private"
	VisibilityPublic  = "public"
)

const (
	// PrivateRunner is the legacy runner group. It carries Vorpal already.
	PrivateRunner = "altf4llc"
	// PrivateKubernetesRunner is the default amd64 runner for private repositories.
	PrivateKubernetesRunner = "altf4llc-k8s"
	// PrivateKubernetesARM64Runner is the ARM64 runner for private repositories.
	PrivateKubernetesARM64Runner = "altf4llc-k8s-arm64"
	// PublicRunner is the GitHub-hosted runner public repositories run on.
	PublicRunner = "ubuntu-latest"
	// PublicARM64Runner is the GitHub-hosted ARM64 runner for public repositories.
	PublicARM64Runner = "ubuntu-latest-arm64"
	// setupVorpalAction installs and starts Vorpal on a runner that lacks it.
	setupVorpalAction = "ALT-F4-LLC/setup-vorpal-action@fd4e00be8a7914a7a6b02f9fae6c132929c08b16"
	// hostedVorpalVersion is the Vorpal release the setup action installs. The
	// templates are written and tested against it.
	hostedVorpalVersion  = "0.6.0"
	githubCLIVersion     = "2.106.0"
	githubCLISHA256X64   = "a476449fa9625413c54a3734eded62e9e480e49f421ff08e7f3b3879c059a033"
	githubCLISHA256ARM64 = "5e8a0c51e1a8345f36bd0b8bb88604b6a5388df16f3ab3e3b9b6d794fa223a67"
	awsCLIVersion        = "2.33.1"
	awsCLISHA256X64      = "1a627f61e0607bf0cfc92f8ddddf0739cc0fd861359c3a10b33bd17d8c43e259"
	awsCLISHA256ARM64    = "cb5cdae9495b0a994efc96b1fa6fb7e1919c6689f426bfd44bfdb04c7d0d4c67"
	// hostedVorpalRegistryBucket is the S3 registry that serves the tool
	// aliases the development environment fetches. The local registry a
	// fresh runner starts has none, so every runner that bootstraps Vorpal
	// selects this bucket.
	hostedVorpalRegistryBucket = "altf4llc-vorpal-registry"
	// configureAWSAction trades the job's GitHub OIDC token for the
	// short-lived AWS credentials the S3 registry needs, so no AWS key is
	// stored in the repository.
	configureAWSAction = "aws-actions/configure-aws-credentials@v6"
	// hostedVorpalRegion is the registry region used by OIDC role sessions and
	// Pod Identity setup.
	hostedVorpalRegion = "us-west-2"
	// awsAccountID owns the registry bucket and the altf4llc-gha-* roles.
	awsAccountID = "677459762413"
)

// Runner returns the repository runner, applying the configured override
// before the visibility default.
func (c Config) Runner() string {
	return c.RunnerForJob("")
}

func (c Config) RunnerForJob(job string) string {
	jobRunner := c.GitHub.Jobs[job].RunsOn
	return resolveRunner(c.Visibility, jobRunner, c.GitHub.RunsOn)
}

func resolveRunner(visibility, jobRunner, repoRunner string) string {
	if jobRunner != "" {
		return jobRunner
	}
	if repoRunner != "" {
		return repoRunner
	}
	if visibility == VisibilityPublic {
		return PublicRunner
	}
	return PrivateKubernetesRunner
}

// NeedsVorpalSetup reports whether the repository runner requires Vorpal setup.
func (c Config) NeedsVorpalSetup() bool {
	return c.NeedsVorpalSetupForJob("")
}

func (c Config) NeedsVorpalSetupForJob(job string) bool {
	return c.RunnerForJob(job) != PrivateRunner
}

func (c Config) NeedsVorpalOIDCForJob(job string) bool {
	runner := c.RunnerForJob(job)
	return runner != PrivateRunner && !runnerUsesPodIdentity(runner)
}

func (c Config) NeedsZipInstallForJob(job string) bool {
	return runnerUsesPodIdentity(c.RunnerForJob(job))
}

func (c Config) NeedsAWSCLIInstallForJob(job string) bool {
	return runnerUsesPodIdentity(c.RunnerForJob(job))
}

func (c Config) AWSCLIInstallStep(indent int) string {
	pad := strings.Repeat(" ", indent)
	var b strings.Builder
	fmt.Fprintf(&b, "%s- name: Install AWS CLI\n%s  env:\n%s    AWS_CLI_VERSION: %s\n%s    AWS_CLI_SHA256_X64: %s\n%s    AWS_CLI_SHA256_ARM64: %s\n%s  run: |\n", pad, pad, pad, awsCLIVersion, pad, awsCLISHA256X64, pad, awsCLISHA256ARM64, pad)
	for _, line := range []string{
		"case \"$RUNNER_ARCH\" in",
		"  X64) arch=x86_64; expected_sha256=\"$AWS_CLI_SHA256_X64\" ;;",
		"  ARM64) arch=aarch64; expected_sha256=\"$AWS_CLI_SHA256_ARM64\" ;;",
		"  *) echo \"::error::Unsupported runner architecture: $RUNNER_ARCH\"; exit 1 ;;",
		"esac",
		"archive=\"awscli-exe-linux-${arch}-${AWS_CLI_VERSION}.zip\"",
		"curl --fail --location --silent --show-error \\",
		"  \"https://awscli.amazonaws.com/${archive}\" \\",
		"  --output \"$RUNNER_TEMP/$archive\"",
		"printf '%s  %s\\n' \"$expected_sha256\" \"$RUNNER_TEMP/$archive\" | sha256sum --check -",
		"unzip -q \"$RUNNER_TEMP/$archive\" -d \"$RUNNER_TEMP\"",
		"sudo \"$RUNNER_TEMP/aws/install\" --install-dir /usr/local/aws-cli --bin-dir /usr/local/bin --update",
		"aws --version",
	} {
		fmt.Fprintf(&b, "%s    %s\n", pad, line)
	}
	return b.String()
}

// VorpalRoleARN returns the IAM role a job on a hosted runner assumes through
// GitHub OIDC to reach the Vorpal registry bucket. The role follows the
// altf4llc-gha-<repository> convention and lives in terraform-aws-gha-iam.
func (c Config) VorpalRoleARN() string {
	return fmt.Sprintf("arn:aws:iam::%s:role/altf4llc-gha-%s-vorpal", awsAccountID, c.Name)
}

// VorpalSetupStep returns the workflow steps that install Vorpal, indented by
// indent spaces.
func (c Config) VorpalSetupStep(indent int) string {
	return c.VorpalSetupStepForJob("", indent)
}

func (c Config) VorpalSetupStepForJob(job string, indent int) string {
	runner := c.RunnerForJob(job)
	return vorpalSetupStep(indent, c.VorpalRoleARN(), runner)
}

func runnerUsesPodIdentity(runner string) bool {
	return runner == PrivateKubernetesRunner || runner == PrivateKubernetesARM64Runner
}

func runnerHasGitHubCLI(runner string) bool {
	switch runner {
	case PrivateKubernetesRunner, PrivateKubernetesARM64Runner, PublicRunner, PublicARM64Runner:
		return true
	default:
		return false
	}
}

func vorpalSetupStep(indent int, roleARN, runner string, conditions ...string) string {
	pad := strings.Repeat(" ", indent)
	podIdentity := runnerUsesPodIdentity(runner)
	var b strings.Builder
	writeStep := func(key, value string) {
		fmt.Fprintf(&b, "%s- %s: %s\n", pad, key, value)
		if len(conditions) > 0 {
			fmt.Fprintf(&b, "%s  if: %s\n", pad, conditions[0])
		}
	}
	if !podIdentity {
		writeStep("uses", configureAWSAction)
		fmt.Fprintf(&b, "%s  with:\n%s    audience: sts.amazonaws.com\n%s    aws-region: %s\n%s    role-to-assume: %s\n", pad, pad, pad, hostedVorpalRegion, pad, roleARN)
	}
	// Runner overrides can reference images whose installed tools are unknown.
	if !runnerHasGitHubCLI(runner) {
		writeStep("name", "Install GitHub CLI")
		fmt.Fprintf(&b, "%s  env:\n%s    GH_CLI_VERSION: %s\n%s    GH_CLI_SHA256_X64: %s\n%s    GH_CLI_SHA256_ARM64: %s\n%s  run: |\n", pad, pad, githubCLIVersion, pad, githubCLISHA256X64, pad, githubCLISHA256ARM64, pad)
		for _, line := range []string{
			"case \"$RUNNER_ARCH\" in",
			"  X64) arch=amd64; expected_sha256=\"$GH_CLI_SHA256_X64\" ;;",
			"  ARM64) arch=arm64; expected_sha256=\"$GH_CLI_SHA256_ARM64\" ;;",
			"  *) echo \"::error::Unsupported runner architecture: $RUNNER_ARCH\"; exit 1 ;;",
			"esac",
			"archive=\"gh_${GH_CLI_VERSION}_linux_${arch}.tar.gz\"",
			"curl --fail --location --silent --show-error \\",
			"  \"https://github.com/cli/cli/releases/download/v${GH_CLI_VERSION}/${archive}\" \\",
			"  --output \"$RUNNER_TEMP/$archive\"",
			"printf '%s  %s\\n' \"$expected_sha256\" \"$RUNNER_TEMP/$archive\" | sha256sum --check -",
			"tar -xzf \"$RUNNER_TEMP/$archive\" -C \"$RUNNER_TEMP\"",
			"mkdir -p \"$RUNNER_TEMP/gh-bin\"",
			"install -m 0755 \"$RUNNER_TEMP/gh_${GH_CLI_VERSION}_linux_${arch}/bin/gh\" \"$RUNNER_TEMP/gh-bin/gh\"",
			"echo \"$RUNNER_TEMP/gh-bin\" >> \"$GITHUB_PATH\"",
		} {
			fmt.Fprintf(&b, "%s    %s\n", pad, line)
		}
	}
	writeStep("uses", setupVorpalAction)
	if podIdentity {
		fmt.Fprintf(&b, "%s  env:\n%s    AWS_REGION: %s\n", pad, pad, hostedVorpalRegion)
	}
	fmt.Fprintf(&b, "%s  with:\n%s    registry-backend: s3\n%s    registry-backend-s3-bucket: %s\n%s    version: %s\n", pad, pad, pad, hostedVorpalRegistryBucket, pad, hostedVorpalVersion)
	return b.String()
}

// validateVisibility rejects an unknown visibility. The key is top-level only:
// a parameters.visibility would be promoted onto the embedded Config by the
// parameter unmarshal and silently win, so it is an error too.
func (c Config) validateVisibility() error {
	// encoding/json matches field names case-insensitively, so every
	// spelling of the key reaches the embedded Config.
	for key := range c.Parameters {
		if strings.EqualFold(key, "visibility") {
			return errors.New("visibility is a top-level key beside name and template, not a parameter")
		}
	}
	switch c.Visibility {
	case "", VisibilityPrivate:
		return nil
	case VisibilityPublic:
		// The plan job uploads terraform.tfplan, which holds variable and
		// state values in cleartext, and a public repository's artifacts
		// download for any signed-in GitHub user.
		if c.Template == TerraformName {
			return fmt.Errorf("the %s template does not support visibility %q: its plan artifact holds cleartext variable and state values", TerraformName, VisibilityPublic)
		}
		return nil
	}
	return fmt.Errorf("unsupported visibility %q: use %q or %q", c.Visibility, VisibilityPrivate, VisibilityPublic)
}

// DevEnvironment returns the Vorpal development environment name, <name>-dev.
func (c Config) DevEnvironment() string {
	return c.Name + "-dev"
}

// JSString returns s as a JavaScript string literal. A JSON string is one.
func (c Config) JSString(s string) (string, error) {
	b, err := json.Marshal(s)
	return string(b), err
}

// ShellQuotedDevEnvironment returns DevEnvironment as one POSIX single-quoted
// shell word, so generated scripts pass it to vorpal verbatim whatever
// characters the name holds.
func (c Config) ShellQuotedDevEnvironment() string {
	return shellQuote(c.DevEnvironment())
}

// ShellQuotedPath returns path as one POSIX single-quoted shell word.
func (Config) ShellQuotedPath(path string) string {
	return shellQuote(path)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

var (
	ErrUnsupportedFileType = errors.New("unsupported config file type")
	ErrUnsupportedTemplate = errors.New("unsupported template selected")
)

func New(configPath string) (Config, error) {
	b, err := os.ReadFile("./" + configPath) //nolint:gosec // config path is chosen by the operator on the command line
	if err != nil {
		return Config{}, err
	}

	// Detect config file type and load it depending on extension
	ext := path.Ext(configPath)
	switch ext {
	case ".json":
		return loadConfigJSON(b)
	case ".yaml", ".yml":
		return loadConfigYaml(b)
	}

	return Config{}, ErrUnsupportedFileType
}

func (c Config) GetTemplater() (Templater, error) {
	if err := c.validateVisibility(); err != nil {
		return nil, err
	}
	if c.Template == TerraformName || c.Template == TerraformModuleName {
		if err := validateTerraformLegacyOptions(c.Parameters); err != nil {
			return nil, err
		}
	}

	switch c.Template {
	case ManifestFluxName, ManifestArgocdName:
		var tpl ManifestCIConfig
		tpl.GitHub = c.GitHub
		tpl.GitHub.Jobs = maps.Clone(c.GitHub.Jobs)
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &tpl); err != nil {
			return nil, err
		}
		c.GitHub = tpl.GitHub
		tpl.Config = c
		return tpl, tpl.validate()

	case "go-cobra-cli":
		if Debug {
			fmt.Println("loading go-cobra-cli templater")
		}
		tpl := NewGoCobraCliConfig(c)

		// Convert the parameters (map type) to JSON
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return tpl, err
		}

		// Then convert them back into the type for the templater selected
		if err := json.Unmarshal(b, &tpl); err != nil {
			return tpl, err
		}
		return tpl, tpl.CI.validate()

	case "go-lambda":
		if Debug {
			fmt.Println("loading go-lambda templater")
		}
		tpl := NewGoLambdaConfig(c)

		// Convert the parameters (map type) to JSON
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return tpl, err
		}

		// Then convert them back into the type for the templater selected
		if err := json.Unmarshal(b, &tpl); err != nil {
			return tpl, err
		}
		return tpl, nil

	case "go-service":
		if Debug {
			fmt.Println("loading go-service templater")
		}
		tpl := NewGoServiceConfig(c)

		// Convert the parameters (map type) to JSON
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return tpl, err
		}

		// Then convert them back into the type for the templater selected
		if err := json.Unmarshal(b, &tpl); err != nil {
			return tpl, err
		}
		return tpl, nil

	case TypeScriptServiceName:
		if Debug {
			fmt.Println("loading typescript-service templater")
		}
		tpl := NewTypeScriptServiceConfig(c)
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return tpl, err
		}
		if err := json.Unmarshal(b, &tpl); err != nil {
			return tpl, err
		}
		return tpl, nil

	case RustServiceName:
		tpl := NewRustServiceConfig(c)
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return tpl, err
		}
		if err := json.Unmarshal(b, &tpl); err != nil {
			return tpl, err
		}
		return tpl, nil

	case PythonServiceName:
		tpl := NewPythonServiceConfig(c)
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return tpl, err
		}
		if err := json.Unmarshal(b, &tpl); err != nil {
			return tpl, err
		}
		return tpl, nil

	case "go-library":
		if Debug {
			fmt.Println("loading go-library templater")
		}
		tpl := NewGoLibraryConfig(c)

		// Convert the parameters (map type) to JSON
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return tpl, err
		}

		// Then convert them back into the type for the templater selected
		if err := json.Unmarshal(b, &tpl); err != nil {
			return tpl, err
		}
		return tpl, nil

	case "terraform":
		if Debug {
			fmt.Println("loading terraform templater")
		}
		tpl := NewTerraformConfig(c)

		// Convert the parameters (map type) to JSON
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return tpl, err
		}

		// Then convert them back into the type for the templater selected
		if err := json.Unmarshal(b, &tpl); err != nil {
			return tpl, err
		}
		privateModules, present, err := terraformPrivateModulesFromParameters(c.Parameters)
		if err != nil {
			return tpl, err
		}
		tpl.GitHub.PrivateModules = privateModules
		tpl.GitHub.privateModulesPresent = present
		return tpl, nil

	case TypeScriptFrontendName:
		if Debug {
			fmt.Println("loading typescript-frontend templater")
		}
		tpl := NewTypeScriptFrontendConfig(c)

		// Convert the parameters (map type) to JSON
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return tpl, err
		}

		// Then convert them back into the type for the templater selected
		if err := json.Unmarshal(b, &tpl); err != nil {
			return tpl, err
		}
		return tpl, nil

	case "terraform-module":
		if Debug {
			fmt.Println("loading terraform module templater")
		}
		tpl := NewTerraformModuleConfig(c)

		// Convert the parameters (map type) to JSON
		b, err := json.Marshal(c.Parameters)
		if err != nil {
			return tpl, err
		}

		// Then convert them back into the type for the templater selected
		if err := json.Unmarshal(b, &tpl); err != nil {
			return tpl, err
		}
		privateModules, present, err := terraformPrivateModulesFromParameters(c.Parameters)
		if err != nil {
			return tpl, err
		}
		tpl.PrivateModules = privateModules
		tpl.privateModulesPresent = present
		return tpl, nil
	}

	return nil, ErrUnsupportedTemplate
}

func loadConfigJSON(b []byte) (Config, error) {
	var cfg Config

	if err := json.Unmarshal(b, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Template == TerraformName || cfg.Template == TerraformModuleName {
		var root map[string]json.RawMessage
		if err := json.Unmarshal(b, &root); err != nil {
			return cfg, err
		}
		keys := make([]string, 0, len(root))
		for key := range root {
			keys = append(keys, key)
		}
		if err := validateTerraformLegacyRootKeys(keys); err != nil {
			return cfg, err
		}
	}

	Cfg = cfg

	return cfg, nil
}

func loadConfigYaml(b []byte) (Config, error) {
	var cfg Config

	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Template == TerraformName || cfg.Template == TerraformModuleName {
		var root map[interface{}]interface{}
		if err := yaml.Unmarshal(b, &root); err != nil {
			return cfg, err
		}
		keys := make([]string, 0, len(root))
		for key := range root {
			if key, ok := key.(string); ok {
				keys = append(keys, key)
			}
		}
		if err := validateTerraformLegacyRootKeys(keys); err != nil {
			return cfg, err
		}
	}

	Cfg = cfg

	return cfg, nil
}
