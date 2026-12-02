package pnpminstall

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Cache reuse requires an actual Node binary identity, not only a pnpm CLI
// version. If a Node provider cannot identify its runtime, rebuild safely.
func dependencyCacheInputs(environment EnvironmentConfig, workingDir, npmrcPath string, paths ...string) ([]string, bool, error) {
	nodeHome, found := environment.Lookup("NODE_HOME")
	if !found || nodeHome == "" {
		return nil, false, nil
	}
	for _, name := range []string{"pnpm-workspace.yaml", "pnpm-lock.yaml", "package.json"} {
		data, readErr := os.ReadFile(filepath.Join(workingDir, name))
		if readErr != nil && !os.IsNotExist(readErr) {
			return nil, false, readErr
		}
		if name == "pnpm-workspace.yaml" && readErr == nil {
			return nil, false, nil
		}
		if strings.Contains(string(data), "workspace:") || strings.Contains(string(data), "link:") || strings.Contains(string(data), "file:") || strings.Contains(string(data), "directory:") {
			return nil, false, nil
		}
	}

	// Hash relevant inherited configuration and the actual target. Only its
	// digest is appended to the short-lived version file, never secret values.
	fingerprint := []string{"os=" + runtime.GOOS, "arch=" + runtime.GOARCH, "target_os=" + os.Getenv("CNB_TARGET_OS"), "target_arch=" + os.Getenv("CNB_TARGET_ARCH")}
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if strings.HasPrefix(strings.ToUpper(key), "NPM_CONFIG_") || strings.HasPrefix(key, "PNPM_") {
			fingerprint = append(fingerprint, item)
		}
	}
	sort.Strings(fingerprint)
	salt := sha256.Sum256([]byte(strings.Join(fingerprint, "\n")))
	response, err := os.OpenFile(paths[len(paths)-1], os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return nil, false, err
	}
	_, writeErr := fmt.Fprintf(response, "\n%x", salt)
	closeErr := response.Close()
	if writeErr != nil {
		return nil, false, writeErr
	}
	if closeErr != nil {
		return nil, false, closeErr
	}
	result := append([]string{}, paths...)
	result = append(result, filepath.Join(nodeHome, "bin", "node"))
	seen := map[string]bool{}
	metadataPath := ""
	if cnbDir := os.Getenv("CNB_BUILDPACK_DIR"); cnbDir != "" {
		metadataPath = filepath.Join(cnbDir, "buildpack.toml")
	}
	for _, path := range append([]string{npmrcPath, metadataPath}, filepath.Join(workingDir, ".npmrc"), filepath.Join(workingDir, "pnpm-workspace.yaml"), filepath.Join(workingDir, ".pnpmfile.cjs"), filepath.Join(workingDir, "pnpmfile.cjs")) {
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		if _, err := os.Stat(path); err == nil {
			result = append(result, path)
		} else if !os.IsNotExist(err) {
			return nil, false, err
		}
	}
	return result, true, nil
}
