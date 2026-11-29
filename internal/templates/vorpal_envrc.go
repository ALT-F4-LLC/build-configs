package templates

import (
	"fmt"
	"os"
	"slices"

	"github.com/BurntSushi/toml"
)

type vorpalSourceConfig interface {
	ShellQuotedDevEnvironment() string
	ShellQuotedPath(string) string
	VorpalSourceIncludes() []string
}

type vorpalEnvrcConfig struct {
	devEnvironment string
	quotePath      func(string) string
	sourceIncludes []string
}

func (c vorpalEnvrcConfig) ShellQuotedDevEnvironment() string {
	return c.devEnvironment
}

func (c vorpalEnvrcConfig) ShellQuotedPath(path string) string {
	return c.quotePath(path)
}

func (c vorpalEnvrcConfig) VorpalSourceIncludes() []string {
	return c.sourceIncludes
}

func vorpalEnvrcContext(context any) (any, error) {
	ignored, err := GetIgnoredFiles(".")
	if err != nil {
		return nil, fmt.Errorf("failed to get ignored files: %w", err)
	}
	if !slices.Contains(ignored, "Vorpal.toml") || slices.Contains(ignored, ".envrc") {
		return context, nil
	}

	sourceConfig, ok := context.(vorpalSourceConfig)
	if !ok {
		return nil, fmt.Errorf("cannot read source includes for .envrc from context %T", context)
	}

	contents, err := os.ReadFile("Vorpal.toml")
	if err != nil {
		return nil, fmt.Errorf("failed to read retained Vorpal.toml: %w", err)
	}
	var manifest struct {
		Source struct {
			Includes []string `toml:"includes"`
		} `toml:"source"`
	}
	metadata, err := toml.Decode(string(contents), &manifest)
	if err != nil {
		return nil, fmt.Errorf("failed to parse retained Vorpal.toml: %w", err)
	}
	if !metadata.IsDefined("source", "includes") {
		return nil, fmt.Errorf("retained Vorpal.toml must define [source].includes so .envrc can watch its inputs")
	}

	return vorpalEnvrcConfig{
		devEnvironment: sourceConfig.ShellQuotedDevEnvironment(),
		quotePath:      sourceConfig.ShellQuotedPath,
		sourceIncludes: manifest.Source.Includes,
	}, nil
}
