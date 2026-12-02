package pnpminstall

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/paketo-buildpacks/packit/v2/pexec"
	"github.com/paketo-buildpacks/packit/v2/scribe"
)

func NewPruneBuildProcess(executable Executable, environment EnvironmentConfig, logger scribe.Logger) PruneBuildProcess {
	return PruneBuildProcess{
		executable:  controlledPNPMExecutable{executable: executable},
		environment: environment,
		logger:      logger,
	}
}

type PruneBuildProcess struct {
	executable  Executable
	environment EnvironmentConfig
	logger      scribe.Logger
}

func (r PruneBuildProcess) ShouldRun(workingDir string, metadata map[string]interface{}, npmrcPath string) (bool, string, error) {
	return true, "", nil
}

func (r PruneBuildProcess) Run(modulesDir, cacheDir, workingDir, npmrcPath string, launch bool) error {
	environment := os.Environ()

	// Set CI=true for pnpm to work correctly in CI environments
	environment = append(environment, "PNPM_HOME="+cacheDir, "CI=true")

	if value, ok := r.environment.Lookup("NPM_CONFIG_LOGLEVEL"); ok {
		environment = append(environment, fmt.Sprintf("NPM_CONFIG_LOGLEVEL=%s", value))
	}

	if npmrcPath != "" {
		environment = append(environment, fmt.Sprintf("NPM_CONFIG_GLOBALCONFIG=%s", npmrcPath))
	}

	// pnpm prune is not workspace-recursive. A locked production install
	// respects workspace links. The first install/rebuild already executed
	// approved scripts with build tools available; do not repeat them after
	// removing development dependencies.
	args := []string{"install", "--prod", "--ignore-scripts", "--frozen-lockfile", "--store-dir", filepath.Join(cacheDir, "store"), "--reporter=append-only"}
	r.logger.Subprocess("Running 'pnpm %s'", strings.Join(args, " "))

	err := r.executable.Execute(pexec.Execution{
		Args:   args,
		Dir:    workingDir,
		Stdout: r.logger.ActionWriter,
		Stderr: r.logger.ActionWriter,
		Env:    environment,
	})
	if err != nil {
		return fmt.Errorf("pnpm production install failed: %w", err)
	}

	return nil
}
