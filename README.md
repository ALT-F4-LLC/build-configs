# build-configs

[![License: Apache 2.0](https://img.shields.io/github/license/ALT-F4-LLC/build-configs)](./LICENSE)
[![Build Status](https://img.shields.io/github/actions/workflow/status/ALT-F4-LLC/build-configs/.github/workflows/ci.yaml)](https://github.com/ALT-F4-LLC/build-configs/actions)

build-configs is an easy-to-use, standardised configuration generator built to
ease development overhead when bootstrapping and updating configuration in
ALT-F4 projects.

It was built primarily to solve problems within ALT-F4, but was chosen to be an
open source project in order to demonstrate how the issue of type-standard
configuration updates in a polyrepo environment could be implemented.

## Installation

Installing build-configs can be done via Vorpal or by Go binary install:

```shell
# with vorpal, from a clone of this repository
vorpal build build-configs
# with go
go install github.com/ALT-F4-LLC/build-configs/cmd/build-configs@latest
```

The Vorpal build places the binary at `bin/build-configs` under the path that
`vorpal build --path build-configs` prints.

## Usage

To generate configuration with build-configs, you can use the `generate`
subcommand in a directory with a `build-configs.yaml` or `build-configs.json`
file present. See [Examples](#examples) for help with this.

```shell
build-configs generate
# when built with vorpal
"$(vorpal build --path build-configs)/bin/build-configs" generate
```

It is also possible to configure build-configs to leave otherwise templated be,
similarly to the `.gitignore` file in a Git repository. The file used is called
`.bcignore`, and takes a direct list of paths (globs are currently unsupported)
to skip templating:

```gitignore
# ignore the justfile, we customize it further.
justfile
```

If `Vorpal.toml` is listed, build-configs uses its `[source].includes` to
generate the `.envrc` watches. Re-run `build-configs generate` after changing
those inputs; the retained manifest must define `[source].includes`.

## Onboarding Terraform Repositories

Add a `build-configs.yaml` at the repository root, then run
`build-configs generate` from that repository. For example:

```yaml
name: terraform-aws-gha-iam
template: terraform
parameters:
  github:
    runsOn: altf4llc
    appToken: true
```

The templates do not generate `Vorpal.lock`. Copy it from a repository using
the same Vorpal SDK version (currently `terraform-github` for SDK 0.6.0, whose
sources SDK 0.6.1 does not change), commit it, and let CI run. Do not generate
`Vorpal.lock` locally.

## Development

The Vorpal dev shell provides Go and golangci-lint. Enter it with direnv, then
lint and build:

```shell
direnv allow
just lint
just build
```

## Templates

The Vorpal config program is Go in the four `go-*` templates, which are tied to
the Go language. Every other template, `terraform`, `terraform-module` and
`typescript-frontend`, writes it in TypeScript on `@altf4llc/vorpal-sdk`, with
`language = "typescript"` in `Vorpal.toml`, and needs no Go toolchain. A new
template that is not tied to a programming language follows the TypeScript
rule; the template lists in `internal/config/vorpal_language_test.go` enforce
it.

Every Go template's `justfile` carries the recipes this repository's own
`justfile` defines, by name:

- `doc-validate` runs `rumdl check --no-cache --deny-config-warnings .`.
- `lint` runs `golangci-lint run ./...`.
- `secret-scan` runs `gitleaks` over the history up to `HEAD`.
- `test` runs `go test -count=1 ./...`, so Go's test cache never reuses a
  result.
- `vuln-scan` runs `govulncheck ./...`.
- `build` runs the language's own build tool, and `package` runs Vorpal. In
  `go-cobra-cli`, `build` runs `go build` on the build directory into
  `dist/<name>`, `package` runs `vorpal build --path <name>`, and `install`
  runs `go install` on the build directory. In `go-library`, `build` is a
  `go build ./...` compile check, `package` runs `vorpal build --path` on its
  development environment, and there is no `install`. In
  `go-lambda`, `build` and `package` take a `profile` argument, and there is
  no `install`: `build` runs `go build` on `cmd/<profile>` into
  `dist/<profile>/<profile>`, with `-tags lambda.norpc` for lambdas only,
  `package` builds the Vorpal artifact and zips it as `bootstrap`, and
  `package-all` packages every lambda. There is no native packaging recipe.
  `go-service` is described under [`go-service`](#go-service).
  `go-cobra-cli`, `go-lambda` and `go-service` CI run the Vorpal package
  recipes and never `build`, which stays a local recipe; `go-library` CI runs
  neither, because every CI step already builds the development environment
  that its `package` builds. Add `dist/` to the project's
  `.gitignore`. Vorpal does not read `.gitignore`, so the `go-lambda` Vorpal
  program excludes the top-level `dist/` directory from every lambda and
  service source itself, and files an earlier `build` or `package` wrote there
  leave the artifact digests unchanged. See [Vorpal source](#vorpal-source). With
  `privateModules` set, the `go-cobra-cli` justfile exports `GOPRIVATE` to
  every recipe, and its `cmd/vorpal/main.go` sets `GOPRIVATE` on the
  development environment and gives the CLI build the same sandbox settings
  and `~/.netrc` credential as a `go-lambda` lambda build, described under
  [Lint and Deploy Options](#lint-and-deploy-options), with the same SDK and
  agent requirements. The CI `build` job writes `~/.netrc` before
  `just package`, and the `check` job before `just check`, because lint
  type-checks packages that import a private module; each removes it
  afterward.
- The `terraform` and `terraform-module` justfiles have a `build` recipe that
  runs `terraform init -backend=false` and `terraform validate`, and a
  `package` recipe that runs `vorpal build --path` on the development
  environment. Their development environments carry `gitleaks`, and their
  `secret-scan` recipe matches the Go templates'. Generated CI runs
  `secret-scan` in the `check` job while `gitleaks` is in the development
  environment. `terraform-module` CI also runs `just build` in a dependent
  `build` job; `terraform` CI has no `build` job. Neither workflow runs
  `package`, because CI uses the development environment directly.
- The Vorpal config program of `terraform` and `terraform-module` is
  TypeScript: `src/vorpal.ts` with `language = "typescript"` in
  `Vorpal.toml`, as in [`typescript-frontend`](#typescript-frontend). Vorpal
  compiles it with `bun build --compile` from `bun.lock`, `package.json`,
  `tsconfig.json` and `src/vorpal.ts`, so the repository needs no Go and no
  `go.mod`. `build-configs generate` also creates `tsconfig.json`, and
  `package.json` with `bun.lock`, when they are missing, and never replaces
  one that exists by default, so Renovate, bun and you own them afterward. The
  `terraform` template can opt in to refreshing only the scaffold-managed
  dependency versions in an existing `package.json` with
  `parameters.scaffold.refreshPackageMetadata: true`; when refreshing an
  existing `package.json`/`bun.lock` pair, the Bun root workspace must have
  matching scaffold-managed dependency specs. If both files are absent, the
  regular scaffold is added; if only one exists, refresh fails. Generation
  validates the lock before writing and stops if its JSONC or root metadata is
  invalid, missing or mismatched. It never rewrites `bun.lock` or `Vorpal.lock`.
  `package.json`
  and `bun.lock` are written as a pair: with either one present or listed in
  `.bcignore`, or with a `bun.lockb`, `package-lock.json`, `yarn.lock` or
  `pnpm-lock.yaml` present, neither is written, and you add
  `@altf4llc/vorpal-sdk` 0.6.1 yourself and run `bun install`. The pair pins
  `@altf4llc/vorpal-sdk` 0.6.1, `typescript` 7.0.2 and `@types/bun` 1.4.4,
  named for the repository. The lock is the `bun.lock` the Vorpal CLI ships
  at its 0.6.1 tag in its TypeScript template, with the SDK entry moved to
  0.6.1 and every package pinned by integrity hash;
  `bun install --frozen-lockfile` accepts it and a plain `bun install` leaves
  it unchanged on bun 1.4.4. Then copy `Vorpal.lock` from a repository using
  the same Vorpal SDK version (currently `terraform-github` for SDK 0.6.0,
  whose sources SDK 0.6.1 does not change), commit it, and let CI run. Do not
  run `vorpal prepare`
  locally; the program declares only the development environment. `.gitignore`
  ignores `node_modules`. There
  is no `vorpal.script`, which the Vorpal CLI reads only for a Go config
  program. A repository that generated an earlier Go version keeps its
  `cmd/vorpal/main.go`, `go.mod` and `go.sum`; delete them. Both justfiles
  also render a `docs` recipe that runs `terraform-docs`. No Vorpal artifact
  provides that tool, so no development environment carries it, and the recipe
  works only where `terraform-docs` is already on the host `PATH`.
- The `typescript-frontend` justfile shares `doc-validate` and `secret-scan`
  and runs bun for the rest; see
  [`typescript-frontend`](#typescript-frontend).

Every template's development environment carries `jq` 1.8.1 and `just`
1.45.0 by default. The Go defaults add `golangci-lint`, `govulncheck`,
`gitleaks` and `rumdl`; `go-lambda` adds `awscli2` 2.33.1 and `openjdk`
25.0.1, and `openapi-generator-cli` with `openapi.enable`. The `terraform`
defaults add `awscli2`, `gitleaks`, `rumdl` and `terraform` at
`vorpal.terraformVersion`;
`terraform-module` drops `awscli2`. The `typescript-frontend` defaults add
`gitleaks` and `rumdl`. The development environments of `typescript-frontend`,
`terraform` and `terraform-module` always carry the Vorpal SDK's `bun` 1.4.4,
which `vorpal.excludeTools` cannot drop. Every
template always includes its
defaults. A `go-cobra-cli` or `go-library` configuration that already adds
`jq` or `just`, or a `terraform` one that adds `jq`, now renders both
versions unless it lists the tool in `vorpal.excludeTools`. Likewise, a
`go-lambda` configuration that already adds a JDK other than
`openjdk:25.0.1` now renders both unless it lists `openjdk` in
`vorpal.excludeTools`. `vorpal.tools`
only appends Vorpal artifact aliases to the defaults and never replaces or
removes one.
`vorpal.excludeTools` opts out of defaults by name (`jq`) or full alias
(`jq:1.8.1`) and never drops an alias listed in `vorpal.tools`; the recipes
that use an excluded tool stop working. Names match the literal text before
`:`. To change a default's version, exclude it and add the new alias.
Earlier versions treated `vorpal.tools` as a replacement list, so a
configuration that left defaults out of it now gets them back unless it lists
them in `vorpal.excludeTools`:

```yaml
parameters:
  vorpal:
    tools:
      - protoc:31.1
    excludeTools:
      - govulncheck
```

Every generated workflow runs all of its checks as steps of one `check` job,
in this order: `secret-scan`, `doc-validate`, `check` (`lint` in `go-lambda`
and `go-service` with `privateModules`), then `vuln-scan`. `terraform` and `terraform-module`
run only `secret-scan` and `check`. Each scan step renders only while the
development environment carries its tool (`rumdl`, `gitleaks` or
`govulncheck`) at any version, so excluding one in `vorpal.excludeTools` also
drops its step. `typescript-frontend`'s `vuln-scan` runs `bun audit`, so it
renders whatever `vorpal.excludeTools` holds.
With `gitleaks`, the job checks out the full history so it
scans every commit; allowlist a false positive in a `.gitleaks.toml` or
`.gitleaksignore` at the repository root. With `privateModules` set, the job
writes the GitHub App token to `~/.netrc` after the credential-free scans and
before the credentialed lint/test steps and `just vuln-scan`, then always
removes it.
A failed step stops the steps after it. Earlier versions ran
`doc-validate`, `secret-scan` and `vuln-scan` as separate jobs; a repository
that requires those status checks must require `check` instead.
Generated CI runs `just test` in the `go-lambda` check job and in
`go-library`'s test job. `typescript-frontend` runs tests in its `check`
job when `scripts.test` is set.

The following jobs need `check`, so a failed check or scan blocks them:
`build` in `go-cobra-cli`, `go-lambda`,
`go-service` and `typescript-frontend`, `test` in `go-library`, `plan` in
`terraform`, and `package` in
`terraform-module`.
Deploy and apply jobs follow those jobs, so they wait on the checks too.

In `python-service`, `typescript-service`, and `rust-service`, build jobs run
alongside `check`. Python's pull-request-only `vuln-scan` also runs
independently. Each image push waits for both `check` and its architecture's
build to succeed.

### Repository Visibility and Runners

Most templates pick their CI runner from the top-level `visibility` key in
`build-configs.yaml`, beside `name` and `template`:

```yaml
---
name: example
template: go-library
visibility: public
```

- `private`, the default when the key is absent, runs every job on
  `altf4llc-k8s`. Set `parameters.github.runsOn` to choose one runner for the
  repository, or `parameters.github.jobs.<job>.runsOn` to override a
  particular job. A job override wins over the repository runner, which wins
  over the visibility default. The legacy `altf4llc` runner remains available;
  it already carries Vorpal.
- `public` defaults to `ubuntu-latest`. The `ubuntu-latest` and
  `ubuntu-24.04-arm` runners provide `gh` for Vorpal release attestation.
  Each job starts `ALT-F4-LLC/setup-vorpal-action`, pinned to Vorpal 0.6.1,
  before any step that runs through the Vorpal shell. The step selects the
  `altf4llc-vorpal-registry` S3 registry, because the local registry a fresh
  runner starts holds none of the tool aliases the development environment
  fetches. A registry needs AWS credentials, which come from GitHub OIDC and
  not from stored keys: ahead of the setup step,
  `aws-actions/configure-aws-credentials` assumes
  `arn:aws:iam::677459762413:role/altf4llc-gha-<name>-vorpal` in `us-west-2`,
  and the setup action passes the session it exports to the Vorpal services.
  Each hosted-runner job that bootstraps Vorpal therefore carries
  `id-token: write`. The repository needs no AWS secret or variable, but the
  role must exist in terraform-aws-gha-iam: trusted by this repository's OIDC
  subjects (`ref:refs/heads/main`, `pull_request`, and any
  `environment:<name>` a job uses) and allowed `s3:GetObject` and
  `s3:PutObject` on `altf4llc-vorpal-registry/*`; Vorpal's worker pushes every
  artifact it builds, and a failed push fails the build. The Vorpal services
  keep the session for the whole job, so a job longer than the role's maximum
  session (one hour by default) loses registry access. Every job builds the
  development environment cold.
- The `altf4llc-k8s` and `altf4llc-k8s-arm64` runner images provide `gh` and
  use EKS Pod Identity for the Vorpal registry. Their setup step passes
  `AWS_REGION: us-west-2` and needs no `id-token: write` for Vorpal.
  The setup action supports x64 and aarch64. ARM64 Vorpal builds require
  `aarch64-linux` in the consumer's Vorpal lockfile.
- For other runner labels that require Vorpal setup, the workflow installs a
  checksum-pinned GitHub CLI before starting the setup action.
- TypeScript deployment jobs use the runner's AWS CLI directly; Kubernetes
  runners install `awscli` for these jobs, while hosted and legacy runners use
  their existing AWS CLI installations.
- Example:

```yaml
parameters:
  github:
    runsOn: altf4llc
    jobs:
      build:
        runsOn: altf4llc-k8s-arm64
```

  Here `build` runs on ARM64 while other jobs use `altf4llc`. Keys under
  `github.jobs` are the rendered workflow job IDs, such as `deploy-prod`.

- Any other visibility value is an error, and so is `visibility` under
  `parameters`. The `terraform` template also rejects `public`, because its
  plan artifact holds cleartext variable and state values.
- Build jobs take the architecture of the runner, so a deploying repository
  moved to a hosted runner builds for the architecture that runner has.
- Pull requests from forks still skip every job, because they carry neither
  secrets nor an OIDC token. A public repository keeps that guard.

The `manifest-flux` and `manifest-argocd` presets require private visibility
and use `altf4llc-k8s` for all jobs. Their Vorpal registry setup uses AWS
OIDC and installs the amd64 GitHub CLI. The Flux preset also runs an
independent `helm-render` job to check committed Helm renders for drift.

### `terraform`

[`examples/terraform-entra/build-configs.yaml`](examples/terraform-entra/build-configs.yaml)
shows the job-specific identity, Doppler login, owners guard, test/check, and
package-metadata refresh options together.

`terraform` reads these options under `parameters.github`; the common
`runsOn` and `jobs.<job>.runsOn` settings are available to every template:

- `runsOn` is the legacy repository-wide override and remains supported,
  including by terraform-quirk-* configurations. `jobs.plan.runsOn` and
  `jobs.apply.runsOn` override it only for their respective jobs.
- `appToken: true` adds an `actions/create-github-app-token` step to the
  plan and apply jobs, after the role is assumed and before checkout. It
  reads the `ALTF4LLC_GITHUB_APP_CLIENT_ID` variable and the
  `ALTF4LLC_GITHUB_APP_PRIVATE_KEY` secret. Only the `just apply` step
  receives the token, as `GITHUB_TOKEN`: the plan job generates it but passes
  it to no step, because a plan runs the pull request's own code. The go-cobra-cli,
  go-lambda and go-service workflows read the same variable and secret.
- `privateModules` is a non-empty list of repository names owned by
  `github.repository_owner`. The Terraform and terraform-module workflows use
  the existing ALTF4LLC GitHub App to create a `contents: read` token scoped to
  those repositories, then expose Git URL rewrites only to the initialization
  step (`just init`, or `just build` for a module). The rewrites use environment
  variables and do not write credentials or change module source URLs. They
  rewrite only SSH sources beginning with `git@github.com:` or
  `ssh://git@github.com/`; HTTPS sources and GitHub shorthand sources are not
  rewritten by this option. This Terraform setting is a repository-name list;
  Go templates use `privateModules` as a glob string of Go module paths.
- `env` sets environment variables on the plan and apply jobs. Values may be
  GitHub expressions such as `${{ secrets.TF_VAR_PROVIDER_TOKEN }}`.
- `plan.env` and `apply.env` overlay `env` for their respective jobs; an overlay
  replaces the shared value for the same key, so each job emits each key once.
- With `privateModules` enabled, the init/build step sets `GIT_CONFIG_COUNT=2`
  and Git config indexes 0 and 1. Those step-level values replace same-named
  inherited variables; additional indexed Git config entries are not merged.
- `plan.steps` and `apply.steps` add named `run` steps after checkout and the
  AWS identity check, before Terraform initialization. Each step uses the
  Vorpal shell and may set its own `env`.
- `postPlanSteps` adds named `run` steps to the plan job. They use the Vorpal
  shell and may set their own `env`. They run in order after a successful plan
  saves `terraform.tfplan`, before the PR summary and plan artifact. A failed
  step fails the plan job.
- `planInApply: true` makes the `main` apply job plan and apply on one runner in
  the `prod` environment. The job uses the apply runner, OIDC role, and
  `apply.env` and `apply.steps` options for both operations. It removes the
  saved plan during cleanup, and the workflow emits no `tf-plan` artifact.
  PR plans and comments still run with their plan configuration. This mode
  cannot be combined with `postPlanSteps`.
- `planArtifact.if` adds a GitHub Actions condition to the plan artifact upload,
  such as `github.ref == 'refs/heads/main'`. `planArtifact.retentionDays` sets the
  `actions/upload-artifact` retention period; it must be 1–90 days and is subject
  to the repository's retention policy. Both options are omitted by default,
  leaving the upload unconditional and using the repository retention setting.
  The plan artifact can contain state and variable values, so restrict access
  and retention accordingly. See
  [upload-artifact retention](https://github.com/actions/upload-artifact#retention-period).
- `serializePlans: true` queues every plan in `tf-lock` with Terraform's state
  lock enabled. Per-PR and non-main dispatch groups move to workflow level.

Set `parameters.renovateEksAddons: true` to generate `.github/renovate-eks.json`
for annotated EKS add-on pins in Terraform files. Point the self-hosted
Renovate instance at this file with `configFileNames`. Hosted Renovate still
reads the standard `.github/renovate.json`.

`parameters.justfile` can add template-independent recipe wiring:

- `checkRecipes` makes the generated `check` recipe depend on the listed
  recipes. With no list, it still runs `terraform fmt -check`.
- `planPrerequisites` and `applyPrerequisites` add Just prerequisites to the
  corresponding generated recipes.
- `extraRecipes` appends Just recipes, for example offline validation, mocked
  tests, an owners guard, or a Doppler OIDC helper.

`parameters.scaffold.refreshPackageMetadata: true` updates only the
scaffold-managed dependency versions in an existing `package.json`, preserving
other fields and dependency entries. Copy a compatible `bun.lock` first (for
the current Terraform scaffold pins, use `terraform-github` as the reference).
For an existing pair, generation parses Bun's JSONC lock and checks the root
workspace's scaffold-managed direct dependency specs before writing. Missing
or malformed root metadata, a missing managed entry, or a version mismatch
produces an actionable error before any generated files are written; copy a
compatible lock or update the scaffold pins. Successful generation leaves
every lock byte unchanged, including transitive entries.

`parameters.role.planArn` and `parameters.role.applyArn` override the OIDC
roles; otherwise they default to `altf4llc-gha-<name>-plan` and
`altf4llc-gha-<name>-apply`. `parameters.role.region` selects the AWS region
for both role assumptions and defaults to `us-west-2`.
`parameters.vorpal.tools` adds artifact aliases to the default development
tools, such as `terraform-docs:0.20.0`.

`parameters.schedule` sets a GitHub Actions cron schedule. Set
`parameters.schedulePlanOnly: true` to skip apply for scheduled runs.
The scheduled plan uses `-detailed-exitcode`, so changes fail the plan job
and an empty plan passes. Scheduled plans still use the `tf-lock` concurrency
group and keep the Terraform state lock.

A workflow-level `tf-production` queue holds each `main` run through plan and
apply. Jobs that retain the Terraform state lock share the `tf-lock` job queue.
Both queues use `queue: max` to allow up to 100 waiting entries.

For pushes and manual dispatches on `main`, the workflow checks the live
branch head before planning, downloading a saved plan and applying. It also
checks at the end of the job before `apply` (`plan`, or `check` with
`planInApply`), so a revision that is already superseded there never starts
the `prod` job. A superseded revision logs a notice and skips the remaining
Terraform work. A failed lookup fails the job.

The `prod` job repeats the check, because `main` can move after the earlier
one, either while `apply` waits to start or before a retry of only that job,
which reuses the earlier result. Such a run skips Terraform and passes, and
GitHub still records a successful `prod` deployment for the superseded
revision. Scheduled runs bypass these checks.

By default, plans on pull requests and manual dispatches outside `main` run
`just plan -lock=false`. Pull request plans use `tf-plan-<number>`, and manual
plans outside `main` use `tf-dispatch-<ref>` with the full ref. These groups
keep only the newest pending entry. The justfile `plan` recipe forwards its
arguments to `terraform plan`.

On pull requests the plan job also renders a summary table of the resource
changes with `jq`, and posts it with the full plan as one comment, which later
runs update in place. The job holds `pull-requests: write`; the other jobs do
not. The comment stays under the 65,536-character comment limit by cutting the
summary and then the plan, and the full plan stays in the workflow log. The
summary step needs `jq` in the Vorpal shell, so a config that excludes the `jq`
tool breaks pull request plans.

The plan job uploads the binary plan as the `tf-plan` artifact. It holds
variable and state values in cleartext, sensitive ones included, so the
template rejects `visibility: public`. The check reads the config, not
the repository, so keep a repository that uses this template private.

The `github.appToken` step in the plan job only generates the token. No plan
step receives it, so a plan that needs the token for a provider or a private
module source runs unauthenticated.

### `terraform-module`

`terraform-module` uses the visibility-selected runner. Its `check` job runs
`just check`; the dependent `build` job runs `just build`, which initializes
without a backend and validates the module.

### `go-cobra-cli`

`go-cobra-cli` scaffolds a Cobra CLI tool with Go that can be used to build out
internal tooling. This is the template this CLI uses.

By default, the generated `check` job runs `just check` on pull requests and
pushes to `main`. Use the optional CI settings to run project-specific commands
inside the Vorpal shell:

```yaml
parameters:
  ci:
    checkCommand: make check-fast
    mainPushCheckCommand: make check-full
    timeoutMinutes: 30
```

- `checkCommand` replaces `just check` on pull requests to any branch and
  pushes to `main`.
- `mainPushCheckCommand` adds a step after the primary check on pushes to
  `main`.
- `timeoutMinutes` sets the timeout for each of the `check` and `build`
  jobs as a positive integer in minutes. Omitting it uses the GitHub Actions
  default.

The fork guard applies to both jobs. To keep a custom Vorpal wrapper or
program, list `.github/vorpal-shell.sh` or `cmd/vorpal/main.go` in `.bcignore`.

Set `parameters.vorpal.exactReleaseToolchain: true` to build the Vorpal CLI
artifact with the exact Go patch release declared in the nearest `go.mod`
from `parameters.vorpal.buildDirectory` up to the source root. A non-default
`toolchain` directive takes precedence over the `go` directive. The build
sets `GOTOOLCHAIN` to that release, fails if the compiler version differs,
and records the version in `go-version.txt` at the artifact root. This option
applies to the CLI artifact build.

### `go-lambda`

`go-lambda` scaffolds an lambda setup in Go.

To use it, you need to run the generator and then run `go mod init` and
`go mod tidy`.

The generated `check` job runs both `just check` (or `just lint` with
`privateModules`) and `just test`. When Lambda packaging runs on an in-cluster
runner, the `build` job installs `zip`, which the packaging recipe requires.

#### Services

`services` lists Go binaries built from `cmd/<name>` that are not lambdas, such
as a long-running MCP server:

```yaml
parameters:
  lambdas: [api]
  services: [mcp]
```

A service is added to `cmd/vorpal/main.go` with build directory `cmd/<name>`,
`-ldflags='-s -w'` and `CGO_ENABLED=0`, as a lambda is, but without
`-tags='lambda.norpc'`. CI builds its Vorpal artifact with
`just package-artifact`, which compiles it, and runs no native `just build`:
there is no zip, upload or deploy step, and the `*-all` recipes in the
`justfile` leave it out. Each `artifacts` entry, an extra Vorpal artifact
name, also gets a `just package-artifact` step. CI builds every lambda,
service and artifact in one `build` job, one step each, rather than one
runner per entry: artifacts first, so a source that does not exclude `dist/`
never sees a lambda zip, then services, then lambdas. The job uploads each
lambda zip. Each `deploy-<environment>` job is likewise one job: it
downloads every zip, then runs `just deploy` for each lambda in order, and
queues behind the previous run for that environment. With `privateModules`
set, one GitHub App token, valid for an hour, covers every package step.
Earlier versions ran `build (<lambda>)`, `build-services (<name>)` and
`deploy-<environment> (<lambda>)` matrix jobs; a repository that requires
those status checks must require `build` and `deploy-<environment>` instead.
`just build <artifact>` no longer builds it, because `build` runs `go build`
on `cmd/<name>`.
`vorpal.extension`'s `Go` hook changes only the Vorpal build, so `just build`
does not see it. The template does not scaffold `cmd/<name>/main.go`.
A name listed in both `lambdas` and `services` is an error. `lambdas` defaults
to `[<name>]`, so set `lambdas: []` for a services-only project. That project
builds and uploads no lambda. `deploy` with an empty `lambdas` is an error,
whatever else the project builds, because there is no zip to deploy. A
project with no lambdas, services or artifacts renders no `build` job.

#### Extension Layers

An optional `layer` builds a Go extension from the configured package path,
stages the executable at its ZIP-relative `target`, and writes the archive to
`zipPath`. For a layer-only project, set `lambdas: []` explicitly: omitting it
retains the default function scaffold. The target basename is the executable
and Vorpal artifact name.

```yaml
parameters:
  lambdas: []
  layer:
    name: altf4llc-lambda-loki-telemetry-api
    source: .
    target: extensions/loki-lambda-layer
    zipPath: dist/extension.zip
    compatibleRuntimes: [provided.al2023]
    compatibleArchitectures: [x86_64]
    publish:
      region: us-west-2
      roleArn: arn:aws:iam::677459762413:role/altf4llc-gha-loki-lambda-layer
```

The layer build explicitly targets `x86_64-linux` (Go `linux/amd64`) with
`CGO_ENABLED=0` and the Go 1.27.4 toolchain pinned by the Vorpal SDK. The
`compatibleArchitectures` metadata must remain `[x86_64]`. Pull requests build,
test and package only; a separate OIDC job publishes the layer only on pushes
to `main`, using the configured role and region.

For a configured layer, `vorpal.includes` must match `go.mod` and `go.sum`.
The validator cannot infer every file a source package compiles or embeds from
`layer.source`; include those files yourself. A missing file will fail the Go
build. Vorpal matches includes as literal path substrings, not globs.

When onboarding a consumer, add `github.com/ALT-F4-LLC/vorpal/sdk/go` at the
version used by the generated template, plus the consumer's required Go/AWS
SDK modules, to that repository's own `go.mod` and `go.sum`. Copy only
`Vorpal.lock` from a `go-lambda` repository using the matching Vorpal SDK
version, then validate it in the consumer's CI. Do not copy a donor's Go module
files or generate the lock locally. Generation also does not remove files left
by the consumer, so retire its legacy `.github/workflows/build-deploy.yaml`
during migration to avoid retaining a second layer publisher.

#### Vorpal SDK Floor

The generated `cmd/vorpal/main.go` calls `config.SYSTEMS`, which the Vorpal Go
SDK (`github.com/ALT-F4-LLC/vorpal/sdk/go`) exports from
`v0.0.0-20260915234803-77ac6ad903ae`. A repository on an older SDK fails to
compile the generated program, so bump the SDK in `go.mod` when adopting
`go-lambda`.

#### OpenAPI Client

`openapi.enable` adds a `build-client` recipe that generates a Go client from
`api/<openapi.filename>` with `openapi-generator-cli`. Three options place and
run it:

```yaml
parameters:
  openapi:
    enable: true
    filename: ai.json
    output: internal/client_ai   # default pkg/client; the recipe deletes it first
    packageName: client_ai       # default client
    generateInCI: true           # default false
```

`output` must be a relative path of letters, digits, `_`, `.`, `/` and `-` with
no `..`, and `packageName` a Go identifier; anything else fails generation.
With `generateInCI`, `just check` depends on `build-client` and the CI `build`
job runs `just build-client` right after checkout, before the GitHub App token
is written, then its package steps. With `generate` set, that job also runs
`just generate` right after checkout. Use it when the generated client is not
committed.

To share a client with other repositories, set `openapi.module` in the
repository that owns the spec. The output must sit outside `internal/`, and
the module path must end with `/<output>`:

```yaml
parameters:
  openapi:
    enable: true
    filename: ai.json
    output: client/ai
    module: github.com/ALT-F4-LLC/quirk-lambda-ai/client/ai
    packageName: client_ai
```

`build-client` then writes `<output>/go.mod`, and the client is committed.
`openapi.module` cannot be combined with `generateInCI`, and needs
`openapi.enable`. The CI `check` job runs `just check-client` before the
GitHub App token is written. It fails when `<output>/go.mod` is not committed,
or when regeneration changes the committed client. `Vorpal.toml` includes the
output, so the owner can import its own client with
`replace <module> => ./<output>`. The client's `go` directive is `goVersion`.

If the generated Go code imports external modules, list their versions in
`openapi.requires` alongside `openapi.module`:

```yaml
    requires:
      - module: gopkg.in/validator.v2
        version: v2.0.1
```

`build-client` uses these requirements to seed the module, then runs
`go mod tidy` to generate the final `go.mod` and `go.sum`. Commit both.
These dependencies must be accessible when `check-client` runs, before the
GitHub App token is written.

A consuming repository imports the module and adds it to `privateModules`,
for example
`privateModules: github.com/ALT-F4-LLC/quirk-service-kit,github.com/ALT-F4-LLC/quirk-lambda-ai/client/ai`.
It then runs `go get <module>@main`. The existing GitHub App token reads the
module in CI, so the App installation must include the owning repository.

#### Lint and Deploy Options

- `lint.disable` lists golangci-lint linters to turn off, such as `errcheck`.
- A `deploy` entry that omits `roleArn` gets
  `arn:aws:iam::<account>:role/altf4llc-gha-<name>-deploy-<environment>`, built
  from the entry's own `environment` and `account`. Earlier versions built it
  from the placeholder environment `unspecified`, which named no real role.
  An entry with no `roleArn` and no `if` therefore now tries a real role on
  every same-repository pull request, so set `if` on every deploy entry. The
  `if` is not a security boundary against a pull request that edits the
  workflow: restrict the role's trust policy to the GitHub environment and
  limit that environment to `main`.
- With `privateModules` set, the `check` job runs `just generate` and
  `just build-client` (when configured) before it writes the GitHub App token
  to `~/.netrc`, then runs `just lint` and `just vuln-scan` and removes the
  token, because lint type-checks packages that import a private module.
  `just lint` runs the linter alone, so no generator runs with the token on
  disk. `just check` still runs the
  generators and the linter locally.
- With `privateModules` set, `cmd/vorpal/main.go` also gives each lambda and
  service build what the Vorpal sandbox needs to fetch the module over HTTPS:
  `GOPRIVATE`, and on Linux targets the git CA bundle
  `/etc/ssl/certs/ca-certificates.crt`. When the build host's `~/.netrc` has a
  `github.com` entry, the program passes its login and password as the
  secrets `NETRC_USERNAME` and `NETRC_PASSWORD` to the artifact being built,
  and to no other. The build script reads them from
  `$VORPAL_SECRET_DIR/NETRC_USERNAME` and `$VORPAL_SECRET_DIR/NETRC_PASSWORD`
  and writes a `.netrc` into the sandbox workspace; no step names a secret in
  its arguments or environment, which the Vorpal worker refuses. A build that
  attaches the credential needs the Vorpal Go SDK in `go.mod` at or after
  `v0.0.0-20261112004409-56d9bfe3f08b`, and a Vorpal agent and worker at
  0.5.0 or later, which seal step secrets and deliver them as files. An older
  SDK carries secret values as strings and is not expected to read the sealed
  values back. The Vorpal agent encrypts every secret in the config it runs,
  so building the development environment, as the `check` job does, attaches
  none. The CI jobs write `~/.netrc` before the Vorpal `package` recipes, and a
  local
  `vorpal build` reads the developer's own `~/.netrc` the same way. Without
  the file the build runs with the other settings only. A config with no
  lambdas and no services gets none of this.
- `deploy[].if` is joined to the fork guard with `&&`. Use
  `github.event_name == 'push' && github.ref == 'refs/heads/main'` to deploy
  only from pushes to `main`. `deploy[].githubEnvironment` runs the job in that
  GitHub environment.

#### Vorpal Source

`cmd/vorpal/main.go` gives each lambda and service builder its own source
through `WithSource`: the project root without the top-level `dist/`
directory, where `just build` and `just package` write, and without the
top-level `.env`, `.direnv` and `.claude`. Vorpal ignores `.gitignore` and
uploads the source to the registry. Excludes match whole path components from
the project root, not globs, so `.env.local` and a nested `cmd/api/.env`
still go in. Every other path stays in the source by
default. `vorpal.includes` narrows every lambda, service and layer source to the
listed paths, relative to the project root, and the excludes still apply:

```yaml
parameters:
  vorpal:
    includes:
      - cmd
      - internal
      - go.mod
      - go.sum
```

The list applies to every lambda, service and layer alike. Vorpal matches each
entry as a literal substring of the file path, not as a glob; `cmd` matches
files under `cmd/`, but can also match unrelated paths containing `cmd`.
Write entries without a leading `./`. The list must cover every path the Go
build compiles or embeds, including the OpenAPI client output (`pkg/client` by
default) and files `generate` writes. `vorpal.includes` does not change the
`[source] includes` list in `Vorpal.toml`, which scopes the Vorpal program
itself.

#### `vorpal.extension`

`vorpal.extension` is the full import path of a package in your own repository.
When set, the generated `cmd/vorpal/main.go` imports it as `project`, calls
`project.Artifacts` once after the development environment, and passes every
lambda and service builder through `project.Go` before it builds:

```yaml
parameters:
  vorpal:
    extension: github.com/example/platform/internal/vorpal
```

The generated `Vorpal.toml` lists only `cmd/vorpal`, `go.mod`, `go.sum` and
`internal/vorpal` under `[source] includes`, so keep the extension package, and
any repository package it imports, under `internal/vorpal`. This has not been
confirmed with a Vorpal build.

The package must export both hooks:

```go
// Artifacts registers extra Vorpal artifacts for the repository.
func Artifacts(ctx *config.ConfigContext) error

// Go adjusts the builder for the lambda or service called name, and returns
// the builder to build. Return b unchanged to leave it alone.
func Go(ctx *config.ConfigContext, name string, b *language.Go) (*language.Go, error)
```

`config` is `github.com/ALT-F4-LLC/vorpal/sdk/go/pkg/config` and `language` is
`github.com/ALT-F4-LLC/vorpal/sdk/go/pkg/artifact/language`. With the extension
unset (the default), `cmd/vorpal/main.go` has no project import and builds each
artifact in one chained call. Either way, the program builds lambdas in one
loop over their names and services in another. Setting `vorpal.extension`
does not change `vorpal.tools`. With `privateModules` set, `project.Go`
receives a builder that already carries the sandbox environment and
credential settings. Its `WithEnvironments` call replaces the environment
list and drops them, so avoid it in the hook. `WithSecrets` and
`WithSourceScript` merge safely.

`project.Go` receives a builder that already carries the
[Vorpal source](#vorpal-source), and a builder with a source ignores
`WithIncludes`, so a hook's `WithIncludes` call no longer takes effect. To
change a lambda's or service's source in the hook, call `WithSource` with a
complete source, and exclude `dist` in it to keep the digest stable; that
source also replaces the `.env`, `.direnv` and `.claude` excludes and
`go-service`'s default allowlist, so carry them over. The
`dist/` exclusion and `vorpal.includes` apply only to the lambda and service
builders; artifacts that `project.Artifacts` registers keep whatever source
they declare.

If you would rather hand-write `cmd/vorpal/main.go`, list it in `.bcignore`
and the generator leaves it alone:

```text
cmd/vorpal/main.go
```

### `go-service`

`go-service` scaffolds a Go service repository: long-running binaries built
from `cmd/<name>` by Vorpal, optionally packed into one OCI image that CI
pushes to a container registry from `main`. It follows `go-lambda`'s
conventions for the fork guard, permissions, scans and the private module
credential, and takes the same `lint`, `privateModules`, `generate`,
`artifacts` and `vorpal` options (`extension`, `script`, `tools`,
`excludeTools` and `includes`). The project name, services and artifacts
must be lowercase letters, digits, `_` and `-`, and
`privateModules` a comma-separated list of module path globs. The template
does not scaffold `cmd/<name>/main.go`. See
[`examples/go-service`](./examples/go-service/build-configs.yaml).

- `services` lists the binaries, and defaults to `[<name>]`. `build <service>`
  runs `go build` into `dist/<service>/<service>`, `install <service>` runs
  `go install`, and `package <name>` runs `vorpal build --path <name>` on a
  service or an `artifacts` entry. Every service builds with `CGO_ENABLED=0`
  and `-ldflags='-s -w'`.
- `vorpal.includes` defaults to `cmd`, `internal`, `pkg`, `go.mod` and
  `go.sum`, unlike `go-lambda`'s whole-root default: Vorpal ignores
  `.gitignore` and uploads the source to the registry, so an allowlist keeps
  a top-level `.env` out; one inside an allowed directory still goes in. Set
  it to the full list when the build compiles or embeds other paths. The
  default leaves out a committed `vendor/` and a root `go.work`, so the build
  downloads modules instead. Entries must be relative paths with no leading
  `./`; an empty entry would match every path.
- `privateModules` is also how a service gets API clients and other shared
  code: import them with `go get` as Go modules and list their repositories,
  such as
  `github.com/ALT-F4-LLC/quirk-service-kit,github.com/ALT-F4-LLC/quirk-lambda-ai`.
  Every build reads them through `GOPRIVATE` and the `~/.netrc` credential.
  Setting the list replaces the `quirk-service-kit` default, so keep it there
  when the service still imports it.
- `image.repository` turns on the image, such as `quirk/backend-discord-bot`,
  without the registry host. The Vorpal program builds `<name>-image` for
  Linux targets only, from the `image.rootfs` alias (default
  `linux-vorpal:latest`, which floats) with every service on it.
  `just package-image` builds it and copies `image.tar` to
  `dist/<name>-image/`, and `just push <registry> [tag]` loads that tarball,
  pushes `<registry>/<repository>:<tag>` with `tag` defaulting to `HEAD`'s
  commit, and removes both local tags on exit. Log in to the registry first;
  CI logs in to ECR (below).

The CI `check` job runs `secret-scan` and `doc-validate`, then, with
`privateModules`, runs `generate`, writes the GitHub App token to `~/.netrc`,
runs `lint` and `vuln-scan`, and always removes `~/.netrc`. Without
`privateModules` it runs `just check` and `vuln-scan`. The `build` job needs
`check`, runs `generate`, writes `~/.netrc`, runs `just package` for every
artifact and service and
`just package-image`, then always removes `~/.netrc`. Building the image under
the image artifact gives every service the private module credential, as
building a service alone does. The Vorpal agent seals each secret afresh per
invocation and the sealed value enters the artifact digest, so with
`privateModules` and `image.repository` both set, `just package-image`
rebuilds every service rather than reusing the `just package` result; this
follows from the Vorpal source and has not been observed in a CI run.

With `image.repository`, the image goes to Amazon ECR through GitHub OIDC,
with no stored registry credential. On a push to `main` the `build` job
uploads `image.tar` as the `image` artifact after `~/.netrc` is removed. A
separate `push` job then runs only when
`github.event_name == 'push' && github.ref == 'refs/heads/main'`, so a pull
request builds the image but never pushes, and on the altf4llc runner never
requests an AWS credential. The `push` job needs `build` and is the only job
with `id-token: write`, except that a `public` render adds it to every job for
the Vorpal registry role (see Repository Visibility and Runners). It holds
no GitHub App token and runs no generator or service build; its only Vorpal
build is the development environment behind `.github/vorpal-shell.sh`, which
runs the repository's `cmd/vorpal` program. It then:

1. downloads the tarball;
2. builds the development environment with `just --version`, so the role
   session covers only the login and the push;
3. assumes `image.roleArn` in `image.region` for 900 seconds with
   `aws-actions/configure-aws-credentials`;
4. logs in to `<image.account>.dkr.ecr.<image.region>.amazonaws.com` with
   `docker/login-action`, which fetches the ECR token with those credentials
   and passes it on stdin;
5. pushes `${{ github.sha }}` with `just push`;
6. runs `docker logout` on every outcome.

The Docker steps set `DOCKER_CONFIG` to `${{ runner.temp }}/docker`, so the
credential never reaches the runner's shared `~/.docker/config.json`; a
credential helper on the runner's `PATH` would still receive it. The `push`
job carries a `concurrency` group per ref with `queue: max` and without
`cancel-in-progress` only when the job resolves to the legacy `altf4llc`
runner. That runner shares a Docker daemon, so pushes to `main` run one at a
time and every commit gets its image tag; in-cluster jobs have a per-job daemon
and omit the queue. No `run:` line
carries a GitHub expression. Every job carries the fork guard, and `check` and
`build` have `permissions: contents: read` only.

- `image.roleArn` is required with `image.repository`, and set without it is
  an error; there is no default role name. Only the `aws` and `aws-us-gov`
  partitions are accepted.
- `image.account` defaults to `677459762413` and `image.region` to
  `us-west-2`. Quote `image.account` in YAML so it stays a string. The
  account is not read from `image.roleArn`: a role in another account pushes
  to `image.account`, which then needs a repository policy granting it.
- `image.githubEnvironment` runs the `push` job in that GitHub environment.
- The job `if` is not a security boundary against a same-repository pull
  request that edits the workflow; the role's trust policy is. It must use
  `StringEquals` on `token.actions.githubusercontent.com:aud` =
  `sts.amazonaws.com` and on `token.actions.githubusercontent.com:sub` =
  `repo:<owner>/<repo>:ref:refs/heads/main`. With `image.githubEnvironment`
  the subject is `repo:<owner>/<repo>:environment:<name>` instead, so a policy
  pinned to the ref stops matching. Give that environment a deployment-branch
  rule limiting it to `main`: without one, a workflow on any branch that
  names the environment gets the same subject. An organization or repository
  with a customized OIDC subject template issues a different `sub`.
- The role needs `ecr:GetAuthorizationToken` on `Resource: "*"`, plus
  `ecr:BatchCheckLayerAvailability`, `ecr:InitiateLayerUpload`,
  `ecr:UploadLayerPart`, `ecr:CompleteLayerUpload` and `ecr:PutImage` on the
  one repository. The repository must already exist as `image.repository` in
  `image.account` and `image.region`; the template creates neither it nor the
  role.

The generated `cmd/vorpal/main.go` needs the Vorpal Go SDK at or after
`v0.0.0-20260915234803-77ac6ad903ae` to compile, and at or after
`v0.0.0-20261112004409-56d9bfe3f08b` with a Vorpal agent and worker at 0.5.0
or later for a build that attaches the private module credential, as
`go-lambda` does.

### `python-service`

`python-service` uses Vorpal 0.6.1 and uv to build a Python package with a
runnable module under `src/`. Provide the application's `pyproject.toml`
and committed `uv.lock`. Generation scaffolds the Bun files for the Vorpal
build program on first use. Set `parameters.python.module` when the import
name differs from the repository name with hyphens replaced by underscores.
`parameters.python.command` overrides the executable name.

The runtime build stages the project readme, declared license files, and
standard setuptools configuration as package build inputs. Use
`parameters.python.runtimeFiles` only for files the application reads at runtime.

CI runs a full dependency audit on pull requests, then lint, secret scan,
compile/import, pytest and the `pg`-marked migration tests against PostgreSQL
18 via `PG_TEST_DSN`. The default recipes expect pip-audit, ruff, pyright,
yamllint, pytest and pytest-xdist in the uv development dependency group.
Set `parameters.checks.useMake: true` to call existing Makefile gates with
these target names. `parameters.checks.roleArn` selects an existing role for
the check jobs.

The generated secret scan runs Gitleaks on Git history. Set
`parameters.checks.detectSecretsBaseline: true` to also scan tracked and
non-ignored untracked files with detect-secrets. With this option, include
`detect-secrets` in the locked uv development dependencies and commit
`.secrets.baseline` at the repository root. The scan uses the baseline's
configured detectors and filters and leaves the file intact. New findings
fail the check.
Set `parameters.checks.requireMigrationTests: true` to fail the migration
check when pytest collects no tests. Both options require the generated checks.

Set `parameters.checks.ignoreVulns` to exempt individual vulnerabilities
through a given UTC date. Each entry requires a CVE, GHSA, or PYSEC `id`,
a last day (`until`, in YYYY-MM-DD format), and a non-empty `reason`.
The generated scan still fails on every other vulnerability, and the
exception expires automatically after its last day. This option requires
`checks.useMake: false` (the default).

```yaml
parameters:
  checks:
    ignoreVulns:
      - id: CVE-2026-1234
        until: "2027-01-15"
        reason: The affected feature is not used; update and remove this when fixed.
```

For a project with local media recipes and no database, these three options
can be enabled independently:

```yaml
parameters:
  checks:
    postgres: false
  vorpal:
    extraTools: ["ffmpeg:8.0.1"]
  just:
    importLocal: true
```

- `checks.postgres` defaults to `true`. Setting it to `false` omits the CI
  service, `PG_TEST_DSN` and the separate `test-migrate` step and recipe for
  both Just and Make checks. The regular test command still runs. This
  setting conflicts with `checks.requireMigrationTests: true`.
- `vorpal.extraTools` adds tagged Vorpal aliases (`name:tag` or
  `namespace/name:tag`) to the development shell only. Choose artifacts
  available for each developer and CI platform. The default list is empty.
- `just.importLocal` defaults to `false`. Before enabling it, move your
  repository recipes into a tracked `justfile.local` at the repository root.
  For a hand-written Justfile, run `git mv justfile justfile.local` before
  generating. Remove `justfile` from `.bcignore` if listed.
  Generation requires the local file and imports it from the generated
  `justfile`. Use distinct recipe names to avoid collisions with generated
  checks. Imported settings apply to all recipes. Keep local setup inside
  the recipes that need it. With this import enabled, CI runs Just with
  `--no-dotenv` so checks can run without a local `.env` file.
  Run `just --list` to see both sets of recipes.

Set `parameters.image.repository` and `parameters.image.roleArn` to use the
shared ECR publisher. CI builds native amd64 and arm64 images and publishes
their index under the short commit SHA on main pushes and the Git tag on
tag pushes. Set `parameters.image.rootfs` for a Vorpal rootfs alias or
`parameters.python.rootfsImage` for a digest-pinned OCI root filesystem that
provides additional runtime libraries. Each root filesystem needs Bash and
the core utilities used by the launcher. List root-level runtime files in
`parameters.python.runtimeFiles` to install them next to `site-packages` in
the runtime artifact.

Vorpal 0.6.1 leaves image configuration empty. Run the image with an
explicit command such as `/usr/local/bin/my-service` and supply environment
variables and writable mounts in the container runtime.

### `rust-service`

`rust-service` builds one root Cargo package with Vorpal 0.6.1. Provide
`Cargo.toml`, a committed `Cargo.lock` and Rust sources under `src/`. Set
`parameters.binary` when the Cargo binary target differs from `name`. The
release artifact contains that binary. Generation adds the TypeScript Vorpal
program and scaffolds its Bun manifest, lockfile and TypeScript config on first
use.

List any additional repository-relative build inputs in
`parameters.vorpal.includes`, such as `[proto, assets]`. The release build
includes `Cargo.toml`, `Cargo.lock`, `build.rs` and `src/` by default.

The generated `just check` runs locked Cargo build, test, Clippy with
warnings denied, and a Gitleaks secret scan. Without image configuration, CI
also packages the release binary. Run `just package-all` from the Vorpal
development environment to build that artifact locally.

For a Cargo workspace, replace `binary` with `programs`, listing each
binary's target name and Cargo package name. Add any other workspace packages
required by those programs to `packages` and include their directories (and
the program packages' directories) in `vorpal.includes`:

```yaml
parameters:
  programs:
    - {name: workspace-producer, package: producer}
    - {name: workspace-consumer, package: consumer}
  packages: [shared]
  vorpal:
    includes: [producer, consumer, shared]
```

The release artifact is named after the project and contains all the listed
programs. Cargo tests and Clippy cover the entire workspace. See the
[ARM64 workspace proof](./examples/rust-workspace-proof/build-configs.yaml).

To build an OCI image, set `parameters.image.repository` to the existing ECR
repository path and `parameters.image.roleArn` to the existing publish role.
The remaining image settings are:

- `account` and `region` default to `677459762413` and `us-west-2`.
- `rootfs` defaults to the Vorpal alias `linux-vorpal:latest`. Each binary is
  available in the image at `/usr/local/bin/<binary>`. Pass that path as the
  container command when running it.
- `platforms` defaults to `[x86_64-linux, aarch64-linux]`. Each platform builds
  on its native runner. Per-job runner overrides take precedence over the
  repository runner and the visibility defaults.
- `githubEnvironment` optionally sets the environment on publish jobs.
- `smokeTest` optionally sets an argv array to run on each published image.

Pull requests from the same repository run checks and build images. A push to
`main` publishes architecture images to ECR and, for two platforms, merges
their digests into a multi-platform tag. ECR authentication uses OIDC on
publish jobs. See the [Rust service proof configuration](./examples/rust-service-proof/build-configs.yaml).

To deploy the image to existing Lambda functions, add
`parameters.deploy` entries:

```yaml
deploy:
  - environment: staging
    githubEnvironment: lambda-staging
    roleArn: arn:aws:iam::000000000000:role/lambda-deploy
    platform: aarch64-linux
    functions: [example-producer, example-consumer]
    postDeployInvoke:
      function: example-refresh
      payloadFile: deploy/refresh.json
```

Each deploy waits for `check` and the image publish job on `main`. It updates
the functions with the architecture-specific commit tag, not the
multi-platform image index. Set `platform` if the image builds for both
architectures; otherwise it defaults to the sole image platform. The
functions must already use the selected architecture and have their image
commands configured and be in the image's region. The deploy waits for
Lambda to apply each update; the deploy role needs
`lambda:UpdateFunctionCode` and `lambda:GetFunctionConfiguration` on those
functions. The entries also accept the `go-lambda` settings `account`,
`region` and `if`.

Set `postDeployInvoke` to optionally invoke one existing Lambda by name in
the same account and region. The deploy role also needs
`lambda:InvokeFunction` on that function. The invocation runs once, with
no retries, after all function updates succeed. An invocation or function
error fails the job. Omit `postDeployInvoke` to skip the invocation.
Set `payloadFile` to pass JSON from a repository-relative file, or omit it
to invoke without a payload. Paths can use letters, digits, dots,
underscores, hyphens and slashes.

#### Known Limits with Vorpal 0.6.1

- The SDK rebuilds the root workspace manifest when packaging. Use explicit
  workspace member paths (not globs), give each program a `[[bin]]` with
  both `name` and `path`, and keep library-only packages at `src/lib.rs`.
  Do not depend on settings defined only in the root workspace manifest,
  such as inherited workspace dependencies or custom profiles.
- For a single root Cargo package, an explicit `[lib]` with the inferred
  `src/lib.rs` path breaks binary and image packaging. The SDK's vendor step
  stages only `Cargo.toml` and
  `Cargo.lock` and creates a stub `src/main.rs`. Cargo checks from the checkout
  can still pass.
- Keep `.cargo/config.toml` out of `parameters.vorpal.includes`. It collides
  with the SDK's vendor symlink at the same path.

### `typescript-service`

`typescript-service` builds Bun/TypeScript services with the Vorpal TypeScript
SDK and packages them into `OciImage` artifacts; it does not use a Dockerfile.
The consumer must provide `@altf4llc/vorpal-sdk` 0.6.1 in `dependencies`, and
TypeScript 7.0.2 and `@types/bun` 1.4.4 in `devDependencies` in its own
`package.json`. The generated program is typechecked against SDK 0.6.1 under a
strict TypeScript configuration. The ARM64 proof pins these versions. The
consumer owns `package.json`, `bun.lock`, `tsconfig.json` and service source;
the template does not generate a package manifest or application lock.
See [`examples/typescript-service`](./examples/typescript-service/build-configs.yaml).

Parameters are `services` (defaults to `[<name>]` and uses the go-service
validated-name rules), `entrypoint` (defaults to `src/main.ts`), optional
`entrypoints` (a service-name-to-relative-TypeScript-path map), and `image`.
Each `entrypoints` key must occur in `services`; values follow the `entrypoint`
path rules, omitted services use `entrypoint`, and resolved entrypoints must be
unique across `services`. Entry points must be inside a directory such as
`src/`; the generated `src/vorpal.ts` path is reserved. `image` accepts:
`repository` (ECR path without the registry hostname), required `roleArn`,
`account` (defaults to `677459762413`), `region` (defaults to `us-west-2`),
`rootfs` (defaults to `linux-vorpal:latest`), `platforms` (defaults to
`[x86_64-linux, aarch64-linux]`), optional `githubEnvironment`, and optional
`smokeTest` argv array. The development environment and service artifacts retain
the TypeScript SDK's supported Linux and Darwin host systems; OCI images are
built only for the two Linux systems. Repository runner overrides apply before
visibility defaults; per-job overrides win over both. When `image.repository`
is absent, CI still runs `check` and a `build` job that packages all configured
services.

`image.smokeTest` is an optional, non-empty argv array such as
`["agent-mcp", "--help"]`. When configured, native smoke jobs run after the
multi-platform manifest is published, or after the push for a single-platform
image. They select and pull the architecture-specific child by digest, verify
the host, Docker daemon and image platforms, and run the exact argv with
container networking disabled. The first element is used as Docker's explicit
entrypoint; remaining elements are passed as separate arguments, without shell
evaluation. Each smoke job has a 10-minute timeout, including setup and the
image pull. The runner still needs network access to authenticate and pull from
ECR. Without `image.smokeTest`, generated output is unchanged.

The generated recipes include `install`, `lint`, `typecheck`, `test`,
`secret-scan`, `doc-validate`, `check`, `build`, `package` and `package-all`.
`check` and `build <service>` depend on `install`, which runs
`bun install --frozen-lockfile`.
With `image.repository`, they also include `package-image`, `push` and
`merge-image`; CI builds natively for each selected architecture, publishes
`<tag>-amd64` / `<tag>-arm64`, and merges the exact digests produced by that
run. A single platform promotes its digest to the unqualified tag without a
merge. When `image.smokeTest` is set, the merge job hands smoke jobs an
immutable index digest from the same run, avoiding mutable-tag races; a
single-platform smoke job instead consumes its push digest directly. Without
`image.repository`, CI still runs `check` and `build` (which
packages all services), with no image publication jobs or recipes. Same-ref
publication is serialized without cancelling an in-flight run. `main` uses
the first seven characters of `GITHUB_SHA`; a release tag uses the unchanged
Git tag. Docker-invalid tags are rejected; release tags ending in `-amd64` or
`-arm64` are also rejected because those suffixes are reserved for architecture
tags. Tags must be at most 122 characters so the architecture suffix fits the
128-character Docker limit.

The template creates neither the ECR repository nor the IAM role. Quote
`image.account` in YAML so it remains a string.

The ECR role trust policy should allow main and release tags as alternatives
in one `StringLike` list, not as simultaneous conditions on `sub`. For
example:

```json
{
  "Condition": {
    "StringEquals": {
      "token.actions.githubusercontent.com:aud": "sts.amazonaws.com"
    },
    "StringLike": {
      "token.actions.githubusercontent.com:sub": [
        "repo:ALT-F4-LLC/agentic-mcp-services:ref:refs/heads/main",
        "repo:ALT-F4-LLC/agentic-mcp-services:ref:refs/tags/*"
      ]
    }
  }
}
```

Only `push` and `merge` on main/tag
pushes receive the ECR role and `id-token: write`; PRs never assume it. Public
hosted `check`/`build` retain go-service's registry-only Vorpal OIDC. Private
ARC `check`/`build` use Pod Identity and request no GitHub OIDC. With
`githubEnvironment`, the OIDC subject becomes
`repo:<owner>/<repo>:environment:<name>` instead of the ref subject; the trust
policy must match `repo:<owner>/<repo>:environment:<name>` instead of the ref
subjects shown above, and the environment should restrict deployment branches.

The template does not generate `Vorpal.lock`: copy a compatible lock into the
consumer repository and let CI produce the authoritative lock; never generate
it locally. CI uploads distinct `vorpal-lock-check`, `vorpal-lock-build-<arch>`
and, when image publishing is disabled, `vorpal-lock-build` artifacts so a
trusted run can supply the authoritative updated lock. The consumer also owns
its package manifest, Bun lock and tsconfig.

### `typescript-frontend`

`typescript-frontend` scaffolds a static TypeScript frontend built with bun,
such as a Vite single-page app. A `package.json` build script writes static
files, and Vorpal packages that output directory as one artifact called
`<name>`. It follows `go-service`'s conventions for the fork guard,
permissions and scans, with no deploy or publish jobs by default. The opt-in
workflow settings below can add static-site artifact handoff and deployment.
The repository name must be lowercase letters, digits, `_` and `-`. See
[`examples/typescript-frontend`](./examples/typescript-frontend/build-configs.yaml)
and the opt-in Astro deployment example at
[`examples/typescript-frontend-altf4blog`](./examples/typescript-frontend-altf4blog/build-configs.yaml).

Like `terraform` and `terraform-module`, its Vorpal config program is TypeScript:
`src/vorpal.ts`, with `language = "typescript"` in `Vorpal.toml`. Vorpal
compiles it with `bun build --compile` from `bun.lock`, `package.json`,
`tsconfig.json` and `src/vorpal.ts`, so the repository needs no Go and no
`go.mod`. The template does not write `package.json`: add
`@altf4llc/vorpal-sdk` as a devDependency yourself. The program is written
against 0.6.1; other versions are untested. 0.6.1 does not export the SDK's
`Bun` builder, so the program defines bun 1.4.4 with the same inputs. An SDK
upgrade that changes the SDK's bun leaves the build step on 1.4.4 and the
development environment on the new version. Compiling the program runs
`bun install --frozen-lockfile` over the whole `package.json` from the public
npm registry, so any change to `package.json`, `bun.lock` or `tsconfig.json`
recompiles it before the next dev shell or CI job. Use a `Vorpal.lock` from a
repository using the same SDK version; do not generate that lock locally. Keep
the app's dependency lock sourced from its own manifest and lockfile.
A repository that generated an earlier Go version keeps its
`cmd/vorpal/main.go`; delete it.

`src/vorpal.ts` sits under `src`, so the project's own `scripts.lint` and
`scripts.typecheck` check it when their globs cover `src`. A strict lint
setup, or a typecheck without `skipLibCheck`, can reject it, and the file
cannot be edited; list it in `.bcignore` to own it instead. It stays out of
the frontend artifact's source, so editing it never rebuilds the frontend.

- `scripts.build` (default `build`), `scripts.lint` (default `lint`),
  `scripts.typecheck` (default `typecheck`) and `scripts.test` (default
  unset) name `package.json` scripts. A name holds letters, digits, `:`,
  `.`, `_` and `-`. With `scripts.test` unset, no `test` recipe or CI step
  renders. `commands.build` replaces the default build-script invocation;
  `commands.check` replaces the lint and typecheck invocations. These are
  single-line shell commands. The package sandbox supplies Bun by default;
  `vorpal.packageTools` adds additional artifacts. Node/npm are not included by
  default. Use Bun-compatible commands such as `bunx` (and `bun --bun` where
  needed); `npx` requires Node/npm.
- `commands.serve`, `commands.preview`, `commands.youtube` and `commands.goCli`
  add local `serve`, `preview`, `update-youtube-json` and `build-notion-cli`
  recipes. `preview` depends on `build`; the Go CLI is a separate build and is
  not added to the static-site artifact. There is no generic app-lock update
  recipe; lock maintenance remains repository-specific.
- `workflow.tags`, `workflow.artifactName` and `workflow.deployments` opt in to
  tag builds, a GitHub Actions artifact handoff, and S3/CloudFront deployment.
  With `workflow.artifactName` set, CI copies the Vorpal package output into a
  fresh directory through the generated `export-site` recipe before uploading
  it.
  Each deployment uses a nested `deploy` block for the shared `DeployConfig`
  ref condition, GitHub environment, OIDC role and region, plus a URL, S3
  bucket and CloudFront distribution ID. Deploy jobs are push-only regardless
  of the configured ref condition; they download the artifact, sync with
  `--delete --acl public-read`, and invalidate `/*`. These settings do not
  affect the default workflow. Dev and prod deployments serialize independently;
  main deployments fail before artifact download if the current main SHA is
  missing or no longer matches the run. All production tag deployments share a
  queue, without semver sorting or latest-tag selection. GitHub orders by when
  a run starts waiting, not dispatch time, and does not guarantee FIFO; `queue:
  max` allows up to 100 pending runs and cancels additional runs when full.
- `workflow.buildOnForkPullRequests: true` opts the frontend check/build jobs
  out of the default fork guard only when their effective runner is not an ARC
  Pod Identity runner. Jobs resolving to `altf4llc-k8s` or
  `altf4llc-k8s-arm64` always retain the same-repository fork guard because
  those runners use Pod Identity for the private Vorpal registry. The opt-in
  behavior remains unchanged for other runners. `workflow.youtubeRefreshCommand`
  runs only in the build job and requires both configured secret names. The
  generated step skips refresh when either secret is unavailable, leaving the
  tracked JSON available to the build; it does not change secret availability
  or use `pull_request_target`.
- Application lock maintenance stays with the consuming repository; this
  template installs with `bun install --frozen-lockfile` and does not create or
  update its app lock. From the app root, after SDK tooling is added, use the
  pinned Bun 1.4.4 to create or update the text lock from that app's manifest
  and verify the frozen install:

  ```sh
  bun add --dev @altf4llc/vorpal-sdk@0.6.1
  bun install --save-text-lockfile --lockfile-only
  bun install --frozen-lockfile
  ```

  Commit the app's own `bun.lock` and include it in `vorpal.includes`; do not
  copy another app's Bun lock. Do not generate `Vorpal.lock` locally; copy it
  from a repository using the same Vorpal SDK version.
- `output` (default `dist`) is the directory the build script writes,
  relative to the root.
- `generate` lists shell lines for a `generate` recipe. `check` depends on
  it, and the CI `build` job runs it before `just package`, so a generated,
  gitignored source such as an API client reaches the Vorpal source. A tool a
  line needs goes in `vorpal.tools`; the example adds `openapi-generator-cli`
  and `openjdk`.
- `audit.level` (`low`, `moderate`, `high` or `critical`) passes
  `--audit-level`, and `audit.production: true` passes `--production`, to
  `bun audit`. Unset, any advisory in any locked package fails `vuln-scan`.
- `vorpal.tools` and `vorpal.excludeTools` manage the development environment.
  `vorpal.packageTools` adds artifact aliases only to the frontend package
  build sandbox; Bun remains included by default. These lists are independent.
  There is no `vorpal.extension`, and no `vorpal.script`, which the Vorpal
  CLI reads only for a Go config program.
- `vorpal.includes` defaults to `bun.lock`, `bunfig.toml`, `index.html`,
  `package.json`, `public`, `src`, `tsconfig.json`, `tsconfig.app.json`,
  `tsconfig.node.json`, and `postcss.config`, `tailwind.config` and
  `vite.config` in their `.js`, `.cjs`, `.mjs` and `.ts` forms (`vite.config`
  also `.mts`). An `.npmrc` stays out, so a private registry configured there
  does not reach the build. Vorpal keeps a path only when an include equals
  it or one of its leading directories: `src` keeps `src/main.tsx`, but
  `tsconfig` keeps no `tsconfig.json`. List every file by its exact name; an
  entry that matches nothing keeps nothing. Setting the list replaces the
  default: list what the build reads, including Vite's `envDir`, such as
  `env`. A `.env` file inside an included directory, such as
  `env/.env.local`, is uploaded to the registry. The `output` directory,
  `node_modules` and `src/vorpal.ts` are excluded either way.

The `justfile` recipes:

- `install` runs `bun install --frozen-lockfile`. `build`, `check`,
  `generate`, `test` and `vuln-scan` depend on it.
- `check` runs `scripts.lint`, then `scripts.typecheck`.
- `build` runs `scripts.build` natively into `output`. CI never runs it.
- `package [name]` runs `vorpal build --path <name>`, defaulting to the
  frontend artifact.
- `export-site`, when `workflow.artifactName` is set, copies the Vorpal package
  output into a fresh `output` directory for upload. It does not rebuild the
  site natively.
- `test` runs `scripts.test`, and `vuln-scan` runs `bun audit` with the
  `audit` flags. `doc-validate` and `secret-scan` match the Go templates'.

The justfile runs package scripts through `bun --bun run`, so package binaries
such as `tsc` and `vite` run under bun even where `node` is on `PATH`. The
package-build sandbox contains Bun by default. A command that invokes Node or
npm directly needs a compatible artifact in `vorpal.packageTools`; otherwise,
Node/npm are absent and Bun substitution for those commands is untested.

The Vorpal artifact installs from `bun.lock` with `--frozen-lockfile`, runs
`bun --bun run <scripts.build>` by default (or `commands.build` when set),
fails when `output` is missing, and copies `output` into the artifact. Bun and
the configured `vorpal.packageTools` artifacts are available to this build.
`bun install` fetches from the public npm registry inside the build. The
template configures no private registry and no credential. Vite builds in its
default mode, `production`, unless `scripts.build` names a script that passes
`--mode`. By default, CI checks that the frontend builds without deploying it;
`workflow.deployments` opts into deployment jobs.

The CI `check` job runs `secret-scan`, `doc-validate`, `check`, `vuln-scan`
and, with `scripts.test`, `test`. The `build` job needs `check` and runs
`generate`, then `just export-site` when `workflow.artifactName` is set, or
`just package <name>` otherwise. Both jobs carry the fork guard and
`permissions: contents: read` on the private in-cluster runners; their
Vorpal setup uses Pod Identity without adding `id-token: write`. A
`public` render adds `id-token: write` for the hosted-runner Vorpal registry
role. Configured deploy jobs request their own OIDC permission for their AWS
role.

There is no deploy job because quirk-frontend-portal, the repository this
template was shaped on, deploys by hand from a workstation (`aws s3 sync` and
a CloudFront invalidation) with the workstation's ambient AWS credentials. It
has no CI, no GitHub OIDC role and no stored secret. A deploy job from CI
would first need a GitHub OIDC role for that bucket and distribution.
Generation overwrites the `justfile`, so keep project recipes such as a manual
deploy in another file, or list `justfile` in `.bcignore`.

### `go-library`

`go-library` scaffolds the Vorpal development environment and CI for a Go
library. A library produces no binary, so `cmd/vorpal/main.go` builds only the
development environment, and CI runs a `check` job and then a `test` job. The
`justfile` carries the shared Go recipes except `install`, `package` builds the
development environment with Vorpal, and the bodies of `build` and `check` are
these:

- `build` runs `go build ./...` as a compile check.
- `check` runs `golangci-lint run ./...`.

The development environment carries `golangci-lint`, `govulncheck`, `gitleaks`,
`jq`, `just` and `rumdl`. `vorpal.tools` appends Vorpal artifact aliases to
that list, and `vorpal.excludeTools` drops a default. Together they pin a
default to another version:

```yaml
parameters:
  vorpal:
    tools:
      - golangci-lint:2.11.4 # added
      - protoc:31.1          # added
    excludeTools:
      - golangci-lint        # drops golangci-lint:2.15.0
      - rumdl
```

The linter configuration is the one every Go template shares. Silence a finding
for one repository with `lint.exclude` rather than editing `.golangci.yaml`.
That shared configuration skips missing doc-comment findings, which also
applies to the exported API of a library.

## Examples

Some example configurations for our template types exist in the
[`examples`](./examples/) directory of the repo.

## Contributing

While this is an internal project at ALT-F4, we still welcome contributions from
the community in case you can spot an improvement or a suggestion!

Feel free to raise PRs and issues against this repository, but also understand
that as this _is_ an internal piece of tooling, some opinionations in templates
and/or logic will be present and we may be stubborn with them!

## License

build-configs is licensed under the [Apache License version 2.0](./LICENSE).
