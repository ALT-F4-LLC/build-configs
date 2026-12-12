package config

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const TypeScriptServiceName = "typescript-service"

const (
	typeScriptServiceVorpalProgram    = "src/vorpal.ts"
	typeScriptServicePublishCondition = "github.event_name == 'push' && (github.ref == 'refs/heads/main' || startsWith(github.ref, 'refs/tags/'))"
	typeScriptServiceBiomeLineWidth   = 100
)

var (
	typeScriptServiceEntrypointPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*\.ts$`)
)

// TypeScriptServiceConfig renders a TypeScript service repository and, when
// image.repository is set, native-architecture OCI builds and ECR publishing.
type TypeScriptServiceConfig struct {
	servicePublishingConfig
	Services    []string          `json:"services,omitempty" yaml:"services,omitempty"`
	Entrypoint  string            `json:"entrypoint,omitempty" yaml:"entrypoint,omitempty"`
	Entrypoints map[string]string `json:"entrypoints,omitempty" yaml:"entrypoints,omitempty"`
}

func NewTypeScriptServiceConfig(c Config) TypeScriptServiceConfig {
	return TypeScriptServiceConfig{
		servicePublishingConfig: newServicePublishingConfig(c),
		Services:                []string{c.Name},
		Entrypoint:              "src/main.ts",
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

func typeScriptImageTargetLiteral(target serviceImageTarget) string {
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

func (c TypeScriptServiceConfig) PublishIf() string {
	return "${{ " + typeScriptServicePublishCondition + " }}"
}

func (c TypeScriptServiceConfig) PublishJobIf(_ string) string {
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
	if err := c.Image.validate(); err != nil {
		return err
	}
	if c.HasImage() {
		return claim(c.ImageArtifact(), "the image")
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
