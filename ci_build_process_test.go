package pnpminstall_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	pnpminstall "github.com/goodrain/pnpm-install"
	"github.com/goodrain/pnpm-install/fakes"
	"github.com/paketo-buildpacks/packit/v2/pexec"
	"github.com/paketo-buildpacks/packit/v2/scribe"
	"github.com/sclevine/spec"

	. "github.com/onsi/gomega"
	. "github.com/paketo-buildpacks/occam/matchers"
)

func testCIBuildProcess(t *testing.T, context spec.G, it spec.S) {
	var (
		Expect = NewWithT(t).Expect

		modulesDir  string
		cacheDir    string
		workingDir  string
		executable  *fakes.Executable
		executions  []pexec.Execution
		summer      *fakes.Summer
		environment *fakes.EnvironmentConfig
		buffer      *bytes.Buffer

		process pnpminstall.CIBuildProcess
	)

	it.Before(func() {
		var err error
		modulesDir, err = os.MkdirTemp("", "modules")
		Expect(err).NotTo(HaveOccurred())

		cacheDir, err = os.MkdirTemp("", "cache")
		Expect(err).NotTo(HaveOccurred())

		workingDir, err = os.MkdirTemp("", "working-dir")
		Expect(err).NotTo(HaveOccurred())

		executable = &fakes.Executable{}
		executable.ExecuteCall.Stub = func(execution pexec.Execution) error {
			executions = append(executions, execution)
			if _, err := fmt.Fprintln(execution.Stdout, "stdout output"); err != nil {
				return err
			}
			if _, err := fmt.Fprintln(execution.Stderr, "stderr output"); err != nil {
				return err
			}
			return nil
		}

		summer = &fakes.Summer{}

		environment = &fakes.EnvironmentConfig{}
		environment.LookupCall.Returns.Value = "some-val"
		environment.LookupCall.Returns.Found = true

		buffer = bytes.NewBuffer(nil)

		process = pnpminstall.NewCIBuildProcess(executable, summer, environment, scribe.NewLogger(buffer))
	})

	it.After(func() {
		Expect(os.RemoveAll(modulesDir)).To(Succeed())
		Expect(os.RemoveAll(cacheDir)).To(Succeed())
		Expect(os.RemoveAll(workingDir)).To(Succeed())
	})

	context("ShouldRun", func() {
		context("when the checksum matches the layer metadata shasum", func() {
			it.Before(func() {
				summer.SumCall.Returns.String = "some-cache-sha"
			})

			it("returns false", func() {
				run, sha, err := process.ShouldRun(workingDir, map[string]interface{}{
					"cache_sha": "some-cache-sha",
				}, "some-npmrc-path")
				Expect(err).NotTo(HaveOccurred())

				Expect(summer.SumCall.Receives.Paths[0]).To(Equal(filepath.Join(workingDir, "package.json")))
				Expect(summer.SumCall.Receives.Paths[1]).To(Equal(filepath.Join(workingDir, "pnpm-lock.yaml")))
				Expect(summer.SumCall.Receives.Paths[2]).To(ContainSubstring("executable_response"))

				Expect(run).To(BeFalse())
				Expect(sha).To(BeEmpty())
				for _, ex := range executions {
					Expect(ex.Env).To(Equal(append(os.Environ(), "NPM_CONFIG_GLOBALCONFIG=some-npmrc-path", "npm_config_manage_package_manager_versions=false")))
				}
				lastExecution := executions[len(executions)-1]
				Expect(lastExecution.Args).To(Equal([]string{"--version"}))
				Expect(lastExecution.Dir).To(Equal(workingDir))
			})
		})

		context("when the checksum does not match the layer metadata shasum", func() {
			it.Before(func() {
				summer.SumCall.Returns.String = "other-cache-sha"
			})

			it("returns false", func() {
				run, sha, err := process.ShouldRun(workingDir, map[string]interface{}{
					"cache_sha": "some-cache-sha",
				}, "some-npmrc-path")
				Expect(err).NotTo(HaveOccurred())

				Expect(summer.SumCall.Receives.Paths[0]).To(Equal(filepath.Join(workingDir, "package.json")))
				Expect(summer.SumCall.Receives.Paths[1]).To(Equal(filepath.Join(workingDir, "pnpm-lock.yaml")))
				Expect(summer.SumCall.Receives.Paths[2]).To(ContainSubstring("executable_response"))

				Expect(run).To(BeTrue())
				Expect(sha).To(Equal("other-cache-sha"))
				for _, ex := range executions {
					Expect(ex.Env).To(Equal(append(os.Environ(), "NPM_CONFIG_GLOBALCONFIG=some-npmrc-path", "npm_config_manage_package_manager_versions=false")))
				}

				lastExecution := executions[len(executions)-1]
				Expect(lastExecution.Args).To(Equal([]string{"--version"}))
				Expect(lastExecution.Dir).To(Equal(workingDir))
			})
		})

		context("when the layer metadata does not have a checksum", func() {
			it.Before(func() {
				summer.SumCall.Returns.String = "other-cache-sha"
			})

			it("returns false", func() {
				run, sha, err := process.ShouldRun(workingDir, nil, "some-npmrc-path")
				Expect(err).NotTo(HaveOccurred())

				Expect(summer.SumCall.Receives.Paths[0]).To(Equal(filepath.Join(workingDir, "package.json")))
				Expect(summer.SumCall.Receives.Paths[1]).To(Equal(filepath.Join(workingDir, "pnpm-lock.yaml")))
				Expect(summer.SumCall.Receives.Paths[2]).To(ContainSubstring("executable_response"))

				Expect(run).To(BeTrue())
				Expect(sha).To(Equal("other-cache-sha"))
				for _, ex := range executions {
					Expect(ex.Env).To(Equal(append(os.Environ(), "NPM_CONFIG_GLOBALCONFIG=some-npmrc-path", "npm_config_manage_package_manager_versions=false")))
				}

				lastExecution := executions[len(executions)-1]
				Expect(lastExecution.Args).To(Equal([]string{"--version"}))
				Expect(lastExecution.Dir).To(Equal(workingDir))
			})
		})

		context("failure cases", func() {
			context("when the there is an error in the checksummer process", func() {
				it.Before(func() {
					summer.SumCall.Returns.Error = errors.New("checksummer error")
				})

				it("returns an error", func() {
					_, _, err := process.ShouldRun(workingDir, nil, "")
					Expect(err).To(MatchError("checksummer error"))
				})
			})

			context("when pnpm get user-agent fails to execute", func() {
				it.Before(func() {
					executable.ExecuteCall.Stub = func(execution pexec.Execution) error {
						return errors.New("very bad error")
					}
					process = pnpminstall.NewCIBuildProcess(executable, summer, environment, scribe.NewLogger(buffer))
				})

				it("fails", func() {
					_, _, err := process.ShouldRun(workingDir, nil, "")
					Expect(err).To(MatchError(ContainSubstring("very bad error")))
					Expect(err).To(MatchError(ContainSubstring("failed to execute pnpm --version")))
				})
			})

		})
	})

	context("Run", func() {
		context("launch is false", func() {
			it("succeeds", func() {
				Expect(process.Run(modulesDir, cacheDir, workingDir, "some-npmrc-path", false)).To(Succeed())

				Expect(executable.ExecuteCall.Receives.Execution.Args).To(Equal([]string{"install", "--frozen-lockfile", "--store-dir", filepath.Join(cacheDir, "store"), "--reporter=append-only"}))
				Expect(executable.ExecuteCall.Receives.Execution.Dir).To(Equal(workingDir))
				Expect(executable.ExecuteCall.Receives.Execution.Env).To(Equal(append(os.Environ(), "PNPM_HOME="+cacheDir, "CI=true", "NPM_CONFIG_LOGLEVEL=some-val", "NPM_CONFIG_GLOBALCONFIG=some-npmrc-path", "NODE_ENV=development", "npm_config_manage_package_manager_versions=false")))
				Expect(buffer.String()).To(ContainLines(
					fmt.Sprintf("    Running 'pnpm install --frozen-lockfile --store-dir %s --reporter=append-only'", filepath.Join(cacheDir, "store")),
					"      stdout output",
					"      stderr output",
				))

				path, err := os.Readlink(filepath.Join(workingDir, "node_modules"))
				Expect(err).NotTo(HaveOccurred())
				Expect(path).To(Equal(filepath.Join(modulesDir, "node_modules")))
			})
		})

		context("launch is true", func() {
			it("succeeds", func() {
				Expect(process.Run(modulesDir, cacheDir, workingDir, "some-npmrc-path", true)).To(Succeed())

				Expect(executable.ExecuteCall.Receives.Execution.Args).To(Equal([]string{"install", "--frozen-lockfile", "--store-dir", filepath.Join(cacheDir, "store"), "--reporter=append-only"}))
				Expect(executable.ExecuteCall.Receives.Execution.Dir).To(Equal(workingDir))
				Expect(executable.ExecuteCall.Receives.Execution.Env).To(Equal(append(os.Environ(), "PNPM_HOME="+cacheDir, "CI=true", "NPM_CONFIG_LOGLEVEL=some-val", "NPM_CONFIG_GLOBALCONFIG=some-npmrc-path", "npm_config_manage_package_manager_versions=false")))
				Expect(buffer.String()).To(ContainLines(
					fmt.Sprintf("    Running 'pnpm install --frozen-lockfile --store-dir %s --reporter=append-only'", filepath.Join(cacheDir, "store")),
					"      stdout output",
					"      stderr output",
				))

				path, err := os.Readlink(filepath.Join(workingDir, "node_modules"))
				Expect(err).NotTo(HaveOccurred())
				Expect(path).To(Equal(filepath.Join(modulesDir, "node_modules")))
			})
		})

		context("failure cases", func() {
			context("when the node_modules directory cannot be created", func() {
				it.Before(func() {
					Expect(os.Chmod(workingDir, 0000)).To(Succeed())
				})

				it.After(func() {
					Expect(os.Chmod(workingDir, os.ModePerm)).To(Succeed())
				})

				it("returns an error", func() {
					err := process.Run(modulesDir, cacheDir, workingDir, "", false)
					Expect(err).To(MatchError(ContainSubstring("permission denied")))
				})
			})

			context("when the node_modules directory cannot be moved to the layer", func() {
				it.Before(func() {
					Expect(os.Chmod(modulesDir, 0000)).To(Succeed())
				})

				it.After(func() {
					Expect(os.Chmod(modulesDir, os.ModePerm)).To(Succeed())
				})

				it("returns an error", func() {
					err := process.Run(modulesDir, cacheDir, workingDir, "", false)
					Expect(err).To(MatchError(ContainSubstring("permission denied")))
				})
			})

			context("when the executable fails", func() {
				it.Before(func() {
					executable.ExecuteCall.Stub = func(execution pexec.Execution) error {
						if _, err := fmt.Fprintln(execution.Stdout, "ci failure on stdout"); err != nil {
							return err
						}
						if _, err := fmt.Fprintln(execution.Stderr, "ci failure on stderr"); err != nil {
							return err
						}
						return errors.New("failed to execute")
					}
				})

				it("returns an error", func() {
					err := process.Run(modulesDir, cacheDir, workingDir, "", false)
					Expect(buffer.String()).To(ContainLines(
						fmt.Sprintf("    Running 'pnpm install --frozen-lockfile --store-dir %s --reporter=append-only'", filepath.Join(cacheDir, "store")),
						"      ci failure on stdout",
						"      ci failure on stderr",
					))
					Expect(err).To(MatchError("pnpm install failed: failed to execute"))
				})
			})
		})
	})
}
