# glci

A validator for GitLab CI/CD configuration. `glci` resolves `.gitlab-ci.yml` the way GitLab
does (`include`, `spec:inputs`, `$[[ inputs.* ]]`, `extends`, `!reference`, `rules`) and runs
a checklist over the result, offline and without pushing anything. The merged configuration is
compared against GitLab's own `ci/lint` output in the project's CI.

It has two audiences:

- a project that wants its pipeline checked before it reaches GitLab;
- the author of a template or a CI/CD component, whose file is not a pipeline on its own and
  has to be checked as a fragment and at every consumer.

## Install

From a checkout of this repository, with the Go toolchain pinned in `go.mod`:

```sh
go install -tags docker ./cmd/glci
```

Without `-tags docker` the binary has no container runtime: everything but `glci run` works.

For CI, each release publishes an image for `linux/amd64` and `linux/arm64`:

```sh
docker pull ghcr.io/kirg0/glci:1.5
```

It is alpine with `git` and a static binary at `/usr/local/bin/glci`. There is no
`ENTRYPOINT`, so the image works as a plain `image:` of a job. Its binary has no container
runtime: the image is for checking, and `glci run` does not work in it. Release `vX.Y.Z` is
tagged `X.Y.Z`. The tags `X.Y`, `X` and `latest` follow the newest stable release in their line.
A pre-release gets only its exact tag. The [Dockerfile](Dockerfile) builds the same image
if your runners cannot pull from `ghcr.io`.

With Homebrew on macOS or Linux:

```sh
brew tap kirg0/glci https://github.com/kirg0/glci
brew install kirg0/glci/glci
```

With Scoop on Windows:

```sh
scoop bucket add glci https://github.com/kirg0/glci
scoop install glci/glci
```

They follow the newest stable release; a pre-release is not packaged.

### Verifying a release

From 1.1.1 on, the release workflow of this repository signs every archive and the image with
[cosign](https://github.com/sigstore/cosign) in keyless mode. On the release page each archive
has its SPDX SBOM, `<archive>.sbom.json`, and its Sigstore bundle, `<archive>.sigstore.json`.
The checksums file also lists the SBOMs and has its own bundle. To verify an archive with
cosign 3 or later:

```sh
cosign verify-blob glci_1.5.0_linux_amd64.tar.gz \
  --bundle glci_1.5.0_linux_amd64.tar.gz.sigstore.json \
  --certificate-identity-regexp '^https://github\.com/kirg0/glci/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The image is signed by its digest, so the floating tags verify the same way. It carries an SBOM
for each platform, which the signature covers:

```sh
cosign verify ghcr.io/kirg0/glci:1.5 \
  --certificate-identity-regexp '^https://github\.com/kirg0/glci/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
docker buildx imagetools inspect ghcr.io/kirg0/glci:1.5 --format '{{ json .SBOM }}'
```

## Usage

```sh
glci                            # run the pipeline locally, in containers
glci run build test             # run these jobs and the jobs they need
glci check                      # the checklist for .gitlab-ci.yml
glci check -f ci/main.yml       # another file
glci lint                       # resolve and validate only
glci dump                       # print the resolved configuration
glci list                       # the jobs of the pipeline
glci tree                       # the stages and jobs as a tree
```

`--output plain` prints the checklist as text, `--output json` prints the `glci.v1` event
stream. `--json PATH` and `--junit PATH` write the same report to files while stdout stays
human-readable.

### Exit codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | `glci run`: a job failed without `allow_failure` |
| 2 | the configuration does not resolve or does not validate |
| 3 | usage or environment error: bad flag, missing file, unreadable `.glci/config.yml`, no container runtime, cancelled with Ctrl-C, SIGTERM or `q` |
| 4 | `glci run`, `glci check`, `glci tree`, `glci matrix`: the configuration resolved, but checks failed at the `--fail-on` level |
| 5 | internal error, or a secrets store that is broken or did not open; the result cannot be trusted |
| 6 | `glci baseline check`, `glci check` with `--check-baseline` or `template.baseline`: the pipeline composition differs from the baseline |

When several apply, the first in `5 → 3 → 2 → 1 → 4 → 6 → 0` wins. Not every command can
return every code; [REFERENCE.md](REFERENCE.md#commands) lists them per command.

## Checking a component

A template or a component is a fragment: hidden jobs are its product, stages and `needs`
targets live at the consumer. A plain `glci check` on it fails by construction.
`--as-template` checks the file the way a consumer would see it, as an
`include: [{ local: <file> }]`, so `spec:inputs`, `$[[ inputs.* ]]` and relative paths behave
exactly as they do after inclusion. Hidden jobs are kept in the output, and the checks that
only make sense for a whole pipeline (`pipe.empty`, `cfg.jobs`, `job.needs.excluded`, and
`cfg.stages`, `cfg.needs`, `cfg.dependencies` unless the resolver reported something for them)
are skipped with the reason `template_mode`.

A typical layout:

```
templates/
  build.yml           the component: a spec: header, then the jobs
fixtures/
  minimal.yml         includes the component with only the required inputs
  custom-stage.yml    sets every input, including the optional ones
.glci/
  config.yml          committed: target GitLab version, inputs for the template itself
ci-baseline.json      committed: the expected composition at every fixture
README.md
```

A fixture is an ordinary `.gitlab-ci.yml` of a consumer:

```yaml
# fixtures/minimal.yml
stages: [test]
include:
  - local: templates/build.yml
    inputs:
      image: golang:1.26
```

The template on its own has no consumer to pass its required inputs, so they come from
`--input KEY=VAL`, `--input-file` or `template.inputs`. Without them the template section
fails `inc.inputs` with code 2.

```yaml
# .glci/config.yml
version: 1
gitlab:
  version: "18.4"        # the target instance; without it glci checks against the latest it knows
template:
  inputs:
    image: alpine:3.24
```

Check the component on its own, then at every consumer, in one call:

```sh
glci check --as-template -f 'templates/*.yml' --fixtures 'fixtures/*.yml'
```

Quote the globs: `glci` expands them itself, `**` included. The report has one section per
template and per fixture, and the exit code is the worst of them. A fixture can also pin the
pipeline it is resolved for under `template.fixtures` in `.glci/config.yml`: `source`, `ref`,
`tag`, `protected`, `base_ref`, `changes` and `variables`. Those fields win over the matching
flags.

### Composition baseline

Validity does not catch a renamed job or a lost `needs` edge: both are valid. The baseline
records which jobs every fixture gets, with their stages, `needs`, `scheduling_type`, `when` and
`allow_failure`,
and a later run compares against it.

```sh
glci baseline write --as-template -f 'templates/*.yml' --fixtures 'fixtures/*.yml' --to ci-baseline.json
glci check --as-template -f 'templates/*.yml' --fixtures 'fixtures/*.yml' --check-baseline ci-baseline.json
```

Write the baseline with the same `--as-template`, `-f` and `--fixtures` that the check uses:
the baseline is keyed by section, and a section the baseline does not hold is a difference
(code 6). Commit `ci-baseline.json` and rewrite it deliberately whenever a change of composition
is intended.

### Repository hygiene

`env.gitignore` warns while glci's local files are not ignored by git, and the CI job below
fails on warnings. Two lines in `.gitignore` cover them and keep the configuration committed:

```gitignore
.glci/*
!.glci/config.yml
```

The CI/CD catalog requires a `README.md` at the root of a component project, and `comp.readme`
warns without one.

## Using in CI

A single job with a single `glci check` call is enough: `--fixtures` aggregates the report
itself, so there is no second step to be cut off by `set -e` and no second event stream
appended to `report.json`.

```yaml
validate-template:
  image: ghcr.io/kirg0/glci:1.5
  variables:
    GLCI_CACHE_DIR: "$CI_PROJECT_DIR/.cache/glci"
    GIT_DEPTH: 0                      # depth > 0: runner fetches only the pipeline's branch, no default branch to merge-base
  script:
    # -f is required: without it --as-template wraps the .gitlab-ci.yml of the component
    # repository itself, not the templates under templates/
    - glci check --as-template -f 'templates/*.yml' --fixtures 'fixtures/*.yml'
        --check-baseline ci-baseline.json
        --non-interactive --fail-on warn
        --output plain --json report.json --junit glci-checks.xml
  cache:
    key: glci-$CI_COMMIT_REF_SLUG
    paths: [".cache/glci"]
  artifacts:
    when: always
    paths: ["report.json"]
    reports:
      junit: glci-checks.xml
```

What each piece is for:

- `--output plain` keeps the job log readable; `--json report.json` keeps the machine-readable
  stream as an artifact, and `--junit` puts one test case per check into the Tests tab.
- `--fail-on warn` fails the job on warnings as well as on blocking failures. Drop it to fail
  only on blocking ones.
- `--non-interactive` never waits for input; a check that would ask counts at its own
  severity.
- `GLCI_CACHE_DIR` moves glci's cache out of `.glci/` so that GitLab's `cache:` carries it
  between runs; the workspace of a job is fresh every time, so without it the cache is always
  cold. The directory sits inside `CI_PROJECT_DIR`, so jobs that use `artifacts:untracked` or
  `git clean` see it too. If that gets in the way, point it outside the working tree; the
  runner then has to keep it, not `cache:`.
- `GIT_DEPTH: 0` matters only when the configuration uses `rules:changes` or `only:changes`.
  At a depth above zero the runner fetches only the branch of the pipeline, so the default
  branch is missing from the clone, the merge base is not found and `env.git.shallow` warns.
  `--base-ref` is the alternative to a full clone.

For a project that checks its own pipeline rather than a component, drop `--as-template`,
`-f`, `--fixtures` and `--check-baseline`: `glci check` reads `.gitlab-ci.yml`.

### Known limitation: owner of the checkout

`git` refuses a repository owned by another uid ("detected dubious ownership"), even for root.
The image runs as root and does not disable this protection. Whether the checkout of a real
job belongs to the uid the job runs as has not been verified yet. If it does not, `env.git`
fails, every `env.git.*` check is skipped as `depends_failed`, and `glci check` exits with 4.
The workaround is to trust the checkout in the job, not in the image:

```yaml
  before_script:
    - git config --global --add safe.directory "$CI_PROJECT_DIR"
```

## Using with AI agents

[skills/glci](skills/glci) is an [Agent Skill](https://agentskills.io) for coding agents. With it,
an agent runs glci on a change to GitLab CI instead of relying on memory or a test push, and
knows which command answers which question and how to read the output. The agent needs glci 1.1
or later on the `PATH`, or Docker to run the `ghcr.io/kirg0/glci` image. If glci is missing, the
agent tells you how to install it and installs nothing without your consent.

In Claude Code, install it as a plugin from this repository:

```sh
claude plugin marketplace add kirg0/glci
claude plugin install glci@glci
```

The skill loads when a task matches its description, or on demand as `/glci:glci`. The plugin
version follows the glci release. Claude Code does not update plugins from third-party
marketplaces by default, so run `claude plugin update glci@glci` after you upgrade glci.

Other clients load a copy of `skills/glci` from their skills directory. Take it from the
release you installed, so the text matches your binary:

```sh
git clone --depth 1 --branch v1.5.0 https://github.com/kirg0/glci glci-src
mkdir -p ~/.agents/skills
cp -r glci-src/skills/glci ~/.agents/skills/
```

| Client | In a project | For your user |
|---|---|---|
| Codex | `.agents/skills/` | `~/.agents/skills/` |
| Gemini CLI | `.gemini/skills/` or `.agents/skills/` | `~/.gemini/skills/` or `~/.agents/skills/` |
| OpenCode | `.opencode/skills/` or `.agents/skills/` | `~/.config/opencode/skills/` or `~/.agents/skills/` |
| GitHub Copilot in VS Code | `.github/skills/` | `~/.copilot/skills/` |
| Claude Code without the plugin | `.claude/skills/` | `~/.claude/skills/` |

The paths are taken from each client's documentation in December 2026. A copied skill does not
update itself: copy it again after you upgrade glci.

## Known differences

Where glci knowingly behaves differently from GitLab:

- Inside GitLab CI, glci takes the predefined variables from the environment, but only the
  names it knows as predefined. Any other `CI_*` name stays undefined.
- glci does not read the releases of the project, so `CI_RELEASE_DESCRIPTION` is defined only in a
  tag pipeline whose profile sets it, or whose environment does inside GitLab CI. A value from the
  environment is not cut to 1024 characters, and `variables:` of a job override it.
- For `only` and `except`, glci evaluates `refs`, `variables`, `changes` and `kubernetes` in
  this fixed order, GitLab in the order they are written. The results differ only when a
  `variables` expression raises an error.
- glci accepts any scalar as the `description` of an input; GitLab rejects `1.5` and `true`.
- GitLab reads an element of an array input with an index, as in `$[[ inputs.a[0] ]]`. glci does not;
  it refuses six or more indices and reports five or fewer as an unknown interpolation.
- glci accepts `spec:include` outside a component but does not read the inputs it declares.
- A child pipeline of a merge request pipeline is itself a merge request pipeline in GitLab, so
  `only: [branches]`, tags and refs do not select its jobs. glci treats every `parent_pipeline`
  child as a branch pipeline and includes them.
- On GitLab 17.11 and 18.0 the check of a string input against its `regex` may differ from 18.11:
  the coercion of the value and the handling of an empty string changed in that range. glci applies
  the 18.11 behaviour on every version.
- From GitLab 19.6 a pipeline is refused when its expanded variables exceed a size limit
  (`expanded variables exceed the limit of ...`). glci does not model that limit.
- When `$[[ inputs.X ]]` or the `regex` of a string input turns an array or a mapping into
  text, glci sorts the keys and prints non-string keys as strings, where GitLab uses Ruby's
  `inspect`.
- GitLab's static CI Lint adds `config should contain either a trigger or a needs:pipeline` to a
  trigger job that also has an error of its own; glci reports only that error.
- GitLab Enterprise Edition accepts two forms of `needs` that GitLab Community Edition refuses:
  `{pipeline: X}` in a trigger job and the full `{project, job, ref}` in an ordinary job. glci
  accepts both without a message, whatever edition you run.
  glci also accepts the job keywords `identity`, `secrets` and `dast_configuration`, which
  Community Edition refuses as unknown keys.
- GitLab accepts a variable named `1A` in `variables:`, and the runner then fails to export
  it. glci reports such a name in `reports:dotenv` only.
- glci estimates the compressed size of `reports:dotenv` with Go's gzip, so a file of random
  letters and digits can pass in glci and fail in GitLab.
- The CI/CD catalog publishes releases, but `comp.version` looks at git tags, so a tag
  without a release passes. Branches and SHAs are not checked.
- glci refuses YAML nested more than 1000 deep, anchors nested more than 100 deep, a
  configuration whose aliases unfold to more than 500 000 nodes, and `!reference` chains that
  produce more than 500 000 nodes. GitLab may accept such a configuration on an instance with
  raised size limits. A job expands to at most 16 384 `parallel:matrix` instances or `needs`
  entries, and variable references in `script` nested deeper than 64 shell levels are not scanned.
  Across the whole configuration with its includes, inputs may put at most 500 000 values of
  arrays and mappings into it and build at most 64 MiB of text. A value that is one whole
  `$[[ inputs.X ]]` block does not count toward the 64 MiB, but the result of `expand_vars` or
  `posix_escape` does, once for each distinct block of a file. Mapping keys that are sequences, mappings or aliases may hold at most
  8 MiB of text. GitLab limits interpolation by the nodes it visits, so on an instance with
  raised size limits it can refuse a configuration that glci accepts.
- glci does not count the carriage returns of CRLF line ends toward `max_yaml_size_bytes`,
  because a Windows checkout may add them to a file stored with LF. GitLab counts the bytes
  stored in the repository, so a document committed with CRLF can pass in glci and fail in
  GitLab. glci estimates the parsed size of a document from below, so it can also accept a
  document that GitLab refuses with "The parsed YAML is too big". For
  `ci_max_total_yaml_size_bytes` it counts every included file as 40 bytes, the least GitLab
  counts for one file, so a list of short files or templates can pass in glci and fail in GitLab.
- In a shallow clone or a clone without a remote, glci takes a `changes` clause as true when its
  `compare_to` is a variable that expands to an empty string. GitLab creates no pipeline in that
  case, and in a complete clone neither does glci.
- The text of a YAML syntax error is glci's own, while GitLab prints that of its parser. For a job
  with both a `~:` and a `"":` key, glci names the unknown key once and GitLab names it twice.
- A secret kept in `.glci/secrets.enc` and declared in `.glci/config.yml`, or typed into the form of
  `check` or `run`, takes no part in resolving the pipeline by its value. In `rules`, `workflow:rules` and
  `include:rules` it is a defined, non-empty variable whose value is `[MASKED]`, even if the secret is
  empty: `$S`, `$S == null` and `$S != ""` work, but a comparison with a string, a pattern or another
  variable sees `[MASKED]` and glci warns about it. An `include` whose address names such a secret is
  refused unless an include strategy (`skip`, `pinned`, `local_file` or `mirror`) keeps the address off
  the network. GitLab uses the value in both places. Pass `--var S=VALUE` to use it in glci too. The
  jobs of `glci run` get the real value.
- A name that `.glci/config.yml` declares under `secrets:` only so that the `secrets:` of a job can
  take its value is also visible to `rules`, `workflow:rules` and `include`, as `[MASKED]`. The
  GitLab server does not know such a name. glci cannot tell it from a masked project variable.
- GitLab creates no pipeline for a merge request without new commits. glci resolves it, with
  `CI_MERGE_REQUEST_DIFF_BASE_SHA` equal to `HEAD`, so that you can run a merge request profile
  before you commit.
- When an `include:remote` fails on TLS, glci reports Go's TLS error and GitLab prints OpenSSL's.
- glci retries a proxy `CONNECT` failure of an `include:remote`. What GitLab answers to it is not measured.

In `glci run`:

- Jobs see the feature flags of GitLab Runner 18.11, with the default values or those your
  variables give them. Only `FF_MASK_ALL_DEFAULT_TOKENS` changes how glci runs a job.
- A retry keeps the `CI_JOB_ID` and the workspace of the job; in GitLab it is a new job.
- A `runner_system_failure` after the last retry cancels the whole run with code 3, even
  under `allow_failure`. In GitLab it is a failed job, and `allow_failure` forgives it.
- Cache keys get no `-protected` or `-non_protected` suffix, and `cache:unprotect` has no
  effect.
- Nothing checks whether a `reports:dotenv` artifact has expired.
- On Linux, a `run` killed hard (a second Ctrl-C, SIGKILL) can leave a job directory with
  files owned by root. The next `run` moves it aside as `*.aside-*`, and `glci clean` cannot
  remove it; remove it as root.

## Documentation

[REFERENCE.md](REFERENCE.md) lists every command, flag, configuration key and check, and what
counts as a breaking change. [CHANGELOG.md](CHANGELOG.md) lists the changes in each release.
[ARCHITECTURE.md](ARCHITECTURE.md) explains how the code is laid out.
