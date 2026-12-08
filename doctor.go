package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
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
				_, _ = fmt.Fprintln(stderr, "--api requires a URL")
				return 2
			}
			i++
			apiURL = args[i]
		default:
			if strings.HasPrefix(args[i], "--api=") {
				apiURL = strings.TrimPrefix(args[i], "--api=")
				continue
			}
			_, _ = fmt.Fprintf(stderr, "unknown doctor flag %q\n", args[i])
			return 2
		}
	}

	verified, digest, _, daemonErr := checkDaemonPluginVerified(apiURL, pluginName)
	leaked := leakedSecretEnvVars(os.Environ())
	goPath, _ := exec.LookPath("go")

	report := map[string]any{
		"plugin":             pluginName,
		"version":            pluginVersion,
		"os":                 runtime.GOOS,
		"arch":               runtime.GOARCH,
		"api_url":            apiURL,
		"plugin_verified":    verified,
		"plugin_digest":      digest,
		"leaked_secret_vars": leaked,
		"go_toolchain":       goPath,
		"ok":                 verified && len(leaked) == 0,
	}
	if daemonErr != nil {
		report["daemon_error"] = daemonErr.Error()
	}

	if wantJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		_, _ = fmt.Fprintf(stdout, "plugin:       %s %s (%s/%s)\n", pluginName, pluginVersion, runtime.GOOS, runtime.GOARCH)
		_, _ = fmt.Fprintf(stdout, "daemon:       %s (verified=%v)\n", apiURL, verified)
		if digest != "" {
			_, _ = fmt.Fprintf(stdout, "digest:       %s\n", digest)
		}
		if daemonErr != nil {
			_, _ = fmt.Fprintf(stderr, "daemon_error: %v\n", daemonErr)
		}
		_, _ = fmt.Fprintf(stdout, "secret_leaks: %d\n", len(leaked))
		_, _ = fmt.Fprintf(stdout, "go_toolchain: %s\n", goPath)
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
			_, _ = fmt.Fprintf(stderr, "unknown status flag %q\n", a)
			return 2
		}
	}
	node := os.Getenv("DIALTONE_NODE")
	if node == "" {
		node, _ = os.Hostname()
	}
	info := map[string]any{
		"plugin":     pluginName,
		"version":    pluginVersion,
		"node":       node,
		"os":         runtime.GOOS,
		"arch":       runtime.GOARCH,
		"channel_id": os.Getenv("DIALTONE_CHANNEL_ID"),
		"plugin_dir": os.Getenv("DIALTONE_PLUGIN_DIR"),
		"data_dir":   os.Getenv("DIALTONE_CHANNEL_DATA_DIR"),
	}
	if wantJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(info)
	} else {
		_, _ = fmt.Fprintf(stdout, "plugin:  %s %s\nnode:    %s (%s/%s)\n",
			pluginName, pluginVersion, node, runtime.GOOS, runtime.GOARCH)
		if cid := os.Getenv("DIALTONE_CHANNEL_ID"); cid != "" {
			_, _ = fmt.Fprintf(stdout, "channel: %s\n", cid)
		}
	}
	return 0
}
