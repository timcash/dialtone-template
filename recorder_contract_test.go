package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func createSamplePluginTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	goMod := "module example.com/sampleplugin\n\ngo 1.22\n"
	cliGo := "package main\n\nconst pluginName = \"sample\"\n"
	sampleTest := `package main

import "testing"

func TestSamplePass(t *testing.T) {}

func TestSampleFail(t *testing.T) {
	t.Fatal("intentional failure")
}

func TestSampleSkip(t *testing.T) {
	t.Skip("intentional skip")
}
`
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cli.go"), []byte(cliGo), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample_test.go"), []byte(sampleTest), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func withTempWorkingDir(t *testing.T, dir string) {
	t.Helper()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(orig)
	})
}

func TestRecorderSingleSourceZeroDriftAndZeroIgnoredWrites(t *testing.T) {
	scaffoldRaw, err := os.ReadFile("scaffold.go")
	if err != nil {
		t.Fatalf("read scaffold.go: %v", err)
	}
	if strings.Contains(string(scaffoldRaw), "func runRepoTests(") {
		t.Fatalf("recorder_sources>1: scaffold.go still embeds an independent runRepoTests literal")
	}

	testRunsRaw, err := os.ReadFile("test_runs.go")
	if err != nil {
		t.Fatalf("read test_runs.go: %v", err)
	}
	diskSrc := string(testRunsRaw)
	if !strings.Contains(diskSrc, "func runRepoTests(") {
		t.Fatalf("recorder_sources==0: test_runs.go missing runRepoTests")
	}

	// generated_drift == 0: renderGeneratedTestRunsGo() must match test_runs.go verbatim.
	generated := renderGeneratedTestRunsGo()
	if strings.TrimSpace(generated) != strings.TrimSpace(diskSrc) {
		t.Fatalf("generated_drift>0: renderGeneratedTestRunsGo() diverged from test_runs.go")
	}

	// Scaffold a fresh plugin and confirm its emitted test_runs.go has zero drift too.
	scaffoldDest := filepath.Join(t.TempDir(), "dialtone-driftcheck")
	var out, errBuf bytes.Buffer
	if rc := Run([]string{"new", "driftcheck", "--dir", scaffoldDest, "--runtime", "go"}, &out, &errBuf); rc != 0 {
		t.Fatalf("scaffold driftcheck failed rc=%d stderr=%s", rc, errBuf.String())
	}
	emitted, err := os.ReadFile(filepath.Join(scaffoldDest, "test_runs.go"))
	if err != nil {
		t.Fatalf("read emitted test_runs.go: %v", err)
	}
	if strings.TrimSpace(string(emitted)) != strings.TrimSpace(diskSrc) {
		t.Fatalf("generated_drift>0: scaffolded plugin test_runs.go diverged from template test_runs.go")
	}

	// ignored_record_writes == 0 and scanner.Err() must be checked.
	if !strings.Contains(diskSrc, "scanner.Err()") {
		t.Fatalf("test_runs.go omits scanner.Err() check")
	}
	fset := token.NewFileSet()
	fileAST, err := parser.ParseFile(fset, "test_runs.go", diskSrc, 0)
	if err != nil {
		t.Fatalf("parse test_runs.go: %v", err)
	}
	ignoredWrites := 0
	ast.Inspect(fileAST, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for _, rhs := range assign.Rhs {
			call, ok := rhs.(*ast.CallExpr)
			if !ok {
				continue
			}
			var callName string
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				callName = fn.Name
			case *ast.SelectorExpr:
				callName = fn.Sel.Name
			}
			switch callName {
			case "WriteFile", "writeRecordFile", "MarshalIndent", "MkdirAll":
				for _, lhs := range assign.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name == "_" {
						ignoredWrites++
						t.Errorf("ignored result of %s at %s", callName, fset.Position(assign.Pos()))
					}
				}
			}
		}
		return true
	})
	if ignoredWrites != 0 {
		t.Fatalf("ignored_record_writes=%d (want 0)", ignoredWrites)
	}
}

func TestRecorderRejectsAllFourEvidenceFaults(t *testing.T) {
	faults := []struct {
		name      string
		failMatch func(path string) bool
		scanLimit int
	}{
		{
			name:      "failed_log_write",
			failMatch: func(p string) bool { return strings.HasSuffix(p, ".log") },
		},
		{
			name: "failed_run_json_write",
			failMatch: func(p string) bool {
				base := filepath.Base(p)
				return strings.HasSuffix(base, ".json") && base != "state.json"
			},
		},
		{
			name:      "failed_state_json_write",
			failMatch: func(p string) bool { return filepath.Base(p) == "state.json" },
		},
		{
			name:      "scanner_err",
			scanLimit: 32,
		},
	}

	falseSuccesses := 0
	for _, f := range faults {
		t.Run(f.name, func(t *testing.T) {
			repoDir := createSamplePluginTestRepo(t)
			withTempWorkingDir(t, repoDir)

			origWrite := writeRecordFile
			origLimit := testOutputScanMaxBytes
			t.Cleanup(func() {
				writeRecordFile = origWrite
				testOutputScanMaxBytes = origLimit
			})

			if f.failMatch != nil {
				writeRecordFile = func(name string, data []byte, perm os.FileMode) error {
					if f.failMatch(name) {
						return errors.New("injected fault: " + f.name)
					}
					return origWrite(name, data, perm)
				}
			}
			if f.scanLimit > 0 {
				testOutputScanMaxBytes = f.scanLimit
			}

			var out, errBuf bytes.Buffer
			rc := runRepoTests([]string{"--filter", "^TestSamplePass$"}, &out, &errBuf)
			if rc == 0 {
				falseSuccesses++
				t.Errorf("fault %s exited 0 (false success); stdout=%s stderr=%s", f.name, out.String(), errBuf.String())
			}

			statePath := filepath.Join(repoDir, "logs", "state.json")
			if raw, err := os.ReadFile(statePath); err == nil {
				var rec recordedTestRun
				if uErr := json.Unmarshal(raw, &rec); uErr == nil && rec.OK {
					falseSuccesses++
					t.Errorf("fault %s produced fresh passing state.json: %s", f.name, string(raw))
				}
			}
		})
	}
	if falseSuccesses != 0 {
		t.Fatalf("false_successes=%d (want 0 across 4 faults)", falseSuccesses)
	}
}

func TestRecorderSixExitContractCases(t *testing.T) {
	passedCases := 0

	// Case 1: --list
	t.Run("list", func(t *testing.T) {
		repoDir := createSamplePluginTestRepo(t)
		withTempWorkingDir(t, repoDir)
		var out, errBuf bytes.Buffer
		rc := runRepoTests([]string{"--list"}, &out, &errBuf)
		if rc != 0 {
			t.Fatalf("--list exited %d stderr=%s", rc, errBuf.String())
		}
		for _, want := range []string{"TestSamplePass", "TestSampleFail", "TestSampleSkip"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("--list missing %s: %s", want, out.String())
			}
		}
		passedCases++
	})

	// Case 2: --filter (supports both --filter=PAT and --filter PAT)
	t.Run("filter", func(t *testing.T) {
		repoDir := createSamplePluginTestRepo(t)
		withTempWorkingDir(t, repoDir)
		var out, errBuf bytes.Buffer
		rc := runRepoTests([]string{"--filter=^TestSamplePass$"}, &out, &errBuf)
		if rc != 0 {
			t.Fatalf("--filter exited %d stderr=%s", rc, errBuf.String())
		}
		raw, err := os.ReadFile(filepath.Join(repoDir, "logs", "state.json"))
		if err != nil {
			t.Fatalf("read state.json: %v", err)
		}
		var rec recordedTestRun
		if err := json.Unmarshal(raw, &rec); err != nil {
			t.Fatalf("decode state.json: %v", err)
		}
		if rec.Schema != "dialtone.test.run.v1" || !rec.OK || rec.Pass != 1 || rec.Fail != 0 || rec.Skip != 0 {
			t.Fatalf("unexpected filter record: %+v", rec)
		}
		passedCases++
	})

	// Case 3: pass (full passing run + log/run/state artifacts)
	t.Run("pass", func(t *testing.T) {
		repoDir := createSamplePluginTestRepo(t)
		withTempWorkingDir(t, repoDir)
		var out, errBuf bytes.Buffer
		rc := runRepoTests([]string{"--filter", "^TestSamplePass$"}, &out, &errBuf)
		if rc != 0 {
			t.Fatalf("pass exited %d stderr=%s", rc, errBuf.String())
		}
		raw, err := os.ReadFile(filepath.Join(repoDir, "logs", "state.json"))
		if err != nil {
			t.Fatalf("read state.json: %v", err)
		}
		var rec recordedTestRun
		if err := json.Unmarshal(raw, &rec); err != nil {
			t.Fatalf("decode state.json: %v", err)
		}
		if !rec.OK || rec.Pass != 1 || rec.Fail != 0 || rec.Skip != 0 || rec.LogFile == "" {
			t.Fatalf("unexpected pass record: %+v", rec)
		}
		if _, err := os.Stat(filepath.Join(repoDir, "logs", rec.LogFile)); err != nil {
			t.Fatalf("missing log artifact %s: %v", rec.LogFile, err)
		}
		if _, err := os.Stat(filepath.Join(repoDir, "logs", rec.ID+".json")); err != nil {
			t.Fatalf("missing run json artifact %s.json: %v", rec.ID, err)
		}
		passedCases++
	})

	// Case 4: fail
	t.Run("fail", func(t *testing.T) {
		repoDir := createSamplePluginTestRepo(t)
		withTempWorkingDir(t, repoDir)
		var out, errBuf bytes.Buffer
		rc := runRepoTests([]string{"--filter", "^TestSampleFail$"}, &out, &errBuf)
		if rc != 1 {
			t.Fatalf("fail expected exit 1, got %d", rc)
		}
		raw, err := os.ReadFile(filepath.Join(repoDir, "logs", "state.json"))
		if err != nil {
			t.Fatalf("read state.json: %v", err)
		}
		var rec recordedTestRun
		if err := json.Unmarshal(raw, &rec); err != nil {
			t.Fatalf("decode state.json: %v", err)
		}
		if rec.OK || rec.Pass != 0 || rec.Fail != 1 || rec.Skip != 0 {
			t.Fatalf("unexpected fail record: %+v", rec)
		}
		passedCases++
	})

	// Case 5: skip
	t.Run("skip", func(t *testing.T) {
		repoDir := createSamplePluginTestRepo(t)
		withTempWorkingDir(t, repoDir)
		var out, errBuf bytes.Buffer
		rc := runRepoTests([]string{"--filter", "^TestSampleSkip$"}, &out, &errBuf)
		if rc != 0 {
			t.Fatalf("skip expected exit 0, got %d stderr=%s", rc, errBuf.String())
		}
		raw, err := os.ReadFile(filepath.Join(repoDir, "logs", "state.json"))
		if err != nil {
			t.Fatalf("read state.json: %v", err)
		}
		var rec recordedTestRun
		if err := json.Unmarshal(raw, &rec); err != nil {
			t.Fatalf("decode state.json: %v", err)
		}
		if !rec.OK || rec.Pass != 0 || rec.Fail != 0 || rec.Skip != 1 {
			t.Fatalf("unexpected skip record: %+v", rec)
		}
		passedCases++
	})

	// Case 6: invalid flags
	t.Run("invalid_flags", func(t *testing.T) {
		repoDir := createSamplePluginTestRepo(t)
		withTempWorkingDir(t, repoDir)
		var out, errBuf bytes.Buffer
		if rc := runRepoTests([]string{"--bogus-flag"}, &out, &errBuf); rc != 2 {
			t.Fatalf("unknown flag expected exit 2, got %d", rc)
		}
		out.Reset()
		errBuf.Reset()
		if rc := runRepoTests([]string{"--filter"}, &out, &errBuf); rc != 2 {
			t.Fatalf("missing --filter arg expected exit 2, got %d", rc)
		}
		passedCases++
	})

	if passedCases != 6 {
		t.Fatalf("exit_contract_cases=%d (want 6)", passedCases)
	}
}
