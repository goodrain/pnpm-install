package pnpminstall_test

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pnpminstall "github.com/goodrain/pnpm-install"
	"github.com/goodrain/pnpm-install/fakes"
	"github.com/paketo-buildpacks/packit/v2"
	"github.com/paketo-buildpacks/packit/v2/chronos"
	"github.com/paketo-buildpacks/packit/v2/fs"
	"github.com/paketo-buildpacks/packit/v2/pexec"
	"github.com/paketo-buildpacks/packit/v2/scribe"
)

type contractTransport struct {
	data      []byte
	root, uri string
}

func (f *contractTransport) Drop(root, uri string) (io.ReadCloser, error) {
	f.root, f.uri = root, uri
	return io.NopCloser(bytes.NewReader(f.data)), nil
}

func TestUnitPNPMBootstrapChecksActualVersionAndVerifiedDistribution(t *testing.T) {
	for _, test := range []struct {
		name, request, manager, before, after string
		metadata, corrupt, wantErr            bool
		installs                              int
	}{
		{name: "BP version changes cached CLI", request: "10.0.0", before: "9.0.0", after: "10.0.0", installs: 1},
		{name: "satisfied explicit request reuses CLI", request: "10.0.0", before: "10.0.0", after: "10.0.0"},
		{name: "packageManager version changes cached CLI", manager: "pnpm@10.0.0", before: "9.0.0", after: "10.0.0", installs: 1},
		{name: "empty explicit packageManager rejected", manager: "pnpm@", before: "10.0.0", wantErr: true},
		{name: "conflicting packageManager rejected", manager: "npm@10.0.0", before: "10.0.0", wantErr: true},
		{name: "unsupported packageManager version rejected", manager: "pnpm@not-a-version", before: "10.0.0", wantErr: true},
		{name: "wrong installed version rejected", request: "10.0.0", before: "9.0.0", after: "9.0.0", installs: 1, wantErr: true},
		{name: "official metadata always verifies artifact", before: "10.0.0", after: "10.0.0", metadata: true, installs: 1},
		{name: "checksum mismatch prevents npm", before: "9.0.0", after: "10.0.0", metadata: true, corrupt: true, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("BP_NODE_PROJECT_PATH", "")
			t.Setenv("CNB_TARGET_OS", "linux")
			t.Setenv("CNB_TARGET_ARCH", "amd64")
			t.Setenv("BP_DEPENDENCY_MIRROR", "file://../../resources")
			work, cnb, layers := t.TempDir(), t.TempDir(), t.TempDir()
			packageJSON := `{"name":"bootstrap-case"}`
			if test.manager != "" {
				packageJSON = `{"name":"bootstrap-case","packageManager":"` + test.manager + `"}`
			}
			if err := os.WriteFile(filepath.Join(work, "package.json"), []byte(packageJSON), 0644); err != nil {
				t.Fatal(err)
			}
			payload := []byte("verified pnpm package fixture")
			transport := &contractTransport{data: payload}
			if test.metadata {
				checksum := sha512.Sum512(payload)
				metadata := fmt.Sprintf(`[metadata.default-versions]
pnpm = "10.0.0"
[[metadata.dependencies]]
id = "pnpm"
version = "10.0.0"
uri = "https://registry.npmjs.org/pnpm/-/pnpm-10.0.0.tgz"
checksum = "sha512:%s"
targets = [{os="linux",arch="amd64"},{os="linux",arch="arm64"}]
`, hex.EncodeToString(checksum[:]))
				if err := os.WriteFile(filepath.Join(cnb, "buildpack.toml"), []byte(metadata), 0644); err != nil {
					t.Fatal(err)
				}
				if test.corrupt {
					transport.data = []byte("tampered")
				}
			}
			env := &fakes.EnvironmentConfig{}
			env.LookupCall.Stub = func(key string) (string, bool) {
				if key == "BP_PNPM_VERSION" && test.request != "" {
					return test.request, true
				}
				return "", false
			}
			installed := test.before
			pnpm, npm := &fakes.Executable{}, &fakes.Executable{}
			pnpm.ExecuteCall.Stub = func(execution pexec.Execution) error {
				assertPNPMVersionSwitchDisabled(t, execution)
				_, err := fmt.Fprintln(execution.Stdout, installed)
				return err
			}
			npm.ExecuteCall.Stub = func(execution pexec.Execution) error {
				if test.metadata {
					if len(execution.Args) != 3 || execution.Args[0] != "install" || execution.Args[1] != "-g" {
						t.Fatalf("unexpected verified install args: %v", execution.Args)
					}
					data, err := os.ReadFile(execution.Args[2])
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(data, payload) {
						t.Fatal("npm received unverified artifact")
					}
				} else if got := execution.Args[2]; got != "pnpm@10.0.0" {
					t.Fatalf("requested version lost: %s", got)
				}
				installed = test.after
				return nil
			}
			build := pnpminstall.Build(&fakes.EntryResolver{}, &fakes.ConfigurationManager{}, &fakes.BuildManager{}, &fakes.PruneProcess{}, chronos.DefaultClock, scribe.NewEmitter(io.Discard), &fakes.SBOMGenerator{}, &fakes.Symlinker{}, env, &fakes.SymlinkResolver{}, pnpminstall.PNPMExecutables{Pnpm: pnpm, Npm: npm, Transport: transport})
			_, err := build(packit.BuildContext{WorkingDir: work, CNBPath: cnb, Layers: packit.Layers{Path: layers}})
			if (err != nil) != test.wantErr {
				t.Fatalf("build err=%v, wantErr=%v", err, test.wantErr)
			}
			if got := npm.ExecuteCall.CallCount; got != test.installs {
				t.Fatalf("npm calls=%d,want%d", got, test.installs)
			}
			if test.metadata && !test.corrupt && (transport.root != cnb || !strings.HasPrefix(transport.uri, "file://../../resources/")) {
				t.Fatalf("mirror did not preserve buildpack-relative scope: root=%s uri=%s", transport.root, transport.uri)
			}
		})
	}
}

func TestUnitPNPMCacheIncludesActualNodeAndWorkspaceConfiguration(t *testing.T) {
	work, node := t.TempDir(), t.TempDir()
	for path, contents := range map[string]string{filepath.Join(work, "package.json"): "{}", filepath.Join(work, "pnpm-lock.yaml"): "lockfileVersion: '9.0'", filepath.Join(node, "bin/node"): "node22-binary"} {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	env := &fakes.EnvironmentConfig{}
	env.LookupCall.Stub = func(key string) (string, bool) {
		if key == "NODE_HOME" {
			return node, true
		}
		return "", false
	}
	executable := &fakes.Executable{}
	executable.ExecuteCall.Stub = func(execution pexec.Execution) error { _, err := fmt.Fprintln(execution.Stdout, "10.0.0"); return err }
	process := pnpminstall.NewCIBuildProcess(executable, fs.NewChecksumCalculator(), env, scribe.NewLogger(io.Discard))
	_, original, err := process.ShouldRun(work, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if run, _, err := process.ShouldRun(work, map[string]interface{}{"cache_sha": original}, ""); err != nil || run {
		t.Fatalf("unchanged cache should be reusable: run=%v err=%v", run, err)
	}
	for _, test := range []struct{ path, content string }{{filepath.Join(node, "bin/node"), "node24-binary"}, {filepath.Join(work, ".npmrc"), "node-linker=hoisted"}, {filepath.Join(work, "pnpm-workspace.yaml"), "onlyBuiltDependencies: [bcrypt]"}} {
		if err := os.WriteFile(test.path, []byte(test.content), 0644); err != nil {
			t.Fatal(err)
		}
		if run, _, err := process.ShouldRun(work, map[string]interface{}{"cache_sha": original}, ""); err != nil || !run {
			t.Fatalf("changed runtime/config must rebuild: run=%v err=%v", run, err)
		}
		_, original, err = process.ShouldRun(work, nil, "")
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(work, "pnpm-workspace.yaml")); err != nil {
		t.Fatal(err)
	}
	_, original, err = process.ShouldRun(work, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NPM_CONFIG_NODE_LINKER", "hoisted")
	if run, _, err := process.ShouldRun(work, map[string]interface{}{"cache_sha": original}, ""); err != nil || !run {
		t.Fatalf("changed inherited PNPM config must rebuild: %v %v", run, err)
	}
	_, original, err = process.ShouldRun(work, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CNB_TARGET_ARCH", "other-target")
	if run, _, err := process.ShouldRun(work, map[string]interface{}{"cache_sha": original}, ""); err != nil || !run {
		t.Fatalf("changed target must rebuild: %v %v", run, err)
	}
	env.LookupCall.Stub = func(string) (string, bool) { return "", false }
	if run, _, err := process.ShouldRun(work, map[string]interface{}{"cache_sha": original}, ""); err != nil || !run {
		t.Fatalf("unknown Node identity must rebuild:run=%v err=%v", run, err)
	}
}

func TestUnitPNPMRebuildPassesNodeHeadersWithoutInvalidNodeLinker(t *testing.T) {
	work, modules, cache := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(work, "node_modules"), 0755); err != nil {
		t.Fatal(err)
	}
	executable := &fakes.Executable{}
	var rebuild pexec.Execution
	executable.ExecuteCall.Stub = func(execution pexec.Execution) error {
		if len(execution.Args) > 0 && execution.Args[0] == "rebuild" {
			rebuild = execution
		}
		return nil
	}
	env := &fakes.EnvironmentConfig{}
	env.LookupCall.Stub = func(key string) (string, bool) {
		if key == "NODE_HOME" {
			return "/runtime/node", true
		}
		return "", false
	}
	process := pnpminstall.NewRebuildBuildProcess(executable, &fakes.Summer{}, env, scribe.NewLogger(io.Discard))
	if err := process.Run(modules, cache, work, "", false); err != nil {
		t.Fatal(err)
	}
	if len(rebuild.Args) != 1 || rebuild.Args[0] != "rebuild" {
		t.Fatalf("invalid PNPM rebuild options %v", rebuild.Args)
	}
	if !strings.Contains(strings.Join(rebuild.Env, "\n"), "npm_config_nodedir=/runtime/node") {
		t.Fatal("Node header location was not provided")
	}
}

func TestUnitPNPMLaunchLayerKeepsProductionModulesAndPreservesBuildCache(t *testing.T) {
	work, cnb, layers := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "package.json"), []byte(`{"name":"layer-isolation"}`), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BP_NODE_PROJECT_PATH", "")
	process := &fakes.BuildProcess{}
	process.ShouldRunCall.Returns.Run = true
	process.RunCall.Stub = func(modulesDir, cacheDir, workingDir, _ string, _ bool) error {
		if err := os.MkdirAll(filepath.Join(modulesDir, "node_modules"), 0755); err != nil {
			return err
		}
		for _, name := range []string{"prod-only.flag", "dev-only.flag"} {
			if err := os.WriteFile(filepath.Join(modulesDir, "node_modules", name), []byte(name), 0644); err != nil {
				return err
			}
		}
		return os.Symlink(filepath.Join(modulesDir, "node_modules"), filepath.Join(workingDir, "node_modules"))
	}
	manager := &fakes.BuildManager{}
	manager.ResolveCall.Returns.BuildProcess = process
	prune := &fakes.PruneProcess{}
	prune.RunCall.Stub = func(_, _, workingDir, _ string, _ bool) error {
		return os.Remove(filepath.Join(workingDir, "node_modules", "dev-only.flag"))
	}
	resolver := &fakes.EntryResolver{}
	resolver.MergeLayerTypesCall.Returns.Build = true
	resolver.MergeLayerTypesCall.Returns.Launch = true
	env := &fakes.EnvironmentConfig{}
	env.LookupBoolCall.Returns.Bool = true
	env.LookupCall.Stub = func(key string) (string, bool) {
		if key == "BP_PNPM_VERSION" {
			return "10.0.0", true
		}
		return "", false
	}
	pnpm := &fakes.Executable{}
	pnpm.ExecuteCall.Stub = func(execution pexec.Execution) error { _, err := fmt.Fprintln(execution.Stdout, "10.0.0"); return err }
	build := pnpminstall.Build(resolver, &fakes.ConfigurationManager{}, manager, prune, chronos.DefaultClock, scribe.NewEmitter(io.Discard), &fakes.SBOMGenerator{}, pnpminstall.NewLinker(t.TempDir()), env, &fakes.SymlinkResolver{}, pnpminstall.PNPMExecutables{Pnpm: pnpm, Npm: &fakes.Executable{}})
	result, err := build(packit.BuildContext{WorkingDir: work, CNBPath: cnb, Layers: packit.Layers{Path: layers}})
	if err != nil {
		t.Fatal(err)
	}
	assertPNPMLayerVersionSwitchDisabled(t, result)
	runtimePath, err := filepath.EvalSymlinks(filepath.Join(work, "node_modules"))
	if err != nil {
		t.Fatal(err)
	}
	expectedRuntime, err := filepath.EvalSymlinks(filepath.Join(layers, "build-modules", "node_modules"))
	if err != nil {
		t.Fatal(err)
	}
	if runtimePath != expectedRuntime {
		t.Fatalf("build scripts lost their build-layer dependencies: %s", runtimePath)
	}
	if _, err := os.Stat(filepath.Join(layers, "launch-modules", "node_modules", "dev-only.flag")); !os.IsNotExist(err) {
		t.Fatalf("development dependency leaked into launch layer: %v", err)
	}
	if _, err := os.Stat(filepath.Join(layers, "launch-modules", "node_modules", "prod-only.flag")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(layers, "build-modules", "node_modules", "dev-only.flag")); err != nil {
		t.Fatalf("production install mutated reusable build cache: %v", err)
	}
}

func TestUnitPNPMCachedLayersKeepBuildToolsUntilLaunch(t *testing.T) {
	work, cnb, layers := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "package.json"), []byte(`{"name":"cached-layer-isolation"}`), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BP_NODE_PROJECT_PATH", "")
	for _, layer := range []string{"build-modules", "launch-modules"} {
		path := filepath.Join(layers, layer, "node_modules")
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "prod-only.flag"), []byte("prod"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(layers, "build-modules", "node_modules", "dev-only.flag"), []byte("dev"), 0644); err != nil {
		t.Fatal(err)
	}
	process := &fakes.BuildProcess{}
	process.ShouldRunCall.Returns.Run = false
	manager := &fakes.BuildManager{}
	manager.ResolveCall.Returns.BuildProcess = process
	resolver := &fakes.EntryResolver{}
	resolver.MergeLayerTypesCall.Returns.Build = true
	resolver.MergeLayerTypesCall.Returns.Launch = true
	env := &fakes.EnvironmentConfig{}
	env.LookupBoolCall.Returns.Bool = true
	env.LookupCall.Stub = func(key string) (string, bool) {
		if key == "BP_PNPM_VERSION" {
			return "10.0.0", true
		}
		return "", false
	}
	pnpm := &fakes.Executable{}
	pnpm.ExecuteCall.Stub = func(execution pexec.Execution) error { _, err := fmt.Fprintln(execution.Stdout, "10.0.0"); return err }
	build := pnpminstall.Build(resolver, &fakes.ConfigurationManager{}, manager, &fakes.PruneProcess{}, chronos.DefaultClock, scribe.NewEmitter(io.Discard), &fakes.SBOMGenerator{}, pnpminstall.NewLinker(t.TempDir()), env, &fakes.SymlinkResolver{}, pnpminstall.PNPMExecutables{Pnpm: pnpm, Npm: &fakes.Executable{}})
	result, err := build(packit.BuildContext{WorkingDir: work, CNBPath: cnb, Layers: packit.Layers{Path: layers}})
	if err != nil {
		t.Fatal(err)
	}
	assertPNPMLayerVersionSwitchDisabled(t, result)
	actual, err := filepath.EvalSymlinks(filepath.Join(work, "node_modules"))
	if err != nil {
		t.Fatal(err)
	}
	expected, err := filepath.EvalSymlinks(filepath.Join(layers, "build-modules", "node_modules"))
	if err != nil {
		t.Fatal(err)
	}
	if actual != expected {
		t.Fatalf("cache hit lost later-buildpack development modules: actual=%s expected=%s", actual, expected)
	}
	if _, err := os.Stat(filepath.Join(layers, "launch-modules", "node_modules", "dev-only.flag")); !os.IsNotExist(err) {
		t.Fatalf("cache hit exposed development dependency: %v", err)
	}
	if process.RunCall.CallCount != 0 {
		t.Fatal("cache-hit fixture unexpectedly reinstalled modules")
	}
}

func TestUnitPNPMLocalWorkspaceCodeChangesCannotReuseCopiedModules(t *testing.T) {
	work, node := t.TempDir(), t.TempDir()
	data := map[string]string{"package.json": `{"dependencies":{"local":"workspace:*"}}`, "pnpm-lock.yaml": "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      local:\n        version: link:packages/local\n", "pnpm-workspace.yaml": "packages: ['packages/*']", "packages/local/index.js": "module.exports='old';"}
	for name, content := range data {
		path := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(node, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(node, "bin/node"), []byte("stable-node"), 0644); err != nil {
		t.Fatal(err)
	}
	env := &fakes.EnvironmentConfig{}
	env.LookupCall.Stub = func(key string) (string, bool) {
		if key == "NODE_HOME" {
			return node, true
		}
		return "", false
	}
	executable := &fakes.Executable{}
	executable.ExecuteCall.Stub = func(execution pexec.Execution) error { _, err := fmt.Fprintln(execution.Stdout, "10.0.0"); return err }
	process := pnpminstall.NewCIBuildProcess(executable, fs.NewChecksumCalculator(), env, scribe.NewLogger(io.Discard))
	_, baseline, err := process.ShouldRun(work, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "packages/local/index.js"), []byte("module.exports='new';"), 0644); err != nil {
		t.Fatal(err)
	}
	if run, _, err := process.ShouldRun(work, map[string]interface{}{"cache_sha": baseline}, ""); err != nil || !run {
		t.Fatalf("local source changes reused a stale copied layer: run=%v err=%v", run, err)
	}
}

func TestUnitPNPMProductionWorkspaceInstallDoesNotMutateBuildLayer(t *testing.T) {
	for _, failInstall := range []bool{false, true} {
		t.Run(fmt.Sprintf("install_error_%t", failInstall), func(t *testing.T) {
			work, cnb, layers := t.TempDir(), t.TempDir(), t.TempDir()
			t.Setenv("BP_NODE_PROJECT_PATH", "")
			for name, content := range map[string]string{
				"package.json":                       `{"name":"workspace-isolation"}`,
				"pnpm-lock.yaml":                     "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      lib:\n        version: link:packages/lib\n",
				"packages/lib/package.json":          `{"name":"lib","version":"1.0.0"}`,
				"packages/lib/node_modules/dev.flag": "build tool",
			} {
				path := filepath.Join(work, name)
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			process := &fakes.BuildProcess{}
			process.ShouldRunCall.Returns.Run = true
			process.RunCall.Stub = func(modulesDir, _, workingDir, _ string, _ bool) error {
				if err := os.MkdirAll(filepath.Join(modulesDir, "node_modules"), 0755); err != nil {
					return err
				}
				return os.Symlink(filepath.Join(modulesDir, "node_modules"), filepath.Join(workingDir, "node_modules"))
			}
			manager := &fakes.BuildManager{}
			manager.ResolveCall.Returns.BuildProcess = process
			prune := &fakes.PruneProcess{}
			prune.RunCall.Stub = func(_, _, workingDir, _ string, _ bool) error {
				if err := os.Remove(filepath.Join(workingDir, "packages/lib/node_modules/dev.flag")); err != nil {
					return err
				}
				if failInstall {
					return fmt.Errorf("production install failed fixture")
				}
				return nil
			}
			resolver := &fakes.EntryResolver{}
			resolver.MergeLayerTypesCall.Returns.Build = true
			resolver.MergeLayerTypesCall.Returns.Launch = true
			env := &fakes.EnvironmentConfig{}
			env.LookupBoolCall.Returns.Bool = true
			env.LookupCall.Stub = func(key string) (string, bool) {
				if key == "BP_PNPM_VERSION" {
					return "10.0.0", true
				}
				return "", false
			}
			pnpm := &fakes.Executable{}
			pnpm.ExecuteCall.Stub = func(execution pexec.Execution) error { _, err := fmt.Fprintln(execution.Stdout, "10.0.0"); return err }
			linker := pnpminstall.NewLinker(t.TempDir())
			build := pnpminstall.Build(resolver, &fakes.ConfigurationManager{}, manager, prune, chronos.DefaultClock, scribe.NewEmitter(io.Discard), &fakes.SBOMGenerator{}, linker, env, pnpminstall.NewLinkedModuleResolver(linker), pnpminstall.PNPMExecutables{Pnpm: pnpm, Npm: &fakes.Executable{}})
			_, err := build(packit.BuildContext{WorkingDir: work, CNBPath: cnb, Layers: packit.Layers{Path: layers}})
			if (err != nil) != failInstall {
				t.Fatalf("unexpected build error: %v", err)
			}
			if _, err := os.Stat(filepath.Join(layers, "build-modules/packages/lib/node_modules/dev.flag")); err != nil {
				t.Fatalf("production install mutated nested build dependencies: %v", err)
			}
			if _, err := os.Stat(filepath.Join(layers, "launch-modules/packages/lib/node_modules/dev.flag")); !os.IsNotExist(err) {
				t.Fatalf("production workspace retains dev dependency: %v", err)
			}
			actual, err := filepath.EvalSymlinks(filepath.Join(work, "packages/lib"))
			if err != nil {
				t.Fatal(err)
			}
			expected, err := filepath.EvalSymlinks(filepath.Join(layers, "build-modules/packages/lib"))
			if err != nil {
				t.Fatal(err)
			}
			if actual != expected {
				t.Fatalf("workspace was not restored for later buildpacks: actual=%s expected=%s", actual, expected)
			}
		})
	}
}

func TestUnitPNPMLaunchOnlyInstallExcludesDevelopmentDependencies(t *testing.T) {
	work, cnb, layers := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("BP_NODE_PROJECT_PATH", "")
	if err := os.WriteFile(filepath.Join(work, "package.json"), []byte(`{"name":"launch-only"}`), 0644); err != nil {
		t.Fatal(err)
	}
	process := &fakes.BuildProcess{}
	process.ShouldRunCall.Returns.Run = true
	process.RunCall.Stub = func(modulesDir, _, workingDir, _ string, _ bool) error {
		if err := os.MkdirAll(filepath.Join(modulesDir, "node_modules"), 0755); err != nil {
			return err
		}
		for _, name := range []string{"prod.flag", "dev.flag"} {
			if err := os.WriteFile(filepath.Join(modulesDir, "node_modules", name), []byte(name), 0644); err != nil {
				return err
			}
		}
		return os.Symlink(filepath.Join(modulesDir, "node_modules"), filepath.Join(workingDir, "node_modules"))
	}
	manager := &fakes.BuildManager{}
	manager.ResolveCall.Returns.BuildProcess = process
	prune := &fakes.PruneProcess{}
	prune.RunCall.Stub = func(_, _, workingDir, _ string, _ bool) error {
		return os.Remove(filepath.Join(workingDir, "node_modules/dev.flag"))
	}
	resolver := &fakes.EntryResolver{}
	resolver.MergeLayerTypesCall.Returns.Launch = true
	env := &fakes.EnvironmentConfig{}
	env.LookupBoolCall.Returns.Bool = true
	env.LookupCall.Stub = func(key string) (string, bool) {
		if key == "BP_PNPM_VERSION" {
			return "10.0.0", true
		}
		return "", false
	}
	pnpm := &fakes.Executable{}
	pnpm.ExecuteCall.Stub = func(execution pexec.Execution) error { _, err := fmt.Fprintln(execution.Stdout, "10.0.0"); return err }
	build := pnpminstall.Build(resolver, &fakes.ConfigurationManager{}, manager, prune, chronos.DefaultClock, scribe.NewEmitter(io.Discard), &fakes.SBOMGenerator{}, pnpminstall.NewLinker(t.TempDir()), env, &fakes.SymlinkResolver{}, pnpminstall.PNPMExecutables{Pnpm: pnpm, Npm: &fakes.Executable{}})
	result, err := build(packit.BuildContext{WorkingDir: work, CNBPath: cnb, Layers: packit.Layers{Path: layers}})
	if err != nil {
		t.Fatal(err)
	}
	assertPNPMLayerVersionSwitchDisabled(t, result)
	if _, err := os.Stat(filepath.Join(work, "node_modules/prod.flag")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work, "node_modules/dev.flag")); !os.IsNotExist(err) {
		t.Fatalf("launch-only runtime includes development dependency: %v", err)
	}
}
