package pnpminstall

import (
	"os"
	"strings"

	"github.com/paketo-buildpacks/packit/v2"
	"github.com/paketo-buildpacks/packit/v2/pexec"
)

const pnpmVersionManagementKey = "npm_config_manage_package_manager_versions"

// This buildpack resolves the requested version before invoking PNPM. PNPM's
// own version manager must not override that choice or fetch another CLI.
type controlledPNPMExecutable struct{ executable Executable }

func (p controlledPNPMExecutable) Execute(execution pexec.Execution) error {
	environment := execution.Env
	if len(environment) == 0 {
		environment = os.Environ()
	}
	controlled := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, pnpmVersionManagementKey) {
			controlled = append(controlled, entry)
		}
	}
	execution.Env = append(controlled, pnpmVersionManagementKey+"=false")
	return p.executable.Execute(execution)
}

func disablePNPMVersionManagement(environment packit.Environment) {
	// Both spellings are overridden so a user-provided uppercase setting
	// cannot conflict with the canonical lowercase PNPM setting at launch.
	environment.Override(pnpmVersionManagementKey, "false")
	environment.Override(strings.ToUpper(pnpmVersionManagementKey), "false")
}
