package pnpminstall

import (
	"fmt"
	"strings"

	"github.com/Masterminds/semver/v3"
)

// PNPMExecutables allows callers and unit tests to supply bootstrap commands.
// Production callers may omit it to use the real pnpm and npm executables.
type PNPMExecutables struct {
	Pnpm, Npm Executable
	Transport PNPMTransport
}

func validatePNPMVersionRequest(request string) error {
	if request == "latest" {
		return nil
	}
	if _, err := semver.NewConstraint(request); err != nil {
		return fmt.Errorf("invalid requested pnpm version %q: %w", request, err)
	}
	return nil
}

func pnpmVersionMatches(request, installed string) bool {
	if request == "latest" {
		return false
	}
	parsed, err := semver.StrictNewVersion(strings.TrimSpace(installed))
	if err != nil {
		return false
	}
	constraint, err := semver.NewConstraint(request)
	return err == nil && constraint.Check(parsed)
}
