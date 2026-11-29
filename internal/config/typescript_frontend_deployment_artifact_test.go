package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func typeScriptFrontendDeploymentTestConfig() TypeScriptFrontendConfig {
	cfg := NewTypeScriptFrontendConfig(Config{Name: "site", Template: TypeScriptFrontendName})
	cfg.Workflow.ArtifactName = "site-dist"
	cfg.Workflow.Tags = []string{"*"}
	cfg.Workflow.Deployments = []TypeScriptFrontendDeployment{
		{
			Name:   "dev",
			Deploy: DeployConfig{If: "github.ref == 'refs/heads/main'", Environment: "dev", GithubEnvironment: "dev", RoleARN: "arn:aws:iam::123456789012:role/site", Region: "us-west-2"},
			URL:    "https://site.example", Bucket: "s3://site-bucket/", DistributionID: "DEV123",
		},
		{
			Name:   "prod",
			Deploy: DeployConfig{If: "startsWith(github.ref, 'refs/tags/')", Environment: "prod", GithubEnvironment: "prod", RoleARN: "arn:aws:iam::123456789012:role/site", Region: "us-west-2"},
			URL:    "https://site.example", Bucket: "s3://prod-site-bucket/", DistributionID: "PROD123",
		},
	}
	return cfg
}

func typeScriptFrontendMockExtractFiles(t *testing.T, destination string, files map[string]string) {
	t.Helper()
	for path, contents := range files {
		target := filepath.Join(destination, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTypeScriptFrontendDeploymentArtifactStartsClean(t *testing.T) {
	typeScriptFrontendRender(t, typeScriptFrontendDeploymentTestConfig())
	wf := typeScriptFrontendReadWorkflow(t)
	cleanupCommand := ""
	for _, jobName := range []string{"deploy-dev", "deploy-prod"} {
		cleanup, download := -1, -1
		for i, step := range wf.Jobs[jobName].Steps {
			if step.Name == "Clean deployment artifact destination" {
				cleanup = i
				cleanupCommand = step.Run
			}
			if step.Uses == "actions/download-artifact@v8" {
				download = i
			}
		}
		if cleanup < 0 || download < 0 || cleanup >= download || cleanupCommand != "rm -rf dist" {
			t.Fatalf("%s cleanup index=%d command=%q, download index=%d", jobName, cleanup, cleanupCommand, download)
		}
	}

	root := t.TempDir()
	dist := filepath.Join(root, "dist")
	if err := os.MkdirAll(dist, 0o750); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dist, "removed-page.html")
	if err := os.WriteFile(stale, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-euo", "pipefail", "-c", cleanupCommand) //nolint:gosec // generated path is validated and fixed by the test config
	cmd.Dir = root
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cleanup step: %v\n%s", err, output)
	}

	typeScriptFrontendMockExtractFiles(t, dist, map[string]string{
		"index.html":               "new homepage",
		".well-known/security.txt": "new policy",
	})
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale artifact remains: %v", err)
	}
	for path, want := range map[string]string{"index.html": "new homepage", ".well-known/security.txt": "new policy"} {
		got, err := os.ReadFile(filepath.Join(dist, filepath.FromSlash(path))) //nolint:gosec // reads mock artifacts written under the test's temporary dist
		if err != nil || string(got) != want {
			t.Errorf("mock artifact %s = %q, %v; want %q", path, got, err, want)
		}
	}
}
