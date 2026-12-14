package config

import (
	"fmt"
	"regexp"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
)

const (
	ManifestFluxName   = "manifest-flux"
	ManifestArgocdName = "manifest-argocd"
)

var (
	manifestArtifactNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	manifestRoleARNPattern      = regexp.MustCompile(`^arn:aws:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]+$`)
)

type ManifestCIConfig struct {
	Config
	RoleARN string `json:"roleArn" yaml:"roleArn"`
}

func (c ManifestCIConfig) validate() error {
	if c.Visibility == VisibilityPublic {
		return fmt.Errorf("the %s template requires private visibility", c.Template)
	}
	jobs := []string{"generate", "prepare", "lint", "build"}
	if c.CheckHelmRender() {
		jobs = append(jobs, "helm-render")
	}
	for _, job := range jobs {
		if runner := c.RunnerForJob(job); runner != PrivateKubernetesRunner {
			return fmt.Errorf("%s job %q requires runner %q, got %q", c.Template, job, PrivateKubernetesRunner, runner)
		}
	}
	if !manifestArtifactNamePattern.MatchString(c.Name) {
		return fmt.Errorf("%s name must be a valid Vorpal artifact name", c.Template)
	}
	if !manifestRoleARNPattern.MatchString(c.RoleARN) {
		return fmt.Errorf("%s parameters.roleArn must be an AWS IAM role ARN", c.Template)
	}
	return nil
}

func (c ManifestCIConfig) CheckHelmRender() bool {
	return c.Template == ManifestFluxName
}

func (c ManifestCIConfig) Render() error {
	data := struct {
		ManifestCIConfig
		SetupVorpalAction    string
		VorpalVersion        string
		VorpalRegistryBucket string
		GitHubCLIVersion     string
		GitHubCLISHA256X64   string
	}{
		ManifestCIConfig:     c,
		SetupVorpalAction:    setupVorpalAction,
		VorpalVersion:        hostedVorpalVersion,
		VorpalRegistryBucket: hostedVorpalRegistryBucket,
		GitHubCLIVersion:     githubCLIVersion,
		GitHubCLISHA256X64:   githubCLISHA256X64,
	}
	files, err := templates.RenderTemplates(templates.RenderMap{
		templates.ManifestCITemplates: {".github/workflows/ci.yaml"},
	}, data)
	if err != nil {
		return err
	}

	return templates.WriteFiles(files)
}
