package config

import (
	"path/filepath"
	"strings"
	"testing"
)

const manifestFluxTestConfig = `name: manifest-flux
template: manifest-flux
parameters:
  roleArn: arn:aws:iam::677459762413:role/altf4llc-gha-manifest-flux
`

func TestManifestFluxSnapshot(t *testing.T) {
	golden, err := filepath.Abs(filepath.Join("testdata", "manifest-flux.golden"))
	if err != nil {
		t.Fatalf("resolve golden path: %v", err)
	}

	cfg, err := loadConfigYaml([]byte(manifestFluxTestConfig + "visibility: private\n"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatalf("select template: %v", err)
	}

	out := t.TempDir()
	t.Chdir(out)
	if err := tpl.Render(); err != nil {
		t.Fatalf("render: %v", err)
	}
	terraformModuleCompareGolden(t, golden, terraformModuleSnapshot(t, out))
}

func TestManifestFluxRunnerSettings(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options string
		wantErr string
	}{
		{name: "private default"},
		{name: "explicit runner", options: "  github:\n    runsOn: altf4llc-k8s\n"},
		{name: "public", options: "visibility: public\n", wantErr: "requires private visibility"},
		{name: "repository override", options: "  github:\n    runsOn: ubuntu-latest\n", wantErr: `job "generate" requires runner "altf4llc-k8s"`},
		{name: "job override", options: "  github:\n    jobs:\n      prepare:\n        runsOn: altf4llc-k8s-arm64\n", wantErr: `job "prepare" requires runner "altf4llc-k8s"`},
		{
			name: "job override preserves repository runner",
			options: `  github:
    jobs:
      generate:
        runsOn: altf4llc-k8s
github:
  runsOn: ubuntu-latest
`,
			wantErr: `job "prepare" requires runner "altf4llc-k8s"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadConfigYaml([]byte(manifestFluxTestConfig + tc.options))
			if err != nil {
				t.Fatalf("load config: %v", err)
			}
			_, err = cfg.GetTemplater()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("select template: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("select template error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}
