package config

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestTypeScriptServiceSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name   string
		golden string
		config string
	}{
		{
			name:   "default",
			golden: "typescript-service-default.golden",
			config: "name: example-service\ntemplate: typescript-service\n",
		},
		{
			name:   "image",
			golden: "typescript-service-image.golden",
			config: "name: example-service\ntemplate: typescript-service\nparameters:\n  image:\n    repository: example/service\n    roleArn: arn:aws:iam::677459762413:role/publish\n",
		},
		{
			name:   "image-smoke-test",
			golden: "typescript-service-image-smoke.golden",
			config: "name: example-service\ntemplate: typescript-service\nparameters:\n  image:\n    repository: example/service\n    roleArn: arn:aws:iam::677459762413:role/publish\n    smokeTest: [\"agent-mcp\", \"--help\"]\n",
		},
		{
			name:   "tags",
			golden: "typescript-service-tags.golden",
			config: "name: example-service\ntemplate: typescript-service\nparameters:\n  image:\n    repository: example/service\n    roleArn: arn:aws:iam::677459762413:role/publish\n    githubEnvironment: release\n    platforms: [aarch64-linux]\n",
		},
		{
			name:   "public",
			golden: "typescript-service-public.golden",
			config: "name: example-service\ntemplate: typescript-service\nvisibility: public\nparameters:\n  image:\n    repository: example/service\n    roleArn: arn:aws:iam::677459762413:role/publish\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			golden, err := filepath.Abs(filepath.Join("testdata", tc.golden))
			if err != nil {
				t.Fatalf("resolve golden path: %v", err)
			}
			var cfg Config
			if err := yaml.Unmarshal([]byte(tc.config), &cfg); err != nil {
				t.Fatalf("parse config: %v", err)
			}
			root := t.TempDir()
			out := filepath.Join(root, "out")
			if err := os.Mkdir(out, 0o750); err != nil {
				t.Fatalf("create render dir: %v", err)
			}
			t.Chdir(out)
			templater, err := cfg.GetTemplater()
			if err != nil {
				t.Fatalf("GetTemplater: %v", err)
			}
			if err := templater.Render(); err != nil {
				t.Fatalf("Render: %v", err)
			}
			terraformModuleCompareGolden(t, golden, terraformModuleSnapshot(t, root))
		})
	}
}
