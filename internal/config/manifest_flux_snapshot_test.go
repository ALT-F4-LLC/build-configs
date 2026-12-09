package config

import (
	"path/filepath"
	"testing"
)

func TestManifestFluxSnapshot(t *testing.T) {
	golden, err := filepath.Abs(filepath.Join("testdata", "manifest-flux.golden"))
	if err != nil {
		t.Fatalf("resolve golden path: %v", err)
	}

	const config = `name: manifest-flux
template: manifest-flux
visibility: private
parameters:
  roleArn: arn:aws:iam::677459762413:role/altf4llc-gha-manifest-flux
`
	cfg, err := loadConfigYaml([]byte(config))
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
