package config

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestPythonServiceSnapshots(t *testing.T) {
	for _, name := range []string{"default", "image", "image-alias-rootfs"} {
		t.Run(name, func(t *testing.T) {
			fixture, err := filepath.Abs(filepath.Join("testdata", "python-service-"+name))
			if err != nil {
				t.Fatal(err)
			}
			input, err := os.ReadFile(fixture + ".yaml") //nolint:gosec // fixed test fixture
			if err != nil {
				t.Fatal(err)
			}
			var cfg Config
			if err := yaml.Unmarshal(input, &cfg); err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			out := filepath.Join(root, "out")
			if err := os.Mkdir(out, 0o750); err != nil {
				t.Fatal(err)
			}
			if name == "default" {
				if err := os.CopyFS(out, os.DirFS(filepath.Join(filepath.Dir(fixture), "python-service-package"))); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(out)
			tpl, err := cfg.GetTemplater()
			if err != nil {
				t.Fatal(err)
			}
			if err := tpl.Render(); err != nil {
				t.Fatal(err)
			}
			terraformModuleCompareGolden(t, fixture+".golden", terraformModuleSnapshot(t, root))
		})
	}
}

func TestPythonServiceOptInChecks(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := NewPythonServiceConfig(Config{Name: "example"})
	cfg.Checks.DetectSecretsBaseline = true
	cfg.Checks.RequireMigrationTests = true
	if err := cfg.Render(); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile("justfile")
	if err != nil {
		t.Fatal(err)
	}
	justfile := string(content)
	for _, want := range []string{
		"gitleaks git --no-banner --redact --exit-code 1 --log-opts=HEAD .",
		`uv run --no-sync python -c "$scan" "$@" > "$report"`,
		`baseline.load(baseline.load_from_file(".secrets.baseline"))`,
		"--slurpfile baseline .secrets.baseline",
		"uv run --no-sync pytest -m pg -v -n 0\n",
	} {
		if !strings.Contains(justfile, want) {
			t.Errorf("opt-in checks must generate %q", want)
		}
	}
}

func TestPythonServiceVulnerabilityScan(t *testing.T) {
	cfg, err := New("testdata/python-service-ignore-vulns.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/python-service-ignore-vulns.justfile.golden")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := tpl.Render(); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile("justfile")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(content, want) {
		t.Fatalf("rendered justfile differs from golden:\ngot:\n%s\nwant:\n%s", content, want)
	}

	if _, err := exec.LookPath("just"); err != nil {
		t.Skip("vulnerability scan recipe test requires just")
	}
	bin := t.TempDir()
	writeVorpalShellTestExecutable(t, filepath.Join(bin, "date"), `#!/bin/sh
test "$*" = '-u +%Y-%m-%d' || exit 2
printf '%s\n' "$TEST_TODAY"
`)
	writeVorpalShellTestExecutable(t, filepath.Join(bin, "uv"), `#!/bin/sh
if [ "$*" = 'sync --locked' ]; then exit 0; fi
test "$1 $2 $3 $4 $5" = 'run --no-sync pip-audit --vulnerability-service pypi' || exit 2
shift 5
ignored_ids=
args="$*"
while [ "$#" -gt 0 ]; do
    test "$1" = --ignore-vuln && test "$#" -ge 2 || exit 2
    ignored_ids="$ignored_ids $2"
    shift 2
done
set -f
for finding in $TEST_FINDINGS; do
    case " $ignored_ids " in
        *" $finding "*) ;;
        *) printf 'pip-audit found %s\n' "$finding"; exit 1 ;;
    esac
done
printf 'pip-audit args: %s\n' "$args"
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	const target = "CVE-2026-137940"
	const other = "PYSEC-2026-1"
	for _, tc := range []struct {
		name, today, findings, want string
		wantFailure                 bool
	}{
		{"before expiry", "2027-01-14", target, "pip-audit args: --ignore-vuln " + target + " --ignore-vuln GHSA-2345-cfgh-jmpq", false},
		{"on last day", "2027-01-15", target, "pip-audit args: --ignore-vuln " + target + "\n", false},
		{"unrelated finding", "2027-01-15", target + " " + other, "pip-audit found " + other, true},
		{"after expiry", "2027-01-16", target, "pip-audit found " + target, true},
		{"no active exceptions", "2027-01-16", "", "pip-audit args: \n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEST_TODAY", tc.today)
			t.Setenv("TEST_FINDINGS", tc.findings)
			output, err := exec.Command("just", "vuln-scan").CombinedOutput()
			var exitErr *exec.ExitError
			if tc.wantFailure {
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
					t.Fatalf("expected finding to fail scan: %v\n%s", err, output)
				}
			} else if err != nil {
				t.Fatalf("scan should pass: %v\n%s", err, output)
			}
			if !strings.Contains(string(output), tc.want) {
				t.Errorf("expected %q in scan output:\n%s", tc.want, output)
			}
		})
	}
}

func TestPythonServiceVulnerabilityExceptionValidation(t *testing.T) {
	for _, tc := range []struct {
		name, id, until, reason, wantError string
		useMake                            bool
	}{
		{"CVE", "CVE-2026-137940", "2028-02-29", "unused feature", "", false},
		{"GHSA", "GHSA-rr9w-vmjp-9cg9", "2027-01-15", "unused feature", "", false},
		{"PYSEC", "PYSEC-2026-1", "2027-01-15", "unused feature", "", false},
		{"missing id", "", "2027-01-15", "unused feature", ".id", false},
		{"invalid id", "CVE-2026-1", "2027-01-15", "unused feature", ".id", false},
		{"missing until", "CVE-2026-137940", "", "unused feature", ".until", false},
		{"invalid date", "CVE-2026-137940", "2027-02-29", "unused feature", ".until", false},
		{"invalid date format", "CVE-2026-137940", "2027-01-5", "unused feature", ".until", false},
		{"missing reason", "CVE-2026-137940", "2027-01-15", "", ".reason", false},
		{"blank reason", "CVE-2026-137940", "2027-01-15", " \t", ".reason", false},
		{"make checks", "CVE-2026-137940", "2027-01-15", "unused feature", "checks.useMake", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewPythonServiceConfig(Config{Name: "example"})
			cfg.Checks.UseMake = tc.useMake
			cfg.Checks.IgnoreVulns = []PythonVulnerabilityException{{ID: tc.id, Until: tc.until, Reason: tc.reason}}
			err := cfg.validate()
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Errorf("want validation error mentioning %q, got %v", tc.wantError, err)
			}
		})
	}
}

func TestPythonServiceVulnerabilityExceptionYAMLDate(t *testing.T) {
	for _, tc := range []struct {
		name, until string
		valid       bool
	}{
		{"unquoted date", "2027-01-15", true},
		{"quoted date", `"2027-01-15"`, true},
		{"non-midnight timestamp", "2027-01-15T01:00:00Z", false},
		{"non-UTC midnight", "2027-01-15T00:00:00+01:00", false},
		{"invalid midnight date", "2027-02-29T00:00:00Z", false},
		{"missing date", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg Config
			if err := yaml.Unmarshal([]byte(`name: example
template: python-service
parameters:
  checks:
    ignoreVulns:
      - id: CVE-2026-137940
        reason: unused feature
        until: `+tc.until+"\n"), &cfg); err != nil {
				t.Fatal(err)
			}
			tpl, err := cfg.GetTemplater()
			if err != nil {
				t.Fatal(err)
			}
			python, ok := tpl.(PythonServiceConfig)
			if !ok {
				t.Fatalf("expected PythonServiceConfig, got %T", tpl)
			}
			err = python.validate()
			if !tc.valid {
				if err == nil || !strings.Contains(err.Error(), ".until") {
					t.Fatalf("expected invalid expiry error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := python.Checks.IgnoreVulns[0].Until; got != "2027-01-15" {
				t.Errorf("expected normalized expiry date, got %q", got)
			}
		})
	}
}

func TestPythonServiceSecretScanHonorsBaselineFilters(t *testing.T) {
	for _, tool := range []string{"detect-secrets", "git", "jq", "just", "python"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("secret-scan recipe test needs %s on PATH: %v", tool, err)
		}
	}
	if err := exec.Command("python", "-c", "import detect_secrets").Run(); err != nil {
		t.Skipf("secret-scan recipe test needs detect-secrets in the Python environment: %v", err)
	}

	rendered := t.TempDir()
	t.Chdir(rendered)
	cfg := NewPythonServiceConfig(Config{Name: "example"})
	cfg.Checks.DetectSecretsBaseline = true
	if err := cfg.Render(); err != nil {
		t.Fatal(err)
	}

	// Run the rendered recipe in a clean repo with the real detect-secrets package.
	// Stub uv environment setup and Gitleaks, which are independent of the filter.
	bin := t.TempDir()
	writeVorpalShellTestExecutable(t, filepath.Join(bin, "uv"), `#!/bin/sh
case "$1" in
    sync) exit 0 ;;
    run) test "$2" = --no-sync || exit 2; shift 2; exec "$@" ;;
esac
exit 2
`)
	writeVorpalShellTestExecutable(t, filepath.Join(bin, "gitleaks"), "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(t.TempDir())
	if output, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, output)
	}
	if err := os.MkdirAll("tests/fixtures", 0o750); err != nil {
		t.Fatal(err)
	}
	fixture := []byte("password: \"sample-local-passphrase\"\n")
	if err := os.WriteFile("tests/fixtures/sample.yaml", fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	baseline, err := exec.Command("detect-secrets", "scan", "--exclude-files", "^tests/fixtures/", "--", "tests/fixtures/sample.yaml").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".secrets.baseline", baseline, 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("git", "add", "--", ".secrets.baseline", "tests/fixtures/sample.yaml").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, output)
	}
	runScan := func() ([]byte, error) {
		return exec.Command("just", "--justfile", filepath.Join(rendered, "justfile"), "--working-directory", ".", "secret-scan").CombinedOutput() //nolint:gosec // runs the justfile rendered into the test's temp dir
	}
	if output, err := runScan(); err != nil {
		t.Fatalf("excluded fixture should pass: %v\n%s", err, output)
	}
	if err := os.WriteFile("new.yaml", fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := runScan(); err == nil || !bytes.Contains(output, []byte("1 new detect-secrets finding(s)")) {
		t.Errorf("new finding should fail the scan: %v\n%s", err, output)
	}
	if err := os.WriteFile("tests/.secrets.baseline", fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := runScan(); err == nil || !bytes.Contains(output, []byte("2 new detect-secrets finding(s)")) {
		t.Errorf("a nested baseline should also be scanned: %v\n%s", err, output)
	}
	got, err := os.ReadFile(".secrets.baseline")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, baseline) {
		t.Error("secret-scan rewrote the committed baseline")
	}

	verifiedOnly, err := exec.Command("detect-secrets", "scan", "--only-verified", "--", "new.yaml").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".secrets.baseline", verifiedOnly, 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := runScan(); err != nil {
		t.Fatalf("a baseline requiring verification should exclude unverified findings: %v\n%s", err, output)
	}
}

func TestPythonServiceValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*PythonServiceConfig)
	}{
		{"command", func(c *PythonServiceConfig) { c.Python.Command = "bad command" }},
		{"untagged-tool", func(c *PythonServiceConfig) { c.Vorpal.ExtraTools = []string{"ffmpeg"} }},
		{"invalid-tool", func(c *PythonServiceConfig) { c.Vorpal.ExtraTools = []string{"a/b/c:1"} }},
		{"required-migrations-without-postgres", func(c *PythonServiceConfig) {
			c.Checks.Postgres = false
			c.Checks.RequireMigrationTests = true
		}},
		{"module", func(c *PythonServiceConfig) { c.Python.Module = "service; echo nope" }},
		{"runtime-file", func(c *PythonServiceConfig) { c.Python.RuntimeFiles = []string{"../service.toml"} }},
		{"missing-image-repository", func(c *PythonServiceConfig) { c.Image.Repository = "" }},
		{"unpinned-rootfs", func(c *PythonServiceConfig) { c.Python.RootfsImage = "docker.io/library/postgres:18" }},
		{"check-role", func(c *PythonServiceConfig) { c.Checks.RoleARN = "publish" }},
		{"make-with-baseline", func(c *PythonServiceConfig) {
			c.Checks.UseMake = true
			c.Checks.DetectSecretsBaseline = true
		}},
		{"make-with-required-migrations", func(c *PythonServiceConfig) {
			c.Checks.UseMake = true
			c.Checks.RequireMigrationTests = true
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NewPythonServiceConfig(Config{Name: "example"})
			cfg.Image.Repository = "example/worker"
			cfg.Image.RoleARN = "arn:aws:iam::677459762413:role/publish"
			cfg.Python.RootfsImage = "docker.io/library/postgres@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328"
			tc.change(&cfg)
			if err := cfg.validate(); err == nil {
				t.Fatal("invalid configuration was accepted")
			}
		})
	}
}

func TestPythonServiceIgnoredJustfile(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := NewPythonServiceConfig(Config{Name: "editor"})
	cfg.Just.ImportLocal = true
	if err := os.WriteFile("justfile.local", []byte("transcode:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".bcignore", []byte("./justfile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Render(); err == nil || !strings.Contains(err.Error(), ".bcignore") {
		t.Fatalf("expected ignored justfile error, got %v", err)
	}
}

func TestPythonServiceLinkedJustfile(t *testing.T) {
	for name, link := range map[string]func(string, string) error{"symlink": os.Symlink, "hardlink": os.Link} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			cfg := NewPythonServiceConfig(Config{Name: "editor"})
			cfg.Just.ImportLocal = true
			const recipe = "transcode:\n    ffmpeg -version\n"
			if err := os.WriteFile("justfile.local", []byte(recipe), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := link("justfile.local", "justfile"); err != nil {
				t.Fatal(err)
			}
			if err := cfg.Render(); err == nil || !strings.Contains(err.Error(), "separate files") {
				t.Fatalf("expected linked justfile error, got %v", err)
			}
			if got, err := os.ReadFile("justfile.local"); err != nil || string(got) != recipe {
				t.Fatalf("local recipe changed: %q, %v", got, err)
			}
		})
	}
}

func TestPythonServiceMediaSnapshot(t *testing.T) {
	cfg, err := New("testdata/python-service-media.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := cfg.GetTemplater()
	if err != nil {
		t.Fatal(err)
	}
	golden, err := filepath.Abs("testdata/python-service-media.golden")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Chdir(root)
	const recipe = "transcode:\n    ffmpeg -version\n"
	if err := os.WriteFile("justfile", []byte(recipe), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := tpl.Render(); err == nil {
		t.Fatal("expected missing justfile.local to fail before overwriting recipes")
	}
	if err := os.Rename("justfile", "justfile.local"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := tpl.Render(); err != nil {
			t.Fatal(err)
		}
		terraformModuleCompareGolden(t, golden, terraformModuleSnapshot(t, root))
	}
	if _, err := exec.LookPath("just"); err != nil {
		t.Skip("recipe discovery requires just")
	}
	output, err := exec.Command("just", "--summary").CombinedOutput()
	if err != nil {
		t.Fatalf("just --summary: %v: %s", err, output)
	}
	for _, name := range []string{"check", "test", "transcode"} {
		if !slices.Contains(strings.Fields(string(output)), name) {
			t.Errorf("missing recipe %s in %s", name, output)
		}
	}
}

func TestPythonServiceMakeWithoutPostgres(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := NewPythonServiceConfig(Config{Name: "example"})
	cfg.Checks.UseMake = true
	cfg.Checks.Postgres = false
	if err := cfg.Render(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"justfile", ".github/workflows/ci.yaml"} {
		data, err := os.ReadFile(path) //nolint:gosec // fixed generated files
		if err != nil {
			t.Fatal(err)
		}
		content := string(data)
		if !strings.Contains(content, "make test\n") || strings.Contains(content, "test-migrate") ||
			strings.Contains(content, "postgres") || strings.Contains(content, "PG_TEST_DSN") {
			t.Errorf("expected regular Make tests without Postgres in %s", path)
		}
	}
}
