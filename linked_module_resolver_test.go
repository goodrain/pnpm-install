package pnpminstall_test

import (
	"os"
	"path/filepath"
	"testing"

	pnpminstall "github.com/goodrain/pnpm-install"
	"github.com/sclevine/spec"

	. "github.com/onsi/gomega"
)

func testLinkedModuleResolver(t *testing.T, context spec.G, it spec.S) {
	var (
		Expect = NewWithT(t).Expect

		workspace, layerPath, otherLayerPath, tmpDir string
		resolver                                     pnpminstall.LinkedModuleResolver
	)

	it.Before(func() {
		var err error
		workspace, err = os.MkdirTemp("", "workspace")
		Expect(err).NotTo(HaveOccurred())

		layerPath, err = os.MkdirTemp("", "layer")
		Expect(err).NotTo(HaveOccurred())

		otherLayerPath, err = os.MkdirTemp("", "another-layer")
		Expect(err).NotTo(HaveOccurred())

		tmpDir, err = os.MkdirTemp("", "")
		Expect(err).NotTo(HaveOccurred())

		Expect(os.MkdirAll(filepath.Join(workspace, "src", "packages", "module-1"), os.ModePerm)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(workspace, "src", "packages", "module-1", "index.js"), nil, 0400)).To(Succeed())

		Expect(os.MkdirAll(filepath.Join(workspace, "workspaces", "example", "module-3"), os.ModePerm)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(workspace, "workspaces", "example", "module-3", "index.js"), nil, 0400)).To(Succeed())

		Expect(os.MkdirAll(filepath.Join(workspace, "module-5"), os.ModePerm)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(workspace, "module-5", "index.js"), nil, 0400)).To(Succeed())

		err = os.WriteFile(filepath.Join(workspace, "pnpm-lock.yaml"), []byte(`lockfileVersion: '9.0'
importers:
  .:
    dependencies:
      "module-1":
        specifier: "workspace:*"
        version: "link:src/packages/module-1"
      "module-2":
        specifier: "^1.0.0"
        version: "1.0.0"
      "module-3":
        specifier: "workspace:*"
        version: "link:workspaces/example/module-3"
      "module-4":
        specifier: "^1.0.0"
        version: "1.0.0"
      "module-5":
        specifier: "workspace:*"
        version: "link:module-5"
`), 0600)
		Expect(err).NotTo(HaveOccurred())

		resolver = pnpminstall.NewLinkedModuleResolver(pnpminstall.NewLinker(tmpDir))
	})

	it.After(func() {
		Expect(os.RemoveAll(workspace)).To(Succeed())
		Expect(os.RemoveAll(layerPath)).To(Succeed())
		Expect(os.RemoveAll(otherLayerPath)).To(Succeed())
		Expect(os.RemoveAll(tmpDir)).To(Succeed())
	})

	context("Resolve", func() {
		it("resolves all linked modules in a pnpm-lock.yaml", func() {
			err := resolver.Resolve(filepath.Join(workspace, "pnpm-lock.yaml"), layerPath)
			Expect(err).NotTo(HaveOccurred())

			Expect(filepath.Join(layerPath, "module-5", "index.js")).To(BeARegularFile())
			Expect(filepath.Join(layerPath, "src", "packages", "module-1", "index.js")).To(BeARegularFile())
			Expect(filepath.Join(layerPath, "workspaces", "example", "module-3", "index.js")).To(BeARegularFile())

			link, err := os.Readlink(filepath.Join(workspace, "module-5"))
			Expect(err).NotTo(HaveOccurred())
			Expect(link).To(Equal(filepath.Join(tmpDir, "module-5")))

			link, err = os.Readlink(link)
			Expect(err).NotTo(HaveOccurred())
			Expect(link).To(Equal(filepath.Join(layerPath, "module-5")))

			link, err = os.Readlink(filepath.Join(workspace, "src", "packages", "module-1"))
			Expect(err).NotTo(HaveOccurred())
			Expect(link).To(Equal(filepath.Join(tmpDir, "src", "packages", "module-1")))

			link, err = os.Readlink(link)
			Expect(err).NotTo(HaveOccurred())
			Expect(link).To(Equal(filepath.Join(layerPath, "src", "packages", "module-1")))

			link, err = os.Readlink(filepath.Join(workspace, "workspaces", "example", "module-3"))
			Expect(err).NotTo(HaveOccurred())
			Expect(link).To(Equal(filepath.Join(tmpDir, "workspaces", "example", "module-3")))

			link, err = os.Readlink(link)
			Expect(err).NotTo(HaveOccurred())
			Expect(link).To(Equal(filepath.Join(layerPath, "workspaces", "example", "module-3")))
		})

		context("failure cases", func() {
			context("when the lockfile cannot be opened", func() {
				it("returns an error", func() {
					err := resolver.Resolve("/no/such/path/to/pnpm-lock.yaml", layerPath)
					Expect(err).To(MatchError(ContainSubstring(`failed to open "pnpm-lock.yaml"`)))
				})
			})

			context("when the lockfile cannot be parsed", func() {
				it.Before(func() {
					Expect(os.WriteFile(filepath.Join(workspace, "pnpm-lock.yaml"), []byte("%%%"), 0600)).To(Succeed())
				})

				it("returns an error", func() {
					err := resolver.Resolve(filepath.Join(workspace, "pnpm-lock.yaml"), layerPath)
					Expect(err).To(MatchError(ContainSubstring(`failed to parse "pnpm-lock.yaml"`)))
				})
			})

			context("when the destination cannot be scaffolded", func() {
				it.Before(func() {
					err := os.WriteFile(filepath.Join(workspace, "pnpm-lock.yaml"), []byte(`lockfileVersion: '9.0'
importers:
  .:
    dependencies:
      "module":
        specifier: "workspace:*"
        version: "link:src/packages/module"
`), 0600)
					Expect(err).NotTo(HaveOccurred())

					Expect(os.Mkdir(filepath.Join(layerPath, "sub-dir"), 0400)).To(Succeed())
				})

				it("returns an error", func() {
					err := resolver.Resolve(filepath.Join(workspace, "pnpm-lock.yaml"), filepath.Join(layerPath, "sub-dir"))
					Expect(err).To(MatchError(ContainSubstring("failed to setup linked module directory scaffolding")))
				})
			})

			context("when the destination exists", func() {
				it.Before(func() {
					Expect(os.MkdirAll(filepath.Join(layerPath, "module-5"), os.ModePerm)).To(Succeed())
					Expect(os.WriteFile(filepath.Join(layerPath, "module-5", "index.js"), nil, 0400)).To(Succeed())
				})

				it("returns an error", func() {
					err := resolver.Resolve(filepath.Join(workspace, "pnpm-lock.yaml"), layerPath)
					Expect(err).To(MatchError(ContainSubstring("failed to copy linked module directory to layer path")))
				})
			})

			context("when the destination cannot be linked", func() {
				it.Before(func() {
					Expect(os.Chmod(tmpDir, 0000)).To(Succeed())
				})

				it("returns an error", func() {
					err := resolver.Resolve(filepath.Join(workspace, "pnpm-lock.yaml"), layerPath)
					Expect(err).To(MatchError(ContainSubstring("failed to symlink linked module directory")))
				})
			})
		})
	})

	context("Copy", func() {
		it.Before(func() {
			Expect(os.MkdirAll(filepath.Join(layerPath, "module-5"), os.ModePerm)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(layerPath, "module-5", "index.js"), nil, 0400)).To(Succeed())

			Expect(os.MkdirAll(filepath.Join(layerPath, "src", "packages", "module-1"), os.ModePerm)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(layerPath, "src", "packages", "module-1", "index.js"), nil, 0400)).To(Succeed())

			Expect(os.MkdirAll(filepath.Join(layerPath, "workspaces", "example", "module-3"), os.ModePerm)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(layerPath, "workspaces", "example", "module-3", "index.js"), nil, 0400)).To(Succeed())

		})

		it("resolves all linked modules in a pnpm-lock.yaml", func() {
			err := resolver.Copy(filepath.Join(workspace, "pnpm-lock.yaml"), layerPath, otherLayerPath)
			Expect(err).NotTo(HaveOccurred())

			Expect(filepath.Join(otherLayerPath, "module-5", "index.js")).To(BeARegularFile())
			Expect(filepath.Join(otherLayerPath, "src", "packages", "module-1", "index.js")).To(BeARegularFile())
			Expect(filepath.Join(otherLayerPath, "workspaces", "example", "module-3", "index.js")).To(BeARegularFile())

		})

		context("failure cases", func() {
			context("when the lockfile cannot be opened", func() {
				it("returns an error", func() {
					err := resolver.Copy("/no/such/path/to/pnpm-lock.yaml", layerPath, otherLayerPath)
					Expect(err).To(MatchError(ContainSubstring(`failed to open "pnpm-lock.yaml"`)))
				})
			})

			context("when the lockfile cannot be parsed", func() {
				it.Before(func() {
					Expect(os.WriteFile(filepath.Join(workspace, "pnpm-lock.yaml"), []byte("%%%"), 0600)).To(Succeed())
				})

				it("returns an error", func() {
					err := resolver.Copy(filepath.Join(workspace, "pnpm-lock.yaml"), layerPath, otherLayerPath)
					Expect(err).To(MatchError(ContainSubstring(`failed to parse "pnpm-lock.yaml"`)))
				})
			})

			context("when the destination cannot be scaffolded", func() {
				it.Before(func() {
					err := os.WriteFile(filepath.Join(workspace, "pnpm-lock.yaml"), []byte(`lockfileVersion: '9.0'
importers:
  .:
    dependencies:
      "module":
        specifier: "workspace:*"
        version: "link:src/packages/module"
`), 0600)
					Expect(err).NotTo(HaveOccurred())

					Expect(os.Mkdir(filepath.Join(otherLayerPath, "sub-dir"), 0400)).To(Succeed())
				})

				it("returns an error", func() {
					err := resolver.Copy(filepath.Join(workspace, "pnpm-lock.yaml"), layerPath, filepath.Join(otherLayerPath, "sub-dir"))
					Expect(err).To(MatchError(ContainSubstring("failed to setup linked module directory scaffolding")))
				})
			})

			context("when the destination exists", func() {
				it.Before(func() {
					Expect(os.MkdirAll(filepath.Join(otherLayerPath, "module-5"), os.ModePerm)).To(Succeed())
					Expect(os.WriteFile(filepath.Join(otherLayerPath, "module-5", "index.js"), nil, 0400)).To(Succeed())
				})

				it("returns an error", func() {
					err := resolver.Copy(filepath.Join(workspace, "pnpm-lock.yaml"), layerPath, otherLayerPath)
					Expect(err).To(MatchError(ContainSubstring("failed to copy linked module directory to layer path")))
				})
			})

		})
	})
}

func TestUnitLinkedModulesPNPMImporterReferences(t *testing.T) {
	root := t.TempDir()
	lock := filepath.Join(root, "pnpm-lock.yaml")
	contents := `lockfileVersion: '9.0'
importers:
  .:
    dependencies:
      root-link:
        specifier: workspace:*
        version: link:packages/shared
    optionalDependencies:
      optional:
        specifier: workspace:*
        version: link:packages/optional
  apps/web:
    devDependencies:
      shared:
        specifier: workspace:*
        version: link:../../packages/shared
      legacy:
        specifier: link:../../packages/legacy
        version: link:../../packages/legacy
packages:
  local@file:packages/local:
    resolution:
      directory: packages/local
      type: directory
`
	if err := os.WriteFile(lock, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	resolver := pnpminstall.NewLinkedModuleResolver(pnpminstall.NewLinker(t.TempDir()))
	parsed, err := resolver.ParseLockfile(lock)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Packages) != 4 {
		t.Fatalf("got %d linked directories, want 4: %#v", len(parsed.Packages), parsed)
	}
	for _, target := range []string{"packages/shared", "packages/optional", "packages/legacy", "packages/local"} {
		found := false
		for _, item := range parsed.Packages {
			if item.Resolved == target && item.Link {
				found = true
			}
		}
		if !found {
			t.Errorf("missing linked target %q in %#v", target, parsed)
		}
	}
}

func TestUnitLinkedModulesRejectEscapingPaths(t *testing.T) {
	for _, reference := range []string{"../outside", "/etc", ".", `..\\outside`} {
		t.Run(reference, func(t *testing.T) {
			root := t.TempDir()
			lock := filepath.Join(root, "pnpm-lock.yaml")
			contents := "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      local:\n        version: 'link:" + reference + "'\n"
			if err := os.WriteFile(lock, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			resolver := pnpminstall.NewLinkedModuleResolver(pnpminstall.NewLinker(t.TempDir()))
			if _, err := resolver.ParseLockfile(lock); err == nil {
				t.Fatalf("unsafe linked target %q accepted", reference)
			}
		})
	}
}

func TestUnitLinkedModulesRejectSymlinkEscapes(t *testing.T) {
	for _, escapeSource := range []bool{true, false} {
		t.Run(map[bool]string{true: "source", false: "destination"}[escapeSource], func(t *testing.T) {
			workspace, layer, outside := t.TempDir(), t.TempDir(), t.TempDir()
			lock := filepath.Join(workspace, "pnpm-lock.yaml")
			if err := os.WriteFile(lock, []byte("lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      local:\n        version: link:packages/local\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(outside, "local"), 0700); err != nil {
				t.Fatal(err)
			}
			if escapeSource {
				if err := os.Symlink(outside, filepath.Join(workspace, "packages")); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.MkdirAll(filepath.Join(workspace, "packages", "local"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(layer, "packages")); err != nil {
					t.Fatal(err)
				}
			}
			resolver := pnpminstall.NewLinkedModuleResolver(pnpminstall.NewLinker(t.TempDir()))
			if err := resolver.Resolve(lock, layer); err == nil {
				t.Fatal("symlink escape accepted")
			}
		})
	}
}

func TestUnitLinkedModulesParseOlderScalarLinks(t *testing.T) {
	root := t.TempDir()
	lock := filepath.Join(root, "pnpm-lock.yaml")
	if err := os.WriteFile(lock, []byte("lockfileVersion: '6.0'\nimporters:\n  .:\n    dependencies:\n      local: link:packages/local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	resolver := pnpminstall.NewLinkedModuleResolver(pnpminstall.NewLinker(t.TempDir()))
	parsed, err := resolver.ParseLockfile(lock)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Packages) != 1 || !parsed.Packages["packages/local"].Link {
		t.Fatalf("scalar link lost: %#v", parsed)
	}
}

func TestUnitLinkedModulesAvoidDuplicateNestedCopies(t *testing.T) {
	root := t.TempDir()
	lock := filepath.Join(root, "pnpm-lock.yaml")
	if err := os.WriteFile(lock, []byte("lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      parent:\n        version: link:packages/local\n      child:\n        version: link:packages/local/nested\n"), 0600); err != nil {
		t.Fatal(err)
	}
	resolver := pnpminstall.NewLinkedModuleResolver(pnpminstall.NewLinker(t.TempDir()))
	parsed, err := resolver.ParseLockfile(lock)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Packages) != 1 || !parsed.Packages["packages/local"].Link {
		t.Fatalf("nested directory would be copied twice: %#v", parsed)
	}
}

func TestUnitLinkedModulesRelinkKeepsIndependentLayers(t *testing.T) {
	workspace, build, launch := t.TempDir(), t.TempDir(), t.TempDir()
	lock := filepath.Join(workspace, "pnpm-lock.yaml")
	if err := os.WriteFile(lock, []byte("lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      local:\n        version: link:packages/local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workspace, "packages/local"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "packages/local/value"), []byte("build"), 0644); err != nil {
		t.Fatal(err)
	}
	resolver := pnpminstall.NewLinkedModuleResolver(pnpminstall.NewLinker(t.TempDir()))
	if err := resolver.Resolve(lock, build); err != nil {
		t.Fatal(err)
	}
	if err := resolver.Copy(lock, build, launch); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(launch, "packages/local/value"), []byte("launch"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := resolver.Relink(lock, launch); err != nil {
		t.Fatal(err)
	}
	value, err := os.ReadFile(filepath.Join(workspace, "packages/local/value"))
	if err != nil {
		t.Fatal(err)
	}
	if string(value) != "launch" {
		t.Fatalf("workspace was not connected to launch copy: %q", value)
	}
	value, err = os.ReadFile(filepath.Join(build, "packages/local/value"))
	if err != nil {
		t.Fatal(err)
	}
	if string(value) != "build" {
		t.Fatalf("build cache changed during relink: %q", value)
	}
	if err := resolver.Relink(lock, build); err != nil {
		t.Fatal(err)
	}
	value, err = os.ReadFile(filepath.Join(workspace, "packages/local/value"))
	if err != nil {
		t.Fatal(err)
	}
	if string(value) != "build" {
		t.Fatalf("build script lost original build layer: %q", value)
	}
	value, err = os.ReadFile(filepath.Join(launch, "packages/local/value"))
	if err != nil {
		t.Fatal(err)
	}
	if string(value) != "launch" {
		t.Fatalf("pruned launch copy was overwritten: %q", value)
	}
}

func TestUnitLinkedModulesRelinkValidatesBeforeReplacingSource(t *testing.T) {
	for _, scenario := range []string{"missing target", "target symlink", "real source directory", "source parent symlink"} {
		t.Run(scenario, func(t *testing.T) {
			workspace, build, launch, outside := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
			lock := filepath.Join(workspace, "pnpm-lock.yaml")
			if err := os.WriteFile(lock, []byte("lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      local:\n        version: link:packages/local\n"), 0600); err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(workspace, "packages/local")
			if err := os.MkdirAll(source, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(source, "value"), []byte("original"), 0644); err != nil {
				t.Fatal(err)
			}
			resolver := pnpminstall.NewLinkedModuleResolver(pnpminstall.NewLinker(t.TempDir()))
			if err := resolver.Resolve(lock, build); err != nil {
				t.Fatal(err)
			}
			if err := resolver.Copy(lock, build, launch); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "missing target":
				if err := os.RemoveAll(filepath.Join(launch, "packages/local")); err != nil {
					t.Fatal(err)
				}
			case "target symlink":
				if err := os.RemoveAll(filepath.Join(launch, "packages")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(launch, "packages")); err != nil {
					t.Fatal(err)
				}
			case "real source directory":
				if err := os.Remove(source); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(source, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(source, "value"), []byte("original"), 0644); err != nil {
					t.Fatal(err)
				}
			case "source parent symlink":
				if err := os.RemoveAll(filepath.Join(workspace, "packages")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(outside, "local"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(outside, "local/value"), []byte("original"), 0644); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(workspace, "packages")); err != nil {
					t.Fatal(err)
				}
			}
			if err := resolver.Relink(lock, launch); err == nil {
				t.Fatal("unsafe relink accepted")
			}
			value, err := os.ReadFile(filepath.Join(source, "value"))
			if err != nil {
				t.Fatal(err)
			}
			if string(value) != "original" {
				t.Fatalf("failed preflight changed source: %q", value)
			}
		})
	}
}
