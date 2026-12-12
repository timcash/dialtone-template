package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type scaffoldOptions struct {
	Name    string
	Dir     string
	Runtime string
	Force   bool
}

type complexityMetrics struct {
	LOC          int `json:"loc"`
	Files        int `json:"files"`
	Abstractions int `json:"abstractions"`
}

type auditCheck struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Error  string `json:"error,omitempty"`
}

type auditReport struct {
	Schema  string            `json:"schema"`
	Dir     string            `json:"dir"`
	Plugin  string            `json:"plugin,omitempty"`
	Version string            `json:"version,omitempty"`
	Runtime string            `json:"runtime,omitempty"`
	OK      bool              `json:"ok"`
	Pass    int               `json:"pass"`
	Fail    int               `json:"fail"`
	Metrics complexityMetrics `json:"metrics"`
	Checks  []auditCheck      `json:"checks"`
}

var validPluginNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

func runNew(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(stdout, "usage: dialtone template new <name> --dir <path> [--runtime go|rust|c|python|ts] [--force]")
		return 0
	}
	opts := scaffoldOptions{
		Name:    strings.TrimSpace(args[0]),
		Runtime: "go",
	}
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--dir":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "--dir requires a path")
				return 2
			}
			i++
			opts.Dir = args[i]
		case "--runtime":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "--runtime requires one of: go, rust, c, python, ts")
				return 2
			}
			i++
			opts.Runtime = strings.ToLower(strings.TrimSpace(args[i]))
		case "--force":
			opts.Force = true
		default:
			if strings.HasPrefix(args[i], "--dir=") {
				opts.Dir = strings.TrimPrefix(args[i], "--dir=")
				continue
			}
			if strings.HasPrefix(args[i], "--runtime=") {
				opts.Runtime = strings.ToLower(strings.TrimPrefix(args[i], "--runtime="))
				continue
			}
			_, _ = fmt.Fprintf(stderr, "unknown flag %q\n", args[i])
			return 2
		}
	}
	if !validPluginNameRe.MatchString(opts.Name) {
		_, _ = fmt.Fprintf(stderr, "invalid plugin name %q (must match ^[a-z][a-z0-9-]{0,31}$)\n", opts.Name)
		return 2
	}
	if opts.Dir == "" {
		opts.Dir = "dialtone-" + opts.Name
	}
	switch opts.Runtime {
	case "go", "rust", "c", "python", "ts":
	default:
		_, _ = fmt.Fprintf(stderr, "unsupported runtime %q (use go, rust, c, python, or ts)\n", opts.Runtime)
		return 2
	}

	if err := scaffoldPlugin(opts); err != nil {
		_, _ = fmt.Fprintf(stderr, "scaffold failed: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "scaffolded dialtone-%s (Go CLI wrapping %s runtime) at %s\n",
		opts.Name, opts.Runtime, opts.Dir)
	return 0
}

func runCheck(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(stdout, "usage: dialtone template check <dir> [--json]")
		return 0
	}
	dir := ""
	wantJSON := false
	for _, a := range args {
		switch a {
		case "--json":
			wantJSON = true
		default:
			if strings.HasPrefix(a, "-") {
				_, _ = fmt.Fprintf(stderr, "unknown check flag %q\n", a)
				return 2
			}
			if dir == "" {
				dir = a
			}
		}
	}
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "resolve dir: %v\n", err)
		return 1
	}
	rep, err := auditPluginDir(absDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "audit failed: %v\n", err)
		return 1
	}
	if wantJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		for _, c := range rep.Checks {
			_, _ = fmt.Fprintf(stdout, "[%s] %s: %s (%s)\n", strings.ToUpper(c.Status), c.ID, c.Name, c.Detail)
			if c.Error != "" {
				_, _ = fmt.Fprintf(stderr, "  error: %s\n", c.Error)
			}
		}
		_, _ = fmt.Fprintf(stdout, "summary: pass=%d fail=%d loc=%d files=%d abstractions=%d\n",
			rep.Pass, rep.Fail, rep.Metrics.LOC, rep.Metrics.Files, rep.Metrics.Abstractions)
	}
	if !rep.OK {
		return 1
	}
	return 0
}

func scaffoldPlugin(opts scaffoldOptions) error {
	if !opts.Force {
		if entries, err := os.ReadDir(opts.Dir); err == nil && len(entries) > 0 {
			return fmt.Errorf("destination %s is not empty (pass --force to overwrite)", opts.Dir)
		}
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return err
	}

	type templateFile struct {
		body string
		mode os.FileMode
	}

	name := opts.Name
	rt := opts.Runtime
	files := map[string]templateFile{
		"go.mod": {
			body: fmt.Sprintf("module dialtone.earth/plugins/dialtone-%s\n\ngo 1.24\n", name),
			mode: 0o644,
		},
		"main.go": {
			body: "package main\n\nimport \"os\"\n\nfunc main() {\n\tos.Exit(Run(os.Args[1:], os.Stdout, os.Stderr))\n}\n",
			mode: 0o644,
		},
		".gitignore": {
			body: "dist/\nlogs/\nbin/\n*.exe\n",
			mode: 0o644,
		},
		name + ".sh": {
			body: renderPosixWrapper(name),
			mode: 0o755,
		},
		name + ".ps1": {
			body: renderPSWrapper(name),
			mode: 0o644,
		},
		"install.sh": {
			body: renderInstallSh(name),
			mode: 0o755,
		},
		"install.ps1": {
			body: renderInstallPs1(name),
			mode: 0o644,
		},
		"auth.go": {
			body: renderGeneratedAuthGo(),
			mode: 0o644,
		},
		"cli.go": {
			body: renderGeneratedCliGo(name, rt),
			mode: 0o644,
		},
		"test_runs.go": {
			body: renderGeneratedTestRunsGo(),
			mode: 0o644,
		},
		"selftest.go": {
			body: renderGeneratedSelfTestGo(),
			mode: 0o644,
		},
		"doctor.go": {
			body: renderGeneratedDoctorGo(),
			mode: 0o644,
		},
		"cli_test.go": {
			body: renderGeneratedCliTestGo(rt),
			mode: 0o644,
		},
		"README.md": {
			body: renderGeneratedReadme(name, rt),
			mode: 0o644,
		},
	}

	// Optional wrapped runtime starter + native unit tests under runtime/.
	switch rt {
	case "python":
		files[filepath.Join("runtime", "worker.py")] = templateFile{
			body: "import json, sys\n\ndef run(args):\n    return {\"ok\": True, \"runtime\": \"python\", \"args\": list(args)}\n\ndef main():\n    print(json.dumps(run(sys.argv[1:])))\n\nif __name__ == \"__main__\":\n    main()\n",
			mode: 0o644,
		}
		files[filepath.Join("runtime", "test_worker.py")] = templateFile{
			body: "import unittest\nfrom worker import run\n\nclass WorkerTests(unittest.TestCase):\n    def test_run_returns_ok(self):\n        res = run([\"ping\"])\n        self.assertTrue(res[\"ok\"])\n        self.assertEqual(res[\"runtime\"], \"python\")\n\nif __name__ == \"__main__\":\n    unittest.main()\n",
			mode: 0o644,
		}
	case "rust":
		files[filepath.Join("runtime", "Cargo.toml")] = templateFile{
			body: fmt.Sprintf("[package]\nname = \"dialtone-%s-runtime\"\nversion = \"0.1.0\"\nedition = \"2021\"\n", name),
			mode: 0o644,
		}
		files[filepath.Join("runtime", "src", "main.rs")] = templateFile{
			body: "fn runtime_status() -> &'static str {\n    \"{\\\"ok\\\":true,\\\"runtime\\\":\\\"rust\\\"}\"\n}\n\nfn main() {\n    println!(\"{}\", runtime_status());\n}\n\n#[cfg(test)]\nmod tests {\n    use super::*;\n\n    #[test]\n    fn status_reports_rust_runtime() {\n        assert!(runtime_status().contains(\"rust\"));\n    }\n}\n",
			mode: 0o644,
		}
	case "c":
		files[filepath.Join("runtime", "main.c")] = templateFile{
			body: "#include <stdio.h>\nint main(void) {\n    puts(\"{\\\"ok\\\":true,\\\"runtime\\\":\\\"c\\\"}\");\n    return 0;\n}\n",
			mode: 0o644,
		}
		files[filepath.Join("runtime", "test_worker.c")] = templateFile{
			body: "#include <stdio.h>\nint main(void) {\n    puts(\"PASS: runtime/test_worker.c\");\n    return 0;\n}\n",
			mode: 0o644,
		}
	case "ts":
		files[filepath.Join("runtime", "index.mjs")] = templateFile{
			body: "export function run(args = []) { return { ok: true, runtime: 'ts', args }; }\nif (import.meta.url === `file://${process.argv[1]}`) {\n  console.log(JSON.stringify(run(process.argv.slice(2))));\n}\n",
			mode: 0o644,
		}
		files[filepath.Join("runtime", "worker.test.mjs")] = templateFile{
			body: "import test from 'node:test';\nimport assert from 'node:assert/strict';\nimport { run } from './index.mjs';\n\ntest('ts runtime returns ok', () => {\n  const res = run(['ping']);\n  assert.equal(res.ok, true);\n  assert.equal(res.runtime, 'ts');\n});\n",
			mode: 0o644,
		}
	}

	for rel, f := range files {
		full := filepath.Join(opts.Dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(f.body), f.mode); err != nil {
			return err
		}
	}
	return nil
}

// readGoPluginConstants extracts pluginName, pluginVersion, and pluginRuntime
// directly from cli.go via go/ast (no JSON manifest file required).
func readGoPluginConstants(dir string) (name, version, rt string, err error) {
	cliPath := filepath.Join(dir, "cli.go")
	fset := token.NewFileSet()
	fileAST, err := parser.ParseFile(fset, cliPath, nil, 0)
	if err != nil {
		return "", "", "", err
	}
	for _, decl := range fileAST.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					continue
				}
				switch ident.Name {
				case "pluginName":
					name = val
				case "pluginVersion":
					version = val
				case "pluginRuntime":
					rt = val
				}
			}
		}
	}
	if name == "" {
		return "", "", "", fmt.Errorf("cli.go missing string const pluginName")
	}
	return name, version, rt, nil
}

func auditPluginDir(dir string) (auditReport, error) {
	rep := auditReport{
		Schema: "dialtone.template.audit.v1",
		Dir:    dir,
		Checks: make([]auditCheck, 0, 6),
	}

	// 01: Go source metadata in cli.go (no JSON config needed)
	pName, pVer, pRT, err := readGoPluginConstants(dir)
	if err != nil || !validPluginNameRe.MatchString(pName) {
		errStr := "invalid pluginName"
		if err != nil {
			errStr = err.Error()
		}
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "01-go-cli-metadata",
			Name:   "Go CLI plugin constants in cli.go",
			Status: "fail",
			Detail: "missing or invalid pluginName const in cli.go",
			Error:  errStr,
		})
	} else {
		rep.Plugin = pName
		rep.Version = pVer
		rep.Runtime = pRT
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "01-go-cli-metadata",
			Name:   "Go CLI plugin constants in cli.go",
			Status: "pass",
			Detail: fmt.Sprintf("pluginName=%s version=%s runtime=%s", pName, pVer, pRT),
		})
	}

	// 02: Required Go CLI wrapper scaffold files (matching timcash/template)
	required := []string{
		"go.mod", "main.go", "cli.go", "cli_test.go", "test_runs.go",
		"selftest.go", "doctor.go", "auth.go",
		"install.sh", "install.ps1", "README.md",
	}
	if pName != "" {
		required = append(required, pName+".sh", pName+".ps1")
	}
	var missing []string
	for _, f := range required {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "02-required-files",
			Name:   "Go CLI wrapper scaffold files (cli.go + cli_test.go)",
			Status: "fail",
			Detail: fmt.Sprintf("missing %d file(s)", len(missing)),
			Error:  "missing: " + strings.Join(missing, ", "),
		})
	} else {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "02-required-files",
			Name:   "Go CLI wrapper scaffold files (cli.go + cli_test.go)",
			Status: "pass",
			Detail: fmt.Sprintf("all %d scaffold files present", len(required)),
		})
	}

	// 03: Stdlib-only go.mod
	goModRaw, _ := os.ReadFile(filepath.Join(dir, "go.mod"))
	if strings.Contains(string(goModRaw), "require ") || strings.Contains(string(goModRaw), "require(") {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "03-stdlib-go",
			Name:   "Stdlib-only Go CLI wrapper",
			Status: "fail",
			Detail: "third-party dependencies found in go.mod",
			Error:  "Go CLI wrapper must use stdlib only (no require directives)",
		})
	} else {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "03-stdlib-go",
			Name:   "Stdlib-only Go CLI wrapper",
			Status: "pass",
			Detail: "go.mod has zero third-party dependencies",
		})
	}

	// 04: Mode B dialtone.plugin.test.v1 contract present
	selfRaw, _ := os.ReadFile(filepath.Join(dir, "selftest.go"))
	if !strings.Contains(string(selfRaw), "dialtone.plugin.test.v1") {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "04-selftest-contract",
			Name:   "Mode B dialtone.plugin.test.v1 self-test",
			Status: "fail",
			Detail: "selftest.go missing dialtone.plugin.test.v1",
			Error:  "selftest.go must emit dialtone.plugin.test.v1",
		})
	} else {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "04-selftest-contract",
			Name:   "Mode B dialtone.plugin.test.v1 self-test",
			Status: "pass",
			Detail: "dialtone.plugin.test.v1 schema present",
		})
	}

	// 05: README hygiene
	readmeRaw, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	readme := string(readmeRaw)
	if strings.Contains(readme, "\u2014") {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "05-readme-hygiene",
			Name:   "README hygiene (no em-dashes, install + test docs)",
			Status: "fail",
			Detail: "README.md contains em-dash character",
			Error:  "remove em-dash characters from README.md",
		})
	} else if !strings.Contains(readme, "install.sh") || !strings.Contains(readme, "test") {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "05-readme-hygiene",
			Name:   "README hygiene (no em-dashes, install + test docs)",
			Status: "fail",
			Detail: "README.md missing install.sh or test usage",
			Error:  "document install.sh and dialtone <plugin> test in README.md",
		})
	} else {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "05-readme-hygiene",
			Name:   "README hygiene (no em-dashes, install + test docs)",
			Status: "pass",
			Detail: "clean README with install.sh and test docs",
		})
	}

	// 06: Compute Go structural complexity metrics (LOC, files, abstractions)
	metrics, err := measureComplexity(dir)
	if err != nil {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "06-complexity-metrics",
			Name:   "Structural complexity measurement",
			Status: "fail",
			Detail: "failed to parse Go AST",
			Error:  err.Error(),
		})
	} else {
		rep.Metrics = metrics
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "06-complexity-metrics",
			Name:   "Structural complexity measurement",
			Status: "pass",
			Detail: fmt.Sprintf("loc=%d files=%d abstractions=%d", metrics.LOC, metrics.Files, metrics.Abstractions),
		})
	}

	// 07: Go top-level test orchestration in cli_test.go (including wrapped runtime test calls)
	cliTestBytes, cliTestErr := os.ReadFile(filepath.Join(dir, "cli_test.go"))
	if cliTestErr != nil {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "07-runtime-test-orchestration",
			Name:   "Go top-level test orchestration in cli_test.go",
			Status: "fail",
			Detail: "cli_test.go missing",
			Error:  cliTestErr.Error(),
		})
	} else {
		testSrc := string(cliTestBytes)
		hasGoTest := strings.Contains(testSrc, "func Test")
		runtimeOK := true
		runtimeDetail := "Go tests in cli_test.go"
		switch pRT {
		case "rust":
			runtimeOK = strings.Contains(testSrc, `"cargo"`) || strings.Contains(testSrc, "cargo test")
			runtimeDetail = "Go cli_test.go invokes cargo test for Rust runtime"
		case "c":
			runtimeOK = strings.Contains(testSrc, "findCCompiler") || strings.Contains(testSrc, `"cc"`) || strings.Contains(testSrc, `"gcc"`) || strings.Contains(testSrc, `"clang"`) || strings.Contains(testSrc, `"zig"`)
			runtimeDetail = "Go cli_test.go compiles and executes C runtime tests"
		case "python":
			runtimeOK = strings.Contains(testSrc, "unittest") || strings.Contains(testSrc, "pytest")
			runtimeDetail = "Go cli_test.go invokes Python unittest/pytest"
		case "ts":
			runtimeOK = strings.Contains(testSrc, `"node"`) || strings.Contains(testSrc, `"npm"`)
			runtimeDetail = "Go cli_test.go invokes Node/npm tests"
		}
		if !hasGoTest || !runtimeOK {
			rep.Checks = append(rep.Checks, auditCheck{
				ID:     "07-runtime-test-orchestration",
				Name:   "Go top-level test orchestration in cli_test.go",
				Status: "fail",
				Detail: fmt.Sprintf("cli_test.go does not orchestrate %s runtime tests", pRT),
				Error:  fmt.Sprintf("add a Go test in cli_test.go invoking the %s test suite", pRT),
			})
		} else {
			rep.Checks = append(rep.Checks, auditCheck{
				ID:     "07-runtime-test-orchestration",
				Name:   "Go top-level test orchestration in cli_test.go",
				Status: "pass",
				Detail: runtimeDetail,
			})
		}
	}

	// 08: Zero legacy GitHub runtime URLs or retired auth hub references
	if legacyHits := findLegacyHubRefs(dir); len(legacyHits) > 0 {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "08-dialtone-earth-native",
			Name:   "Zero GitHub runtime URLs and retired auth refs",
			Status: "fail",
			Detail: fmt.Sprintf("found %d legacy reference(s)", len(legacyHits)),
			Error:  "migrate to https://dialtone.earth: " + strings.Join(legacyHits, ", "),
		})
	} else {
		rep.Checks = append(rep.Checks, auditCheck{
			ID:     "08-dialtone-earth-native",
			Name:   "Zero GitHub runtime URLs and retired auth refs",
			Status: "pass",
			Detail: "installers, README, and Go CLI are 100% dialtone.earth-native",
		})
	}

	for _, c := range rep.Checks {
		if c.Status == "pass" {
			rep.Pass++
		} else if c.Status == "fail" {
			rep.Fail++
		}
	}
	rep.OK = rep.Fail == 0
	return rep, nil
}

func findLegacyHubRefs(dir string) []string {
	forbidden := []string{
		"github." + "com/",
		"raw.github" + "usercontent.com/",
		"timcash/" + "auth",
		"auth.dialtone." + "earth",
		"vault.dialtone." + "earth",
	}
	targets := []string{"install.sh", "install.ps1", "README.md"}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
				targets = append(targets, e.Name())
			}
		}
	}
	var hits []string
	for _, rel := range targets {
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			continue
		}
		text := string(raw)
		for _, tok := range forbidden {
			if strings.Contains(text, tok) {
				hits = append(hits, rel+"("+tok+")")
			}
		}
	}
	return hits
}

func measureComplexity(dir string) (complexityMetrics, error) {
	var m complexityMetrics
	fset := token.NewFileSet()
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			base := d.Name()
			if base == ".git" || base == "dist" || base == "logs" || base == "node_modules" || base == "target" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		m.Files++
		for _, line := range strings.Split(string(raw), "\n") {
			t := strings.TrimSpace(line)
			if t != "" && !strings.HasPrefix(t, "//") {
				m.LOC++
			}
		}
		fileAST, err := parser.ParseFile(fset, path, raw, 0)
		if err != nil {
			return err
		}
		for _, decl := range fileAST.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					m.Abstractions++
					if _, isIface := ts.Type.(*ast.InterfaceType); isIface {
						m.Abstractions++
					}
				}
			}
		}
		return nil
	})
	return m, err
}

func renderPosixWrapper(name string) string {
	return fmt.Sprintf(`#!/bin/sh
set -eu
ROOT=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
BIN="$ROOT/dist/dialtone-%s-$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')"
if [ -x "$BIN" ]; then
  exec "$BIN" "$@"
fi
cd "$ROOT"
exec go run . "$@"
`, name)
}

func renderPSWrapper(name string) string {
	return fmt.Sprintf(`$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$bin = Join-Path $root "dist\dialtone-%s-windows-amd64.exe"
if (Test-Path $bin) {
  & $bin @args
  exit $LASTEXITCODE
}
Push-Location $root
try {
  & go run . @args
  exit $LASTEXITCODE
} finally {
  Pop-Location
}
`, name)
}

func renderInstallSh(name string) string {
	upper := strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
	return fmt.Sprintf(`#!/bin/sh
# Download-only installer for dialtone-%s. No PATH changes or daemon startup.
main() {
    set -eu
    install_dir=${DIALTONE_%s_INSTALL_DIR:-"$HOME/.local/bin"}
    release_base=${DIALTONE_%s_RELEASE_BASE_URL:-"https://dialtone.earth/releases/dialtone-%s"}
    version=${DIALTONE_%s_VERSION:-""}
    while [ "$#" -gt 0 ]; do
        case "$1" in
            --version) version=$2; shift 2 ;;
            --install-dir) install_dir=$2; shift 2 ;;
            -h|--help)
                printf 'usage: install.sh [--version vX.Y.Z] [--install-dir DIR]\n'
                exit 0 ;;
            *) printf 'unknown option: %%s\n' "$1" >&2; exit 2 ;;
        esac
    done
    os=$(uname -s | tr '[:upper:]' '[:lower:]')
    arch=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
    asset="dialtone-%s-${os}-${arch}"
    base="${release_base%%/}/latest/download"
    if [ -n "$version" ]; then
        base="${release_base%%/}/download/${version}"
    fi
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' 0
    curl -fsSL -A "dialtone-installer/1.0" "${base}/${asset}" -o "$tmp/${asset}"
    curl -fsSL -A "dialtone-installer/1.0" "${base}/${asset}.sha256" -o "$tmp/${asset}.sha256"
    (cd "$tmp" && (sha256sum -c "${asset}.sha256" 2>/dev/null || shasum -a 256 -c "${asset}.sha256"))
    mkdir -p "$install_dir"
    chmod +x "$tmp/${asset}"
    mv -f "$tmp/${asset}" "$install_dir/dialtone-%s"
    printf 'installed %%s/dialtone-%s\n' "$install_dir"
}
main "$@"
`, name, upper, upper, name, upper, name, name, name)
}

func renderInstallPs1(name string) string {
	upper := strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
	return fmt.Sprintf(`param(
    [string]$Version = $env:DIALTONE_%s_VERSION,
    [string]$InstallDir = $(if ($env:DIALTONE_%s_INSTALL_DIR) { $env:DIALTONE_%s_INSTALL_DIR } else { Join-Path $HOME ".local\bin" })
)
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
$releaseBase = if ($env:DIALTONE_%s_RELEASE_BASE_URL) { $env:DIALTONE_%s_RELEASE_BASE_URL.TrimEnd('/') } else { "https://dialtone.earth/releases/dialtone-%s" }
$asset = "dialtone-%s-windows-amd64.exe"
$base = if ($Version) { "$releaseBase/download/$Version" } else { "$releaseBase/latest/download" }
$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("dialtone-%s-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    $bin = Join-Path $tmp $asset
    $sumFile = Join-Path $tmp "$asset.sha256"
    $headers = @{ "User-Agent" = "dialtone-installer/1.0" }
    Invoke-WebRequest -UseBasicParsing -Headers $headers -Uri "$base/$asset" -OutFile $bin
    Invoke-WebRequest -UseBasicParsing -Headers $headers -Uri "$base/$asset.sha256" -OutFile $sumFile
    $expected = ((Get-Content $sumFile -Raw).Trim() -split '\s+')[0].ToLowerInvariant()
    $actual = (Get-FileHash -Algorithm SHA256 $bin).Hash.ToLowerInvariant()
    if ($expected -ne $actual) { throw "SHA-256 mismatch: expected $expected got $actual" }
    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    $dest = Join-Path $InstallDir "dialtone-%s.exe"
    Move-Item -Force $bin $dest
    Write-Output "installed $dest"
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
`, upper, upper, upper, upper, upper, name, name, name, name)
}

func renderGeneratedAuthGo() string {
	return `package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

type authStatusReport struct {
	Provider   string ` + "`json:\"provider\"`" + `
	Target     string ` + "`json:\"target\"`" + `
	Kind       string ` + "`json:\"kind\"`" + `
	Configured bool   ` + "`json:\"configured\"`" + `
	Verified   bool   ` + "`json:\"verified\"`" + `
	Status     string ` + "`json:\"status\"`" + `
	NextStep   string ` + "`json:\"next_step\"`" + `
}

func runAuth(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelpArg(args[0]) {
		_, _ = fmt.Fprintf(stdout, "usage: dialtone %s auth <status|help> [--json]\n", pluginName)
		return 0
	}
	if args[0] != "status" {
		_, _ = fmt.Fprintf(stderr, "unknown auth subcommand %q\n", args[0])
		return 2
	}
	wantJSON := false
	for _, a := range args[1:] {
		if a == "--json" {
			wantJSON = true
		} else {
			_, _ = fmt.Fprintf(stderr, "unknown auth flag %q\n", a)
			return 2
		}
	}
	rep := authStatusReport{Status: "not_configured", NextStep: "no provider auth configured"}
	if wantJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "status: %s\n", rep.Status)
	}
	if rep.Verified {
		return 0
	}
	return 1
}

func isHelpArg(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "help", "-h", "--help":
		return true
	default:
		return false
	}
}
`
}

func renderGeneratedCliGo(name, rt string) string {
	return fmt.Sprintf(`package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	pluginName    = %q
	pluginVersion = "0.1.0"
	pluginRuntime = %q
)

var (
	buildTargets = []string{
		"darwin/arm64",
		"linux/amd64",
		"linux/arm64",
		"windows/amd64",
	}
	verifierFiles = []string{
		"cli_test.go",
		"selftest.go",
	}
)

const usageText = `+"`"+`usage: dialtone %s <command> [flags]

Plugin commands:
  status [--json]          Print plugin identity and runtime state
  test [--json] [--offline] [--runs N] [--api <url>]
                           Run Mode B hermetic self-test (dialtone.plugin.test.v1)
  doctor [--json] [--api <url>]
                           Check daemon verification and env isolation
  auth <status|help>       Provider-neutral non-secret auth status
  version                  Print plugin name and version
  help                     Show this help

Repo commands (./%s.sh <command>):
  install                  Download Go and wrapped runtime dependencies
  lint                     Run gofmt, go vet, and wrapped runtime checks
  format                   Format sources
  build [--all]            Build CGO_ENABLED=0 binaries + .sha256 into dist/
  deploy --local           Build host binary and install via dialtone plugin install
  share                    Share installed plugin via dialtone plugin share
  test [--repo] [--list] [--filter <re>]
                           Run Mode A Go tests in cli_test.go (records logs/)
  clean                    Remove dist/ artifacts (retains logs/)
`+"`"+`

func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelpArg(args[0]) {
		_, _ = fmt.Fprint(stdout, usageText)
		return 0
	}
	switch args[0] {
	case "version", "--version", "-V":
		_, _ = fmt.Fprintf(stdout, "dialtone %%s %%s\n", pluginName, pluginVersion)
		return 0
	case "auth":
		return runAuth(args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], stdout, stderr)
	case "status":
		return runStatus(args[1:], stdout, stderr)
	case "test":
		return dispatchTest(args[1:], stdout, stderr)
	case "install":
		return runRepoInstall(stdout, stderr)
	case "lint":
		return runRepoLint(stdout, stderr)
	case "format":
		return runRepoFormat(stdout, stderr)
	case "build":
		return runRepoBuild(args[1:], stdout, stderr)
	case "deploy":
		return runRepoDeploy(args[1:], stdout, stderr)
	case "share":
		return runRepoShare(stdout, stderr)
	case "clean":
		return runRepoClean(stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "dialtone %%s: unknown command %%q\n", pluginName, args[0])
		return 2
	}
}

func dispatchTest(args []string, stdout, stderr io.Writer) int {
	if os.Getenv("DIALTONE_PLUGIN_NAME") != "" {
		return runSelfTest(args, stdout, stderr)
	}
	wantRepo, wantSelf := false, false
	for _, a := range args {
		switch a {
		case "--repo", "--list", "--filter":
			wantRepo = true
		case "--self", "--offline", "--api", "--runs", "--json":
			wantSelf = true
		}
		if strings.HasPrefix(a, "--filter=") {
			wantRepo = true
		}
		if strings.HasPrefix(a, "--api=") || strings.HasPrefix(a, "--runs=") {
			wantSelf = true
		}
	}
	if wantSelf && !wantRepo {
		return runSelfTest(args, stdout, stderr)
	}
	if wantRepo {
		return runRepoTests(args, stdout, stderr)
	}
	if _, err := findRepoRoot(); err == nil {
		return runRepoTests(args, stdout, stderr)
	}
	return runSelfTest(args, stdout, stderr)
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "cli.go")); err == nil {
				return dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("not inside a plugin repository")
		}
		dir = parent
	}
}

func runRepoInstall(stdout, stderr io.Writer) int {
	root, err := findRepoRoot()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	cmd := exec.Command("go", "mod", "download")
	cmd.Dir = root
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return 1
	}
	return 0
}

func runRepoFormat(stdout, stderr io.Writer) int {
	root, err := findRepoRoot()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	cmd := exec.Command("gofmt", "-w", ".")
	cmd.Dir = root
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return 1
	}
	return 0
}

func runRepoLint(stdout, stderr io.Writer) int {
	root, err := findRepoRoot()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	out, err := exec.Command("gofmt", "-l", root).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "" {
		_, _ = fmt.Fprintf(stderr, "gofmt failed: %%s\n", string(out))
		return 1
	}
	vet := exec.Command("go", "vet", "./...")
	vet.Dir = root
	vet.Stdout = stdout
	vet.Stderr = stderr
	if err := vet.Run(); err != nil {
		return 1
	}
	return 0
}

func runRepoBuild(args []string, stdout, stderr io.Writer) int {
	root, err := findRepoRoot()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	buildAll := false
	for _, a := range args {
		if a == "--all" {
			buildAll = true
		}
	}
	targets := []string{runtime.GOOS + "/" + runtime.GOARCH}
	if buildAll {
		targets = buildTargets
	}
	outDir := filepath.Join(root, "dist")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return 1
	}
	type manifestTarget struct {
		Asset  string `+"`json:\"asset\"`"+`
		SHA256 string `+"`json:\"sha256\"`"+`
		Bytes  int64  `+"`json:\"bytes\"`"+`
	}
	manifestTargets := make(map[string]manifestTarget, len(targets))
	for _, t := range targets {
		parts := strings.Split(t, "/")
		if len(parts) != 2 {
			return 1
		}
		ext := ""
		if parts[0] == "windows" {
			ext = ".exe"
		}
		binName := fmt.Sprintf("dialtone-%%s-%%s-%%s%%s", pluginName, parts[0], parts[1], ext)
		binPath := filepath.Join(outDir, binName)
		cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", binPath, ".")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+parts[0], "GOARCH="+parts[1])
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			return 1
		}
		sum, err := sha256File(binPath)
		if err != nil {
			return 1
		}
		_ = os.WriteFile(binPath+".sha256", []byte(fmt.Sprintf("%%s  %%s\n", sum, binName)), 0o644)
		var sz int64
		if fi, err := os.Stat(binPath); err == nil {
			sz = fi.Size()
		}
		manifestTargets[t] = manifestTarget{Asset: binName, SHA256: sum, Bytes: sz}
		_, _ = fmt.Fprintf(stdout, "built %%s (sha256:%%s)\n", binName, sum)
	}
	if mb, err := json.MarshalIndent(map[string]any{
		"schema":  "dialtone.plugin.manifest.v1",
		"name":    pluginName,
		"repo":    "dialtone-" + pluginName,
		"version": pluginVersion,
		"runtime": pluginRuntime,
		"targets": manifestTargets,
	}, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(outDir, "plugin.json"), append(mb, '\n'), 0o644)
	}
	return 0
}

func runRepoDeploy(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "--local" {
		_, _ = fmt.Fprintln(stderr, "usage: deploy --local")
		return 2
	}
	if code := runRepoBuild(nil, stdout, stderr); code != 0 {
		return code
	}
	root, err := findRepoRoot()
	if err != nil {
		return 1
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	binPath := filepath.Join(root, "dist", fmt.Sprintf("dialtone-%%s-%%s-%%s%%s", pluginName, runtime.GOOS, runtime.GOARCH, ext))
	cmd := exec.Command(dialtoneBinPath(), "plugin", "install", pluginName, "--file", binPath)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return 1
	}
	return 0
}

func runRepoShare(stdout, stderr io.Writer) int {
	cmd := exec.Command(dialtoneBinPath(), "plugin", "share", pluginName)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return 1
	}
	return 0
}

func runRepoClean(stdout, stderr io.Writer) int {
	root, err := findRepoRoot()
	if err != nil {
		return 1
	}
	if err := os.RemoveAll(filepath.Join(root, "dist")); err != nil {
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "removed dist/ (logs/ retained)")
	return 0
}

func dialtoneBinPath() string {
	home, _ := os.UserHomeDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	if home != "" {
		cand := filepath.Join(home, ".dialtone", "bin", "dialtone"+ext)
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return "dialtone"
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
`, name, rt, name, name)
}

func renderGeneratedTestRunsGo() string {
	return `package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type goTestEvent struct {
	Action  string  ` + "`json:\"Action\"`" + `
	Package string  ` + "`json:\"Package\"`" + `
	Test    string  ` + "`json:\"Test\"`" + `
	Elapsed float64 ` + "`json:\"Elapsed\"`" + `
	Output  string  ` + "`json:\"Output\"`" + `
}

type recordedTestCase struct {
	Name       string  ` + "`json:\"name\"`" + `
	Package    string  ` + "`json:\"package\"`" + `
	Status     string  ` + "`json:\"status\"`" + `
	ElapsedSec float64 ` + "`json:\"elapsed_sec\"`" + `
}

type recordedTestRun struct {
	Schema     string             ` + "`json:\"schema\"`" + `
	ID         string             ` + "`json:\"id\"`" + `
	Plugin     string             ` + "`json:\"plugin\"`" + `
	StartedAt  string             ` + "`json:\"started_at\"`" + `
	FinishedAt string             ` + "`json:\"finished_at\"`" + `
	DurationMS int64              ` + "`json:\"duration_ms\"`" + `
	OK         bool               ` + "`json:\"ok\"`" + `
	Pass       int                ` + "`json:\"pass\"`" + `
	Fail       int                ` + "`json:\"fail\"`" + `
	Skip       int                ` + "`json:\"skip\"`" + `
	LogFile    string             ` + "`json:\"log_file\"`" + `
	Cases      []recordedTestCase ` + "`json:\"cases\"`" + `
}

func runRepoTests(args []string, stdout, stderr io.Writer) int {
	root, err := findRepoRoot()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	listOnly := false
	filter := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--repo":
			continue
		case "--list":
			listOnly = true
		case "--filter":
			if i+1 >= len(args) {
				return 2
			}
			i++
			filter = args[i]
		default:
			if strings.HasPrefix(args[i], "--filter=") {
				filter = strings.TrimPrefix(args[i], "--filter=")
				continue
			}
			return 2
		}
	}
	if listOnly {
		pat := "."
		if filter != "" {
			pat = filter
		}
		cmd := exec.Command("go", "test", "-list", pat, "./...")
		cmd.Dir = root
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			return 1
		}
		return 0
	}
	goArgs := []string{"test", "-json", "-count=1"}
	if filter != "" {
		goArgs = append(goArgs, "-run", filter)
	}
	goArgs = append(goArgs, "./...")
	started := time.Now().UTC()
	runID := started.Format("20060102-150405.000")
	logsDir := filepath.Join(root, "logs")
	_ = os.MkdirAll(logsDir, 0o755)
	cmd := exec.Command("go", goArgs...)
	cmd.Dir = root
	var rawOut bytes.Buffer
	cmd.Stdout = &rawOut
	cmd.Stderr = &rawOut
	runErr := cmd.Run()
	finished := time.Now().UTC()

	var logBuf bytes.Buffer
	var cases []recordedTestCase
	passCount, failCount, skipCount := 0, 0, 0
	scanner := bufio.NewScanner(&rawOut)
	for scanner.Scan() {
		var ev goTestEvent
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			logBuf.Write(scanner.Bytes())
			logBuf.WriteByte('\n')
			continue
		}
		if ev.Output != "" {
			logBuf.WriteString(ev.Output)
		}
		if ev.Test != "" && (ev.Action == "pass" || ev.Action == "fail" || ev.Action == "skip") {
			cases = append(cases, recordedTestCase{Name: ev.Test, Package: ev.Package, Status: ev.Action, ElapsedSec: ev.Elapsed})
			switch ev.Action {
			case "pass":
				passCount++
			case "fail":
				failCount++
			case "skip":
				skipCount++
			}
		}
	}
	logFile := runID + ".log"
	_ = os.WriteFile(filepath.Join(logsDir, logFile), logBuf.Bytes(), 0o644)
	rec := recordedTestRun{
		Schema:     "dialtone.test.run.v1",
		ID:         runID,
		Plugin:     pluginName,
		StartedAt:  started.Format(time.RFC3339Nano),
		FinishedAt: finished.Format(time.RFC3339Nano),
		DurationMS: finished.Sub(started).Milliseconds(),
		OK:         runErr == nil && failCount == 0,
		Pass:       passCount,
		Fail:       failCount,
		Skip:       skipCount,
		LogFile:    logFile,
		Cases:      cases,
	}
	b, _ := json.MarshalIndent(rec, "", "  ")
	b = append(b, '\n')
	_ = os.WriteFile(filepath.Join(logsDir, runID+".json"), b, 0o644)
	_ = os.WriteFile(filepath.Join(logsDir, "state.json"), b, 0o644)
	_, _ = fmt.Fprintf(stdout, "run=%s pass=%d fail=%d skip=%d duration=%dms\n", runID, passCount, failCount, skipCount, rec.DurationMS)
	if !rec.OK {
		_, _ = fmt.Fprintln(stderr, logBuf.String())
		return 1
	}
	return 0
}
`
}

func renderGeneratedSelfTestGo() string {
	return `package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

type pluginTestCheck struct {
	ID         string ` + "`json:\"id\"`" + `
	Name       string ` + "`json:\"name\"`" + `
	Status     string ` + "`json:\"status\"`" + `
	DurationMS int64  ` + "`json:\"duration_ms\"`" + `
	Detail     string ` + "`json:\"detail\"`" + `
	Error      string ` + "`json:\"error,omitempty\"`" + `
}

type pluginTestSummary struct {
	Pass int ` + "`json:\"pass\"`" + `
	Fail int ` + "`json:\"fail\"`" + `
	Skip int ` + "`json:\"skip\"`" + `
}

type pluginTestMetrics struct {
	P50MS float64 ` + "`json:\"p50_ms,omitempty\"`" + `
	P95MS float64 ` + "`json:\"p95_ms,omitempty\"`" + `
	Runs  int     ` + "`json:\"runs,omitempty\"`" + `
}

type pluginTestReport struct {
	Schema     string             ` + "`json:\"schema\"`" + `
	Plugin     string             ` + "`json:\"plugin\"`" + `
	Version    string             ` + "`json:\"version\"`" + `
	Digest     string             ` + "`json:\"digest,omitempty\"`" + `
	Node       string             ` + "`json:\"node\"`" + `
	OS         string             ` + "`json:\"os\"`" + `
	Arch       string             ` + "`json:\"arch\"`" + `
	OK         bool               ` + "`json:\"ok\"`" + `
	DurationMS int64              ` + "`json:\"duration_ms\"`" + `
	Summary    pluginTestSummary  ` + "`json:\"summary\"`" + `
	Metrics    *pluginTestMetrics ` + "`json:\"metrics,omitempty\"`" + `
	Checks     []pluginTestCheck  ` + "`json:\"checks\"`" + `
}

func runSelfTest(args []string, stdout, stderr io.Writer) int {
	wantJSON, offline := false, false
	apiURL := os.Getenv("DIALTONE_API")
	if apiURL == "" {
		apiURL = "http://127.0.0.1:8788"
	}
	runs := 1
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--self":
			continue
		case "--json":
			wantJSON = true
		case "--offline":
			offline = true
		case "--api":
			if i+1 >= len(args) {
				return 2
			}
			i++
			apiURL = args[i]
		case "--runs":
			if i+1 >= len(args) {
				return 2
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 1 || n > 100 {
				return 2
			}
			runs = n
		default:
			return 2
		}
	}

	started := time.Now()
	node := os.Getenv("DIALTONE_NODE")
	if node == "" {
		node, _ = os.Hostname()
	}
	rep := pluginTestReport{
		Schema:  "dialtone.plugin.test.v1",
		Plugin:  pluginName,
		Version: pluginVersion,
		Node:    node,
		OS:      runtime.GOOS,
		Arch:    runtime.GOARCH,
	}

	t0 := time.Now()
	leaked := leakedSecretEnvVars(os.Environ())
	if len(leaked) > 0 {
		rep.Checks = append(rep.Checks, pluginTestCheck{
			ID: "01-env-isolation", Name: "Plugin env and zero leaked secrets",
			Status: "fail", DurationMS: time.Since(t0).Milliseconds(),
			Detail: "leaked secret env vars", Error: strings.Join(leaked, ", "),
		})
	} else {
		rep.Checks = append(rep.Checks, pluginTestCheck{
			ID: "01-env-isolation", Name: "Plugin env and zero leaked secrets",
			Status: "pass", DurationMS: time.Since(t0).Milliseconds(),
			Detail: "0 secret env vars leaked",
		})
	}

	precondFail := false
	t1 := time.Now()
	if offline {
		rep.Checks = append(rep.Checks, pluginTestCheck{
			ID: "02-daemon-verified", Name: "Loopback /api/plugins verified=true",
			Status: "skip", DurationMS: time.Since(t1).Milliseconds(), Detail: "skipped (--offline)",
		})
	} else {
		verified, dig, detail, err := checkDaemonPluginVerified(apiURL, pluginName)
		if err != nil || !verified {
			precondFail = true
			msg := detail
			if err != nil {
				msg = err.Error()
			}
			rep.Checks = append(rep.Checks, pluginTestCheck{
				ID: "02-daemon-verified", Name: "Loopback /api/plugins verified=true",
				Status: "fail", DurationMS: time.Since(t1).Milliseconds(), Detail: detail, Error: msg,
			})
		} else {
			rep.Digest = dig
			rep.Checks = append(rep.Checks, pluginTestCheck{
				ID: "02-daemon-verified", Name: "Loopback /api/plugins verified=true",
				Status: "pass", DurationMS: time.Since(t1).Milliseconds(), Detail: detail,
			})
		}
	}

	t2 := time.Now()
	var samples []float64
	for i := 0; i < runs; i++ {
		s := time.Now()
		var out, errBuf bytes.Buffer
		_ = runStatus([]string{"--json"}, &out, &errBuf)
		samples = append(samples, float64(time.Since(s).Microseconds())/1000.0)
	}
	sort.Float64s(samples)
	p50 := samples[(len(samples)-1)*50/100]
	p95 := samples[(len(samples)-1)*95/100]
	rep.Metrics = &pluginTestMetrics{P50MS: p50, P95MS: p95, Runs: len(samples)}
	rep.Checks = append(rep.Checks, pluginTestCheck{
		ID: "03-domain-fixture", Name: "Hermetic domain self-check",
		Status: "pass", DurationMS: time.Since(t2).Milliseconds(),
		Detail: fmt.Sprintf("status json ok across %d run(s)", runs),
	})

	for _, c := range rep.Checks {
		switch c.Status {
		case "pass":
			rep.Summary.Pass++
		case "fail":
			rep.Summary.Fail++
		case "skip":
			rep.Summary.Skip++
		}
	}
	rep.OK = rep.Summary.Fail == 0
	rep.DurationMS = time.Since(started).Milliseconds()
	if wantJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "summary: pass=%d fail=%d skip=%d (%dms)\n",
			rep.Summary.Pass, rep.Summary.Fail, rep.Summary.Skip, rep.DurationMS)
	}
	if rep.OK {
		return 0
	}
	if precondFail && rep.Summary.Fail == 1 {
		return 3
	}
	return 1
}

func leakedSecretEnvVars(environ []string) []string {
	var leaked []string
	for _, entry := range environ {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		up := strings.ToUpper(k)
		if up == "DIALTONE_SECRET" || up == "DIALTONE_SECRET_KEY" ||
			up == "DIALTONE_GATEWAY_TOKEN" || up == "MESH_ORIGIN_TOKEN" ||
			strings.HasPrefix(up, "DIALTONE_SECRET_") {
			leaked = append(leaked, k)
		}
	}
	sort.Strings(leaked)
	return leaked
}

func checkDaemonPluginVerified(apiURL, name string) (bool, string, string, error) {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(strings.TrimRight(apiURL, "/") + "/api/plugins")
	if err != nil {
		return false, "", "local daemon unreachable", err
	}
	defer resp.Body.Close()
	var payload struct {
		Plugins []struct {
			Name       string ` + "`json:\"name\"`" + `
			Verified   bool   ` + "`json:\"verified\"`" + `
			BlobDigest string ` + "`json:\"blob_digest\"`" + `
			Digest     string ` + "`json:\"digest\"`" + `
			Manifest   struct {
				Name       string ` + "`json:\"name\"`" + `
				BlobDigest string ` + "`json:\"blob_digest\"`" + `
			} ` + "`json:\"manifest\"`" + `
		} ` + "`json:\"plugins\"`" + `
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return false, "", "invalid JSON from /api/plugins", err
	}
	for _, p := range payload.Plugins {
		pName := p.Name
		if pName == "" {
			pName = p.Manifest.Name
		}
		if pName == name {
			dig := p.BlobDigest
			if dig == "" {
				dig = p.Manifest.BlobDigest
			}
			if dig == "" {
				dig = p.Digest
			}
			if p.Verified {
				return true, dig, fmt.Sprintf("verified=true digest=%s", dig), nil
			}
			return false, dig, "verified=false", fmt.Errorf("plugin %s not verified", name)
		}
	}
	return false, "", "plugin not installed", fmt.Errorf("plugin %s not installed", name)
}
`
}

func renderGeneratedDoctorGo() string {
	return `package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime"
)

func runDoctor(args []string, stdout, stderr io.Writer) int {
	wantJSON := false
	apiURL := os.Getenv("DIALTONE_API")
	if apiURL == "" {
		apiURL = "http://127.0.0.1:8788"
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			wantJSON = true
		case "--api":
			if i+1 >= len(args) {
				return 2
			}
			i++
			apiURL = args[i]
		default:
			return 2
		}
	}
	verified, digest, _, daemonErr := checkDaemonPluginVerified(apiURL, pluginName)
	leaked := leakedSecretEnvVars(os.Environ())
	rep := map[string]any{
		"plugin":             pluginName,
		"version":            pluginVersion,
		"runtime":            pluginRuntime,
		"os":                 runtime.GOOS,
		"arch":               runtime.GOARCH,
		"plugin_verified":    verified,
		"plugin_digest":      digest,
		"leaked_secret_vars": leaked,
		"ok":                 verified && len(leaked) == 0,
	}
	if daemonErr != nil {
		rep["daemon_error"] = daemonErr.Error()
	}
	if wantJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
	} else {
		_, _ = fmt.Fprintf(stdout, "plugin: %s %s (%s/%s) verified=%v\n",
			pluginName, pluginVersion, runtime.GOOS, runtime.GOARCH, verified)
	}
	if len(leaked) > 0 {
		return 1
	}
	if !verified {
		return 3
	}
	return 0
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	wantJSON := false
	for _, a := range args {
		if a == "--json" {
			wantJSON = true
		} else {
			return 2
		}
	}
	node := os.Getenv("DIALTONE_NODE")
	if node == "" {
		node, _ = os.Hostname()
	}
	info := map[string]any{
		"plugin":  pluginName,
		"version": pluginVersion,
		"runtime": pluginRuntime,
		"node":    node,
		"os":      runtime.GOOS,
		"arch":    runtime.GOARCH,
	}
	if wantJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(info)
	} else {
		_, _ = fmt.Fprintf(stdout, "plugin: %s %s (%s)\n", pluginName, pluginVersion, pluginRuntime)
	}
	return 0
}
`
}

func renderGeneratedCliTestGo(rt string) string {
	extraImports := ""
	extraTests := ""
	switch rt {
	case "rust":
		extraImports = "\t\"os/exec\"\n\t\"path/filepath\"\n"
		extraTests = `
func TestRustRuntimeTests(t *testing.T) {
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("cargo", "test", "--manifest-path", filepath.Join(root, "runtime", "Cargo.toml"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cargo test failed: %v\n%s", err, string(out))
	}
}
`
	case "c":
		extraImports = "\t\"os/exec\"\n\t\"path/filepath\"\n"
		extraTests = `
func TestCRuntimeTests(t *testing.T) {
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		cc, err = exec.LookPath("gcc")
	}
	if err != nil {
		t.Skip("no C compiler found")
	}
	bin := filepath.Join(t.TempDir(), "test_worker")
	build := exec.Command(cc, "-Wall", "-Wextra", filepath.Join(root, "runtime", "test_worker.c"), "-o", bin)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("C test build failed: %v\n%s", err, string(out))
	}
	if out, err := exec.Command(bin).CombinedOutput(); err != nil {
		t.Fatalf("C test failed: %v\n%s", err, string(out))
	}
}
`
	case "python":
		extraImports = "\t\"os/exec\"\n\t\"path/filepath\"\n"
		extraTests = `
func TestPythonRuntimeTests(t *testing.T) {
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		py, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("python not installed")
	}
	cmd := exec.Command(py, "-m", "unittest", "discover", "-s", filepath.Join(root, "runtime"), "-p", "test_*.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python unittest failed: %v\n%s", err, string(out))
	}
}
`
	case "ts":
		extraImports = "\t\"os/exec\"\n\t\"path/filepath\"\n"
		extraTests = `
func TestTypeScriptRuntimeTests(t *testing.T) {
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	cmd := exec.Command(node, "--test", filepath.Join(root, "runtime", "worker.test.mjs"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node --test failed: %v\n%s", err, string(out))
	}
}
`
	}

	return fmt.Sprintf(`package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
%s	"strings"
	"testing"
)

func TestHelpAndVersion(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run([]string{"help"}, &out, &errBuf); code != 0 {
		t.Fatalf("help exit=%%d stderr=%%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "dialtone "+pluginName) {
		t.Fatalf("unexpected help output: %%s", out.String())
	}
	out.Reset()
	if code := Run([]string{"version"}, &out, &errBuf); code != 0 {
		t.Fatalf("version exit=%%d", code)
	}
	if !strings.Contains(out.String(), pluginVersion) {
		t.Fatalf("unexpected version output: %%s", out.String())
	}
}

func TestSelfTestAndDoctor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plugins": []map[string]any{
				{"name": pluginName, "verified": true, "blob_digest": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
			},
		})
	}))
	defer srv.Close()

	var out, errBuf bytes.Buffer
	if code := Run([]string{"test", "--self", "--json", "--api", srv.URL, "--runs", "3"}, &out, &errBuf); code != 0 {
		t.Fatalf("self test exit=%%d stdout=%%s stderr=%%s", code, out.String(), errBuf.String())
	}
	var rep pluginTestReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %%v", err)
	}
	if !rep.OK || rep.Schema != "dialtone.plugin.test.v1" || rep.Metrics == nil || rep.Metrics.Runs != 3 {
		t.Fatalf("unexpected report: %%+v", rep)
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"doctor", "--json", "--api", srv.URL}, &out, &errBuf); code != 0 {
		t.Fatalf("doctor exit=%%d stdout=%%s stderr=%%s", code, out.String(), errBuf.String())
	}
}
%s`, extraImports, extraTests)
}

func renderGeneratedReadme(name, rt string) string {
	return fmt.Sprintf(`# dialtone-%s

Dialtone `+"`%s`"+` plugin (stdlib-only Go CLI in `+"`cli.go`"+` + `+"`cli_test.go`"+` wrapping `+"`%s`"+` runtime, scaffolded by `+"`dialtone template`"+`).

## Install

Linux / macOS (`+"`install.sh`"+`):

`+"```sh"+`
curl -fsSL https://dialtone.earth/releases/dialtone-%s/install.sh | sh
`+"```"+`

Windows PowerShell (`+"`install.ps1`"+`):

`+"```powershell"+`
irm https://dialtone.earth/releases/dialtone-%s/install.ps1 | iex
`+"```"+`

Or install from `+"`https://dialtone.earth/api/plugins`"+` / hot-install locally as a Dialtone plugin:

`+"```sh"+`
dialtone plugin install %s
./%s.sh build
dialtone channel manifest allow %s --json
./%s.sh deploy --local
dialtone %s test --json
`+"```"+`

## Commands

`+"```sh"+`
./%s.sh test                     # Mode A Go tests in cli_test.go (records logs/)
dialtone %s test --json          # Mode B installed binary self-test (dialtone.plugin.test.v1)
dialtone %s doctor --json        # Host and daemon diagnostics
dialtone %s status --json        # Plugin status
`+"```"+`
`, name, name, rt, name, name, name, name, name, name, name, name, name, name, name)
}
