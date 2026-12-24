package config

import (
	"archive/zip"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func goLambdaOpenAPIModuleConfig(module, output string, generateInCI bool) GoLambdaConfig {
	cfg := NewGoLambdaConfig(Config{Name: "example", Template: GoLambdaName})
	cfg.Lambdas = []string{"api"}
	cfg.OpenAPI.Enable = true
	cfg.OpenAPI.Filename = "spec.yaml"
	cfg.OpenAPI.Output = output
	cfg.OpenAPI.PackageName = "client_example"
	cfg.OpenAPI.GenerateInCI = generateInCI
	cfg.OpenAPI.Module = module
	return cfg
}

func TestGoLambdaOpenAPIModuleWritesGoModAndCheckClient(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := goLambdaOpenAPIModuleConfig("github.com/example/svc/client/example", "client/example", false).Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	justfile := goLambdaReadFile(t, "justfile")
	_, body := goLambdaJustfileRecipe(t, justfile, "build-client")
	if want := `printf 'module %s\n\ngo %s\n' 'github.com/example/svc/client/example' '1.22' > client/example/go.mod`; !strings.Contains(strings.Join(body, "\n"), want) {
		t.Errorf("build-client does not write the module go.mod:\n%s", strings.Join(body, "\n"))
	}
	if !strings.Contains(justfile, "\ncheck-client: build-client\n") {
		t.Errorf("justfile has no check-client recipe depending on build-client")
	}
	wf := goLambdaReadFile(t, goLambdaWorkflowPath)
	_, check, ok := strings.Cut(wf, "  check:")
	check, _, found := strings.Cut(check, "generate-token")
	if !ok || !found {
		t.Fatalf("workflow has no check job with a token step:\n%s", wf)
	}
	if !strings.Contains(check, "just check-client") {
		t.Errorf("check job does not run check-client before the token:\n%s", check)
	}
}

func goLambdaRunPinnedRequirementsRecipe(t *testing.T, dependencyGoVersion string) ([]byte, error) {
	t.Helper()
	t.Chdir(t.TempDir())
	const output = "client/example"
	cfg := goLambdaOpenAPIModuleConfig("github.com/example/svc/"+output, output, false)
	cfg.OpenAPI.Requires = []OpenAPIRequirement{{Module: "example.com/validator", Version: "v1.2.3"}}
	if err := cfg.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}

	proxy := t.TempDir()
	proxyDir := filepath.Join(proxy, "example.com", "validator", "@v")
	if err := os.MkdirAll(proxyDir, 0o750); err != nil {
		t.Fatal(err)
	}
	mod := "module example.com/validator\n\ngo " + dependencyGoVersion + "\n"
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	for _, file := range []struct{ name, body string }{
		{"go.mod", mod},
		{"validator.go", "package validator\n"},
	} {
		w, err := z.Create("example.com/validator@v1.2.3/" + file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(file.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string][]byte{
		"v1.2.3.mod":  []byte(mod),
		"v1.2.3.info": []byte(`{"Version":"v1.2.3"}`),
		"v1.2.3.zip":  archive.Bytes(),
	} {
		if err := os.WriteFile(filepath.Join(proxyDir, name), contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	generator := "#!/bin/sh\nmkdir -p " + output + "\nprintf '%s\\n' 'package client_example' 'import _ \"example.com/validator\"' > " + output + "/client.go\n"
	if err := os.WriteFile(filepath.Join(bin, "openapi-generator-cli"), []byte(generator), 0o700); err != nil { //nolint:gosec // the stub must be executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("GOFLAGS", "-modcacherw")
	t.Setenv("GOPROXY", "file://"+proxy)
	t.Setenv("GONOPROXY", "none")
	t.Setenv("GOSUMDB", "off")
	t.Setenv("GOWORK", filepath.Join(t.TempDir(), "unused.work"))
	_, body := goLambdaJustfileRecipe(t, goLambdaReadFile(t, "justfile"), "build-client")
	cmd := exec.Command("bash", "-c", strings.Join(body, "\n")) //nolint:gosec // runs the recipe the test itself rendered
	return cmd.CombinedOutput()
}

func TestGoLambdaOpenAPIModulePinnedRequirements(t *testing.T) {
	if out, err := goLambdaRunPinnedRequirementsRecipe(t, "1.22"); err != nil {
		t.Fatalf("build-client recipe failed: %v\n%s", err, out)
	}
	if got := goLambdaReadFile(t, "client/example/go.mod"); !strings.Contains(got, "require example.com/validator v1.2.3\n") ||
		!strings.Contains(got, "go 1.22\n") {
		t.Errorf("go.mod does not contain the configured requirement and Go version:\n%s", got)
	}
	if got := goLambdaReadFile(t, "client/example/go.sum"); !strings.Contains(got, "example.com/validator v1.2.3 h1:") ||
		!strings.Contains(got, "example.com/validator v1.2.3/go.mod h1:") {
		t.Errorf("go.sum does not contain both dependency checksums:\n%s", got)
	}
}

func TestGoLambdaOpenAPIModuleRejectsDependencyRequiringNewerGo(t *testing.T) {
	out, err := goLambdaRunPinnedRequirementsRecipe(t, "1.23")
	if err == nil || !strings.Contains(string(out), "requires go@1.23, but 1.22 is requested") {
		t.Fatalf("build-client should reject a dependency requiring newer Go: %v\n%s", err, out)
	}
}

func TestGoLambdaOpenAPIModuleInvalidRequirements(t *testing.T) {
	pin := OpenAPIRequirement{"example.com/validator", "v1.2.3"}
	for _, tc := range []struct {
		name, module string
		enabled      bool
		pins         []OpenAPIRequirement
	}{
		{"disabled", "", false, []OpenAPIRequirement{pin}},
		{"missing module", "", true, []OpenAPIRequirement{pin}},
		{"duplicate", "github.com/example/svc/client/example", true, []OpenAPIRequirement{pin, pin}},
		{"version query", "github.com/example/svc/client/example", true, []OpenAPIRequirement{{pin.Module, "latest"}}},
		{"leading zero", "github.com/example/svc/client/example", true, []OpenAPIRequirement{{pin.Module, "v1.02.3"}}},
		{"shorthand version", "github.com/example/svc/client/example", true, []OpenAPIRequirement{{pin.Module, "v1.2"}}},
		{"build metadata", "github.com/example/svc/client/example", true, []OpenAPIRequirement{{pin.Module, "v1.2.3+build"}}},
		{"major version mismatch", "github.com/example/svc/client/example", true, []OpenAPIRequirement{{pin.Module + "/v2", pin.Version}}},
		{"shell quote", "github.com/example/svc/client/example", true, []OpenAPIRequirement{{pin.Module + "'", pin.Version}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			cfg := goLambdaOpenAPIModuleConfig(tc.module, "client/example", false)
			cfg.OpenAPI.Enable = tc.enabled
			cfg.OpenAPI.Requires = tc.pins
			if err := cfg.Render(); err == nil || !strings.Contains(err.Error(), "openapi.requires") {
				t.Fatalf("Render: got %v, want an openapi.requires error", err)
			}
		})
	}
}

func TestGoLambdaOpenAPIModuleRejected(t *testing.T) {
	for name, cfg := range map[string]GoLambdaConfig{
		"generateInCI":    goLambdaOpenAPIModuleConfig("github.com/example/svc/client/example", "client/example", true),
		"internal output": goLambdaOpenAPIModuleConfig("github.com/example/svc/internal/client", "internal/client", false),
		"path mismatch":   goLambdaOpenAPIModuleConfig("github.com/example/svc/other", "client/example", false),
		"shell quote":     goLambdaOpenAPIModuleConfig("github.com/x'/client/example", "client/example", false),
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := cfg.Render(); err == nil {
				t.Fatal("Render succeeded, want an error")
			}
		})
	}
}

func TestGoLambdaOpenAPIModuleRequiresEnable(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := goLambdaOpenAPIModuleConfig("github.com/example/svc/client/example", "client/example", false)
	cfg.OpenAPI.Enable = false
	if err := cfg.Render(); err == nil {
		t.Fatal("Render succeeded with module set and enable false")
	}
}

func TestGoLambdaOpenAPIModuleCheckClientWithoutPrivateModules(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := goLambdaOpenAPIModuleConfig("github.com/example/svc/client/example", "client/example", false)
	cfg.PrivateModules = ""
	if err := cfg.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	wf := goLambdaReadFile(t, goLambdaWorkflowPath)
	_, check, ok := strings.Cut(wf, "  check:")
	if !ok {
		t.Fatalf("workflow has no check job:\n%s", wf)
	}
	if i, j := strings.Index(check, "just check-client"), strings.Index(check, "run: just check\n"); i < 0 || j < 0 || i > j {
		t.Errorf("check job does not run check-client before just check:\n%s", check[:min(len(check), 600)])
	}
}
