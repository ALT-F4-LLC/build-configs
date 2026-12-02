package config

import (
	"fmt"
	"testing"
)

func TestTerraformPrivateModulesCaseInsensitiveKey(t *testing.T) {
	for _, template := range []string{TerraformName, "terraform-module"} {
		for _, key := range []string{"PrivateModules", "PRIVATEMODULES"} {
			t.Run(template+"/"+key, func(t *testing.T) {
				config := fmt.Sprintf("name: example\ntemplate: %s\nparameters:\n  github:\n    %s: [module-one]\n", template, key)
				workflow := renderPrivateModulesWorkflow(t, config)
				jobName := "plan"
				if template == "terraform-module" {
					jobName = "build"
				}
				assertPrivateModulesToken(t, workflow.Jobs[jobName].Steps, "module-one")
			})
		}

		t.Run(template+"/case-insensitive empty list", func(t *testing.T) {
			config := fmt.Sprintf("name: example\ntemplate: %s\nparameters:\n  github:\n    PrivateModules: []\n", template)
			if _, err := renderPrivateModulesWorkflowResult(t, config); err == nil {
				t.Fatal("expected empty case-insensitive privateModules to fail")
			}
		})
	}
}
