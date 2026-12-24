package pythoncacert

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testCommit = "0123456789012345678901234567890123456789"

const testPEM = "-----BEGIN CERTIFICATE-----\nnew\n-----END CERTIFICATE-----\n"

func testDigest(content string) string {
	file := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	return fmt.Sprintf("%x", sha256.Sum256([]byte(file)))
}

func testLock(name, version, digest string, platforms ...string) string {
	lock := "lockfile = 1\n"
	for _, platform := range platforms {
		lock += fmt.Sprintf("\n[[sources]]\nname = %q\npath = %q\nincludes = []\nexcludes = []\ndigest = %q\nplatform = %q\n",
			name, fmt.Sprintf(mirrorURL, version), digest, platform)
	}
	return lock
}

func testCheckout(t *testing.T) (string, map[string]string) {
	t.Helper()
	digest := testDigest("old")
	files := map[string]string{
		pinFile:      testLock("python-cacert", "100", digest, platforms...),
		templateFile: "  const caBundleVersion = \"100\";\n",
		"internal/config/testdata/python-service-image.golden": "const caBundleVersion = \"100\";\ndigest = \"" + digest + "\"\n",
		"internal/config/testdata/python-service-other.golden": "no pin\n",
	}
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, files
}

func testFetch(version, lock, pem string) Fetch {
	responses := map[string]string{
		commitURL: testCommit,
		rawURL + testCommit + "/script/source/registry.json": `{"sources":[{"name":"zlib","version":"1.3.1"},{"name":"curl-cacert","version":"` + version + `"}]}`,
		rawURL + testCommit + "/Vorpal.lock":                 lock,
		fmt.Sprintf(mirrorURL, version):                      pem,
	}
	return func(_ context.Context, url string) ([]byte, error) {
		response, ok := responses[url]
		if !ok {
			return nil, fmt.Errorf("GET %s: 404 Not Found", url)
		}
		return []byte(response), nil
	}
}

func assertFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(root, name)) //nolint:gosec // test file
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Errorf("%s =\n%s\nwant:\n%s", name, got, want)
		}
	}
}

func TestUpdate(t *testing.T) {
	digest := testDigest(testPEM)
	fetch := testFetch("200", testLock("curl-cacert", "200", digest, "aarch64-darwin", "x86_64-linux", "aarch64-linux"), testPEM)
	changed := []string{
		"internal/config/python_cacert.lock",
		"internal/config/testdata/python-service-image.golden",
		templateFile,
	}

	root, files := testCheckout(t)
	result, err := Update(context.Background(), root, fetch, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Files, changed) || result.From != "100" || result.To != "200" || result.Commit != testCommit {
		t.Errorf("unexpected dry run result %+v", result)
	}
	assertFiles(t, root, files)

	if _, err := Update(context.Background(), root, fetch, false); err != nil {
		t.Fatal(err)
	}
	replacer := strings.NewReplacer("100", "200", testDigest("old"), digest)
	for _, name := range changed {
		files[name] = replacer.Replace(files[name])
	}
	files[pinFile] = testLock("python-cacert", "200", digest, platforms...)
	assertFiles(t, root, files)

	result, err = Update(context.Background(), root, fetch, false)
	if err != nil || len(result.Files) != 0 {
		t.Errorf("second run must change nothing: %v %+v", err, result)
	}
}

func TestUpdateRejects(t *testing.T) {
	digest := testDigest(testPEM)
	good := testLock("curl-cacert", "200", digest, platforms...)
	for _, tc := range []struct {
		name, want string
		fetch      Fetch
	}{
		{"missing platform", "missing curl-cacert entry for aarch64-linux", testFetch("200", testLock("curl-cacert", "200", digest, "x86_64-linux"), testPEM)},
		{"duplicate platform", "duplicate", testFetch("200", testLock("curl-cacert", "200", digest, "x86_64-linux", "x86_64-linux", "aarch64-linux"), testPEM)},
		{"platforms differ", "differs between platforms", testFetch("200", strings.Replace(good, digest, testDigest("x"), 1), testPEM)},
		{"registry ahead of lock", "mismatch", testFetch("300", good, testPEM)},
		{"unexpected path", "unexpected curl-cacert path", testFetch("200", strings.ReplaceAll(good, "sdk.vorpal.build", "example.com"), testPEM)},
		{"mirror bytes differ", "mismatch", testFetch("200", good, testPEM+"tampered")},
		{"no certificate", "holds no certificate", testFetch("200", testLock("curl-cacert", "200", testDigest("<html>"), platforms...), "<html>")},
		{"rollback", "rollback", testFetch("99", testLock("curl-cacert", "99", digest, platforms...), testPEM)},
		{"same version new bytes", "changed from", testFetch("100", testLock("curl-cacert", "100", digest, platforms...), testPEM)},
		{"version injection", "numeric", testFetch("1;x", good, testPEM)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, files := testCheckout(t)
			_, err := Update(context.Background(), root, tc.fetch, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want error containing %q, got %v", tc.want, err)
			}
			assertFiles(t, root, files)
		})
	}
}
