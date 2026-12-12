package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelpAndVersion(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run([]string{"help"}, &out, &errBuf); code != 0 {
		t.Fatalf("help exit=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "dialtone template") {
		t.Fatalf("unexpected help output: %s", out.String())
	}
	out.Reset()
	if code := Run([]string{"version"}, &out, &errBuf); code != 0 {
		t.Fatalf("version exit=%d", code)
	}
	if strings.TrimSpace(out.String()) != "dialtone template "+pluginVersion {
		t.Fatalf("unexpected version output: %q", out.String())
	}
}

func TestAuthContract(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := Run([]string{"auth", "status", "--json"}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("stock auth status expected exit 1, got %d", code)
	}
	var rep authStatusReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid auth json: %v", err)
	}
	if rep.Status != "not_configured" || rep.Configured || rep.Verified {
		t.Fatalf("unexpected stock auth report: %+v", rep)
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"auth", "bogus"}, &out, &errBuf); code != 2 {
		t.Fatalf("invalid auth subcommand expected exit 2, got %d", code)
	}
}

func TestSelfTestAndDoctor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plugins": []map[string]any{
				{
					"name":        pluginName,
					"verified":    true,
					"blob_digest": "sha256:1111111111111111111111111111111111111111111111111111111111111111",
				},
			},
		})
	}))
	defer srv.Close()

	var out, errBuf bytes.Buffer
	code := Run([]string{"test", "--self", "--json", "--api", srv.URL, "--runs", "2"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("self test exit=%d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
	var rep pluginTestReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode self-test json: %v", err)
	}
	if !rep.OK || rep.Schema != "dialtone.plugin.test.v1" || rep.Summary.Pass != 4 || rep.Summary.Fail != 0 {
		t.Fatalf("unexpected self-test report: %+v", rep)
	}
	if rep.Metrics == nil || rep.Metrics.Runs != 2 || rep.Metrics.LOC == 0 {
		t.Fatalf("expected timing and complexity metrics, got: %+v", rep.Metrics)
	}

	// Offline skips daemon check and exits 0.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"test", "--self", "--offline", "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("offline self-test exit=%d stdout=%s", code, out.String())
	}

	// Missing daemon precondition returns exit 3.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"test", "--self", "--json", "--api", "http://127.0.0.1:1"}, &out, &errBuf); code != 3 {
		t.Fatalf("unreachable daemon expected exit 3, got %d", code)
	}

	// Doctor succeeds against mock daemon.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"doctor", "--json", "--api", srv.URL}, &out, &errBuf); code != 0 {
		t.Fatalf("doctor exit=%d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}
}

func TestScaffoldNewPluginBuildsAndPassesGoTest(t *testing.T) {
	tmp := t.TempDir()
	dest := filepath.Join(tmp, "dialtone-sample")

	var out, errBuf bytes.Buffer
	if code := Run([]string{"new", "sample", "--dir", dest, "--runtime", "python"}, &out, &errBuf); code != 0 {
		t.Fatalf("new sample exit=%d stderr=%s", code, errBuf.String())
	}

	// Verify wrapped runtime starter exists.
	if _, err := os.Stat(filepath.Join(dest, "runtime", "worker.py")); err != nil {
		t.Fatalf("expected runtime/worker.py: %v", err)
	}

	// Verify compliance audit passes on the generated repo.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"check", dest, "--json"}, &out, &errBuf); code != 0 {
		t.Fatalf("check sample exit=%d stdout=%s stderr=%s", code, out.String(), errBuf.String())
	}

	// Run real `go test ./...` inside the generated plugin repo.
	cmd := exec.Command("go", "test", "-count=1", "./...")
	cmd.Dir = dest
	if testOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated plugin go test failed: %v\n%s", err, string(testOut))
	}
}

func TestSelfAuditAndCompiledBinarySmoke(t *testing.T) {
	root, err := findRepoRoot()
	if err != nil {
		t.Fatalf("findRepoRoot: %v", err)
	}
	rep, err := auditPluginDir(root)
	if err != nil {
		t.Fatalf("auditPluginDir: %v", err)
	}
	if !rep.OK || rep.Pass != 8 || rep.Fail != 0 {
		t.Fatalf("template repo failed 8/8 self-audit (pass=%d fail=%d): %+v", rep.Pass, rep.Fail, rep.Checks)
	}

	// Compile the real binary and run Mode B --offline --json smoke test.
	binPath := filepath.Join(t.TempDir(), "dialtone-template")
	build := exec.Command("go", "build", "-o", binPath, ".")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}
	smoke := exec.Command(binPath, "test", "--offline", "--json")
	smoke.Env = append(os.Environ(), "DIALTONE_PLUGIN_NAME=template")
	smokeOut, err := smoke.CombinedOutput()
	if err != nil {
		t.Fatalf("compiled binary Mode B test failed: %v\n%s", err, string(smokeOut))
	}
	var smokeRep pluginTestReport
	if err := json.Unmarshal(smokeOut, &smokeRep); err != nil {
		t.Fatalf("decode smoke json: %v\n%s", err, string(smokeOut))
	}
	if !smokeRep.OK || smokeRep.Plugin != "template" {
		t.Fatalf("unexpected smoke report: %+v", smokeRep)
	}
}

func TestAuditFlagsLegacyGitHubAndAuthRefs(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "dialtone-legacy")
	var out, errBuf bytes.Buffer
	if code := Run([]string{"new", "legacy", "--dir", dest, "--runtime", "go"}, &out, &errBuf); code != 0 {
		t.Fatalf("new legacy exit=%d stderr=%s", code, errBuf.String())
	}
	rep, err := auditPluginDir(dest)
	if err != nil || !rep.OK || rep.Pass != 8 {
		t.Fatalf("fresh scaffold expected 8/8 pass, got err=%v rep=%+v", err, rep)
	}
	// Inject a legacy GitHub URL into install.sh and confirm 08-dialtone-earth-native fails.
	instPath := filepath.Join(dest, "install.sh")
	if err := os.WriteFile(instPath, []byte("#!/bin/sh\ncurl https://github."+"com/timcash/dialtone-legacy/releases\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	badRep, err := auditPluginDir(dest)
	if err != nil || badRep.OK || badRep.Fail != 1 {
		t.Fatalf("expected 08-dialtone-earth-native failure, got err=%v rep=%+v", err, badRep)
	}
}
