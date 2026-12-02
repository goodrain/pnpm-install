# Rainbond Buildpack for PNPM Install

The PNPM Install CNB installs and verifies the requested PNPM version using the
Node Engine CNB, then manages application dependencies from `pnpm-lock.yaml`.

## Integration

The PNPM Install CNB provides `node_modules` as a dependency. Downstream
buildpacks can require the `node_modules` dependency by generating a [Build
Plan TOML](https://github.com/buildpacks/spec/blob/master/buildpack.md#build-plan-toml)
file that looks like the following:

```toml
[[requires]]

  # The name of the PNPM Install dependency is "node_modules". This value is
  # considered part of the public API for the buildpack and will not change
  # without a plan for deprecation.
  name = "node_modules"

  # Note: The version field is unsupported as there is no version for a set of
  # node modules.

  # The PNPM Install buildpack supports some non-required metadata options.
  [requires.metadata]

    # Setting the build flag to true will ensure that the node modules are
    # available for subsequent buildpacks during their build phase.
    # If you are writing a buildpack that needs to run a node module during its build
    # process, this flag should be set to true.
    build = true

    # Setting the launch flag to true will ensure that the packages managed by
    # PNPM will be available for the running application. If you
    # are writing an application that needs to run node modules at runtime, this
    # flag should be set to true.
    launch = true
```

## Configuration

| Environment Variable           | Description                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `$BP_PNPM_VERSION`              | If set, this requested version of `pnpm` will be used instead of the one provided by the `nodejs` installation.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| `$BP_KEEP_NODE_BUILD_CACHE`    | If set to `true` (default `false`), the folder `node_modules/.cache` will not be removed after the build, but will be readonly at runtime.                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `BP_PNPM_INCLUDE_BUILD_PYTHON` | If set, or if set to `true` (default `false`), the [cpython](https://github.com/paketo-buildpacks/cpython) buildpack will participate making Python available on the PATH only during the build. This is required because `pnpm install` uses `node-gyp` to compile native modules, which requires Python. Note that the `BP_PNPM_INCLUDE_BUILD_PYTHON` variable is not necessary for the [builder-jammy-full](https://github.com/paketo-buildpacks/builder-jammy-full) and for the UBI builders ([ubi-8-builder](https://github.com/paketo-buildpacks/builder-ubi8-base), [ubi-9-builder](https://github.com/paketo-buildpacks/ubi-9-builder), etc.), as Python is already available on the PATH. |

## Usage

To package this buildpack for consumption:

```
$ ./scripts/package.sh --version <version-number>
```

This will create a `buildpackage.cnb` file under the `build` directory which you
can use to build your app as follows:
`pack build <app-name> -p <path-to-app> -b <path/to/node-engine.cnb> -b build/buildpackage.cnb`

## Specifying a project path

To specify a project subdirectory to be used as the root of the app, please use
the `BP_NODE_PROJECT_PATH` environment variable at build time either directly
(e.g. `pack build my-app --env BP_NODE_PROJECT_PATH=./src/my-app`) or through a
[`project.toml`
file](https://github.com/buildpacks/spec/blob/main/extensions/project-descriptor.md).
This could be useful if your app is a part of a monorepo.

## Run Tests

To run all unit tests, run:

```
./scripts/unit.sh
```

To run all integration tests, run:

```
/scripts/integration.sh
```

## Stack support

For most apps, the PNPM Install Buildpack runs fine on the [Base
builder](https://github.com/paketo-buildpacks/stacks#metadata-for-paketo-buildrun-stack-images).
But when the app requires compilation of native extensions using `node-gyp`,
the buildpack requires that you use the [Full
builder](https://github.com/paketo-buildpacks/stacks#metadata-for-paketo-buildrun-stack-images).
This is because `node-gyp` requires `python` that's absent on the Base builder,
and the module may require other shared objects.

## PNPM fork behavior

- `BP_PNPM_VERSION` takes precedence over `package.json`'s `packageManager`; the buildpack's declared default is used otherwise. Cached PNPM executables must satisfy the request, and a newly installed executable is checked again. Automatic PNPM version management is disabled for bootstrap, build commands, subsequent buildpacks and launch, so PNPM cannot independently override the selected version or download another CLI.
- Release metadata declares an exact default and a verified distribution. The tarball is downloaded to a temporary file, checked before npm sees it, installed, and removed. `BP_DEPENDENCY_MIRROR` supports HTTPS or `file://` mirrors; relative file mirrors resolve from the buildpack directory, never the application directory.
- Corepack integrity-qualified packageManager versions are verified when they match a declared distribution. A different integrity-qualified version without a matching verified distribution fails explicitly; the integrity suffix is never silently discarded.
- Build-module cache keys include the actual Node binary, target and inherited package-manager configuration, and available npmrc inputs. Workspace/local directory inputs conservatively rebuild module layers because their code can change without a lockfile version change. The PNPM download store remains cached.
- Production dependencies are installed with the frozen lockfile and `--prod`; the build's development dependencies remain available to subsequent buildpacks. The launch exec.d helper switches links to production modules at application start.
- PNPM lifecycle script approvals remain controlled by the project. The first complete install/rebuild executes permitted scripts with build tools available; the production-only install uses `--ignore-scripts` so it preserves the existing build outputs without rerunning scripts after removing their development tools. The buildpack does not globally enable otherwise blocked dependency scripts.

## Release metadata contract

An official release pipeline updates only the following standard TOML metadata, preserving the PNPM fork source and unit tests. There must be one matching PNPM dependency, a complete supported-target declaration, and a valid upstream checksum. For example (replace the checksum placeholder with the actual published checksum):

```toml
[metadata.default-versions]
pnpm = "10.34.9"

[[metadata.dependencies]]
id = "pnpm"
version = "10.34.9"
uri = "https://registry.npmjs.org/pnpm/-/pnpm-10.34.9.tgz"
checksum = "sha512:<actual upstream hexadecimal checksum>"
targets = [{os = "linux", arch = "amd64"}, {os = "linux", arch = "arm64"}]
```

Partial, mismatched or unsupported metadata is rejected. An unconfigured legacy caller can retain the previous `latest` behavior; official release preparation requires the complete metadata contract. Unit tests use their own temporary metadata and fake command/transport boundaries, so publishing a new default does not require rewriting test expectations or accessing a real global npm installation.
