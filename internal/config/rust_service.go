package config

import (
	"fmt"
	"io/fs"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const RustServiceName = "rust-service"

const rustServicePublishCondition = "github.event_name == 'push' && github.ref == 'refs/heads/main'"

// RustServiceConfig builds one root Cargo package into a Vorpal artifact and,
// when an image is configured, packages its binary for ECR.
type RustServiceConfig struct {
	servicePublishingConfig
	Binary string `json:"binary,omitempty" yaml:"binary,omitempty"`
	Vorpal struct {
		Includes []string `json:"includes,omitempty" yaml:"includes,omitempty"`
	} `json:"vorpal,omitempty" yaml:"vorpal,omitempty"`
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

func (c RustServiceConfig) validate() error {
	if !goServiceNamePattern.MatchString(c.Name) {
		return fmt.Errorf("name %q must be lowercase letters, digits, _ and -, starting with a letter or digit", c.Name)
	}
	if !goServiceNamePattern.MatchString(c.Binary) {
		return fmt.Errorf("binary %q must be lowercase letters, digits, _ and -, starting with a letter or digit", c.Binary)
	}
	if c.Binary == c.DevEnvironment() || c.HasImage() && c.Binary == c.ImageArtifact() {
		return fmt.Errorf("binary %q conflicts with a generated Vorpal artifact name", c.Binary)
	}
	for _, include := range c.Vorpal.Includes {
		if include == "." || !fs.ValidPath(include) {
			return fmt.Errorf("vorpal.includes entry %q must be a repository-relative file or directory", include)
		}
	}
	return c.Image.validate()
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
