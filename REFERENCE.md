# glci reference

This file lists every command, flag, configuration key and check of `glci`. The overview,
the install instructions and the exit codes are in [README.md](README.md).

- [Commands](#commands)
- [Flags](#flags)
- [Not implemented in this release](#not-implemented-in-this-release)
- [Environment variables](#environment-variables)
- [Variable precedence](#variable-precedence)
- [.glci/config.yml](#glciconfigyml)
- [.glci/local.yml](#glcilocalyml)
- [Checks](#checks)
- [Compatibility and versioning](#compatibility-and-versioning)

## Commands

```
glci [command] [flags] [job...]
```

`run` is the default command. A word in the position of a command that names no command is
taken as a job name and goes to `run`, so `glci build` runs the job `build`, and `glci version`
runs a job named `version` (the version is printed by `--version`). A job name that
is not in the pipeline stops `run` with code 3 before any job starts.

| Command | What it does | Exit codes |
|---|---|---|
| `glci run [job...]` | run the pipeline, or the named jobs with all their `needs` ancestors, in containers | 0, 1, 2, 3, 4, 5 |
| `glci check` | run the checks and show the checklist; asks for missing input in a terminal | 0, 2, 3, 4, 5, 6 |
| `glci lint` | resolve and validate only, no checks | 0, 2, 3 |
| `glci dump` | print the resolved pipeline as YAML | 0, 2, 3 |
| `glci list` | the jobs with their stage, `when` and `needs` | 0, 2, 3 |
| `glci show <job>` | one resolved job and the explanation of its `rules` decision | 0, 2, 3 |
| `glci graph` | the job DAG as DOT or Mermaid | 0, 2, 3 |
| `glci tree` | the stages and jobs of a profile, without running them | 0, 2, 3, 4 |
| `glci matrix [profile...]` | a table of jobs across profiles | 0, 2, 3, 4 |
| `glci diff A B` | the differences between two profiles, or against a baseline | 0, 2, 3 |
| `glci vars` | the pipeline variables, whether each is defined and where it comes from | 0, 2, 3 |
| `glci baseline write` | record the composition baseline | 0, 2, 3 |
| `glci baseline check` | compare the composition against a baseline | 0, 2, 3, 6 |
| `glci profiles list` | the profiles of `.glci/config.yml`: name, source, ref, number of variables | 0, 3, 5 |
| `glci profiles suggest` | generate profiles that cover the branches of `rules`, as YAML on stdout | 0, 2, 3 |
| `glci includes list` | every include: source, strategy, status, date of the cached copy | 0, 2, 3, 5 |
| `glci includes test` | check that every include can be fetched, without resolving the pipeline | 0, 2, 3, 5 |
| `glci includes pin URL FILE` | save a copy of an include and record the `pinned` strategy for it | 0, 2, 3, 5 |
| `glci includes refresh [URL]` | fetch the cached includes again | 0, 2, 3, 5 |
| `glci includes why URL` | explain which file brings an include into the configuration | 0, 2, 3, 5 |
| `glci secrets list` | the names of the stored secrets | 0, 3, 5 |
| `glci secrets set NAME` | store a secret | 0, 3, 5 |
| `glci secrets unset NAME` | remove a secret | 0, 3, 5 |
| `glci secrets rotate` | re-encrypt the store under a fresh data key | 0, 3, 5 |
| `glci secrets passwd` | change the master password | 0, 3, 5 |
| `glci secrets export` | print the secrets as dotenv or JSON | 0, 3, 5 |
| `glci init` | set up `.glci/` interactively | 0, 3, 5 |
| `glci clean` | remove caches, artifacts, job workspaces, logs and `state.json` | 0, 3, 5 |

Any command exits with 5 on an internal error. The meaning of each code and their order of
precedence are in [README.md](README.md#exit-codes).

Command notes:

- `glci lint` and `glci dump` stop before `workflow`, `parallel:matrix` and `rules`, so they do
  not depend on the profile. `glci dump --form merged` stops even earlier, after `include`,
  `extends` and `!reference`; that is the form GitLab's `ci/lint` returns as `merged_yaml`.
- `glci dump` writes only the YAML document to stdout. Its events go to stderr, so
  `glci dump --form merged > merged.yml` gives a file that parses.
- `glci tree` and `glci matrix` run only the schema checks and `job.excluded`,
  `job.needs.excluded` and `pipe.empty`. They touch neither the network nor the container
  runtime. `glci matrix` also runs `cfg.unreachable` over its set of profiles.
- `glci vars` prints the value of every variable as it is declared, without expanding the
  references inside it, and covers the pipeline level only: variables of jobs and of `rules`
  are not listed. A variable that the profile removes is listed as `<not defined>`.
- `glci clean` never removes `config.yml`, `local.yml`, `secrets.enc` and `secrets.serial`.
  `--all` also removes the cached includes under `.glci/includes/`, except the pinned copies
  in `.glci/includes/manual/`. On Linux it cannot remove a job directory that a killed `run`
  left with files owned by root; it names the directory and exits with 3.
- `glci run` starts no job if the configuration does not resolve, the secret store fails, or
  a check fails at the `--fail-on` level. Code 1 means a job failed without `allow_failure`;
  a manual job that was not started, a blocked job and a skipped job are not failures.
- Ctrl-C, SIGTERM and `q` cancel any command with code 3. A second Ctrl-C exits at once,
  without cleaning up.

## Flags

Every command has the flags below in its `--help`, but not every command reads all of them.
Where only some commands read a flag, the column "Read by" names them, and any other command
stops with code 3 and `flag --NAME is not implemented in this release`. A few commands also
refuse flags that make no sense for them, with code 3 and
`flag --NAME does not apply to command "..."`:

| Command | Global flags it accepts |
|---|---|
| `glci clean` | `-C`, `--no-color`, `--output`, `--json` |
| `glci init` | `-C`, `-f`, `--non-interactive`, `--no-color`, `--output` |
| `glci secrets` and its subcommands | `-C`, `--non-interactive`, `--no-color`, `--output` |
| `glci profiles list`, `glci profiles suggest` | all except `-p`, `--source`, `--ref`, `--base-ref`, `--changed` |

A command line error (an unknown flag, a bad value, an empty value where one is needed) is
code 3.

### Project and input

| Flag | Read by | Meaning |
|---|---|---|
| `-f`, `--file` | | path or glob of the pipeline file, repeatable; default `.gitlab-ci.yml`. Relative to `-C`. Only `check` accepts more than one file |
| `-C`, `--cwd` | | project root: includes, git and every relative path are taken from it; default the current directory |
| `--no-git` | | do not read git; set `CI_*` by hand |
| `--as-template` | | the file is a template or component, checked as a consumer would include it |
| `--fixtures` | `check`, `baseline write`, `baseline check`, `diff --baseline` | glob of consumer fixtures, repeatable |
| `--input` | | `spec:inputs` value as `KEY=VAL`, or `KEY:json=VAL` for an array, boolean or number; repeatable |
| `--input-file` | | YAML file of `spec:inputs` values, repeatable |

### Profile and variables

| Flag | Meaning |
|---|---|
| `-p`, `--profile` | profile from `profiles:` of `.glci/config.yml`; default `default`. The fields of the profile win over the flags below, except `manual`, which adds to `--manual` |
| `--source` | `CI_PIPELINE_SOURCE`, one of the values listed under [`profiles.<name>.source`](#profiles) |
| `--ref` | branch or tag: `refs/tags/NAME` is a tag, `refs/heads/NAME` and a bare name a branch |
| `--var` | variable as `KEY=VAL`, split at the first `=`, repeatable |
| `--var-file` | file of variables, repeatable, the last one wins; `.yml` and `.yaml` are YAML, anything else dotenv |
| `--host-env` | let the whole environment of the host act as a variable source |
| `--strict-vars` | expanding an undefined variable is an error instead of an empty string |
| `--ignore-var` | pattern of variable names never reported as undefined, repeatable |
| `--base-ref` | base of the comparison for `rules:changes`; must name a commit of a full clone |
| `--changed` | treat this path as changed for `rules:changes` instead of asking git, repeatable |

### Resolution

| Flag | Meaning |
|---|---|
| `--offline` | no network: includes come from the cache whatever their age; together with `--refresh-includes` is code 3 |
| `--refresh-includes` | fetch includes again past the cache and overwrite it |
| `--allow-unknown-keys` | an unknown key of the pipeline configuration warns instead of failing |
| `--explain` | print the resolution trace: where every key came from |
| `--gitlab-version` | target GitLab version; overrides `gitlab.version` |

### Running jobs

| Flag | Read by | Meaning |
|---|---|---|
| `--stage` | `run` | run this stage only |
| `--no-needs` | `run` | ignore `needs` when selecting jobs |
| `--manual` | `run` | treat this manual job as started, repeatable |
| `--no-delay` | `run` | do not wait out `start_in` of `when: delayed` |
| `--concurrency` | `run` | maximum number of jobs at once; default `runtime.concurrency`, then the number of CPUs |
| `--workspace` | `run` | `isolated` (default): each job gets its own copy of the working tree; `shared`: jobs work in the checkout itself |
| `--workspace-source` | `run` | what an isolated workspace gets: `worktree` (default, uncommitted changes included) or `head` |
| `--docker-host` | `check`, `run` | endpoint of the container runtime, used as given |
| `--pull` | `check`, `run` | image pull policy: `always`, `missing` (default) or `never`; `image:pull_policy` of a job wins over it, and it wins over `runtime.pull` |
| `--privileged` | `run` | run services privileged, which docker-in-docker needs |
| `--keep-containers` | `run` | keep the containers of a job after it ends |
| `--no-cache` | `check`, `run` | ignore `cache:` |
| `--no-artifacts` | `check`, `run` | neither save nor restore artifacts, `reports:` included |
| `--pipeline-id` | `run` | fix `CI_PIPELINE_ID` and `CI_PIPELINE_IID` to this number instead of the local counter |

`--docker-host`, `--pull`, `--privileged` and `glci run` itself need a build with container
runtime support. The release archives and the Homebrew and Scoop packages have it. The CI
image and `go install` without `-tags docker` do not: there these flags and `glci run` are
code 3, and the checks marked (1) below are skipped.

### Checks

| Flag | Meaning |
|---|---|
| `--skip-checks` | check IDs to skip, comma-separated, repeatable; adds to `checks.skip` |
| `--fail-on` | `block` (default): code 4 on a failed blocking check; `warn`: also on warnings. Overrides `checks.fail_on` |
| `--non-interactive` | never ask; a check that would ask counts at its own severity |
| `--check-baseline` | `check` only: compare the pipeline composition against this baseline; a difference is code 6 |

### Output

| Flag | Meaning |
|---|---|
| `--output` | `tui`, `pretty`, `plain`, `json` (the `glci.v1` event stream on stdout) or `json-brief` (the same stream cut down to the verdict and what went wrong, see below). By default a command with a full-screen view uses `tui` in a terminal; everything else prints `plain` |
| `--tree-view` | `stages` (stage columns) or `graph`; by default columns, stacked below 100 terminal columns |
| `--json` | write the full `glci.v1` event stream to this file as well, whatever `--output` says; relative to the current directory, not to `-C` |
| `--junit` | write a JUnit XML report, one test case per check; only commands that run checks accept it |
| `--no-color` | no colour. `NO_COLOR` does the same; an explicit `--no-color=false` wins over it |

`--output json-brief` is for AI agents and scripts that read the result into a small context. Every line it prints is a line of the `--output json` stream, in the same order. It leaves out `pipeline_resolved`, `job_log`, `job_started`, `checks_planned`, `fixture_started`, `profile_started`, passed and skipped checks, and `job_finished` of jobs that succeeded or never ran. Everything else stays, so `run_started` still comes first and `pipeline_finished` last. Skipped checks that had something to check are listed in `checks_finished.unverified`. Under `glci run` the output of jobs is not printed to stderr; it stays in the job log files, and `job_finished.log` names the file. Add `--json PATH` to get the full stream in a file from the same run.

### Command flags

| Flag | Command | Meaning |
|---|---|---|
| `--all` | `glci clean` | also remove the cached includes, except `.glci/includes/manual/` |
| `--format` | `glci graph` | `dot` or `mermaid`; required |
| `--format` | `glci secrets export` | `dotenv` or `json` |
| `--form` | `glci dump` | `typed` (default) or `merged` |
| `--to` | `glci baseline write` | path to write the baseline to, relative to `-C` |
| `--from` | `glci baseline check` | path to read the baseline from, relative to `-C` |
| `--baseline` | `glci diff` | compare against this baseline file or git revision instead of two profiles |
| `--from-file` | `glci secrets set` | read the value from this file instead of the terminal |
| `--kdf-memory` | `glci secrets passwd` | lower the memory cost of Argon2id, in MiB, for small machines |
| `--max` | `glci profiles suggest` | maximum number of profiles, the base one included; `0` is no limit |

`-h`, `--help` print the help of any command.

`--version` prints one line, `glci <version>`, to stdout and exits with code 0. It can follow
any command, and the command does not run: no file is read or created, no event stream is
written whatever `--output` says. Nothing else on the command line is checked either: not the
values of the other flags, not the positional arguments, and not whether the command or a flag
is implemented. A command line that does not parse, such as an unknown flag or a value of the
wrong type, still exits with code 3. `--help` takes precedence over `--version`, and
`--version=false` turns the flag off. The flag has no short form.

## Not implemented in this release

These are registered, so they show in `--help`, but using them stops the command with code 3
and `flag --NAME is not implemented in this release`:

| Flag or value | Instead |
|---|---|
| `--runtime` | `--docker-host` or `DOCKER_HOST` name the runtime endpoint |
| `--recheck` | none in this release |
| `--password-command` | `password_command` in `.glci/local.yml`, or `GLCI_MASTER_PASSWORD` |
| `glci graph --format ascii` | `dot` or `mermaid` |
| `--output json` and `--json` with `glci graph` | `--format dot` or `--format mermaid` |
| `--output tui` with `glci lint`, `glci show` and `glci matrix` | `pretty` or `plain` |
| `--output json` with `glci init`, `glci includes` and `glci secrets` | `plain` |
| `--junit` with a command that runs no checks | `glci check` |

## Environment variables

| Variable | Meaning |
|---|---|
| `GLCI_MASTER_PASSWORD` | master password of the secret store. It is visible in the environment of the process: use it in CI and containers, not on a shared machine |
| `GLCI_CACHE_DIR` | directory for the cache of checks and includes outside the working tree, for example under GitLab's `cache:` |
| `NO_COLOR` | no colour, as `--no-color` |
| `GITLAB_CI` | when `true`, glci takes the predefined `CI_*` variables of the surrounding pipeline from the environment, and ignores `password_command` |
| `DOCKER_HOST` | endpoint of the container runtime, as for the Docker CLI |

## Variable precedence

From the highest to the lowest:

1. `--var`
2. `--var-file`, the last file wins
3. variables of the profile, or of the fixture
4. secrets from `.glci/secrets.enc`
5. `variables.<name>.default` of `.glci/config.yml`
6. `reports:dotenv` of the jobs a job depends on
7. `variables:` of the matching `rules:` entry
8. `variables:` of the job and of its `parallel:matrix` instance
9. global `variables:`, and `variables:` of the matching `workflow:rules` entry
10. the environment of the host, only with `--host-env`
11. predefined `CI_*` variables

Values on levels 1 to 5 expand references to other variables, as values of `variables:` do.
The environment of the host and predefined variables are taken as they are.

Under `GITLAB_CI=true` the predefined variables that GitLab sets come from the environment of
the job glci runs in. A `CI_*` name that glci does not know as predefined stays undefined in
this mode as well. Six names that the runner sets after the job variables
(`CI_DISPOSABLE_ENVIRONMENT`, `CI_SHARED_ENVIRONMENT`, `CI_RUNNER_VERSION`,
`CI_RUNNER_REVISION`, `CI_RUNNER_EXECUTABLE_ARCH`, `RUNNER_TEMP_PROJECT_DIR`) cannot be
overridden. `var.shadow` warns when a variable overrides another predefined name.

## .glci/config.yml

The file is committed, so it holds declarations and settings and never a secret value. An
unknown key, a value of the wrong type or a broken file stops every command with code 3
before any check runs. A scalar in a string field is taken as written: `gitlab.version: 17.10`
is `"17.10"`, and a `default` of `010` is `"010"`. An integer field takes only a YAML integer.

```yaml
version: 1
gitlab:
  url: https://gitlab.example.com
  token_secret: GITLAB_TOKEN
  version: "18.4"
runtime:
  pull: missing
  concurrency: 4
checks:
  skip: [env.git.dirty]
  fail_on: warn
```

### Top level

| Key | Type | Meaning |
|---|---|---|
| `version` | integer | format version of the file, `1` |
| `ignore_vars` | list of patterns | variable names never reported by `var.undefined`, as `--ignore-var` |

### gitlab

| Key | Type | Meaning |
|---|---|---|
| `gitlab.url` | URL | the instance for `include:project` and `include:component` |
| `gitlab.token_secret` | secret name | the token for that instance, by its name in `secrets:`; without it the requests are anonymous |
| `gitlab.version` | string | target GitLab version: decides which keywords and limits apply. Without it glci uses the newest version it knows and `cfg.version` says so. `--gitlab-version` overrides it |
| `gitlab.limits.ci_max_includes` | integer | maximum number of includes, default 150 |
| `gitlab.limits.ci_needs_size_limit` | integer | maximum number of `needs` of a job, default 50 |
| `gitlab.limits.ci_max_total_yaml_size_bytes` | integer | maximum total size of all included files |
| `gitlab.limits.dotenv_variables` | integer | maximum number of variables in `reports:dotenv`, default 20 |
| `gitlab.limits.dotenv_size` | integer | maximum size of `reports:dotenv` in bytes, default 5120 |
| `gitlab.limits.max_artifacts_size` | integer | maximum artifact archive of a job in MB, default 100 |

The limits are settings of an instance; set them when yours differ from the defaults of the
target version.

### includes

Rules for fetching an include that cannot be fetched as written. glci tries them in order and
takes the first match; without a match the strategy is `direct`. `include:local` is never
matched.

```yaml
includes:
  - match: "https://raw.corp.local/shared/ci.yml"
    strategy: local_file
    path: vendor/shared-ci/ci.yml
  - match: "https://gitlab.corp/api/v4/projects/12/repository/files/*"
    strategy: http
    headers:
      PRIVATE-TOKEN: "@secret:CORP_TOKEN"
    tls:
      ca_file: certs/corp-ca.pem
  - match: "group/templates@main:/ci/*.yml"
    strategy: gitlab_api
    url: https://gitlab.corp
    token_secret: CORP_TOKEN
  - match: "https://gone.example.com/legacy.yml"
    strategy: pinned
    file: .glci/includes/manual/legacy.yml
    sha256: "e3b0c44298fc1c149afbf4c8996fb924..."
```

| Key | Meaning |
|---|---|
| `includes[].match` | the include it applies to: an exact address or a glob (`*` stays within one `/` segment, `**/` crosses them, `{a,b}`, `[...]`), compared with the address after and then before variable expansion. The address of `remote` is the URL; of `project`, `<project>@<ref or HEAD>:<file>`; of `template`, the name; of `component`, the component address |
| `includes[].strategy` | one of the strategies below |
| `includes[].path` | `local_file`: the file in the repository that replaces the include |
| `includes[].url` | `gitlab_api`: the instance; `mirror`: the URL to fetch instead |
| `includes[].token_secret` | `http`, `gitlab_api`, `mirror`: name of the secret sent as the token; `proxy`: `user:password` for the proxy |
| `includes[].headers` | `http`, `mirror`: request headers; `@secret:NAME` inside a value is replaced by the secret |
| `includes[].tls.ca_file` | `http`: an extra CA certificate; a relative path is taken from the project root |
| `includes[].proxy` | `proxy`: the HTTP or SOCKS proxy |
| `includes[].file` | `pinned`: the saved copy in the repository |
| `includes[].sha256` | `pinned`: the checksum the copy must have |
| `includes[].reason` | `skip`: why, shown in the warning |

| Strategy | Applies to | Required keys | What it does |
|---|---|---|---|
| `direct` | all | | fetch as written |
| `local_file` | all | `path` | read a file of the repository instead |
| `http` | `remote` | | the same URL with `headers`, `token_secret` and `tls.ca_file` |
| `gitlab_api` | `project`, `component` | `url` | the GitLab API of another instance |
| `proxy` | all | `proxy` | the same address through a proxy |
| `mirror` | all | `url` | another URL with the same content |
| `pinned` | all | `file`, `sha256` | a saved copy; a checksum mismatch is a blocking failure |
| `cached` | all | | the cache only, whatever its age, never the network |
| `skip` | all | | do not include; `inc.skipped` warns on every run and the tree is marked incomplete |

A key that the strategy does not read is a configuration error. `path` and `file` must point
inside the repository. A secret is sent only to a host listed for it under
`allow_secret_hosts` of `.glci/local.yml`, and only over `https` or to the loopback address.
`glci includes pin` and the input form of `glci check` write these rules for you.

### runtime

| Key | Meaning |
|---|---|
| `runtime.prefer` | `auto`, `docker` or `podman`. Accepted, without effect in this release |
| `runtime.pull` | default image pull policy: `always`, `missing` or `never`; `--pull` overrides it |
| `runtime.concurrency` | default for `--concurrency` |

### variables

Declarations of the variables the pipeline expects.

```yaml
variables:
  DEPLOY_HOST:
    description: host to deploy to
    default: staging.local
  SENTRY_DSN:
    protected: true
```

| Key | Meaning |
|---|---|
| `variables.<name>.description` | free text |
| `variables.<name>.required` | marks the variable as one the pipeline needs; glci does not act on it in this release |
| `variables.<name>.default` | the value, on level 5 of the precedence. The input form of `glci check` saves answers here |
| `variables.<name>.protected` | the variable is protected in GitLab; `var.protected` reports it when the ref of the profile is not protected |

### secrets

Declarations of the secrets in `.glci/secrets.enc`. The values are set with `glci secrets set`.

```yaml
secrets:
  - name: DOCKER_AUTH_CONFIG
    masked: true
  - name: SSH_PRIVATE_KEY
    type: file
    masked: true
```

| Key | Meaning |
|---|---|
| `secrets[].name` | variable name of the secret; required and unique |
| `secrets[].description` | free text |
| `secrets[].type` | empty for a value, `file` for a file variable |
| `secrets[].masked` | mask the value in job logs |
| `secrets[].protected` | the secret is protected in GitLab, as `variables.<name>.protected` |

`gitlab.token_secret` and `includes[].token_secret` must name a declared secret.

### template

For a project whose file is a template or a CI/CD component.

| Key | Meaning |
|---|---|
| `template.as_template` | default for `--as-template` |
| `template.baseline` | default for `--check-baseline` |
| `template.inputs` | `spec:inputs` values for checking the template itself |
| `template.fixtures[].path` | path or glob of fixture files |
| `template.fixtures[].profile` | profile to resolve the fixture for |
| `template.fixtures[].source` | as `profiles.<name>.source` |
| `template.fixtures[].ref` | as `profiles.<name>.ref` |
| `template.fixtures[].tag` | as `profiles.<name>.tag` |
| `template.fixtures[].protected` | as `profiles.<name>.protected` |
| `template.fixtures[].base_ref` | as `profiles.<name>.base_ref` |
| `template.fixtures[].changes` | as `profiles.<name>.changes` |
| `template.fixtures[].variables` | a flat mapping of variables; a `null` value is an empty string |

A fixture sets either `profile` or the other pipeline fields, not both. Its fields win over
the matching flags, and replace `--profile` as a whole. `template.fixtures[].path` and
`template.baseline` must point inside the repository.

### profiles

A profile describes the pipeline to resolve for: its source, ref and variables. Without
`profiles:`, `default` is a push to the current branch.

```yaml
profiles:
  default:
    source: push
    ref: HEAD
  mr-to-main:
    source: merge_request_event
    ref: feature/tui
    base_ref: origin/main
    variables:
      CI_MERGE_REQUEST_TARGET_BRANCH_NAME: main
  nightly:
    extends: default
    source: schedule
    ref: main
    protected: true
  release:
    source: push
    ref: v1.2.3
    tag: true
    protected: true
```

| Key | Meaning |
|---|---|
| `profiles.<name>.description` | free text |
| `profiles.<name>.source` | `CI_PIPELINE_SOURCE`. It also decides which predefined variables exist, as in GitLab: a merge request pipeline has no `CI_COMMIT_BRANCH`, for example |
| `profiles.<name>.ref` | branch or tag |
| `profiles.<name>.tag` | the ref is a tag: `CI_COMMIT_TAG` is set and `CI_COMMIT_BRANCH` is not |
| `profiles.<name>.protected` | the ref is protected; for a merge request, both branches are |
| `profiles.<name>.base_ref` | base of the comparison for `rules:changes` |
| `profiles.<name>.changes` | the changed files, instead of asking git |
| `profiles.<name>.variables` | variables of the profile, on level 3 of the precedence |
| `profiles.<name>.unset` | variables to remove, on top of those the source removes |
| `profiles.<name>.manual` | manual jobs treated as started; adds to `--manual` |
| `profiles.<name>.extends` | one parent profile. Scalars are inherited, `variables` and `unset` merge by name with the child winning, `changes` and `manual` are replaced whole |

Sources: `push`, `web`, `trigger`, `schedule`, `api`, `external`, `pipeline`, `chat`,
`webide`, `merge_request_event`, `external_pull_request_event`, `parent_pipeline`,
`ondemand_dast_scan`, `ondemand_dast_validation`, `security_orchestration_policy`,
`container_registry_push`, `duo_workflow`, `pipeline_execution_policy_schedule`,
`dependency_management_security_update`.

For `merge_request_event`, glci fills in the `CI_MERGE_REQUEST_*` variables it can derive.
The rest come from the profile or are reported by `var.undefined`.

### checks

| Key | Meaning |
|---|---|
| `checks.skip` | check IDs skipped for this project |
| `checks.network_ttl` | how long a fetched include stays fresh in the cache, default `15m`; `0s` re-fetches on every run |
| `checks.fail_on` | default for `--fail-on`: `block` or `warn` |

## .glci/local.yml

Settings of one machine. Keep it out of git: a `local.yml` that git tracks is not read at all
and stops every command with code 3, because a file that arrives with a commit cannot grant
trust to the machine. Under `--no-git`, or when git cannot answer, glci cannot tell, so it
reads the file but ignores `password_command`, `allow_secret_hosts` and `allow_local_network`
with a warning.

```yaml
default_branch: main
password_command: pass show glci/project
allow_secret_hosts:
  GITLAB_TOKEN: [gitlab.example.com]
  CORP_TOKEN: [gitlab.corp, raw.corp.local]
allow_local_network: true
```

| Key | Meaning |
|---|---|
| `default_branch` | `CI_DEFAULT_BRANCH` when git has no `refs/remotes/origin/HEAD` |
| `password_command` | command that prints the master password, run by `glci run` only. It runs in the shell of the system; a non-zero exit or an empty output is an error. Ignored with a warning when `GITLAB_CI=true` |
| `allow_secret_hosts` | for each secret, the hosts it may be sent to. Exact host names, no wildcards |
| `allow_local_network` | let `include:remote` reach loopback and private addresses |

The master password comes from `password_command` (for `run`), then `GLCI_MASTER_PASSWORD`,
then the terminal.

## Checks

`--skip-checks` and `checks.skip` take these IDs. A check fails at its severity: `block`
gives code 4, `warn` gives code 4 only with `--fail-on warn`, `info` never does. A skipped
check shows the reason: `depends_failed`, `not_applicable`, `offline`, `template_mode`,
`not_implemented` or `user_skipped`.

Groups: A, environment; B, configuration; C, includes and network; D, variables and secrets;
E, jobs of a profile.

| ID | Group | Severity | What it checks |
|---|---|---|---|
| `env.git` | A | block | git is on PATH and the working directory is a repository |
| `env.git.head` | A | block | HEAD resolves and the repository has at least one commit |
| `env.git.remote` | A | warn | an origin remote exists and `CI_PROJECT_*` can be derived from it |
| `env.git.dirty` | A | info | the working tree has uncommitted changes, so `CI_COMMIT_SHA` does not match the files a job sees |
| `env.git.shallow` | A | warn | the clone is shallow or lacks the default branch, so a merge base cannot be computed |
| `env.git.detached` | A | info | HEAD is detached, so the branch name comes from the profile and not from git |
| `env.ci` | A | info | glci itself runs inside CI, so part of `CI_*` comes from the environment |
| `env.runtime` | A | block | the Docker or Podman API answers `/_ping` (1) |
| `env.runtime.machine` | A | block | the runtime virtual machine is running on Windows and macOS (1) |
| `env.runtime.version` | A | warn | the runtime API version is at least the supported minimum (1) |
| `env.privileged` | A | block | privileged containers are available, for configurations that use docker-in-docker (1) |
| `env.disk` | A | warn | free disk space covers the estimate for images, artifacts and cache |
| `env.network` | A | warn | the network is reachable, unless `--offline` was given |
| `env.gitignore` | A | warn | `.glci/secrets.enc` and the rest of the local state are ignored by git |
| `env.pathlen` | A | warn | artifact paths stay under 260 characters on Windows |
| `cfg.file` | B | block | the pipeline file is found and readable |
| `cfg.bom` | B | warn | the file does not start with a UTF-8 BOM |
| `cfg.crlf` | B | info | CRLF line endings were found and normalized |
| `cfg.yaml` | B | block | the YAML syntax is valid |
| `cfg.schema` | B | block | no unknown keys and no wrong types |
| `cfg.accepted` | B | info | keys accepted without any local effect are listed |
| `cfg.stages` | B | block | every stage used by a job is declared; duplicate and unused stages are noted |
| `cfg.extends` | B | block | `extends` targets exist, form no cycle and nest at most 11 deep |
| `cfg.reference` | B | block | `!reference` arguments are paths that resolve, with no circular chain |
| `cfg.inherit` | B | block | no inheritable key is declared both at the top level and inside `default:` (2) |
| `cfg.needs` | B | block | `needs` targets exist, sit in the same or an earlier stage, form no cycle and stay under the limit |
| `cfg.dependencies` | B | block | with `needs`, every dependency is a need; otherwise it exists in the same or an earlier stage |
| `cfg.dupes` | B | block | no mapping holds a duplicate key |
| `cfg.cachekey` | B | block | `cache:key` holds no slash and is neither `.` nor `..` |
| `cfg.varname` | B | block | variable keys are strings or integers |
| `cfg.delayed` | B | block | `start_in` and `when: delayed` appear only together |
| `cfg.duration` | B | block | `timeout`, `start_in` and `expire_in` are durations within their limits |
| `cfg.jobs` | B | block | the configuration holds at least one visible job |
| `cfg.jobname` | B | block | every visible job is named by a non-blank string of at most 255 characters |
| `cfg.script` | B | block | every job has exactly one of `script`, `trigger` or `run` |
| `cfg.rules` | B | block | every `rules:if` expression parses and its `when` is allowed there |
| `cfg.spec` | B | block | `spec:inputs` are declared correctly: type, default, options and regex |
| `cfg.interp` | B | block | every `$[[ inputs.NAME ]]` names a declared input and every function is known |
| `cfg.limits` | B | warn | the configuration stays within the instance limits of the target version |
| `cfg.deprecated` | B | info | `only`/`except` and other deprecated keywords are reported |
| `cfg.unreachable` | B | warn | jobs unreachable under every profile of the set are reported (`glci matrix`) |
| `cfg.version` | B | info | no target GitLab version was given, so the newest known one is used |
| `comp.layout` | B | block | the component sits at `templates/<name>.yml` or `templates/<name>/template.yml`, with no rival file |
| `comp.spec` | B | warn | the component has a `spec:` document and every input carries a description |
| `comp.version` | B | warn | the version referenced by the README and the fixtures exists as a git tag GitLab accepts |
| `comp.readme` | B | warn | `README.md` is present in the repository root, as the CI/CD catalog requires |
| `inc.local` | C | block | `include:local` files exist, globs match at least one file and every path stays inside the repository |
| `inc.limits` | C | block | the include tree holds at most `ci_max_includes` entries, counting a file every time it is included |
| `inc.form` | C | block | the include is complete: `file` for `project`, a version for `component`, an absolute URL for `remote` |
| `sec.store` | C | block | `secrets.enc` opens and its format version is supported |
| `inc.remote` | C | block | the `include:remote` URL answers and its TLS is valid |
| `inc.project` | C | block | the API answers, the token is valid and carries `read_api`, and the project, ref and file exist |
| `inc.template` | C | block | the `include:template` file exists among GitLab's templates at the target version |
| `inc.component` | C | block | the component resolves and the requested version exists |
| `inc.inputs` | C | block | required inputs are passed, their types match, their values pass `options` and `regex`, and none is undeclared |
| `inc.strategy` | C | warn | includes fetched with a strategy other than `direct` are listed |
| `inc.skipped` | C | warn | an include has the `skip` strategy, so the pipeline is incomplete |
| `inc.cache` | C | info | a cached copy exists for an include that cannot be reached |
| `inc.pinned` | C | warn | the pinned copy still matches its source when the source is reachable |
| `sec.egress` | C | block | no secret is sent to a host outside `allow_secret_hosts` of `local.yml` |
| `reg.auth` | C | warn | the image registry is reachable with the available credentials |
| `reg.ratelimit` | C | info | the anonymous Docker Hub rate limit is close to exhaustion |
| `sec.perms` | D | warn | the secret store is readable by its owner only |
| `sec.missing` | D | block | every declared secret is present in the store |
| `sec.weak` | D | warn | no secret is shorter than 8 characters or outside the base64 alphabet, which would make masking unreliable |
| `sec.leak` | D | block | `config.yml` holds nothing that looks like a secret |
| `var.undefined` | D | warn | variables used by the configuration but defined nowhere are reported |
| `var.empty` | D | info | variables that are defined but empty are reported |
| `var.file` | D | info | `type: file` variables and the container paths they are written to are listed |
| `var.shadow` | D | warn | a user variable overrides a predefined `CI_*` one |
| `var.protected` | D | info | a variable is marked protected while the ref of the profile is not |
| `var.expand` | D | block | the variables of every included job expand with no circular reference |
| `img.present` | E | block | job images are present locally or can be pulled (1) |
| `img.platform` | E | warn | the architecture of an image matches the host (1) |
| `svc.images` | E | block | service images are available (1) |
| `svc.ready` | E | warn | a service image declares `ExposedPorts`, without which readiness is waited for blindly (1) |
| `svc.ports` | E | warn | two services of one job do not share a network alias |
| `job.tags` | E | info | jobs with `tags` are listed: tags are ignored locally |
| `job.manual` | E | info | jobs with `when: manual` are listed: they need `--manual` |
| `job.excluded` | E | info | jobs excluded by `rules` in this profile are listed with the rule that decided |
| `job.needs.excluded` | E | block | no job needs a job excluded by `rules` in this profile without `optional: true` |
| `pipe.empty` | E | block | a pipeline is created: `workflow:rules` let it through and at least one job is left |
| `job.trigger` | E | warn | `trigger:` child pipelines are resolved but never run |
| `job.unsupported` | E | warn | keys that glci accepts without effect are used |
| `art.paths` | E | warn | artifact paths stay inside the working directory |
| `art.size` | E | warn | the estimated artifact archive of each job stays under `max_artifacts_size` |
| `cache.writable` | E | block | `.glci/cache` is writable |
| `res.concurrency` | E | info | jobs serialized by `resource_group` are listed |

(1) Needs a build with container runtime support; otherwise skipped as `not_implemented`.
(2) Not implemented in this release: skipped as `not_implemented`.

## Compatibility and versioning

Versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html): release `vX.Y.Z`
is version `X.Y.Z`. The first release is `1.0.0`. A pre-release such as `1.1.0-rc.1` makes no
compatibility promise. Every release is described in [CHANGELOG.md](CHANGELOG.md).

The public API is what other tools build on:

- command names and their positional arguments;
- flags: names, types, accepted values and defaults, and the `glci --version` line;
- exit codes, their meaning, their order of precedence and the codes each command can return;
- check IDs with their group and severity, the check statuses and the `Skip` reasons;
- the `glci.v1` event stream: events, fields, the values of enumerated fields, their order and
  the stream guarantees; the structure of the JUnit report;
- the forms of `glci dump` and the formats of `glci graph`;
- the keys of `.glci/config.yml` and `.glci/local.yml` with their defaults, the fixture format,
  the baseline format and the format of `.glci/secrets.enc`;
- the environment variables listed above, as `glci` reads them;
- the release archives and checksum file names, the image name and its tags, the platforms.

Not part of the API: output meant for people (`plain`, `pretty`, the terminal view, `--explain`,
`--help`), the free-text fields of events (`detail`, `message`, `hint`, the labels of `fixes`),
error texts, the content of DOT and Mermaid output, anything under `.glci/` beyond the files
named above (caches and work directories may be reset by a new version), timings, memory use,
binary size and the Go packages of the module.

The agent skill in `skills/glci` and the Claude Code plugin that ships it are documentation,
like the README: any release may change their text. The skill name `glci`, its path
`skills/glci` and the plugin ID `glci@glci` are part of the delivery, as the archive names are,
and only a major release changes them.

The verdict on a particular configuration is not part of the API. A check status, the jobs
of a pipeline, `glci dump --form merged` and the exit code for a given configuration may change
in any release that fixes a defect. `glci` follows GitLab: a configuration that `glci` accepts
and GitLab rejects is a bug in `glci`, and fixing it is a patch even when the result gets
stricter.

A major release is needed to:

- remove or rename a command, flag, flag value, check ID, event, event field, value of an
  enumerated field or configuration key, or to change its type, meaning or default;
- change the severity or the group of an existing check, in either direction: a lower severity
  would let a failing check pass someone's `--fail-on` threshold;
- add an exit code beyond 0-6, change the meaning or the precedence of a code, or let a command
  return a code it could not return before (except a code that replaces "not implemented"
  together with the implementation);
- change the event stream incompatibly, which also changes its `schema` value (`glci.v2`);
- stop reading a baseline or a secret store written by an earlier release of the same major
  version;
- drop a platform, rename the image or the archives, or drop a supported GitLab version.

A minor release may:

- add a command, flag, flag value, configuration key, event, event field or a value of an
  enumerated field; consumers of the event stream must skip a value they do not know, as they
  skip an unknown event. Exit codes, severities and check statuses are closed sets: only a
  major release extends them;
- add a check with any severity, or implement a check, flag or value that was "not
  implemented"; the set of checks is therefore the same throughout an `X.Y` line;
- add a baseline field; a baseline written without it is not compared on it;
- make a rule of `glci`'s own, one that does not come from GitLab, find more;
- support a new GitLab version or a new platform;
- deprecate something. A deprecated feature keeps working until the next major release.

A patch release fixes defects without changing the API, even when the result for some
configuration gets stricter. A defect is a difference from GitLab, confirmed against a GitLab
instance or its source, or a difference from the behaviour documented here. A patch release also
carries security fixes, wording, performance and documentation.

In CI, pin `X.Y` (for example `ghcr.io/kirg0/glci:1.0`) to get fixes only. Pinning `X` also
brings new checks, which may fail a pipeline that passed before.
