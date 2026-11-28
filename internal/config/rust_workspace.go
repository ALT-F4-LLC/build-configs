package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

// RustWorkspaceName is the configuration name for a Rust workspace with a
// nested pnpm frontend.
const RustWorkspaceName = "rust-workspace"

const rustWorkspaceVorpalProgram = "src/vorpal.ts"

var (
	rustWorkspaceNamePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	rustWorkspaceBinaryPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	rustWorkspacePathPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*$`)
	rustWorkspaceDefaultTools  = []string{
		"cargo-audit:0.21.2",
		"gitleaks:8.30.1",
		"jq:1.8.1",
		"just:1.45.0",
		"k6:0.54.0",
		"libpq:16.4",
		"pkg-config:0.29.2",
		"process-compose:1.34.0",
		"rumdl:0.3.2",
	}
	rustWorkspaceDefaultIncludes = []string{
		"Cargo.lock",
		"Cargo.toml",
		"bin",
		"libs",
		"services",
	}
	rustWorkspaceDefaultWebIncludes = []string{
		"index.html",
		"package.json",
		"pnpm-lock.yaml",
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
)

// RustWorkspaceVorpalConfig configures the source and tools used by the
// generated Vorpal program.
type RustWorkspaceVorpalConfig struct {
	Tools        []string `json:"tools,omitempty" yaml:"tools,omitempty"`
	ExcludeTools []string `json:"excludeTools,omitempty" yaml:"excludeTools,omitempty"`
	Includes     []string `json:"includes,omitempty" yaml:"includes,omitempty"`
}

// RustWorkspaceConfig renders a Rust workspace and nested pnpm frontend.
type RustWorkspaceConfig struct {
	Config
	Binary  string                    `json:"binary,omitempty" yaml:"binary,omitempty"`
	WebPath string                    `json:"webPath,omitempty" yaml:"webPath,omitempty"`
	Vorpal  RustWorkspaceVorpalConfig `json:"vorpal,omitempty" yaml:"vorpal,omitempty"`
}

// NewRustWorkspaceConfig applies the Rust workspace template defaults.
func NewRustWorkspaceConfig(c Config) RustWorkspaceConfig {
	return RustWorkspaceConfig{Config: c, Binary: c.Name, WebPath: "web"}
}

// DevTools returns the pinned defaults plus configured tools, minus exclusions.
func (c RustWorkspaceConfig) DevTools() []string {
	return resolveTools(rustWorkspaceDefaultTools, c.Vorpal.Tools, c.Vorpal.ExcludeTools)
}

// HasDevTool reports whether the development environment carries the named
// tool at any version.
func (c RustWorkspaceConfig) HasDevTool(name string) bool {
	return hasTool(c.DevTools(), name)
}

// ForkGuardedIf returns the same fork guard used by go-lambda.
func (c RustWorkspaceConfig) ForkGuardedIf(condition string) string {
	return GoLambdaConfig{}.ForkGuardedIf(condition)
}

// SourceIncludes returns the paths the Vorpal program sends to the build.
func (c RustWorkspaceConfig) SourceIncludes() []string {
	if len(c.Vorpal.Includes) > 0 {
		return slices.Clone(c.Vorpal.Includes)
	}
	includes := slices.Clone(rustWorkspaceDefaultIncludes)
	for _, include := range rustWorkspaceDefaultWebIncludes {
		includes = append(includes, c.WebPath+"/"+include)
	}
	return append(includes, "bun.lock", "package.json", rustWorkspaceVorpalProgram, "tsconfig.json")
}

// RustSourceIncludes removes the frontend and config-program files from the
// Cargo source so they are not uploaded with the Rust build.
func (c RustWorkspaceConfig) RustSourceIncludes() []string {
	var includes []string
	for _, include := range c.SourceIncludes() {
		if include == c.WebPath || strings.HasPrefix(include, c.WebPath+"/") {
			continue
		}
		if slices.Contains([]string{"bun.lock", "package.json", "tsconfig.json", rustWorkspaceVorpalProgram}, include) {
			continue
		}
		includes = append(includes, include)
	}
	return includes
}

func (c RustWorkspaceConfig) validate() error {
	if !rustWorkspaceNamePattern.MatchString(c.Name) {
		return fmt.Errorf("name %q must contain lowercase letters, numbers, '.', '_' or '-'", c.Name)
	}
	if !rustWorkspaceBinaryPattern.MatchString(c.Binary) {
		return fmt.Errorf("binary %q must contain only letters, numbers, '.', '_' or '-'", c.Binary)
	}
	if !rustWorkspacePathPattern.MatchString(c.WebPath) {
		return fmt.Errorf("webPath %q must be a non-empty relative path with no '..' segments", c.WebPath)
	}
	for _, include := range c.Vorpal.Includes {
		if include == "" || strings.HasPrefix(include, "/") || strings.HasPrefix(include, "./") || slices.Contains(strings.Split(include, "/"), "..") {
			return fmt.Errorf("vorpal.includes entry %q must be a non-empty relative path with no leading ./ or /, and no .. segment", include)
		}
	}
	return nil
}

func (c RustWorkspaceConfig) renderMap() templates.RenderMap {
	return templates.RenderMap{
		templates.AllCommonTemplates: {
			".github/renovate.json",
		},
		templates.TerraformCommonTemplates: {
			"bun.lock",
			"package.json",
			"tsconfig.json",
		},
		templates.VorpalCommonTemplates: vorpalCommonFiles(),
		templates.RustWorkspaceTemplates: {
			".github/workflows/ci.yaml",
			"justfile",
			"Vorpal.toml",
		},
	}
}

// Render writes the generated Vorpal config program and project recipes.
func (c RustWorkspaceConfig) Render() error {
	if err := c.validate(); err != nil {
		return err
	}
	files, err := templates.RenderTemplates(c.renderMap(), c)
	if err != nil {
		return err
	}
	program, err := templates.RenderTemplate(templates.RustWorkspaceTemplates, rustWorkspaceVorpalProgram+".tmpl", c)
	if err != nil {
		return err
	}
	files["./"+rustWorkspaceVorpalProgram] = program
	if err := templates.WriteFiles(files); err != nil {
		return err
	}
	return makeVorpalShellExecutable()
}
