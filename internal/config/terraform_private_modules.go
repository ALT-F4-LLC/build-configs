package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var terraformPrivateModuleNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func terraformPrivateModulesFromParameters(parameters map[string]interface{}) ([]string, bool, error) {
	data, err := json.Marshal(parameters)
	if err != nil {
		return nil, false, err
	}
	var parameterConfig struct {
		GitHub json.RawMessage `json:"github"`
	}
	if err := json.Unmarshal(data, &parameterConfig); err != nil {
		return nil, false, err
	}
	if len(parameterConfig.GitHub) == 0 || string(parameterConfig.GitHub) == "null" {
		return nil, false, nil
	}
	var github map[string]json.RawMessage
	if err := json.Unmarshal(parameterConfig.GitHub, &github); err != nil {
		return nil, false, err
	}
	raw, present := github["privateModules"]
	if !present {
		return nil, false, nil
	}
	var modules []string
	if err := json.Unmarshal(raw, &modules); err != nil {
		return nil, true, fmt.Errorf("parameters.github.privateModules must be a list of repository names: %w", err)
	}
	return modules, true, nil
}

func validateTerraformPrivateModules(modules []string, present bool) error {
	if !present {
		return nil
	}
	if len(modules) == 0 {
		return errors.New("parameters.github.privateModules must contain at least one repository name")
	}
	for _, name := range modules {
		if name == "." || name == ".." || !terraformPrivateModuleNamePattern.MatchString(name) {
			return fmt.Errorf("parameters.github.privateModules entry %q must be a repository name under the repository owner", name)
		}
	}
	return nil
}

func privateModulesRepositories(modules []string) string {
	return strings.Join(modules, ",")
}

func (c GitHubConfig) PrivateModulesRepositories() string {
	return privateModulesRepositories(c.PrivateModules)
}

func (c TerraformModuleConfig) PrivateModulesRepositories() string {
	return privateModulesRepositories(c.PrivateModules)
}
