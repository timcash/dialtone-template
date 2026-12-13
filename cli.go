package main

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

// Plugin identity, wrapped runtime, build matrix, and verifier files live in Go
// code (not a JSON config file), matching the timcash/template pattern.
const (
	pluginName    = "template"
	pluginVersion = "0.1.0"
	pluginRuntime = "go"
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

const usageText = `usage: dialtone template <command> [flags]

Plugin commands (work anywhere after install, zero Go toolchain required):
  new <name> --dir <path> [--runtime go|rust|c|python|ts]
                           Scaffold a new dialtone-<name> Go CLI plugin repo
  check <dir> [--json]     Audit a plugin repo against the Go CLI template contract
  test [--json] [--offline] [--runs N] [--api <url>]
                           Run Mode B hermetic self-test (dialtone.plugin.test.v1)
  doctor [--json] [--api <url>]
                           Diagnose host OS/arch, daemon verification, and env isolation
  status [--json]          Print plugin identity, version, runtime, and channel state
  auth <status|help>       Provider-neutral non-secret auth status (exit 0/1/2)
  version                  Print plugin name and version
  help                     Show this help

Repo dev and packaging commands (run inside a plugin repo via ./template.sh):
  install                  Download Go modules and wrapped runtime dependencies
  lint                     Run gofmt, go vet, wrapped runtime checks, and audit
  format                   Format Go (and wrapped runtime) sources in place
  build [--all] [--out <dir>]
                           Compile CGO_ENABLED=0 binaries + .sha256 checksums into dist/
  deploy --local           Build host binary and run dialtone plugin install template --file
  share                    Run dialtone plugin share template
  test [--repo] [--list] [--filter <re>]
                           Run Mode A Go tests in cli_test.go (records logs/<id>.{json,log})
  clean                    Remove dist/ build artifacts (retains logs/)
`

func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelpArg(args[0]) {
		_, _ = fmt.Fprint(stdout, usageText)
		return 0
	}

	switch args[0] {
	case "version", "--version", "-V":
		_, _ = fmt.Fprintf(stdout, "dialtone %s %s\n", pluginName, pluginVersion)
		return 0
	case "logs":
		return runLogsCmd(args[1:], stdout, stderr)
	case "auth":
		return runAuth(args[1:], stdout, stderr)
	case "new":
		rc := runNew(args[1:], stdout, stderr)
		if rc == 0 {
			emitPluginEvent("info", "event", "PLUGIN_SCAFFOLD", "Scaffolded new Dialtone plugin repo", strings.Join(args[1:], " "))
		}
		return rc
	case "check":
		return runCheck(args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], stdout, stderr)
	case "status":
		return runStatus(args[1:], stdout, stderr)
	case "test":
		return dispatchTest(args[1:], stdout, stderr)
	case "install":
		rc := runRepoInstall(stdout, stderr)
		if rc == 0 {
			emitPluginEvent("info", "install", "PLUGIN_INSTALL", fmt.Sprintf("Installed %s %s dependencies", pluginName, pluginVersion), "")
		} else {
			emitPluginEvent("error", "error", "PLUGIN_INSTALL_ERR", fmt.Sprintf("Failed installing %s %s (exit %d)", pluginName, pluginVersion, rc), "")
		}
		return rc
	case "lint":
		return runRepoLint(stdout, stderr)
	case "format":
		return runRepoFormat(stdout, stderr)
	case "build":
		return runRepoBuild(args[1:], stdout, stderr)
	case "deploy":
		rc := runRepoDeploy(args[1:], stdout, stderr)
		if rc == 0 {
			emitPluginEvent("info", "install", "PLUGIN_DEPLOY", fmt.Sprintf("Deployed %s %s locally", pluginName, pluginVersion), "")
		} else {
			emitPluginEvent("error", "error", "PLUGIN_DEPLOY_ERR", fmt.Sprintf("Deploy of %s %s failed (exit %d)", pluginName, pluginVersion, rc), "")
		}
		return rc
	case "share":
		return runRepoShare(stdout, stderr)
	case "clean":
		return runRepoClean(stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "dialtone %s: unknown command %q\n\n%s", pluginName, args[0], usageText)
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
			return "", fmt.Errorf("not inside a dialtone plugin repository (missing go.mod and cli.go)")
		}
		dir = parent
	}
}

// runWrappedRuntimeCommand delegates install/format/lint/build for optional
// non-Go code under runtime/ without ever letting runtime code shell back to Go.
func runWrappedRuntimeCommand(root, phase string, stdout, stderr io.Writer) error {
	rtDir := filepath.Join(root, "runtime")
	if _, err := os.Stat(rtDir); err != nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(rtDir, "Cargo.toml")); err == nil {
		var cmd *exec.Cmd
		switch phase {
		case "install":
			cmd = exec.Command("cargo", "fetch")
		case "format":
			cmd = exec.Command("cargo", "fmt", "--all")
		case "lint":
			cmd = exec.Command("cargo", "check")
		case "build":
			cmd = exec.Command("cargo", "build", "--release")
		}
		if cmd != nil {
			cmd.Dir = rtDir
			cmd.Stdout = stdout
			cmd.Stderr = stderr
			return cmd.Run()
		}
	}
	return nil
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
		_, _ = fmt.Fprintf(stderr, "install failed: %v\n", err)
		return 1
	}
	if err := runWrappedRuntimeCommand(root, "install", stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "wrapped runtime install failed: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "dependencies ready")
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
		_, _ = fmt.Fprintf(stderr, "format failed: %v\n", err)
		return 1
	}
	if err := runWrappedRuntimeCommand(root, "format", stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "wrapped runtime format failed: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintln(stdout, "formatted sources")
	return 0
}

func runRepoLint(stdout, stderr io.Writer) int {
	root, err := findRepoRoot()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	out, err := exec.Command("gofmt", "-l", root).CombinedOutput()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gofmt check failed: %v\n%s\n", err, string(out))
		return 1
	}
	if unformatted := strings.TrimSpace(string(out)); unformatted != "" {
		_, _ = fmt.Fprintf(stderr, "unformatted Go files:\n%s\n", unformatted)
		return 1
	}
	vet := exec.Command("go", "vet", "./...")
	vet.Dir = root
	vet.Stdout = stdout
	vet.Stderr = stderr
	if err := vet.Run(); err != nil {
		_, _ = fmt.Fprintf(stderr, "go vet failed: %v\n", err)
		return 1
	}
	if err := runWrappedRuntimeCommand(root, "lint", stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "wrapped runtime lint failed: %v\n", err)
		return 1
	}
	rep, err := auditPluginDir(root)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "audit failed: %v\n", err)
		return 1
	}
	if !rep.OK {
		for _, c := range rep.Checks {
			if c.Status == "fail" {
				_, _ = fmt.Fprintf(stderr, "lint fail [%s]: %s (%s)\n", c.ID, c.Name, c.Error)
			}
		}
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "lint passed (loc=%d files=%d abstractions=%d)\n",
		rep.Metrics.LOC, rep.Metrics.Files, rep.Metrics.Abstractions)
	return 0
}

func runRepoBuild(args []string, stdout, stderr io.Writer) int {
	root, err := findRepoRoot()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	buildAll := false
	outDir := filepath.Join(root, "dist")
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--all":
			buildAll = true
		case "--out":
			if i+1 >= len(args) {
				_, _ = fmt.Fprintln(stderr, "--out requires a directory")
				return 2
			}
			i++
			outDir = args[i]
		default:
			_, _ = fmt.Fprintf(stderr, "unknown build flag %q\n", args[i])
			return 2
		}
	}

	if err := runWrappedRuntimeCommand(root, "build", stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "wrapped runtime build failed: %v\n", err)
		return 1
	}

	targets := []string{runtime.GOOS + "/" + runtime.GOARCH}
	if buildAll {
		targets = buildTargets
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		_, _ = fmt.Fprintf(stderr, "mkdir %s: %v\n", outDir, err)
		return 1
	}

	type manifestTarget struct {
		Asset  string `json:"asset"`
		SHA256 string `json:"sha256"`
		Bytes  int64  `json:"bytes"`
	}
	manifestTargets := make(map[string]manifestTarget, len(targets))
	for _, t := range targets {
		parts := strings.Split(t, "/")
		if len(parts) != 2 {
			_, _ = fmt.Fprintf(stderr, "invalid target %q\n", t)
			return 1
		}
		goos, goarch := parts[0], parts[1]
		ext := ""
		if goos == "windows" {
			ext = ".exe"
		}
		binName := fmt.Sprintf("dialtone-%s-%s-%s%s", pluginName, goos, goarch, ext)
		binPath := filepath.Join(outDir, binName)
		cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", binPath, ".")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			_, _ = fmt.Fprintf(stderr, "build %s failed: %v\n", t, err)
			return 1
		}
		sum, err := sha256File(binPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "checksum %s: %v\n", binName, err)
			return 1
		}
		if err := os.WriteFile(binPath+".sha256", []byte(fmt.Sprintf("%s  %s\n", sum, binName)), 0o644); err != nil {
			_, _ = fmt.Fprintf(stderr, "write sha256: %v\n", err)
			return 1
		}
		var sz int64
		if fi, err := os.Stat(binPath); err == nil {
			sz = fi.Size()
		}
		manifestTargets[t] = manifestTarget{Asset: binName, SHA256: sum, Bytes: sz}
		_, _ = fmt.Fprintf(stdout, "built %s (sha256:%s)\n", binName, sum)
	}
	manifestBytes, err := json.MarshalIndent(map[string]any{
		"schema":  "dialtone.plugin.manifest.v1",
		"name":    pluginName,
		"repo":    "dialtone-" + pluginName,
		"version": pluginVersion,
		"runtime": pluginRuntime,
		"targets": manifestTargets,
	}, "", "  ")
	if err == nil {
		_ = os.WriteFile(filepath.Join(outDir, "plugin.json"), append(manifestBytes, '\n'), 0o644)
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
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	binPath := filepath.Join(root, "dist", fmt.Sprintf("dialtone-%s-%s-%s%s", pluginName, runtime.GOOS, runtime.GOARCH, ext))
	cmd := exec.Command(dialtoneBinPath(), "plugin", "install", pluginName, "--file", binPath)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		_, _ = fmt.Fprintf(stderr, "dialtone plugin install %s failed: %v\n", pluginName, err)
		return 1
	}
	return 0
}

func runRepoShare(stdout, stderr io.Writer) int {
	cmd := exec.Command(dialtoneBinPath(), "plugin", "share", pluginName)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		_, _ = fmt.Fprintf(stderr, "dialtone plugin share %s failed: %v\n", pluginName, err)
		return 1
	}
	return 0
}

func runRepoClean(stdout, stderr io.Writer) int {
	root, err := findRepoRoot()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	if err := os.RemoveAll(filepath.Join(root, "dist")); err != nil {
		_, _ = fmt.Fprintf(stderr, "clean dist: %v\n", err)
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
