package pnpminstall_test

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pnpminstall "github.com/goodrain/pnpm-install"
	"github.com/goodrain/pnpm-install/fakes"
	"github.com/paketo-buildpacks/packit/v2"
	"github.com/paketo-buildpacks/packit/v2/pexec"
	"github.com/paketo-buildpacks/packit/v2/scribe"
)

func assertPNPMVersionSwitchDisabled(t *testing.T, execution pexec.Execution) {
	t.Helper()
	found := 0
	for _, entry := range execution.Env {
		key, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "npm_config_manage_package_manager_versions") {
			found++
			if value != "false" {
				t.Fatalf("PNPM can override the selected version: %q", entry)
			}
		}
	}
	if found != 1 {
		t.Fatalf("PNPM must have exactly one enforced version-management setting, got %d", found)
	}
}

func TestUnitPNPMProcessesPreventAutomaticVersionSwitching(t *testing.T) {
	for _, kind := range []string{"ci", "install", "rebuild", "production"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("npm_config_manage_package_manager_versions", "true")
			t.Setenv("NPM_CONFIG_MANAGE_PACKAGE_MANAGER_VERSIONS", "true")
			work, modules, cache := t.TempDir(), t.TempDir(), t.TempDir()
			if err := os.Mkdir(filepath.Join(work, "node_modules"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, "package.json"), []byte(`{"packageManager":"pnpm@10.0.0"}`), 0644); err != nil {
				t.Fatal(err)
			}
			executable := &fakes.Executable{}
			executable.ExecuteCall.Stub = func(execution pexec.Execution) error {
				assertPNPMVersionSwitchDisabled(t, execution)
				if execution.Stdout != nil {
					_, err := fmt.Fprintln(execution.Stdout, "10.34.9")
					return err
				}
				return nil
			}
			env, summer, logger := &fakes.EnvironmentConfig{}, &fakes.Summer{}, scribe.NewLogger(io.Discard)
			var process pnpminstall.BuildProcess
			switch kind {
			case "ci":
				process = pnpminstall.NewCIBuildProcess(executable, summer, env, logger)
			case "install":
				process = pnpminstall.NewInstallBuildProcess(executable, env, logger)
			case "rebuild":
				process = pnpminstall.NewRebuildBuildProcess(executable, summer, env, logger)
			case "production":
				process = pnpminstall.NewPruneBuildProcess(executable, env, logger)
			}
			if _, _, err := process.ShouldRun(work, nil, ""); err != nil {
				t.Fatal(err)
			}
			if err := process.Run(modules, cache, work, "", false); err != nil {
				t.Fatal(err)
			}
			if executable.ExecuteCall.CallCount == 0 {
				t.Fatal("fixture did not execute PNPM")
			}
		})
	}
}

func assertPNPMLayerVersionSwitchDisabled(t *testing.T, result packit.BuildResult) {
	t.Helper()
	for _, layer := range result.Layers {
		for _, scope := range []struct {
			enabled bool
			env     packit.Environment
		}{{layer.Build, layer.BuildEnv}, {layer.Launch, layer.LaunchEnv}} {
			if !scope.enabled {
				continue
			}
			for _, key := range []string{"npm_config_manage_package_manager_versions", "NPM_CONFIG_MANAGE_PACKAGE_MANAGER_VERSIONS"} {
				if scope.env[key+".override"] != "false" {
					t.Fatalf("%s permits automatic PNPM version changes: %s", layer.Name, key)
				}
			}
		}
	}
}
