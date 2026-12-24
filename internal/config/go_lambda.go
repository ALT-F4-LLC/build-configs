package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const (
	GoLambdaName = "go-lambda"

	// goLambdaForkGuard keeps CI jobs, which run on the self-hosted runner
	// and may hold secrets, from running for pull requests opened from forks.
	goLambdaForkGuard = "github.event_name != 'pull_request' || github.event.pull_request.head.repo.full_name == github.repository"
)

type GoLambdaConfig struct {
	Config
	GoVersion      string             `json:"goVersion,omitempty" yaml:"goVersion,omitempty"`
	Lint           GolangCILintConfig `json:"lint,omitempty" yaml:"lint,omitempty"`
	Quirk          QuirkConfig        `json:"quirk,omitempty" yaml:"quirk,omitempty"`
	Deploy         []DeployConfig     `json:"deploy,omitempty" yaml:"deploy,omitempty"`
	PrivateModules string             `json:"privateModules,omitempty" yaml:"privateModules,omitempty"`
	Lambdas        []string           `json:"lambdas,omitempty" yaml:"lambdas,omitempty"`
	// Services are Go binaries built from cmd/<name> that are not lambdas.
	// CI only builds them: no zip, upload or deploy, and no scaffolded
	// entrypoint.
	Services []string `json:"services,omitempty" yaml:"services,omitempty"`
	// Generate lists shell lines for a `generate` justfile recipe that
	// `check` depends on, for files the build needs but the repository does
	// not commit. Empty omits the recipe. just interpolates `{{ }}` in each
	// line. A line holds no newline.
	Generate []string `json:"generate,omitempty" yaml:"generate,omitempty"`
	// FunctionName is the Lambda function name passed to the deploy recipe's
	// --function-name, as a just string: `{{ environment }}` and `{{ lambda }}`
	// are the recipe parameters. Empty uses
	// `quirk-{{ environment }}-<quirk.service>-{{ lambda }}`.
	FunctionName string `json:"functionName,omitempty" yaml:"functionName,omitempty"`
	// Artifacts are extra Vorpal artifact names that CI builds with
	// `just package-artifact <name>`, as a step of the build job. Unlike services they
	// do not pass through the generated vorpal program's Go() hook.
	Artifacts []string             `json:"artifacts,omitempty" yaml:"artifacts,omitempty"`
	Layer     *GoLambdaLayerConfig `json:"layer,omitempty" yaml:"layer,omitempty"`
	OpenAPI   OpenAPIConfig        `json:"openapi,omitempty" yaml:"openapi,omitempty"`
	Vorpal    GoLambdaVorpalConfig `json:"vorpal,omitempty" yaml:"vorpal,omitempty"`
}

type GoLambdaVorpalConfig struct {
	// Extension is the full import path of the repository's own package that
	// hooks into cmd/vorpal/main.go; empty turns the hooks off. The package
	// must export `Artifacts(ctx *config.ConfigContext) error` and
	// `Go(ctx *config.ConfigContext, name string, b *language.Go) (*language.Go, error)`.
	Extension string `json:"extension,omitempty" yaml:"extension,omitempty"`
	// Script is the `script` command in Vorpal.toml; unset omits the line.
	Script string `json:"script,omitempty" yaml:"script,omitempty"`
	// Tools are Vorpal artifact aliases added to the default `dev`
	// environment tools.
	Tools []string `json:"tools,omitempty" yaml:"tools,omitempty"`
	// ExcludeTools removes default tools by name (`jq`) or full alias
	// (`jq:1.8.1`).
	ExcludeTools []string `json:"excludeTools,omitempty" yaml:"excludeTools,omitempty"`
	// Includes narrows the source of every lambda, service and layer artifact to
	// these paths, relative to the project root. The excludes (top-level
	// dist, .env, .direnv and .claude) apply either way; unset, go-lambda
	// sends every other path and go-service an allowlist.
	Includes []string `json:"includes,omitempty" yaml:"includes,omitempty"`
}

// DevTools returns the Vorpal artifact aliases the development environment
// fetches: the defaults (with openapi-generator-cli when OpenAPI is enabled)
// plus Tools, minus ExcludeTools.
func (c GoLambdaConfig) DevTools() []string {
	defaults := goLambdaDefaultTools
	if c.OpenAPI.Enable {
		defaults = append(slices.Clone(defaults), goLambdaOpenAPITool)
	}
	return resolveTools(defaults, c.Vorpal.Tools, c.Vorpal.ExcludeTools)
}

// VorpalSourceIncludes returns the inputs used to build the generated Vorpal program.
func (c GoLambdaConfig) VorpalSourceIncludes() []string {
	includes := []string{"cmd/vorpal"}
	if c.OpenAPI.Module != "" {
		includes = append(includes, c.OpenAPI.Output)
	}
	return append(includes, "go.mod", "go.sum", "internal/vorpal")
}

func NewGoLambdaConfig(c Config) GoLambdaConfig {
	return GoLambdaConfig{
		Config:         c,
		GoVersion:      "1.22",
		PrivateModules: "github.com/ALT-F4-LLC/quirk-service-kit",
		Lint:           NewGolangCiLintConfig(),
		Quirk:          NewQuirkConfig(c),
		Deploy:         []DeployConfig{},
		Lambdas:        []string{c.Name},
		OpenAPI:        NewOpenAPIConfig(),
	}
}

func (c GoLambdaConfig) renderMap() templates.RenderMap {
	return templates.RenderMap{
		templates.AllCommonTemplates: {
			".github/renovate.json",
		},
		templates.GoCommonTemplates: {
			".editorconfig",
			".golangci.yaml",
		},
		templates.VorpalCommonTemplates: vorpalCommonFiles(),
		templates.GoLambdaTemplates: {
			".github/workflows/ci.yaml",
			"justfile",
			"Vorpal.toml",
		},
	}
}

func (c GoLambdaConfig) Render() error {
	for _, service := range c.Services {
		if slices.Contains(c.Lambdas, service) {
			return fmt.Errorf("%q is listed in both lambdas and services; a name can be only one", service)
		}
	}
	if c.Layer != nil {
		if err := c.Layer.validate(c); err != nil {
			return err
		}
	}

	if c.OpenAPI.Enable {
		if err := c.OpenAPI.validate(); err != nil {
			return err
		}
	}
	if !c.OpenAPI.Enable && c.OpenAPI.Module != "" {
		return errors.New("openapi.module is set but openapi.enable is false; build-client publishes the module")
	}
	if !c.OpenAPI.Enable && len(c.OpenAPI.Requires) > 0 {
		return errors.New("openapi.requires is set but openapi.enable is false")
	}

	for _, line := range c.Generate {
		if strings.ContainsAny(line, "\r\n") {
			return fmt.Errorf("generate line %q contains a newline; list one shell line per entry", line)
		}
	}

	// Deploy jobs publish lambda zips, so without lambdas they would have
	// nothing to deploy. Reject the config instead of dropping them silently.
	if len(c.Lambdas) == 0 && len(c.Deploy) > 0 {
		return errors.New("deploy is set but lambdas is empty; services and artifacts are built only, so there is nothing to deploy")
	}

	files, err := templates.RenderTemplates(c.renderMap(), c)
	if err != nil {
		return err
	}

	vorpalProgram, err := templates.RenderTemplate(
		templates.GoLambdaTemplates,
		"cmd/vorpal/main.go.tmpl",
		c,
	)
	if err != nil {
		return err
	}
	files["./cmd/vorpal/main.go"] = vorpalProgram

	// Create lambda entrypoints on first template run
	for _, lambda := range c.Lambdas {
		entry := fmt.Sprintf("cmd/%s/main.go", lambda)

		if _, err := os.Stat(entry); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				out, err := templates.RenderTemplate(
					templates.GoLambdaTemplates,
					"cmd/[lambda]/main.go.tmpl",
					c,
				)
				if err != nil {
					return err
				}
				files[entry] = out
			} else {
				// Error was unexpected
				return err
			}
		} else {
			// File exists
			continue
		}
	}

	if err := templates.WriteFiles(files); err != nil {
		return err
	}

	return makeVorpalShellExecutable()
}

// DeployFunctionName returns the just string for the deploy recipe's
// --function-name. The default holds just interpolations as data, which
// text/template does not re-evaluate.
func (c GoLambdaConfig) DeployFunctionName() string {
	if c.FunctionName != "" {
		return c.FunctionName
	}
	return "quirk-{{ environment }}-" + c.Quirk.Service + "-{{ lambda }}"
}

// ForkGuardedIf returns a GitHub Actions job `if:` expression that requires
// the fork guard and, when condition is set, condition as well. condition may
// be bare or wrapped in `${{ }}`. Both operands are parenthesised because
// `&&` binds tighter than `||` inside the guard.
func (c GoLambdaConfig) ForkGuardedIf(condition string) string {
	condition = strings.TrimSpace(condition)
	if inner, ok := strings.CutPrefix(condition, "${{"); ok {
		if inner, ok := strings.CutSuffix(inner, "}}"); ok {
			condition = strings.TrimSpace(inner)
		}
	}
	if condition == "" {
		return "${{ " + goLambdaForkGuard + " }}"
	}
	return "${{ (" + goLambdaForkGuard + ") && (" + condition + ") }}"
}

// HasDevTool reports whether the development environment carries the named
// tool at any version.
func (c GoLambdaConfig) HasDevTool(name string) bool {
	return hasTool(c.DevTools(), name)
}
