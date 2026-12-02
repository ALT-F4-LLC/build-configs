package config

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

var (
	goLambdaLayerNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,140}$`)
	goLambdaLayerExecPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,140}$`)
	goLambdaLayerPathPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
	goLambdaRuntimePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	goLambdaRegionPattern    = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]+)+-[0-9]+$`)
	goLambdaRoleARNPattern   = regexp.MustCompile(`^arn:aws:iam::[0-9]{12}:role/[A-Za-z0-9+=,.@_/-]+$`)
)

// GoLambdaLayerConfig configures a single extension layer built from a Go package.
type GoLambdaLayerConfig struct {
	Name                    string                     `json:"name,omitempty" yaml:"name,omitempty"`
	Source                  string                     `json:"source,omitempty" yaml:"source,omitempty"`
	Target                  string                     `json:"target,omitempty" yaml:"target,omitempty"`
	ZipPath                 string                     `json:"zipPath,omitempty" yaml:"zipPath,omitempty"`
	CompatibleRuntimes      []string                   `json:"compatibleRuntimes,omitempty" yaml:"compatibleRuntimes,omitempty"`
	CompatibleArchitectures []string                   `json:"compatibleArchitectures,omitempty" yaml:"compatibleArchitectures,omitempty"`
	Publish                 GoLambdaLayerPublishConfig `json:"publish,omitempty" yaml:"publish,omitempty"`
}

// GoLambdaLayerPublishConfig configures OIDC publication of a Go Lambda layer.
type GoLambdaLayerPublishConfig struct {
	Region  string `json:"region,omitempty" yaml:"region,omitempty"`
	RoleARN string `json:"roleArn,omitempty" yaml:"roleArn,omitempty"`
}

// BuildName is the Vorpal artifact and executable name derived from the ZIP entry.
func (l GoLambdaLayerConfig) BuildName() string {
	return path.Base(l.Target)
}

// TargetDirectory is the directory containing the ZIP entry.
func (l GoLambdaLayerConfig) TargetDirectory() string {
	return path.Dir(l.Target)
}

// ZipDirectory is the directory containing the layer ZIP.
func (l GoLambdaLayerConfig) ZipDirectory() string {
	return path.Dir(l.ZipPath)
}

// CompatibleRuntimeArgs returns the AWS CLI space-separated runtime values.
func (l GoLambdaLayerConfig) CompatibleRuntimeArgs() string {
	return strings.Join(l.CompatibleRuntimes, " ")
}

// CompatibleArchitectureArgs returns the AWS CLI space-separated architecture values.
func (l GoLambdaLayerConfig) CompatibleArchitectureArgs() string {
	return strings.Join(l.CompatibleArchitectures, " ")
}

func (l GoLambdaLayerConfig) validate(c GoLambdaConfig) error {
	if !goLambdaLayerNamePattern.MatchString(l.Name) {
		return fmt.Errorf("layer.name %q must contain 1-140 letters, digits, hyphens or underscores", l.Name)
	}
	if !validGoLambdaLayerPath(l.Source) {
		return fmt.Errorf("layer.source %q must be a repository-relative Go package path without parent traversal", l.Source)
	}
	targetParts := strings.Split(l.Target, "/")
	if !validGoLambdaLayerPath(l.Target) || len(targetParts) != 2 || targetParts[0] != "extensions" || !goLambdaLayerExecPattern.MatchString(path.Base(l.Target)) {
		return fmt.Errorf("layer.target %q must be extensions/<executable> with a valid executable name", l.Target)
	}
	if !validGoLambdaLayerPath(l.ZipPath) || !strings.HasPrefix(l.ZipPath, "dist/") || path.Ext(l.ZipPath) != ".zip" {
		return fmt.Errorf("layer.zipPath %q must be a repository-relative .zip path under dist/ without parent traversal", l.ZipPath)
	}
	if hasHiddenGoLambdaLayerPathPart(l.ZipPath) {
		return fmt.Errorf("layer.zipPath %q must not contain hidden path components; upload-artifact excludes them by default", l.ZipPath)
	}
	if len(l.CompatibleRuntimes) == 0 {
		return fmt.Errorf("layer.compatibleRuntimes must contain at least one Lambda runtime")
	}
	seenRuntimes := make(map[string]struct{}, len(l.CompatibleRuntimes))
	for _, runtime := range l.CompatibleRuntimes {
		if !goLambdaRuntimePattern.MatchString(runtime) {
			return fmt.Errorf("layer.compatibleRuntimes contains invalid runtime %q", runtime)
		}
		if _, exists := seenRuntimes[runtime]; exists {
			return fmt.Errorf("layer.compatibleRuntimes contains duplicate runtime %q", runtime)
		}
		seenRuntimes[runtime] = struct{}{}
	}
	if !slices.Equal(l.CompatibleArchitectures, []string{"x86_64"}) {
		return fmt.Errorf("layer.compatibleArchitectures must be [x86_64] because the layer binary targets x86_64-linux")
	}
	if !goLambdaRegionPattern.MatchString(l.Publish.Region) {
		return fmt.Errorf("layer.publish.region %q is not a valid AWS region", l.Publish.Region)
	}
	if !goLambdaRoleARNPattern.MatchString(l.Publish.RoleARN) {
		return fmt.Errorf("layer.publish.roleArn %q must be an AWS IAM role ARN", l.Publish.RoleARN)
	}
	if !c.HasDevTool("awscli2") {
		return fmt.Errorf("layer publication requires awscli2 in the Vorpal development tools")
	}
	if err := l.validateIncludes(c.Vorpal.Includes); err != nil {
		return err
	}
	for _, names := range [][]string{c.Lambdas, c.Services, c.Artifacts} {
		if slices.Contains(names, l.BuildName()) {
			return fmt.Errorf("layer target basename %q conflicts with a lambda, service or artifact name", l.BuildName())
		}
	}
	if l.BuildName() == c.Name+"-dev" {
		return fmt.Errorf("layer target basename %q conflicts with the %q development artifact", l.BuildName(), c.Name+"-dev")
	}
	for _, lambda := range c.Lambdas {
		if l.ZipPath == path.Join("dist", lambda, "lambda.zip") {
			return fmt.Errorf("layer.zipPath %q conflicts with the function ZIP for lambda %q", l.ZipPath, lambda)
		}
	}
	return nil
}

func (l GoLambdaLayerConfig) validateIncludes(includes []string) error {
	if len(includes) == 0 {
		return nil
	}
	if l.Source != "." && !goLambdaLayerSourceIncluded(includes, l.Source) {
		return fmt.Errorf("vorpal.includes must include layer.source %q and the Go module files when layer is configured; missing %q", l.Source, l.Source)
	}
	for _, required := range []string{"go.mod", "go.sum"} {
		if !goLambdaLayerPathIncluded(includes, required) {
			return fmt.Errorf("vorpal.includes must include layer.source %q and the Go module files when layer is configured; missing %q", l.Source, required)
		}
	}
	return nil
}

func goLambdaLayerSourceIncluded(includes []string, source string) bool {
	for _, include := range includes {
		if include == "." || strings.Contains(source, include) || (!strings.ContainsAny(include, "*?[]") && strings.HasPrefix(include, source+"/")) {
			return true
		}
	}
	return false
}

func goLambdaLayerPathIncluded(includes []string, required string) bool {
	for _, include := range includes {
		if strings.Contains(required, include) {
			return true
		}
	}
	return false
}

func validGoLambdaLayerPath(value string) bool {
	if value == "." {
		return true
	}
	if value == "" || !goLambdaLayerPathPattern.MatchString(value) || path.IsAbs(value) || strings.Contains(value, "\\") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func hasHiddenGoLambdaLayerPathPart(value string) bool {
	for _, part := range strings.Split(value, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}
