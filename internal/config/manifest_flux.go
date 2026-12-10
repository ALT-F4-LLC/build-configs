package config

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const ManifestFluxName = "manifest-flux"

var (
	manifestFluxNamePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	manifestFluxRoleARNPattern = regexp.MustCompile(`^arn:aws:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]+$`)
)

type ManifestFluxConfig struct {
	Config
	RoleARN string `json:"roleArn" yaml:"roleArn"`
}

func (c ManifestFluxConfig) validate() error {
	if c.Visibility == VisibilityPublic {
		return errors.New("the manifest-flux template requires private visibility")
	}
	for _, job := range []string{"generate", "prepare", "lint", "build"} {
		if runner := c.RunnerForJob(job); runner != PrivateKubernetesRunner {
			return fmt.Errorf("manifest-flux job %q requires runner %q, got %q", job, PrivateKubernetesRunner, runner)
		}
	}
	if !manifestFluxNamePattern.MatchString(c.Name) {
		return errors.New("manifest-flux name must be a valid Vorpal artifact name")
	}
	if !manifestFluxRoleARNPattern.MatchString(c.RoleARN) {
		return errors.New("manifest-flux parameters.roleArn must be an AWS IAM role ARN")
	}
	return nil
}

func (c ManifestFluxConfig) Render() error {
	files, err := templates.RenderTemplates(templates.RenderMap{
		templates.ManifestFluxTemplates: {".github/workflows/ci.yaml"},
	}, c)
	if err != nil {
		return err
	}

	return templates.WriteFiles(files)
}
