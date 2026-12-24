package config

import (
	"os"
	"strings"
	"testing"
)

const testSDKLock = `lockfile = 1

[[sources]]
name = "curl-cacert"
path = "https://sdk.vorpal.build/source/cacert-1.pem"
includes = []
excludes = []
digest = "aaaa"
platform = "x86_64-linux"
`

const testUnrelatedLock = `
[[sources]]
name = "zlib"
path = "https://sdk.vorpal.build/source/zlib-1.3.1.tar.gz"
includes = []
excludes = []
digest = "bbbb"
platform = "x86_64-linux"
`

const testStalePins = `
[[sources]]
name = "python-cacert"
path = "https://sdk.vorpal.build/source/cacert-1.pem"
includes = []
excludes = []
digest = "aaaa"
platform = "aarch64-linux"
`

func renderPythonImage(t *testing.T) error {
	t.Helper()
	cfg := NewPythonServiceConfig(Config{Name: "example"})
	cfg.Image.Repository = "example/worker"
	cfg.Image.RoleARN = "arn:aws:iam::677459762413:role/publish"
	return cfg.Render()
}

func TestPythonServiceCACertLock(t *testing.T) {
	adopted := testSDKLock + "\n" + pythonCACertLock + testUnrelatedLock
	for _, tc := range []struct{ name, existing, want string }{
		{"no lock", "", "lockfile = 1\n\n" + pythonCACertLock},
		{"empty lock", "lockfile = 1\nsources = []\n", "lockfile = 1\n\n" + pythonCACertLock},
		{"first adoption", testSDKLock + testUnrelatedLock, adopted},
		{"appended last", testSDKLock, testSDKLock + "\n" + pythonCACertLock},
		{"inserted first", "lockfile = 1\n" + testUnrelatedLock, "lockfile = 1\n\n" + pythonCACertLock + testUnrelatedLock},
		{"stale pins", testSDKLock + testStalePins + testUnrelatedLock, adopted},
		{"stale pin last", testSDKLock + testStalePins, testSDKLock + "\n" + pythonCACertLock},
		{"repeat generation", adopted, adopted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if tc.existing != "" {
				if err := os.WriteFile(vorpalLock, []byte(tc.existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if err := renderPythonImage(t); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(vorpalLock)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != tc.want {
					t.Fatalf("Vorpal.lock =\n%s\nwant:\n%s", got, tc.want)
				}
			}
		})
	}
}

func TestPythonServiceCACertLockMalformed(t *testing.T) {
	for name, existing := range map[string]string{
		"syntax":         "lockfile = 1\n[[sources]\n",
		"empty":          "",
		"version":        "lockfile = 2\n",
		"missing digest": "lockfile = 1\n\n[[sources]]\nname = \"zlib\"\n",
		"inline sources": "lockfile = 1\nsources = [{ name = \"zlib\", digest = \"bbbb\" }]\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile(vorpalLock, []byte(existing), 0o600); err != nil {
				t.Fatal(err)
			}
			err := renderPythonImage(t)
			if err == nil || !strings.Contains(err.Error(), vorpalLock) {
				t.Fatalf("want an error naming %s, got %v", vorpalLock, err)
			}
			got, err := os.ReadFile(vorpalLock)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != existing {
				t.Errorf("malformed lock was rewritten:\n%s", got)
			}
			if _, err := os.Stat("justfile"); !os.IsNotExist(err) {
				t.Errorf("generation must stop before writing files, got %v", err)
			}
		})
	}
}

func TestPythonServiceCACertLockOptOut(t *testing.T) {
	for _, ignored := range []string{"Vorpal.lock", "src/vorpal.ts"} {
		t.Run(ignored, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile(".bcignore", []byte(ignored+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(vorpalLock, []byte("not a lock"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := renderPythonImage(t); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(vorpalLock)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != "not a lock" {
				t.Errorf("ignored lock was rewritten:\n%s", got)
			}
		})
	}
	t.Run("no image", func(t *testing.T) {
		t.Chdir(t.TempDir())
		if err := NewPythonServiceConfig(Config{Name: "example"}).Render(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(vorpalLock); !os.IsNotExist(err) {
			t.Errorf("a service without an image needs no Vorpal.lock, got %v", err)
		}
	})
}

func TestPythonServiceCACertPinMatchesTemplate(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := renderPythonImage(t); err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile("src/vorpal.ts")
	if err != nil {
		t.Fatal(err)
	}
	_, version, found := strings.Cut(string(program), `const caBundleVersion = "`)
	version, _, _ = strings.Cut(version, `"`)
	want := `path = "https://sdk.vorpal.build/source/cacert-` + version + `.pem"`
	if !found || strings.Count(pythonCACertLock, want) != 2 {
		t.Errorf("template pin %q does not match both lock entries:\n%s", version, pythonCACertLock)
	}
}
