package config

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ALT-F4-LLC/build-configs/internal/templates"
	"gopkg.in/yaml.v3"
)

func TestTypeScriptServiceSmokeHelperIsOptIn(t *testing.T) {
	cfg := typeScriptServiceImageConfig()
	if slices.Contains(cfg.renderMap()[templates.ImagePublisherTemplates], ".github/scripts/smoke-image.sh") {
		t.Fatal("unconfigured smoke helper is included in the render map")
	}
	cfg.Image.SmokeTest = []string{"agent-mcp", "--help"}
	if !slices.Contains(cfg.renderMap()[templates.ImagePublisherTemplates], ".github/scripts/smoke-image.sh") {
		t.Fatal("configured smoke helper is missing from the render map")
	}
}

func renderTypeScriptServiceWorkflow(t *testing.T, cfg TypeScriptServiceConfig) visibilityWorkflow {
	t.Helper()
	typeScriptServiceRender(t, cfg)
	data, err := os.ReadFile(filepath.Join(".github", "workflows", "ci.yaml"))
	if err != nil {
		t.Fatalf("read rendered workflow: %v", err)
	}
	var workflow visibilityWorkflow
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatalf("parse rendered workflow: %v\n%s", err, data)
	}
	return workflow
}

func workflowNeeds(job visibilityJob, target string) bool {
	switch needs := job.Needs.(type) {
	case []any:
		for _, item := range needs {
			if item == target {
				return true
			}
		}
	case string:
		return needs == target
	}
	return false
}

func TestTypeScriptServiceSmokeWorkflowUsesManifestAndNativeJobs(t *testing.T) {
	cfg := typeScriptServiceImageConfig()
	cfg.Image.SmokeTest = []string{"agent-mcp", "--help"}
	workflow := renderTypeScriptServiceWorkflow(t, cfg)

	for _, target := range cfg.ImageTargets() {
		jobName := "smoke-" + target.Arch
		job, ok := workflow.Jobs[jobName]
		if !ok {
			t.Fatalf("missing smoke job %s", jobName)
		}
		if job.RunsOn != cfg.RunnerForPlatform(jobName, target.System) {
			t.Errorf("%s runs on %q, want native runner %q", jobName, job.RunsOn, cfg.RunnerForPlatform(jobName, target.System))
		}
		if job.TimeoutMinutes != 10 {
			t.Errorf("%s timeout = %d minutes, want 10", jobName, job.TimeoutMinutes)
		}
		if !workflowNeeds(job, "merge") {
			t.Errorf("%s does not depend on manifest merge: %#v", jobName, job.Needs)
		}
		if job.Permissions["id-token"] != "write" {
			t.Errorf("%s does not request the existing ECR OIDC role", jobName)
		}
		foundIndexArtifact, foundRun := false, false
		for _, step := range job.Steps {
			foundIndexArtifact = foundIndexArtifact || (step.Uses == "actions/download-artifact@v8" && step.With["name"] == "image-index-digest")
			if strings.Contains(step.Run, "smoke-image.sh run") {
				foundRun = true
				if step.Env["ARCH"] != target.Arch {
					t.Errorf("%s run ARCH = %q, want %q", jobName, step.Env["ARCH"], target.Arch)
				}
				if step.Env["SMOKE_TEST_ARGV_BASE64"] != cfg.Image.SmokeTestArgvBase64() {
					t.Errorf("%s does not pass the serialized configured argv", jobName)
				}
			}
		}
		if !foundIndexArtifact || !foundRun {
			t.Errorf("%s lacks index-digest handoff or smoke invocation", jobName)
		}
	}

	merge := workflow.Jobs["merge"]
	foundCapture, foundIndexArtifact := false, false
	for _, step := range merge.Steps {
		foundCapture = foundCapture || strings.Contains(step.Run, "smoke-image.sh capture-index")
		foundIndexArtifact = foundIndexArtifact || (step.Uses == "actions/upload-artifact@v7" && step.With["name"] == "image-index-digest")
	}
	if !foundCapture || !foundIndexArtifact {
		t.Error("merge job does not capture and upload the immutable index digest")
	}
}

func TestTypeScriptServiceSinglePlatformSmokeRunsAfterPush(t *testing.T) {
	cfg := typeScriptServiceImageConfig()
	cfg.Image.Platforms = []string{"aarch64-linux"}
	cfg.Image.SmokeTest = []string{"agent-mcp", "--help"}
	workflow := renderTypeScriptServiceWorkflow(t, cfg)

	if _, ok := workflow.Jobs["merge"]; ok {
		t.Fatal("single-platform smoke workflow unexpectedly renders a merge job")
	}
	if _, ok := workflow.Jobs["smoke-amd64"]; ok {
		t.Fatal("single-platform smoke workflow unexpectedly renders amd64")
	}
	smoke := workflow.Jobs["smoke-arm64"]
	if !workflowNeeds(smoke, "push-arm64") {
		t.Fatalf("single-platform smoke job needs %#v, want push-arm64", smoke.Needs)
	}
	if smoke.TimeoutMinutes != 10 {
		t.Errorf("single-platform smoke timeout = %d minutes, want 10", smoke.TimeoutMinutes)
	}
	foundPushDigest, foundSmokeDigest := false, false
	for _, step := range workflow.Jobs["push-arm64"].Steps {
		foundPushDigest = foundPushDigest || (step.Uses == "actions/upload-artifact@v7" && step.With["name"] == "image-digest-arm64")
	}
	for _, step := range smoke.Steps {
		foundSmokeDigest = foundSmokeDigest || (step.Uses == "actions/download-artifact@v8" && step.With["name"] == "image-digest-arm64")
	}
	if !foundPushDigest || !foundSmokeDigest {
		t.Error("single-platform smoke path does not hand the push digest to its smoke job")
	}
}

type smokeManifestEntry struct {
	architecture string
	digest       string
}

func smokeManifest(t *testing.T, entries ...smokeManifestEntry) string {
	t.Helper()
	manifests := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		manifests = append(manifests, map[string]any{
			"digest": entry.digest,
			"platform": map[string]any{
				"os":           "linux",
				"architecture": entry.architecture,
			},
		})
	}
	encoded, err := json.Marshal(map[string]any{"schemaVersion": 2, "manifests": manifests})
	if err != nil {
		t.Fatalf("encode manifest fixture: %v", err)
	}
	return string(encoded)
}

type smokeScriptHarness struct {
	script     string
	root       string
	runnerTemp string
	manifest   string
	values     map[string]string
}

func newSmokeScriptHarness(t *testing.T, cfg TypeScriptServiceConfig) *smokeScriptHarness {
	t.Helper()
	typeScriptServiceRender(t, cfg)
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatalf("create fake bin: %v", err)
	}
	runnerTemp := filepath.Join(root, "runner-temp")
	if err := os.MkdirAll(filepath.Join(runnerTemp, "digests"), 0o700); err != nil {
		t.Fatalf("create runner temp: %v", err)
	}
	manifest := filepath.Join(root, "manifest.json")
	if err := os.WriteFile(manifest, []byte(smokeManifest(t)), 0o600); err != nil {
		t.Fatalf("write manifest fixture: %v", err)
	}

	docker := strings.Join([]string{
		"#!/usr/bin/env bash",
		"set -euo pipefail",
		"printf '%s\\n' \"$*\" >> \"$DOCKER_CALLS\"",
		"if [[ \"$1\" == buildx && \"$2\" == imagetools && \"$3\" == inspect ]]; then",
		"  if [[ \"$4\" == --format ]]; then",
		"    if [[ \"$5\" != \"{{.Manifest.Digest}}\" ]]; then printf 'unexpected inspect format: %s\\n' \"$5\" >&2; exit 64; fi",
		"    printf '%s\\n' \"$INDEX_DIGEST\"",
		"    exit 0",
		"  fi",
		"  if [[ \"$4\" == --raw ]]; then cat \"$MANIFEST_FILE\"; exit 0; fi",
		"fi",
		"if [[ \"$1\" == info ]]; then printf '%s\\n' \"$DOCKER_ARCH_VALUE\"; exit 0; fi",
		"if [[ \"$1\" == pull ]]; then exit 0; fi",
		"if [[ \"$1\" == image && \"$2\" == inspect ]]; then printf '%s\\n' \"$IMAGE_PLATFORM_VALUE\"; exit 0; fi",
		"if [[ \"$1\" == run ]]; then printf '%s\\0' \"$@\" > \"$DOCKER_RUN_ARGS\"; exit \"$DOCKER_RUN_EXIT\"; fi",
		"exit 64",
	}, "\n") + "\n"
	dockerPath := filepath.Join(bin, "docker")
	if err := os.WriteFile(dockerPath, []byte(docker), 0o600); err != nil {
		t.Fatalf("write fake docker: %v", err)
	}
	if err := os.Chmod(dockerPath, 0o700); err != nil { //nolint:gosec // the test-local Docker stub must be executable
		t.Fatalf("make fake docker executable: %v", err)
	}
	uname := "#!/usr/bin/env bash\nprintf '%s\\n' \"$HOST_ARCH_VALUE\"\n"
	unamePath := filepath.Join(bin, "uname")
	if err := os.WriteFile(unamePath, []byte(uname), 0o600); err != nil {
		t.Fatalf("write fake uname: %v", err)
	}
	if err := os.Chmod(unamePath, 0o700); err != nil { //nolint:gosec // the test-local uname stub must be executable
		t.Fatalf("make fake uname executable: %v", err)
	}

	calls := filepath.Join(root, "docker-calls")
	runArgs := filepath.Join(root, "docker-run-args")
	values := map[string]string{
		"PATH":                 bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"RUNNER_TEMP":          runnerTemp,
		"GITHUB_REF":           "refs/heads/main",
		"GITHUB_SHA":           "abcdef0123456789",
		"DOCKER_CALLS":         calls,
		"DOCKER_RUN_ARGS":      runArgs,
		"DOCKER_RUN_EXIT":      "0",
		"DOCKER_ARCH_VALUE":    "x86_64",
		"HOST_ARCH_VALUE":      "x86_64",
		"IMAGE_PLATFORM_VALUE": "linux/amd64",
		"INDEX_DIGEST":         "sha256:" + strings.Repeat("f", 64),
		"MANIFEST_FILE":        manifest,
	}
	return &smokeScriptHarness{
		script:     filepath.Join(".github", "scripts", "smoke-image.sh"),
		root:       root,
		runnerTemp: runnerTemp,
		manifest:   manifest,
		values:     values,
	}
}

func (h *smokeScriptHarness) env() []string {
	env := make([]string, 0, len(os.Environ())+len(h.values))
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if _, overridden := h.values[key]; !overridden {
			env = append(env, entry)
		}
	}
	for key, value := range h.values {
		env = append(env, key+"="+value)
	}
	return env
}

func (h *smokeScriptHarness) run(args ...string) ([]byte, error) {
	cmd := exec.Command("bash", append([]string{h.script}, args...)...) //nolint:gosec // script and arguments are controlled by this test
	cmd.Env = h.env()
	return cmd.CombinedOutput()
}

func (h *smokeScriptHarness) writeDigest(t *testing.T, arch, digest string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.runnerTemp, "digests", arch), []byte(digest+"\n"), 0o600); err != nil {
		t.Fatalf("write %s digest fixture: %v", arch, err)
	}
}

func (h *smokeScriptHarness) writeManifest(t *testing.T, entries ...smokeManifestEntry) {
	t.Helper()
	if err := os.WriteFile(h.manifest, []byte(smokeManifest(t, entries...)), 0o600); err != nil {
		t.Fatalf("write manifest fixture: %v", err)
	}
}

func TestTypeScriptServiceSmokeScriptPinsIndexAndPreservesArgv(t *testing.T) {
	argv := []string{"agent-mcp", "--help", "--label", "$(touch marker) ; '$HOME'", ""}
	cfg := typeScriptServiceImageConfig()
	cfg.Image.SmokeTest = argv
	h := newSmokeScriptHarness(t, cfg)

	amd64Digest := "sha256:" + strings.Repeat("a", 64)
	arm64Digest := "sha256:" + strings.Repeat("b", 64)
	indexDigest := h.values["INDEX_DIGEST"]
	h.writeDigest(t, "amd64", amd64Digest)
	h.writeDigest(t, "arm64", arm64Digest)
	h.writeManifest(t,
		smokeManifestEntry{architecture: "amd64", digest: amd64Digest},
		smokeManifestEntry{architecture: "arm64", digest: arm64Digest},
		smokeManifestEntry{architecture: "unknown", digest: "sha256:" + strings.Repeat("c", 64)},
	)

	if output, err := h.run("capture-index", "registry.example", "org/service", "amd64", "arm64"); err != nil {
		t.Fatalf("capture-index failed: %v\n%s", err, output)
	}
	captured, err := os.ReadFile(filepath.Join(h.runnerTemp, "digests", "index"))
	if err != nil {
		t.Fatalf("read captured index digest: %v", err)
	}
	if strings.TrimSpace(string(captured)) != indexDigest {
		t.Fatalf("captured index digest = %q, want %q", captured, indexDigest)
	}

	marker := filepath.Join(h.root, "unexpected")
	argv[3] = "$(touch " + marker + ") ; '$HOME'"
	cfg.Image.SmokeTest = argv
	encodedArgv := cfg.Image.SmokeTestArgvBase64()
	if output, err := h.run("run", "registry.example", "org/service", "amd64", encodedArgv); err != nil {
		t.Fatalf("smoke run failed: %v\n%s", err, output)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("shell syntax in argv was evaluated; marker stat error = %v", err)
	}

	calls, err := os.ReadFile(h.values["DOCKER_CALLS"])
	if err != nil {
		t.Fatalf("read Docker calls: %v", err)
	}
	callLog := string(calls)
	for _, expected := range []string{
		"imagetools inspect --raw registry.example/org/service@" + indexDigest,
		"pull --platform linux/amd64 registry.example/org/service@" + amd64Digest,
	} {
		if !strings.Contains(callLog, expected) {
			t.Errorf("Docker calls do not include %q:\n%s", expected, callLog)
		}
	}

	rawArgs, err := os.ReadFile(h.values["DOCKER_RUN_ARGS"])
	if err != nil {
		t.Fatalf("read Docker run argv: %v", err)
	}
	gotArgs := strings.Split(string(rawArgs), "\x00")
	if len(gotArgs) > 0 && gotArgs[len(gotArgs)-1] == "" {
		gotArgs = gotArgs[:len(gotArgs)-1]
	}
	wantArgs := []string{"run", "--rm", "--network", "none", "--platform", "linux/amd64", "--entrypoint", "agent-mcp", "registry.example/org/service@" + amd64Digest, "--help", "--label", argv[3], ""}
	if strings.Join(gotArgs, "\x00") != strings.Join(wantArgs, "\x00") {
		t.Errorf("docker run argv = %#v, want %#v", gotArgs, wantArgs)
	}

	h.values["DOCKER_RUN_EXIT"] = "23"
	_, err = h.run("run", "registry.example", "org/service", "amd64", encodedArgv)
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 23 {
		t.Errorf("non-zero container exit = %v, want exit code 23", err)
	}
}

func TestTypeScriptServiceSmokeScriptRejectsInvalidIndexes(t *testing.T) {
	amd64Digest := "sha256:" + strings.Repeat("a", 64)
	arm64Digest := "sha256:" + strings.Repeat("b", 64)
	otherDigest := "sha256:" + strings.Repeat("c", 64)
	for _, tc := range []struct {
		name    string
		entries []smokeManifestEntry
		amd64   string
		arm64   string
	}{
		{
			name:    "missing architecture",
			entries: []smokeManifestEntry{{architecture: "amd64", digest: amd64Digest}},
			amd64:   amd64Digest,
			arm64:   arm64Digest,
		},
		{
			name: "duplicate architecture",
			entries: []smokeManifestEntry{
				{architecture: "amd64", digest: amd64Digest},
				{architecture: "amd64", digest: otherDigest},
				{architecture: "arm64", digest: arm64Digest},
			},
			amd64: amd64Digest,
			arm64: arm64Digest,
		},
		{
			name:    "child digest mismatch",
			entries: []smokeManifestEntry{{architecture: "amd64", digest: otherDigest}, {architecture: "arm64", digest: arm64Digest}},
			amd64:   amd64Digest,
			arm64:   arm64Digest,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := typeScriptServiceImageConfig()
			cfg.Image.SmokeTest = []string{"agent-mcp", "--help"}
			h := newSmokeScriptHarness(t, cfg)
			h.writeDigest(t, "amd64", tc.amd64)
			h.writeDigest(t, "arm64", tc.arm64)
			h.writeManifest(t, tc.entries...)
			output, err := h.run("capture-index", "registry.example", "org/service", "amd64", "arm64")
			if err == nil {
				t.Fatalf("capture-index accepted invalid manifest:\n%s", output)
			}
		})
	}
}

func TestTypeScriptServiceSinglePlatformSmokeUsesPushDigest(t *testing.T) {
	cfg := typeScriptServiceImageConfig()
	cfg.Image.Platforms = []string{"aarch64-linux"}
	cfg.Image.SmokeTest = []string{"agent-mcp", "--help"}
	h := newSmokeScriptHarness(t, cfg)
	digest := "sha256:" + strings.Repeat("d", 64)
	h.writeDigest(t, "arm64", digest)
	h.values["HOST_ARCH_VALUE"] = "aarch64"
	h.values["DOCKER_ARCH_VALUE"] = "arm64"
	h.values["IMAGE_PLATFORM_VALUE"] = "linux/arm64"

	if output, err := h.run("run", "registry.example", "org/service", "arm64", cfg.Image.SmokeTestArgvBase64()); err != nil {
		t.Fatalf("single-platform smoke run failed: %v\n%s", err, output)
	}
	calls, err := os.ReadFile(h.values["DOCKER_CALLS"])
	if err != nil {
		t.Fatalf("read Docker calls: %v", err)
	}
	callLog := string(calls)
	if strings.Contains(callLog, "imagetools inspect") {
		t.Errorf("single-platform smoke unexpectedly inspected an index:\n%s", callLog)
	}
	if !strings.Contains(callLog, "pull --platform linux/arm64 registry.example/org/service@"+digest) {
		t.Errorf("single-platform smoke did not pull its push digest:\n%s", callLog)
	}
}

func TestTypeScriptServiceSmokeScriptRejectsPlatformMismatch(t *testing.T) {
	cfg := typeScriptServiceImageConfig()
	cfg.Image.SmokeTest = []string{"agent-mcp", "--help"}
	h := newSmokeScriptHarness(t, cfg)
	h.writeDigest(t, "amd64", "sha256:"+strings.Repeat("a", 64))

	h.values["HOST_ARCH_VALUE"] = "aarch64"
	output, err := h.run("run", "registry.example", "org/service", "amd64", cfg.Image.SmokeTestArgvBase64())
	if err == nil || !strings.Contains(string(output), "not running on a native host") {
		t.Fatalf("smoke accepted a non-native host: %v\n%s", err, output)
	}
	if calls, readErr := os.ReadFile(h.values["DOCKER_CALLS"]); readErr == nil && strings.Contains(string(calls), "pull ") {
		t.Errorf("smoke pulled before rejecting the non-native host:\n%s", calls)
	}

	h.values["HOST_ARCH_VALUE"] = "x86_64"
	h.values["DOCKER_ARCH_VALUE"] = "aarch64"
	output, err = h.run("run", "registry.example", "org/service", "amd64", cfg.Image.SmokeTestArgvBase64())
	if err == nil || !strings.Contains(string(output), "not running on a native host") {
		t.Fatalf("smoke accepted a non-native Docker daemon: %v\n%s", err, output)
	}
	if calls, readErr := os.ReadFile(h.values["DOCKER_CALLS"]); readErr == nil && strings.Contains(string(calls), "pull ") {
		t.Errorf("smoke pulled before rejecting the non-native Docker daemon:\n%s", calls)
	}

	h.values["DOCKER_ARCH_VALUE"] = "x86_64"
	h.values["IMAGE_PLATFORM_VALUE"] = "linux/arm64"
	output, err = h.run("run", "registry.example", "org/service", "amd64", cfg.Image.SmokeTestArgvBase64())
	if err == nil || !strings.Contains(string(output), "does not match linux/amd64") {
		t.Fatalf("smoke accepted a mismatched image platform: %v\n%s", err, output)
	}
}
