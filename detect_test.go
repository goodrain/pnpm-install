package pnpminstall_test

import (
	"os"
	"path/filepath"
	"testing"

	pnpminstall "github.com/goodrain/pnpm-install"
	"github.com/paketo-buildpacks/packit/v2"
	"github.com/sclevine/spec"

	. "github.com/onsi/gomega"
)

func testDetect(t *testing.T, context spec.G, it spec.S) {
	var (
		Expect = NewWithT(t).Expect

		detect     packit.DetectFunc
		filePath   string
		workingDir string
	)

	it.Before(func() {
		workingDir = t.TempDir()
		filePath = filepath.Join(workingDir, "package.json")
		Expect(os.WriteFile(filePath, []byte(`{
			"engines": {
					"node": "1.2.3"
			}
		}`), 0600)).To(Succeed())

		t.Setenv("BP_NODE_PROJECT_PATH", "")
		Expect(os.WriteFile(filepath.Join(workingDir, "pnpm-lock.yaml"), []byte("lockfileVersion: '9.0'\nimporters:\n  .: {}\n"), 0600)).To(Succeed())

		detect = pnpminstall.Detect()
	})

	it("returns a plan that provides node_modules", func() {
		result, err := detect(packit.DetectContext{
			WorkingDir: workingDir,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Plan).To(Equal(packit.BuildPlan{
			Provides: []packit.BuildPlanProvision{
				{Name: pnpminstall.NodeModules},
			},
			Requires: []packit.BuildPlanRequirement{
				{
					Name: pnpminstall.Node,
					Metadata: pnpminstall.BuildPlanMetadata{
						Version:       "1.2.3",
						VersionSource: "package.json",
						Build:         true,
					},
				},
			},
			Or: []packit.BuildPlan{
				{
					Provides: []packit.BuildPlanProvision{
						{Name: pnpminstall.NodeModules},
						{Name: pnpminstall.Npm},
					},
					Requires: []packit.BuildPlanRequirement{
						{
							Name: pnpminstall.Node,
							Metadata: pnpminstall.BuildPlanMetadata{
								Version:       "1.2.3",
								VersionSource: "package.json",
								Build:         true,
							},
						},
					},
				},
			},
		}))

	})

	context("when the package.json does not declare a node engine version", func() {
		it.Before(func() {
			Expect(os.WriteFile(filePath, []byte(`{
			}`), 0600)).To(Succeed())
		})

		it("returns a plan that does not declare a node version", func() {
			result, err := detect(packit.DetectContext{
				WorkingDir: workingDir,
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Plan).To(Equal(packit.BuildPlan{
				Provides: []packit.BuildPlanProvision{
					{Name: pnpminstall.NodeModules},
				},
				Requires: []packit.BuildPlanRequirement{
					{
						Name: pnpminstall.Node,
						Metadata: pnpminstall.BuildPlanMetadata{
							Build: true,
						},
					},
				},
				Or: []packit.BuildPlan{
					{
						Provides: []packit.BuildPlanProvision{
							{Name: pnpminstall.NodeModules},
							{Name: pnpminstall.Npm},
						},
						Requires: []packit.BuildPlanRequirement{
							{
								Name: pnpminstall.Node,
								Metadata: pnpminstall.BuildPlanMetadata{
									Build: true,
								},
							},
						},
					},
				},
			}))
		})
	})

	context("when the package.json file does not exist", func() {
		it.Before(func() {
			Expect(os.Remove(filePath)).To(Succeed())
		})

		it("fails detection", func() {
			_, err := detect(packit.DetectContext{
				WorkingDir: workingDir,
			})
			Expect(err).To(MatchError(packit.Fail.WithMessage("no 'package.json' found in project path %s", workingDir)))
		})
	})

	context("when $BP_PNPM_INCLUDE_BUILD_PYTHON env variable is present", func() {
		it.Before(func() {
			Expect(os.WriteFile(filePath, []byte(`{
			}`), 0600)).To(Succeed())
		})

		it.After(func() {
			Expect(os.Unsetenv("BP_PNPM_INCLUDE_BUILD_PYTHON")).To(Succeed())
		})

		it("has been set to true, it should include cpython buildpack", func() {
			Expect(os.Setenv("BP_PNPM_INCLUDE_BUILD_PYTHON", "true")).To(Succeed())
			result, err := detect(packit.DetectContext{
				WorkingDir: workingDir,
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Plan).To(Equal(packit.BuildPlan{
				Provides: []packit.BuildPlanProvision{
					{Name: pnpminstall.NodeModules},
				},
				Requires: []packit.BuildPlanRequirement{
					{
						Name: pnpminstall.Node,
						Metadata: pnpminstall.BuildPlanMetadata{
							Build: true,
						},
					},
					{
						Name: pnpminstall.Cpython,
						Metadata: pnpminstall.BuildPlanMetadata{
							Build:  true,
							Launch: false,
						},
					},
				},
				Or: []packit.BuildPlan{
					{
						Provides: []packit.BuildPlanProvision{
							{Name: pnpminstall.NodeModules},
							{Name: pnpminstall.Npm},
						},
						Requires: []packit.BuildPlanRequirement{
							{
								Name: pnpminstall.Node,
								Metadata: pnpminstall.BuildPlanMetadata{
									Build: true,
								},
							},
							{
								Name: pnpminstall.Cpython,
								Metadata: pnpminstall.BuildPlanMetadata{
									Build:  true,
									Launch: false,
								},
							},
						},
					},
				},
			}))

		})

		it("has no value, it should include cpython buildpack", func() {
			Expect(os.Setenv("BP_PNPM_INCLUDE_BUILD_PYTHON", "")).To(Succeed())

			result, err := detect(packit.DetectContext{
				WorkingDir: workingDir,
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Plan).To(Equal(packit.BuildPlan{
				Provides: []packit.BuildPlanProvision{
					{Name: pnpminstall.NodeModules},
				},
				Requires: []packit.BuildPlanRequirement{
					{
						Name: pnpminstall.Node,
						Metadata: pnpminstall.BuildPlanMetadata{
							Build: true,
						},
					},
					{
						Name: pnpminstall.Cpython,
						Metadata: pnpminstall.BuildPlanMetadata{
							Build:  true,
							Launch: false,
						},
					},
				},
				Or: []packit.BuildPlan{
					{
						Provides: []packit.BuildPlanProvision{
							{Name: pnpminstall.NodeModules},
							{Name: pnpminstall.Npm},
						},
						Requires: []packit.BuildPlanRequirement{
							{
								Name: pnpminstall.Node,
								Metadata: pnpminstall.BuildPlanMetadata{
									Build: true,
								},
							},
							{
								Name: pnpminstall.Cpython,
								Metadata: pnpminstall.BuildPlanMetadata{
									Build:  true,
									Launch: false,
								},
							},
						},
					},
				},
			}))
		})

		it("has been set to false, it does not include cpython buildpack", func() {
			Expect(os.Setenv("BP_PNPM_INCLUDE_BUILD_PYTHON", "false")).To(Succeed())

			result, err := detect(packit.DetectContext{
				WorkingDir: workingDir,
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Plan).To(Equal(packit.BuildPlan{
				Provides: []packit.BuildPlanProvision{
					{Name: pnpminstall.NodeModules},
				},
				Requires: []packit.BuildPlanRequirement{
					{
						Name: pnpminstall.Node,
						Metadata: pnpminstall.BuildPlanMetadata{
							Build: true,
						},
					},
				},
				Or: []packit.BuildPlan{
					{
						Provides: []packit.BuildPlanProvision{
							{Name: pnpminstall.NodeModules},
							{Name: pnpminstall.Npm},
						},
						Requires: []packit.BuildPlanRequirement{
							{
								Name: pnpminstall.Node,
								Metadata: pnpminstall.BuildPlanMetadata{
									Build: true,
								},
							},
						},
					},
				},
			}))
		})

		it("has been set to a random string, it does not include cpython buildpack", func() {
			Expect(os.Setenv("BP_PNPM_INCLUDE_BUILD_PYTHON", "random-string")).To(Succeed())

			result, err := detect(packit.DetectContext{
				WorkingDir: workingDir,
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Plan).To(Equal(packit.BuildPlan{
				Provides: []packit.BuildPlanProvision{
					{Name: pnpminstall.NodeModules},
				},
				Requires: []packit.BuildPlanRequirement{
					{
						Name: pnpminstall.Node,
						Metadata: pnpminstall.BuildPlanMetadata{
							Build: true,
						},
					},
				},
				Or: []packit.BuildPlan{
					{
						Provides: []packit.BuildPlanProvision{
							{Name: pnpminstall.NodeModules},
							{Name: pnpminstall.Npm},
						},
						Requires: []packit.BuildPlanRequirement{
							{
								Name: pnpminstall.Node,
								Metadata: pnpminstall.BuildPlanMetadata{
									Build: true,
								},
							},
						},
					},
				},
			}))
		})
	})

	context("failure cases", func() {
		context("when the package.json parser fails", func() {
			it.Before(func() {
				Expect(os.WriteFile(filePath, []byte(`%%%`), 0600)).To(Succeed())
			})

			it("returns an error", func() {
				_, err := detect(packit.DetectContext{
					WorkingDir: workingDir,
				})
				Expect(err).To(MatchError("unable to decode package.json invalid character '%' looking for beginning of value"))
			})
		})

		context("when the project path parser fails", func() {
			it.Before(func() {
				t.Setenv("BP_NODE_PROJECT_PATH", "does_not_exist")
			})

			it("returns an error", func() {
				_, err := detect(packit.DetectContext{
					WorkingDir: "/working-dir",
				})
				Expect(err).To(MatchError("could not find project path \"/working-dir/does_not_exist\": stat /working-dir/does_not_exist: no such file or directory"))
			})
		})
	})
}
