package pnpminstall

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/paketo-buildpacks/packit/v2/fs"
	"gopkg.in/yaml.v3"
)

// PnpmLockfileData represents local package references in pnpm-lock.yaml.
// pnpm 9 and 10 put workspace links under importers, not packages.resolution.
type PnpmLockfileData struct {
	Importers map[string]struct {
		Dependencies         map[string]interface{} `yaml:"dependencies"`
		DevDependencies      map[string]interface{} `yaml:"devDependencies"`
		OptionalDependencies map[string]interface{} `yaml:"optionalDependencies"`
	} `yaml:"importers"`
	Packages map[string]struct {
		Resolution struct {
			Directory string `yaml:"directory"`
		} `yaml:"resolution"`
	} `yaml:"packages"`
}

type Lockfile struct {
	Packages map[string]struct {
		Resolved string `json:"resolved"`
		Link     bool   `json:"link"`
	} `json:"packages"`
}

// WorkspaceRelinker is optional so existing SymlinkResolver implementations
// remain compatible. It reconnects workspace paths to copies already in a layer.
type WorkspaceRelinker interface {
	Relink(lockfilePath, layerPath string) error
}

type LinkedModuleResolver struct {
	linker Symlinker
}

func NewLinkedModuleResolver(linker Symlinker) LinkedModuleResolver {
	return LinkedModuleResolver{linker: linker}
}

func (r LinkedModuleResolver) ParseLockfile(lockfilePath string) (lockfile Lockfile, err error) {
	file, err := os.Open(lockfilePath)
	if err != nil {
		return Lockfile{}, fmt.Errorf(`failed to open "%s": %w`, PnpmLockfile, err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf(`failed to close "%s": %w`, PnpmLockfile, closeErr)
		}
	}()

	var pnpmLockfile PnpmLockfileData
	if err := yaml.NewDecoder(file).Decode(&pnpmLockfile); err != nil {
		return Lockfile{}, fmt.Errorf(`failed to parse "%s": %w`, PnpmLockfile, err)
	}
	lockfile.Packages = make(map[string]struct {
		Resolved string `json:"resolved"`
		Link     bool   `json:"link"`
	})
	add := func(importer, target string) error {
		if filepath.IsAbs(target) || strings.Contains(target, `\`) {
			return fmt.Errorf("linked module target must stay inside the workspace: %q", target)
		}
		path := filepath.Clean(filepath.Join(importer, target))
		if path == "." || path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator)) {
			return fmt.Errorf("linked module target must stay inside the workspace: %q", target)
		}
		entry := lockfile.Packages[path]
		entry.Resolved, entry.Link = path, true
		lockfile.Packages[path] = entry
		return nil
	}
	for importer, record := range pnpmLockfile.Importers {
		if filepath.IsAbs(importer) || strings.Contains(importer, `\`) || importer == ".." || strings.HasPrefix(filepath.Clean(importer), ".."+string(filepath.Separator)) {
			return Lockfile{}, fmt.Errorf("lockfile importer must stay inside the workspace: %q", importer)
		}
		for _, dependencies := range []map[string]interface{}{record.Dependencies, record.DevDependencies, record.OptionalDependencies} {
			for _, dependency := range dependencies {
				var reference string
				switch value := dependency.(type) {
				case string:
					reference = value
				case map[string]interface{}:
					reference, _ = value["version"].(string)
				}
				if strings.HasPrefix(reference, "link:") {
					if err := add(importer, strings.TrimPrefix(reference, "link:")); err != nil {
						return Lockfile{}, err
					}
				}
			}
		}
	}
	for _, pkg := range pnpmLockfile.Packages {
		if pkg.Resolution.Directory != "" {
			if err := add(".", pkg.Resolution.Directory); err != nil {
				return Lockfile{}, err
			}
		}
	}
	// Copy a directory only once. A parent link already carries any nested
	// targets; copying those again would overwrite an already populated layer.
	paths := linkedModulePaths(lockfile)
	for index, path := range paths {
		for _, parent := range paths[:index] {
			if strings.HasPrefix(path, parent+string(filepath.Separator)) {
				delete(lockfile.Packages, path)
				break
			}
		}
	}
	return lockfile, nil
}

func linkedModulePaths(lockfile Lockfile) []string {
	var paths []string
	for _, entry := range lockfile.Packages {
		if entry.Link {
			paths = append(paths, entry.Resolved)
		}
	}
	sort.Strings(paths)
	return paths
}

// Reject symlink traversal before copying or replacing a package directory.
// The root is supplied by the platform; lockfile paths are always relative.
func linkedModulePath(root, relative string) (string, error) {
	current := root
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("linked module path contains a symlink: %s", relative)
		}
	}
	return current, nil
}

func (r LinkedModuleResolver) Copy(lockfilePath, sourceLayerPath, targetLayerPath string) error {
	lockfile, err := r.ParseLockfile(lockfilePath)
	if err != nil {
		return err
	}
	for _, path := range linkedModulePaths(lockfile) {
		source, err := linkedModulePath(sourceLayerPath, path)
		if err != nil {
			return fmt.Errorf("failed to copy linked module directory to layer path: %w", err)
		}
		destination, err := linkedModulePath(targetLayerPath, path)
		if err != nil {
			return fmt.Errorf("failed to setup linked module directory scaffolding: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(destination), os.ModePerm); err != nil {
			return fmt.Errorf("failed to setup linked module directory scaffolding: %w", err)
		}
		if err := fs.Copy(source, destination); err != nil {
			return fmt.Errorf("failed to copy linked module directory to layer path: %w", err)
		}
	}
	return nil
}

func (r LinkedModuleResolver) Resolve(lockfilePath, layerPath string) error {
	lockfile, err := r.ParseLockfile(lockfilePath)
	if err != nil {
		return err
	}
	for _, path := range linkedModulePaths(lockfile) {
		source, err := linkedModulePath(filepath.Dir(lockfilePath), path)
		if err != nil {
			return fmt.Errorf("failed to copy linked module directory to layer path: %w", err)
		}
		destination, err := linkedModulePath(layerPath, path)
		if err != nil {
			return fmt.Errorf("failed to setup linked module directory scaffolding: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(destination), os.ModePerm); err != nil {
			return fmt.Errorf("failed to setup linked module directory scaffolding: %w", err)
		}
		if err := fs.Copy(source, destination); err != nil {
			return fmt.Errorf("failed to copy linked module directory to layer path: %w", err)
		}
		if err := r.linker.WithPath(path).Link(source, destination); err != nil {
			return fmt.Errorf("failed to symlink linked module directory: %w", err)
		}
	}
	return nil
}

// Relink switches existing workspace symlinks without copying or modifying the
// layer directories. Validate all paths first so a missing copy cannot remove
// the original source. Real source directories are never deleted here.
func (r LinkedModuleResolver) Relink(lockfilePath, layerPath string) error {
	lockfile, err := r.ParseLockfile(lockfilePath)
	if err != nil {
		return err
	}
	type relink struct{ path, source, target string }
	var links []relink
	workspace := filepath.Dir(lockfilePath)
	for _, path := range linkedModulePaths(lockfile) {
		if r.linker == nil {
			return fmt.Errorf("workspace relinking requires a linker")
		}
		target, err := linkedModulePath(layerPath, path)
		if err != nil {
			return fmt.Errorf("unsafe workspace relink target: %w", err)
		}
		info, err := os.Stat(target)
		if err != nil {
			return fmt.Errorf("workspace relink target is unavailable: %w", err)
		}
		if !info.IsDir() {
			return fmt.Errorf("workspace relink target is not a directory: %s", path)
		}
		parent, err := linkedModulePath(workspace, filepath.Dir(path))
		if err != nil {
			return fmt.Errorf("unsafe workspace relink source parent: %w", err)
		}
		source := filepath.Join(parent, filepath.Base(path))
		info, err = os.Lstat(source)
		if err != nil {
			return fmt.Errorf("workspace relink source is unavailable: %w", err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("refusing to replace a real workspace source directory during relink: %s", path)
		}
		links = append(links, relink{path: path, source: source, target: target})
	}
	for _, link := range links {
		if err := r.linker.WithPath(link.path).Link(link.source, link.target); err != nil {
			return fmt.Errorf("failed to relink workspace module: %w", err)
		}
	}
	return nil
}
