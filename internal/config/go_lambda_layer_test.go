package config

import (
	"archive/zip"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func goLambdaLayerExampleConfig(t *testing.T) GoLambdaConfig {
	t.Helper()

	example, err := filepath.Abs(filepath.Join("..", "..", "examples", "go-lambda-extension-layer", "build-configs.yaml"))
	if err != nil {
		t.Fatalf("resolve example path: %v", err)
	}
	data, err := os.ReadFile(example) //nolint:gosec // reads the checked-in example fixture
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("parse example: %v", err)
	}
	templater, err := cfg.GetTemplater()
	if err != nil {
		t.Fatalf("GetTemplater: %v", err)
	}
	lambda, ok := templater.(GoLambdaConfig)
	if !ok {
		t.Fatalf("templater is %T, want GoLambdaConfig", templater)
	}
	return lambda
}

func TestGoLambdaLayerExampleUsesApprovedConfig(t *testing.T) {
	cfg := goLambdaLayerExampleConfig(t)
	if cfg.Visibility != VisibilityPrivate {
		t.Errorf("visibility = %q, want %q", cfg.Visibility, VisibilityPrivate)
	}
	if len(cfg.Lambdas) != 0 {
		t.Fatalf("lambdas = %q, want an explicit empty list", cfg.Lambdas)
	}
	if cfg.Layer == nil {
		t.Fatal("layer is nil")
	}
	if got, want := cfg.Layer.Name, "altf4llc-lambda-loki-telemetry-api"; got != want {
		t.Errorf("layer.name = %q, want %q", got, want)
	}
	if got, want := cfg.Layer.Source, "."; got != want {
		t.Errorf("layer.source = %q, want %q", got, want)
	}
	if got, want := cfg.Layer.Target, "extensions/loki-lambda-layer"; got != want {
		t.Errorf("layer.target = %q, want %q", got, want)
	}
	if got, want := cfg.Layer.ZipPath, "dist/extension.zip"; got != want {
		t.Errorf("layer.zipPath = %q, want %q", got, want)
	}
	if !slices.Equal(cfg.Layer.CompatibleRuntimes, []string{"provided.al2023"}) {
		t.Errorf("layer.compatibleRuntimes = %q", cfg.Layer.CompatibleRuntimes)
	}
	if !slices.Equal(cfg.Layer.CompatibleArchitectures, []string{"x86_64"}) {
		t.Errorf("layer.compatibleArchitectures = %q", cfg.Layer.CompatibleArchitectures)
	}
	if got, want := cfg.Layer.Publish.Region, "us-west-2"; got != want {
		t.Errorf("layer.publish.region = %q, want %q", got, want)
	}
	if got, want := cfg.Layer.Publish.RoleARN, "arn:aws:iam::677459762413:role/altf4llc-gha-loki-lambda-layer"; got != want {
		t.Errorf("layer.publish.roleArn = %q, want %q", got, want)
	}
}

func TestGoLambdaLayerConfigRoundTrip(t *testing.T) {
	cfg := goLambdaLayerExampleConfig(t)
	encoded, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal layer config: %v", err)
	}
	var roundTripped GoLambdaConfig
	if err := yaml.Unmarshal(encoded, &roundTripped); err != nil {
		t.Fatalf("unmarshal layer config: %v", err)
	}
	if !reflect.DeepEqual(roundTripped.Layer, cfg.Layer) {
		t.Fatalf("round-tripped layer = %#v, want %#v", roundTripped.Layer, cfg.Layer)
	}
}

func TestGoLambdaLayerSnapshotAndIdempotence(t *testing.T) {
	cfg := goLambdaLayerExampleConfig(t)
	golden, err := filepath.Abs(filepath.Join("testdata", "go-lambda-extension-layer.golden"))
	if err != nil {
		t.Fatalf("resolve golden path: %v", err)
	}

	root := t.TempDir()
	out := filepath.Join(root, "out")
	if err := os.Mkdir(out, 0o750); err != nil {
		t.Fatalf("create render dir: %v", err)
	}
	t.Chdir(out)
	if err := cfg.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if _, err := os.Stat(filepath.Join("cmd", "loki-lambda-layer", "main.go")); err == nil {
		t.Fatal("layer-only config scaffolded a phantom Lambda entrypoint")
	} else if !os.IsNotExist(err) {
		t.Fatalf("stat phantom Lambda entrypoint: %v", err)
	}
	first := append(bytes.TrimRight(terraformModuleSnapshot(t, root), "\n"), '\n')
	if err := cfg.Render(); err != nil {
		t.Fatalf("second Render: %v", err)
	}
	second := append(bytes.TrimRight(terraformModuleSnapshot(t, root), "\n"), '\n')
	if !bytes.Equal(first, second) {
		t.Fatal("rendering the layer example twice changed its generated files")
	}
	terraformModuleCompareGolden(t, golden, first)
}

func TestGoLambdaLayerValidation(t *testing.T) {
	tests := []struct {
		name   string
		want   string
		mutate func(*GoLambdaConfig)
	}{
		{
			name: "source traversal",
			want: "layer.source",
			mutate: func(c *GoLambdaConfig) {
				c.Layer.Source = "../cmd"
			},
		},
		{
			name: "target traversal",
			want: "layer.target",
			mutate: func(c *GoLambdaConfig) {
				c.Layer.Target = "extensions/../bootstrap"
			},
		},
		{
			name: "target dot segment",
			want: "layer.target",
			mutate: func(c *GoLambdaConfig) {
				c.Layer.Target = "extensions/./bootstrap"
			},
		},
		{
			name: "nested extension target",
			want: "layer.target",
			mutate: func(c *GoLambdaConfig) {
				c.Layer.Target = "extensions/bin/bootstrap"
			},
		},
		{
			name: "invalid executable name",
			want: "layer.target",
			mutate: func(c *GoLambdaConfig) {
				c.Layer.Target = "extensions/invalid.name"
			},
		},
		{
			name: "zip path outside dist",
			want: "layer.zipPath",
			mutate: func(c *GoLambdaConfig) {
				c.Layer.ZipPath = "../extension.zip"
			},
		},
		{
			name: "hidden zip file",
			want: "hidden",
			mutate: func(c *GoLambdaConfig) {
				c.Layer.ZipPath = "dist/.extension.zip"
			},
		},
		{
			name: "hidden zip directory",
			want: "hidden",
			mutate: func(c *GoLambdaConfig) {
				c.Layer.ZipPath = "dist/.release/extension.zip"
			},
		},
		{
			name: "lambda build name collision",
			want: "conflicts",
			mutate: func(c *GoLambdaConfig) {
				c.Lambdas = []string{"loki-lambda-layer"}
			},
		},
		{
			name: "service build name collision",
			want: "conflicts",
			mutate: func(c *GoLambdaConfig) {
				c.Services = []string{"loki-lambda-layer"}
			},
		},
		{
			name: "artifact build name collision",
			want: "conflicts",
			mutate: func(c *GoLambdaConfig) {
				c.Artifacts = []string{"loki-lambda-layer"}
			},
		},
		{
			name: "development artifact build name collision",
			want: "development artifact",
			mutate: func(c *GoLambdaConfig) {
				c.Layer.Target = "extensions/" + c.Name + "-dev"
			},
		},
		{
			name: "function ZIP path collision",
			want: "conflicts with the function ZIP",
			mutate: func(c *GoLambdaConfig) {
				c.Lambdas = []string{"api"}
				c.Layer.ZipPath = "dist/api/lambda.zip"
			},
		},
		{
			name: "architecture metadata mismatch",
			want: "compatibleArchitectures",
			mutate: func(c *GoLambdaConfig) {
				c.Layer.CompatibleArchitectures = []string{"arm64"}
			},
		},
		{
			name: "AWS CLI excluded",
			want: "requires awscli2",
			mutate: func(c *GoLambdaConfig) {
				c.Vorpal.ExcludeTools = []string{"awscli2"}
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := goLambdaLayerExampleConfig(t)
			tc.mutate(&cfg)
			t.Chdir(t.TempDir())
			err := cfg.Render()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Render error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestGoLambdaLayerBuildTargetsLinuxAMD64(t *testing.T) {
	cfg := goLambdaLayerExampleConfig(t)
	t.Chdir(t.TempDir())
	if err := cfg.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	source := goLambdaReadFile(t, "cmd/vorpal/main.go")
	for _, want := range []string{
		`language.NewGo(layerBuildName, []string{"x86_64-linux"})`,
		`WithBuildDirectory(".")`,
		`WithBuildPath(".")`,
		`WithBuildFlags("-ldflags='-s -w' -tags='lambda.norpc'")`,
		`WithSource(source(layerBuildName))`,
		`const cgoDisabled = "CGO_ENABLED=0"`,
	} {
		if !strings.Contains(source, want) {
			t.Errorf("generated Vorpal program is missing %q:\n%s", want, source)
		}
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "cmd/vorpal/main.go", source, parser.AllErrors); err != nil {
		t.Fatalf("parse generated Vorpal program: %v", err)
	}
}

func TestGoLambdaLayerRegistrationIsScopedToRequestedArtifact(t *testing.T) {
	for _, tc := range []struct {
		name      string
		extension string
	}{{name: "direct"}, {name: "vorpal extension", extension: "github.com/example/go-lambda-extension"}} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := goLambdaLayerExampleConfig(t)
			cfg.Vorpal.Extension = tc.extension
			t.Chdir(t.TempDir())
			if err := cfg.Render(); err != nil {
				t.Fatalf("Render: %v", err)
			}
			source := goLambdaReadFile(t, "cmd/vorpal/main.go")
			if !strings.Contains(source, `NewGoDevelopmentEnvironment("loki-lambda-layer-dev", config.SYSTEMS)`) {
				t.Fatalf("generated development environment does not include all Vorpal systems:\n%s", source)
			}
			file, err := parser.ParseFile(token.NewFileSet(), "cmd/vorpal/main.go", source, parser.AllErrors)
			if err != nil {
				t.Fatalf("parse generated Vorpal program: %v", err)
			}
			var layerGates []*ast.IfStmt
			var layerBuilds []*ast.CallExpr
			var targetGuards []*ast.IfStmt
			ast.Inspect(file, func(node ast.Node) bool {
				switch node := node.(type) {
				case *ast.IfStmt:
					if isLayerArtifactGate(node.Cond) {
						layerGates = append(layerGates, node)
					}
					if isLayerTargetGuard(node.Cond) {
						targetGuards = append(targetGuards, node)
					}
				case *ast.CallExpr:
					if isLayerGoBuildCall(node) {
						layerBuilds = append(layerBuilds, node)
					}
				}
				return node != nil
			})
			if len(layerGates) != 1 || len(layerBuilds) == 0 {
				t.Fatalf("layer SDK registrations = %d, artifact gates = %d; want registrations under one gate", len(layerBuilds), len(layerGates))
			}
			for _, build := range layerBuilds {
				if build.Pos() < layerGates[0].Body.Pos() || build.End() > layerGates[0].Body.End() {
					t.Errorf("layer SDK registration is outside the requested-artifact gate")
				}
			}
			if len(targetGuards) != 1 || targetGuards[0].Pos() < layerGates[0].Body.Pos() || targetGuards[0].End() > layerGates[0].Body.End() {
				t.Errorf("layer target guard count = %d; want one guard inside the requested-artifact gate", len(targetGuards))
			}
		})
	}
}

func isLayerGoBuildCall(node ast.Node) bool {
	call, ok := node.(*ast.CallExpr)
	if !ok {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "NewGo" || len(call.Args) == 0 {
		return false
	}
	name, ok := call.Args[0].(*ast.Ident)
	return ok && name.Name == "layerBuildName"
}

func isLayerArtifactGate(condition ast.Expr) bool {
	binary, ok := condition.(*ast.BinaryExpr)
	if !ok || binary.Op != token.EQL {
		return false
	}
	call, ok := binary.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "GetArtifactName" {
		return false
	}
	context, ok := selector.X.(*ast.Ident)
	if !ok || context.Name != "ctx" {
		return false
	}
	layerName, ok := binary.Y.(*ast.Ident)
	return ok && layerName.Name == "layerBuildName"
}

func isLayerTargetGuard(condition ast.Expr) bool {
	binary, ok := condition.(*ast.BinaryExpr)
	if !ok || binary.Op != token.NEQ {
		return false
	}
	call, ok := binary.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "GetTargetStr" {
		return false
	}
	context, ok := selector.X.(*ast.Ident)
	if !ok || context.Name != "ctx" {
		return false
	}
	target, ok := binary.Y.(*ast.BasicLit)
	return ok && target.Kind == token.STRING && target.Value == `"x86_64-linux"`
}

func TestGoLambdaLayerRendersNonDefaultSourceAndPaths(t *testing.T) {
	cfg := goLambdaLayerExampleConfig(t)
	cfg.Layer.Source = "internal/layer"
	cfg.Layer.Target = "extensions/custom-layer"
	cfg.Layer.ZipPath = "dist/release/custom-layer.zip"
	t.Chdir(t.TempDir())
	if err := cfg.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	vorpal := goLambdaReadFile(t, "cmd/vorpal/main.go")
	if !strings.Contains(vorpal, `WithBuildDirectory("internal/layer")`) {
		t.Errorf("generated Vorpal build does not use the configured source package:\n%s", vorpal)
	}
	justfile := goLambdaReadFile(t, "justfile")
	for _, want := range []string{
		"vorpal build --system x86_64-linux --path 'custom-layer'",
		`dist/layer-package/extensions/custom-layer`,
		`dist/release/.layer-package.XXXXXX`,
		`dist/release/custom-layer.zip`,
	} {
		if !strings.Contains(justfile, want) {
			t.Errorf("generated package recipe is missing %q:\n%s", want, justfile)
		}
	}
}

func TestGoLambdaLayerPackageZipsExecutableAtTarget(t *testing.T) {
	for _, tool := range []string{"bash", "zip"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("layer package recipe needs %s on PATH: %v", tool, err)
		}
	}
	cfg := goLambdaLayerExampleConfig(t)
	cfg.Layer.Source = "internal/layer"
	cfg.Layer.Target = "extensions/custom-layer"
	cfg.Layer.ZipPath = "dist/release/custom-layer.zip"
	t.Chdir(t.TempDir())
	if err := cfg.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	justfile := goLambdaReadFile(t, "justfile")
	header, body := goLambdaJustfileRecipe(t, justfile, "package-layer")
	if header != "package-layer:" {
		t.Fatalf("package-layer header = %q", header)
	}

	stubRoot := t.TempDir()
	artifact := filepath.Join(stubRoot, "artifact")
	if err := os.MkdirAll(filepath.Join(artifact, "bin"), 0o750); err != nil {
		t.Fatal(err)
	}
	binary := "initial extension layer binary"
	binaryPath := filepath.Join(artifact, "bin", cfg.Layer.BuildName())
	if err := os.WriteFile(binaryPath, []byte(binary), 0o555); err != nil { //nolint:gosec // stands in for a read-only store binary
		t.Fatal(err)
	}
	stubBin := filepath.Join(stubRoot, "bin")
	if err := os.Mkdir(stubBin, 0o750); err != nil {
		t.Fatal(err)
	}
	stub := fmt.Sprintf("#!/bin/sh\n[ \"$*\" = \"build --system x86_64-linux --path %s\" ] || { echo \"unexpected vorpal $*\" >&2; exit 1; }\nprintf '%%s\\n' %s\n", cfg.Layer.BuildName(), shellQuoteGoLambdaTest(artifact))
	if err := os.WriteFile(filepath.Join(stubBin, "vorpal"), []byte(stub), 0o755); err != nil { //nolint:gosec // the stub must be executable
		t.Fatal(err)
	}

	runRecipe := func() {
		t.Helper()
		cmd := exec.Command("bash", "-c", strings.Join(body, "\n")) //nolint:gosec // runs the recipe rendered by this test
		cmd.Env = append(os.Environ(), "PATH="+stubBin+string(os.PathListSeparator)+os.Getenv("PATH"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("package-layer recipe failed: %v\n%s", err, out)
		}
	}
	runRecipe()

	staged := filepath.Join("dist", "layer-package", filepath.FromSlash(cfg.Layer.Target))
	info, err := os.Stat(staged)
	if err != nil {
		t.Fatalf("stat staged extension: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Errorf("staged extension mode = %#o, want executable", info.Mode().Perm())
	}

	archive, err := zip.OpenReader(cfg.Layer.ZipPath)
	if err != nil {
		t.Fatalf("open layer ZIP: %v", err)
	}
	if len(archive.File) != 1 || archive.File[0].Name != cfg.Layer.Target {
		var names []string
		for _, file := range archive.File {
			names = append(names, file.Name)
		}
		t.Fatalf("layer ZIP entries = %q, want [%q]", names, cfg.Layer.Target)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}

	stalePath := filepath.Join("dist", "layer-package", "extensions", "stale-extension")
	if err := os.WriteFile(stalePath, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	staleZip := exec.Command("zip", "-q", filepath.Join("..", "release", "custom-layer.zip"), filepath.Join("extensions", "stale-extension")) //nolint:gosec // creates a stale test archive entry
	staleZip.Dir = filepath.Join("dist", "layer-package")
	if out, err := staleZip.CombinedOutput(); err != nil {
		t.Fatalf("add stale ZIP entry: %v\n%s", err, out)
	}
	archive, err = zip.OpenReader(cfg.Layer.ZipPath)
	if err != nil {
		t.Fatalf("open ZIP with stale entry: %v", err)
	}
	if len(archive.File) != 2 {
		_ = archive.Close()
		t.Fatalf("entries before repackage = %d, want old target and stale entry", len(archive.File))
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}

	binary = "updated extension layer binary"
	if err := os.Chmod(binaryPath, 0o755); err != nil { //nolint:gosec // the fake artifact must be executable
		t.Fatal(err)
	}
	if err := os.WriteFile(binaryPath, []byte(binary), 0o555); err != nil { //nolint:gosec // fake artifact is executable
		t.Fatal(err)
	}
	runRecipe()

	archive, err = zip.OpenReader(cfg.Layer.ZipPath)
	if err != nil {
		t.Fatalf("open repackaged layer ZIP: %v", err)
	}
	defer func() { _ = archive.Close() }()
	if len(archive.File) != 1 || archive.File[0].Name != cfg.Layer.Target {
		var names []string
		for _, file := range archive.File {
			names = append(names, file.Name)
		}
		t.Fatalf("repackaged layer ZIP entries = %q, want only %q", names, cfg.Layer.Target)
	}
	if mode := archive.File[0].Mode().Perm(); mode&0o111 == 0 {
		t.Errorf("zipped extension mode = %#o, want executable", mode)
	}
	reader, err := archive.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if string(content) != binary {
		t.Errorf("zipped extension = %q, want %q", content, binary)
	}
}

func TestGoLambdaLayerPackageRejectsLibraryArchive(t *testing.T) {
	for _, tool := range []string{"bash", "go", "zip"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("layer package recipe needs %s on PATH: %v", tool, err)
		}
	}
	cfg := goLambdaLayerExampleConfig(t)
	cfg.Layer.Source = "internal/layer"
	cfg.Layer.Target = "extensions/custom-layer"
	cfg.Layer.ZipPath = "dist/release/custom-layer.zip"
	t.Chdir(t.TempDir())
	if err := cfg.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	_, body := goLambdaJustfileRecipe(t, goLambdaReadFile(t, "justfile"), "package-layer")

	fixtureRoot := t.TempDir()
	moduleRoot := filepath.Join(fixtureRoot, "module")
	artifact := filepath.Join(fixtureRoot, "artifact")
	if err := os.MkdirAll(moduleRoot, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(artifact, "bin"), 0o750); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"go.mod":     "module example.com/library\n\ngo 1.27\n",
		"library.go": "package library\n\nfunc Value() int { return 1 }\n",
	} {
		if err := os.WriteFile(filepath.Join(moduleRoot, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	binaryPath := filepath.Join(artifact, "bin", cfg.Layer.BuildName())
	build := exec.Command("go", "build", "-o", binaryPath, ".") //nolint:gosec // builds a test fixture in a temporary module
	build.Dir = moduleRoot
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build library package archive: %v\n%s", err, out)
	}
	info, err := os.Stat(binaryPath)
	if err != nil {
		t.Fatalf("stat Go package archive: %v", err)
	}
	if info.Mode().Perm()&0o111 != 0 {
		t.Fatalf("Go package archive mode = %#o, want non-executable", info.Mode().Perm())
	}

	stubBin := filepath.Join(fixtureRoot, "bin")
	if err := os.Mkdir(stubBin, 0o750); err != nil {
		t.Fatal(err)
	}
	stub := fmt.Sprintf("#!/bin/sh\n[ \"$*\" = \"build --system x86_64-linux --path %s\" ] || { echo \"unexpected vorpal $*\" >&2; exit 1; }\nprintf '%%s\\n' %s\n", cfg.Layer.BuildName(), shellQuoteGoLambdaTest(artifact))
	if err := os.WriteFile(filepath.Join(stubBin, "vorpal"), []byte(stub), 0o755); err != nil { //nolint:gosec // the stub must be executable
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", strings.Join(body, "\n")) //nolint:gosec // runs the recipe rendered by this test
	cmd.Env = append(os.Environ(), "PATH="+stubBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("package-layer accepted a Go library archive as an extension:\n%s", out)
	}
	if _, err := os.Stat(cfg.Layer.ZipPath); err == nil || !os.IsNotExist(err) {
		t.Fatalf("layer ZIP exists after rejecting the Go library archive, stat error = %v", err)
	}
}

func TestGoLambdaLayerWorkflowBuildsOnPRAndPublishesOnlyOnMainPush(t *testing.T) {
	cfg := goLambdaLayerExampleConfig(t)
	cfg.Layer.Source = "internal/layer"
	cfg.Layer.Target = "extensions/custom-layer"
	cfg.Layer.ZipPath = "dist/release/custom-layer.zip"
	t.Chdir(t.TempDir())
	if err := cfg.Render(); err != nil {
		t.Fatalf("Render: %v", err)
	}
	content := goLambdaReadFile(t, ".github/workflows/ci.yaml")
	type workflowStep struct {
		Run   string         `yaml:"run"`
		Shell string         `yaml:"shell"`
		Uses  string         `yaml:"uses"`
		With  map[string]any `yaml:"with"`
	}
	type workflowJob struct {
		If          string            `yaml:"if"`
		Permissions map[string]string `yaml:"permissions"`
		Needs       []string          `yaml:"needs"`
		Steps       []workflowStep    `yaml:"steps"`
	}
	var workflow struct {
		On   map[string]any         `yaml:"on"`
		Jobs map[string]workflowJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(content), &workflow); err != nil {
		t.Fatalf("parse generated workflow YAML: %v\n%s", err, content)
	}
	if _, ok := workflow.On["pull_request"]; !ok {
		t.Fatal("generated workflow does not trigger on pull requests")
	}
	if _, ok := workflow.On["push"]; !ok {
		t.Fatal("generated workflow does not trigger on pushes")
	}
	build, ok := workflow.Jobs["build"]
	if !ok {
		t.Fatal("generated workflow has no build job")
	}
	packageStep := false
	uploadStep := false
	for _, step := range build.Steps {
		if step.Run == "just package-layer" && step.Shell == "bash .github/vorpal-shell.sh {0}" {
			packageStep = true
		}
		if step.Uses == "actions/upload-artifact@v7" && step.With["name"] == "lambda-dist" && step.With["path"] == cfg.Layer.ZipPath {
			uploadStep = true
		}
	}
	if !packageStep {
		t.Error("build job does not run package-layer in the Vorpal shell")
	}
	if !uploadStep {
		t.Error("build job does not upload the configured layer ZIP as lambda-dist")
	}

	publish, ok := workflow.Jobs["publish-layer"]
	if !ok {
		t.Fatal("generated workflow has no publish-layer job")
	}
	if !strings.Contains(publish.If, "github.event_name == 'push'") || !strings.Contains(publish.If, "github.ref == 'refs/heads/main'") {
		t.Errorf("publish-layer condition is not main-push-only: %s", publish.If)
	}
	if publish.Permissions["id-token"] != "write" || publish.Permissions["contents"] != "read" {
		t.Errorf("publish-layer permissions = %#v", publish.Permissions)
	}
	if !slices.Equal(publish.Needs, []string{"build"}) {
		t.Errorf("publish-layer needs = %q, want [build]", publish.Needs)
	}
	downloadStep := false
	publishStep := false
	credentialsStep := false
	for _, step := range publish.Steps {
		if step.Uses == "actions/download-artifact@v8" && step.With["name"] == "lambda-dist" && step.With["path"] == cfg.Layer.ZipDirectory() {
			downloadStep = true
		}
		if step.Uses == "aws-actions/configure-aws-credentials@v6" &&
			step.With["aws-region"] == cfg.Layer.Publish.Region &&
			step.With["role-to-assume"] == cfg.Layer.Publish.RoleARN {
			credentialsStep = true
		}
		if strings.Contains(step.Run, "aws lambda publish-layer-version") &&
			strings.Contains(step.Run, "--layer-name \""+cfg.Layer.Name+"\"") &&
			strings.Contains(step.Run, "--zip-file \"fileb://"+cfg.Layer.ZipPath+"\"") &&
			strings.Contains(step.Run, "--compatible-runtimes provided.al2023") &&
			strings.Contains(step.Run, "--compatible-architectures x86_64") &&
			strings.Contains(step.Run, "--region \""+cfg.Layer.Publish.Region+"\"") {
			publishStep = true
		}
	}
	if !downloadStep {
		t.Error("publish-layer job does not download lambda-dist to the configured ZIP directory")
	}
	if !credentialsStep {
		t.Error("publish-layer job does not assume the configured role in the configured region")
	}
	if !publishStep {
		t.Error("publish-layer job does not publish the configured layer metadata")
	}
}

func shellQuoteGoLambdaTest(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func TestGoLambdaLayerIncludesSupportExplicitPackageFiles(t *testing.T) {
	cfg := goLambdaLayerExampleConfig(t)
	if err := cfg.Layer.validateIncludes([]string{"go.mod", "go.sum", "main.go", "helper.go"}); err != nil {
		t.Fatalf("root package files were rejected: %v", err)
	}

	cfg.Layer.Source = "internal/layer"
	if err := cfg.Layer.validateIncludes([]string{"go.mod", "go.sum", "internal/layer/main.go", "internal/layer/helper.go"}); err != nil {
		t.Fatalf("explicit source-package files were rejected: %v", err)
	}
}

func TestGoLambdaLayerIncludesTreatDoubleStarLiterally(t *testing.T) {
	cfg := goLambdaLayerExampleConfig(t)
	cfg.Layer.Source = "internal/layer"
	for _, include := range []string{"**", "internal/layer/**"} {
		if goLambdaLayerPathIncluded([]string{include}, "internal/layer/main.go") || goLambdaLayerPathIncluded([]string{include}, "go.mod") {
			t.Fatalf("literal include %q unexpectedly matched a Go file", include)
		}
		if err := cfg.Layer.validateIncludes([]string{include, "go.mod", "go.sum"}); err != nil {
			t.Fatalf("source completeness cannot be inferred from literal include %q: %v", include, err)
		}
	}
}

func TestGoLambdaLayerIncludesUseLiteralSubstrings(t *testing.T) {
	cfg := goLambdaLayerExampleConfig(t)
	cfg.Layer.Source = "internal/layer"
	if err := cfg.Layer.validateIncludes([]string{"layer", "go"}); err != nil {
		t.Fatalf("Vorpal includes literal substrings of file paths: %v", err)
	}
	if err := cfg.Layer.validateIncludes([]string{"internal/layer", "./go.mod", "go.sum"}); err == nil || !strings.Contains(err.Error(), "go.mod") {
		t.Fatalf("validateIncludes error = %v, want an error for unmatched literal ./go.mod", err)
	}
}

func TestGoLambdaLayerIncludesAcceptSourceFilenameSubstrings(t *testing.T) {
	cfg := goLambdaLayerExampleConfig(t)
	cfg.Layer.Source = "internal/layer"
	for _, includes := range [][]string{
		{"go"},
		{".go", "go.mod", "go.sum"},
	} {
		if err := cfg.Layer.validateIncludes(includes); err != nil {
			t.Errorf("source files selected by %q were rejected: %v", includes, err)
		}
	}
	if err := cfg.Layer.validateIncludes([]string{"cmd", "go.mod", "go.sum"}); err != nil {
		t.Fatalf("source coverage cannot be inferred without package files: %v", err)
	}
}
