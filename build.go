package pnpminstall

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/paketo-buildpacks/libnodejs"
	"github.com/paketo-buildpacks/packit/v2/pexec"
	"github.com/paketo-buildpacks/packit/v2/sbom"

	"github.com/paketo-buildpacks/packit/v2"
	"github.com/paketo-buildpacks/packit/v2/chronos"
	"github.com/paketo-buildpacks/packit/v2/fs"
	"github.com/paketo-buildpacks/packit/v2/scribe"
)

const NODE_MODULES_CACHE = "node_modules_cache"

//go:generate faux --interface BuildManager --output fakes/build_manager.go
type BuildManager interface {
	Resolve(workingDir string) (BuildProcess, bool, error)
}

//go:generate faux --interface EntryResolver --output fakes/entry_resolver.go
type EntryResolver interface {
	MergeLayerTypes(string, []packit.BuildpackPlanEntry) (launch, build bool)
}

//go:generate faux --interface SBOMGenerator --output fakes/sbom_generator.go
type SBOMGenerator interface {
	Generate(dir string) (sbom.SBOM, error)
}

//go:generate faux --interface ConfigurationManager --output fakes/configuration_manager.go
type ConfigurationManager interface {
	DeterminePath(typ, platformDir, entry string) (path string, err error)
}

//go:generate faux --interface PruneProcess --output fakes/prune_process.go
type PruneProcess interface {
	ShouldRun(workingDir string, metadata map[string]interface{}, npmrcPath string) (run bool, sha string, err error)
	Run(modulesDir, cacheDir, workingDir, npmrcPath string, launch bool) error
}

//go:generate faux --interface Symlinker --output fakes/symlinker.go
type Symlinker interface {
	WithPath(path string) Symlinker
	Link(source, target string) error
}

//go:generate faux --interface SymlinkResolver --output fakes/symlink_resolver.go
type SymlinkResolver interface {
	ParseLockfile(lockfilePath string) (Lockfile, error)
	Copy(lockfilePath, sourceLayerPath, targetLayerPath string) error
	Resolve(lockfilePath, layerPath string) error
}

func Build(entryResolver EntryResolver,
	configurationManager ConfigurationManager,
	buildManager BuildManager,
	pruneProcess PruneProcess,
	clock chronos.Clock,
	logger scribe.Emitter,
	sbomGenerator SBOMGenerator,
	linker Symlinker,
	environment EnvironmentConfig,
	symlinkResolver SymlinkResolver,
	bootstrap ...PNPMExecutables,
) packit.BuildFunc {
	tools := PNPMExecutables{Pnpm: pexec.NewExecutable("pnpm"), Npm: pexec.NewExecutable("npm")}
	if len(bootstrap) == 1 {
		tools = bootstrap[0]
	}
	if tools.Transport == nil {
		tools.Transport = defaultPNPMTransport{}
	}
	if tools.Pnpm != nil {
		tools.Pnpm = controlledPNPMExecutable{executable: tools.Pnpm}
	}
	return func(context packit.BuildContext) (packit.BuildResult, error) {
		logger.Title("%s %s", context.BuildpackInfo.Name, context.BuildpackInfo.Version)

		globalNpmrcPath, err := configurationManager.DeterminePath("npmrc", context.Platform.Path, ".npmrc")
		if err != nil {
			return packit.BuildResult{}, err
		}

		logger.Process("Resolving installation process")

		projectPath, err := libnodejs.FindProjectPath(context.WorkingDir)
		if err != nil {
			return packit.BuildResult{}, err
		}

		distribution, distributionErr := loadPNPMDistribution(context.CNBPath)
		if distributionErr != nil {
			return packit.BuildResult{}, distributionErr
		}
		defaultVersion := "latest"
		if distribution != nil {
			defaultVersion = distribution.Version
		}
		// Determine pnpm version from multiple sources (priority order):
		// 1. BP_PNPM_VERSION environment variable
		// 2. packageManager field in package.json (e.g., "pnpm@9.0.0")
		// 3. Verified metadata default, or legacy "latest" when absent
		pnpmVersion, found := environment.Lookup("BP_PNPM_VERSION")
		pnpmVersion = strings.TrimSpace(pnpmVersion)
		found = found && pnpmVersion != ""
		versionSource := "default"
		if found {
			versionSource = "BP_PNPM_VERSION"
		} else {
			// Try to read packageManager from package.json
			packageJSONPath := filepath.Join(projectPath, "package.json")
			if data, err := os.ReadFile(packageJSONPath); err == nil {
				var pkg struct {
					PackageManager string `json:"packageManager"`
				}
				if err := json.Unmarshal(data, &pkg); err != nil {
					return packit.BuildResult{}, fmt.Errorf("invalid packageManager declaration in package.json: %w", err)
				}
				if pkg.PackageManager != "" {
					manager, version, ok := strings.Cut(pkg.PackageManager, "@")
					if !ok || manager != "pnpm" || strings.TrimSpace(version) == "" {
						return packit.BuildResult{}, fmt.Errorf("packageManager must declare a supported pnpm version")
					}
					pnpmVersion = version
					versionSource = "package.json"
				}
			}
			if pnpmVersion == "" {
				pnpmVersion = defaultVersion
			}
		}

		if len(bootstrap) > 1 || tools.Pnpm == nil || tools.Npm == nil {
			return packit.BuildResult{}, fmt.Errorf("invalid pnpm bootstrap executables")
		}
		requestedVersion, integrityChecksum, requestErr := pnpmRequest(pnpmVersion)
		if requestErr != nil {
			return packit.BuildResult{}, requestErr
		}
		if integrityChecksum != "" && (distribution == nil || requestedVersion != distribution.Version) {
			return packit.BuildResult{}, fmt.Errorf("integrity-qualified pnpm version needs matching verified distribution metadata")
		}
		pnpmVersion = requestedVersion
		if err := validatePNPMVersionRequest(pnpmVersion); err != nil {
			return packit.BuildResult{}, err
		}
		// A cached executable is reusable only when its actual version meets
		// the request. The mutable 'latest' default cannot prove freshness.
		var versionOutput bytes.Buffer
		check := func() error {
			versionOutput.Reset()
			return tools.Pnpm.Execute(pexec.Execution{Args: []string{"--version"}, Dir: projectPath,
				Stdout: io.MultiWriter(&versionOutput, logger.ActionWriter), Stderr: logger.ActionWriter})
		}
		err = check()
		if err != nil || (distribution != nil && distribution.Version == pnpmVersion) || !pnpmVersionMatches(pnpmVersion, versionOutput.String()) {
			logger.Process("Installing pnpm version %s (source: %s)", pnpmVersion, versionSource)
			args := []string{"install", "-g", fmt.Sprintf("pnpm@%s", pnpmVersion)}
			if distribution != nil && distribution.Version == pnpmVersion {
				archive, cleanup, fetchErr := fetchPNPMDistribution(context.CNBPath, *distribution, integrityChecksum, tools.Transport)
				if fetchErr != nil {
					return packit.BuildResult{}, fetchErr
				}
				defer cleanup()
				args = []string{"install", "-g", archive}
			}
			logger.Subprocess("Running 'npm %s'", strings.Join(args, " "))
			if err = tools.Npm.Execute(pexec.Execution{Args: args, Dir: projectPath,
				Stdout: logger.ActionWriter, Stderr: logger.ActionWriter}); err != nil {
				return packit.BuildResult{}, fmt.Errorf("installation of pnpm failed: %w", err)
			}
			if err = check(); err != nil {
				return packit.BuildResult{}, fmt.Errorf("checking installed pnpm version failed: %w", err)
			}
			if pnpmVersion == "latest" {
				if !pnpmVersionMatches("*", versionOutput.String()) {
					return packit.BuildResult{}, fmt.Errorf("installed pnpm did not report a valid version")
				}
			} else if !pnpmVersionMatches(pnpmVersion, versionOutput.String()) {
				return packit.BuildResult{}, fmt.Errorf("installed pnpm version %q does not satisfy requested %q", strings.TrimSpace(versionOutput.String()), pnpmVersion)
			}
		}

		pnpmCacheLayer, err := context.Layers.Get(LayerNameCache)
		if err != nil {
			return packit.BuildResult{}, err
		}

		pnpmCacheLayer.Cache = true

		process, cacheFound, err := buildManager.Resolve(projectPath)
		if err != nil {
			return packit.BuildResult{}, err
		}

		if cacheFound {
			pnpmCacheLayer, err = UpdatePnpmCacheLayer(logger, projectPath, pnpmCacheLayer)
			if err != nil {
				return packit.BuildResult{}, err
			}
		}

		sbomDisabled, err := environment.LookupBool("BP_DISABLE_SBOM")
		if err != nil {
			return packit.BuildResult{}, err
		}

		launch, build := entryResolver.MergeLayerTypes(NodeModules, context.Plan.Entries)

		var layers []packit.Layer
		var buildLayerPath string
		if build {
			layer, err := context.Layers.Get("build-modules")
			if err != nil {
				return packit.BuildResult{}, err
			}
			buildLayerPath = layer.Path

			run, sha, err := process.ShouldRun(projectPath, layer.Metadata, globalNpmrcPath)
			if err != nil {
				return packit.BuildResult{}, err
			}

			if run {
				logger.Process("Executing build environment install process")

				layer, err = layer.Reset()
				if err != nil {
					return packit.BuildResult{}, err
				}

				duration, err := clock.Measure(func() error {
					return process.Run(layer.Path, pnpmCacheLayer.Path, projectPath, globalNpmrcPath, false)
				})
				if err != nil {
					return packit.BuildResult{}, err
				}

				err = linker.Link(filepath.Join(projectPath, "node_modules"), filepath.Join(layer.Path, "node_modules"))
				if err != nil {
					return packit.BuildResult{}, err
				}

				err = symlinkResolver.Resolve(filepath.Join(projectPath, PnpmLockfile), layer.Path)
				if err != nil {
					return packit.BuildResult{}, err
				}

				logger.Action("Completed in %s", duration.Round(time.Millisecond))
				logger.Break()

				layer.Metadata = map[string]interface{}{
					"cache_sha": sha,
				}

				if globalNpmrcPath != "" {
					layer.BuildEnv.Default("NPM_CONFIG_GLOBALCONFIG", globalNpmrcPath)
				}
				nodeModulesPath := filepath.Join(layer.Path, "node_modules")
				layer.BuildEnv.Append("PATH", filepath.Join(nodeModulesPath, ".bin"), string(os.PathListSeparator))
				layer.BuildEnv.Prepend("PATH", filepath.Join(nodeModulesPath, ".bin_local"), string(os.PathListSeparator))
				layer.BuildEnv.Override("NODE_ENV", "development")

				logger.EnvironmentVariables(layer)

				if sbomDisabled {
					logger.Subprocess("Skipping SBOM generation for Node Install")
					logger.Break()
				} else {
					logger.GeneratingSBOM(layer.Path)

					var sbomContent sbom.SBOM
					duration, err = clock.Measure(func() error {
						sbomContent, err = sbomGenerator.Generate(context.WorkingDir)
						return err
					})
					if err != nil {
						return packit.BuildResult{}, err
					}
					logger.Action("Completed in %s", duration.Round(time.Millisecond))
					logger.Break()

					logger.FormattingSBOM(context.BuildpackInfo.SBOMFormats...)

					layer.SBOM, err = sbomContent.InFormats(context.BuildpackInfo.SBOMFormats...)
					if err != nil {
						return packit.BuildResult{}, err
					}
				}
			} else {
				logger.Process("Reusing cached layer %s", layer.Path)

				err = linker.Link(filepath.Join(projectPath, "node_modules"), filepath.Join(layer.Path, "node_modules"))
				if err != nil {
					return packit.BuildResult{}, err
				}
			}
			disablePNPMVersionManagement(layer.BuildEnv)
			layer.Build = true
			layer.Cache = !run || sha != ""

			layers = append(layers, layer)
		}

		if launch {
			layer, err := context.Layers.Get("launch-modules")
			if err != nil {
				return packit.BuildResult{}, err
			}

			run, sha, err := process.ShouldRun(projectPath, layer.Metadata, globalNpmrcPath)
			if err != nil {
				return packit.BuildResult{}, err
			}

			if run {
				logger.Process("Executing launch environment install process")

				layer, err = layer.Reset()
				if err != nil {
					return packit.BuildResult{}, err
				}

				restoreWorkspace := func() error { return nil }
				if build {
					// Copy workspace packages before installing production
					// dependencies: pnpm follows their source symlinks too.
					lockfilePath := filepath.Join(projectPath, PnpmLockfile)
					if err := symlinkResolver.Copy(lockfilePath, buildLayerPath, layer.Path); err != nil {
						return packit.BuildResult{}, err
					}
					// Detach the workspace link before copying so production
					// dependency installation cannot mutate the build cache.
					if err := os.RemoveAll(filepath.Join(projectPath, "node_modules")); err != nil {
						return packit.BuildResult{}, err
					}
					err := fs.Copy(filepath.Join(buildLayerPath, "node_modules"), filepath.Join(projectPath, "node_modules"))
					if err != nil {
						return packit.BuildResult{}, err
					}
					if relinker, ok := symlinkResolver.(WorkspaceRelinker); ok {
						restoreWorkspace = func() error { return relinker.Relink(lockfilePath, buildLayerPath) }
						if err := relinker.Relink(lockfilePath, layer.Path); err != nil {
							return packit.BuildResult{}, errors.Join(err, restoreWorkspace())
						}
					}
					process = pruneProcess
				}

				duration, err := clock.Measure(func() error {
					installErr := process.Run(layer.Path, pnpmCacheLayer.Path, projectPath, globalNpmrcPath, true)
					if installErr == nil && !build {
						// CI/rebuild may include development dependencies. A
						// launch-only layer must also enforce production scope.
						installErr = pruneProcess.Run(layer.Path, pnpmCacheLayer.Path, projectPath, globalNpmrcPath, true)
					}
					// Later buildpacks must still see the unmodified build
					// packages, including when the production install fails.
					return errors.Join(installErr, restoreWorkspace())
				})
				if err != nil {
					return packit.BuildResult{}, err
				}
				targetLayerPath := layer.Path

				if build {
					err = fs.Move(filepath.Join(projectPath, "node_modules"), filepath.Join(layer.Path, "node_modules"))
					if err != nil {
						return packit.BuildResult{}, err
					}
					// Later buildpacks still need development dependencies.
					// The launch exec.d helper rewires this link to the
					// production layer when the application actually starts.
					targetLayerPath = buildLayerPath
				}

				layer.ExecD = []string{filepath.Join(context.CNBPath, "bin", "setup-symlinks")}

				err = linker.Link(filepath.Join(projectPath, "node_modules"), filepath.Join(targetLayerPath, "node_modules"))
				if err != nil {
					return packit.BuildResult{}, err
				}

				keepBuildCache, _ := environment.Lookup("BP_KEEP_NODE_BUILD_CACHE")
				if keepBuildCache != "true" {
					linkName := filepath.Join(layer.Path, "node_modules", ".cache")
					err = os.RemoveAll(linkName)
					if err != nil {
						return packit.BuildResult{}, err
					}

					cacheFolder := filepath.Join(os.TempDir(), NODE_MODULES_CACHE)
					err = os.Symlink(cacheFolder, linkName)
					if err != nil {
						return packit.BuildResult{}, err
					}
				}

				if !build {
					err = symlinkResolver.Resolve(filepath.Join(projectPath, PnpmLockfile), targetLayerPath)
					if err != nil {
						return packit.BuildResult{}, err
					}
				}

				logger.Action("Completed in %s", duration.Round(time.Millisecond))
				logger.Break()

				layer.Metadata = map[string]interface{}{
					"cache_sha": sha,
				}

				layer.LaunchEnv.Default("NPM_CONFIG_LOGLEVEL", "error")
				layer.LaunchEnv.Default("NODE_PROJECT_PATH", projectPath)
				nodeModulesPath := filepath.Join(layer.Path, "node_modules")
				layer.LaunchEnv.Append("PATH", filepath.Join(nodeModulesPath, ".bin"), string(os.PathListSeparator))
				layer.LaunchEnv.Prepend("PATH", filepath.Join(nodeModulesPath, ".bin_local"), string(os.PathListSeparator))

				logger.EnvironmentVariables(layer)

				if sbomDisabled {
					logger.Subprocess("Skipping SBOM generation for Node Install")
					logger.Break()
				} else {
					logger.GeneratingSBOM(layer.Path)

					var sbomContent sbom.SBOM
					duration, err = clock.Measure(func() error {
						sbomContent, err = sbomGenerator.Generate(context.WorkingDir)
						return err
					})
					if err != nil {
						return packit.BuildResult{}, err
					}
					logger.Action("Completed in %s", duration.Round(time.Millisecond))
					logger.Break()

					logger.FormattingSBOM(context.BuildpackInfo.SBOMFormats...)

					layer.SBOM, err = sbomContent.InFormats(context.BuildpackInfo.SBOMFormats...)
					if err != nil {
						return packit.BuildResult{}, err
					}
				}
			} else {
				logger.Process("Reusing cached layer %s", layer.Path)
				if !build {
					err = linker.Link(filepath.Join(projectPath, "node_modules"), filepath.Join(layer.Path, "node_modules"))
					if err != nil {
						return packit.BuildResult{}, err
					}
				}
			}

			disablePNPMVersionManagement(layer.LaunchEnv)
			layer.Launch = true

			layers = append(layers, layer)
		}

		exists, err := fs.Exists(pnpmCacheLayer.Path)
		if exists {
			if !fs.IsEmptyDir(pnpmCacheLayer.Path) {
				layers = append(layers, pnpmCacheLayer)
			}
		}
		if err != nil {
			return packit.BuildResult{}, err
		}

		logger.Break()

		return packit.BuildResult{Layers: layers}, nil
	}
}
