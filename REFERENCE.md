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
- [Event stream](#event-stream)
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
| `glci graph` | the job DAG as DOT, Mermaid or plain text | 0, 2, 3 |
| `glci tree` | the stages and jobs of a profile, without running them | 0, 2, 3, 4 |
| `glci matrix [profile...]` | a table of jobs across profiles | 0, 2, 3, 4 |
| `glci diff A B` | the differences between two profiles, or against a baseline | 0, 2, 3 |
| `glci vars` | the pipeline variables, whether each is defined and where it comes from | 0, 2, 3 |
| `glci baseline write` | record the composition baseline | 0, 2, 3 |
| `glci baseline check` | compare the composition against a baseline | 0, 2, 3, 6 |
| `glci profiles` | the same list as `glci profiles list`; in a terminal, on the Profiles screen | 0, 3, 5 |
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
| `glci agent start` | start the password agent, which keeps the key of the secret store between commands | 0, 3 |
| `glci agent status` | whether the agent runs, how many keys it holds and until when; 3 when it does not run | 0, 3 |
| `glci agent stop` | wipe the keys and end the agent | 0, 3 |
| `glci init` | set up `.glci/` interactively; in a terminal, on the Init screen | 0, 3, 5 |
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
  are not listed. The `variables:` of the matching `workflow:rules` entry are, so the list depends
  on the profile. A variable that the profile removes is listed as `<not defined>`.
- `glci clean` never removes `config.yml`, `local.yml`, `secrets.enc` and `secrets.serial`.
  `--all` also removes the cached includes under `.glci/includes/`, except the pinned copies
  in `.glci/includes/manual/`. On Linux it cannot remove a job directory that a killed `run`
  left with files owned by root; it names the directory and exits with 3.
- `glci run` starts no job if the configuration does not resolve, the secret store fails, or
  a check fails at the `--fail-on` level. Code 1 means a job failed without `allow_failure`;
  a manual job that was not started, a blocked job and a skipped job are not failures.
- `glci init` opens the Init screen only when it can ask: stdin is a terminal too and there is
  no `--non-interactive`. Otherwise it prints `plain`. It writes nothing before the last answer,
  so canceling at a question leaves no files. After the screen closes, its lines are printed to
  stdout and stderr as `plain` prints them.
- Ctrl-C, SIGTERM and `q` cancel any command with code 3. While you type an answer, `q` is a
  letter: use Ctrl-C. A second Ctrl-C exits at once, without cleaning up.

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
| `glci secrets` and its subcommands | `-C`, `--non-interactive`, `--no-color`, `--output`, `--json` |
| `glci agent` and its subcommands | `--non-interactive`, `--no-color`, `--output` |
| `glci profiles`, `glci profiles list`, `glci profiles suggest` | all except `-p`, `--source`, `--ref`, `--base-ref`, `--changed` |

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
| `--ref` | branch or tag: `refs/tags/NAME` is a tag, `refs/heads/NAME` and a bare name a branch. A tag together with the source `merge_request_event` or `external_pull_request_event` is refused with code 3: GitLab creates no such pipeline |
| `--var` | variable as `KEY=VAL`, split at the first `=`, repeatable |
| `--var-file` | file of variables, repeatable, the last one wins; `.yml` and `.yaml` are YAML, anything else dotenv |
| `--host-env` | let the whole environment of the host act as a variable source |
| `--strict-vars` | expanding an undefined variable is an error instead of an empty string |
| `--ignore-var` | pattern of variable names never reported as undefined, repeatable |
| `--base-ref` | base of the comparison for `rules:changes` and of `CI_MERGE_REQUEST_DIFF_BASE_SHA`; must name a commit of a full clone. In a merge request, a branch given here is `CI_MERGE_REQUEST_TARGET_BRANCH_NAME`; with a tag, a SHA or `HEAD~1` that name is `CI_DEFAULT_BRANCH`. A name git does not know (`--no-git`, an incomplete clone) is taken as written |
| `--changed` | treat this path as changed for `rules:changes` instead of asking git, repeatable |

### Resolution

| Flag | Meaning |
|---|---|
| `--offline` | no network: includes come from the cache whatever their age; together with `--refresh-includes` is code 3 |
| `--refresh-includes` | fetch includes again past the cache and overwrite it |
| `--allow-unknown-keys` | an unknown key of the pipeline configuration warns instead of failing |
| `--explain` | print the resolution trace: where every key came from. `matrix`, `diff` and `baseline` print the trace of every profile, and profiles with the same trace share one copy |
| `--gitlab-version` | target GitLab version; overrides `gitlab.version` |

### Running jobs

| Flag | Read by | Meaning |
|---|---|---|
| `--stage` | `run` | run this stage only |
| `--no-needs` | `run` | ignore `needs` when selecting jobs |
| `--manual` | `run` | treat this manual job as started, repeatable. On the Run screen, `R` also starts the selected manual job |
| `--no-delay` | `run` | do not wait out `start_in` of `when: delayed` |
| `--concurrency` | `run` | maximum number of jobs at once; default `runtime.concurrency`, then the number of CPUs |
| `--workspace` | `run` | `isolated` (default): each job gets its own copy of the working tree; `shared`: jobs work in the checkout itself |
| `--workspace-source` | `run` | what an isolated workspace gets: `worktree` (default, uncommitted changes included) or `head` |
| `--docker-host` | `check`, `run` | endpoint of the container runtime, used as given |
| `--pull` | `check`, `run` | image pull policy: `always`, `missing` (default) or `never`; `image:pull_policy` of a job wins over it, and it wins over `runtime.pull` |
| `--privileged` | `run` | run services privileged, which docker-in-docker needs |
| `--keep-containers` | `run` | keep the containers of a job after it ends |
| `--password-command` | `run` | command that prints the master password of the secret store; wins over `password_command` in `.glci/local.yml`. With `GITLAB_CI=true` it is code 3 |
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
| `--recheck` | `check` and `run`: ask the network again instead of using the answers kept in `state.json`; the include cache is not touched |
| `--check-baseline` | `check` only: compare the pipeline composition against this baseline; a difference is code 6 |

### Output

| Flag | Meaning |
|---|---|
| `--output` | `tui`, `pretty`, `plain`, `json` (the [`glci.v1` event stream](#event-stream) on stdout) or `json-brief` (the same stream cut down to the verdict and what went wrong, see below). By default a command with a full-screen view uses `tui` in a terminal; everything else prints `plain` |
| `--tree-view` | `stages` (stage columns) or `graph`; by default columns, stacked below 100 terminal columns |
| `--json` | write the full `glci.v1` event stream to this file as well, whatever `--output` says; relative to the current directory, not to `-C` |
| `--junit` | write a JUnit XML report, one test case per check; only commands that run checks accept it |
| `--no-color` | no colour. `NO_COLOR` does the same; an explicit `--no-color=false` wins over it |

`--output json-brief` is for AI agents and scripts that read the result into a small context. Every line it prints is a line of the `--output json` stream, in the same order. It leaves out the events that list the pipeline and the progress of the run, passed and skipped checks, and `job_finished` of jobs that succeeded or never ran; the [events table](#events) has the full list. `run_started` still comes first and `pipeline_finished` last. Skipped checks that had something to check are listed in `checks_finished.unverified`. Under `glci run` the output of jobs is not printed to stderr; it stays in the job log files, and `job_finished.log` names the file. Add `--json PATH` to get the full stream in a file from the same run.

### Command flags

| Flag | Command | Meaning |
|---|---|---|
| `--all` | `glci clean` | also remove the cached includes, except `.glci/includes/manual/` |
| `--format` | `glci graph` | `dot`, `mermaid` or `ascii`; required |
| `--format` | `glci secrets export` | `dotenv` or `json` |
| `--form` | `glci dump` | `typed` (default) or `merged` |
| `--to` | `glci baseline write` | path to write the baseline to, relative to `-C` |
| `--from` | `glci baseline check` | path to read the baseline from, relative to `-C` |
| `--baseline` | `glci diff` | compare against this baseline file or git revision instead of two profiles |
| `--from-file` | `glci secrets set` | read the value from this file instead of the terminal |
| `--kdf-memory` | `glci secrets passwd` | lower the memory cost of Argon2id, in MiB, for small machines |
| `--ttl` | `glci agent start` | how long the agent lives, from `1m` to `24h`; default `8h` |
| `--foreground` | `glci agent start` | stay in this process instead of the background, for a service manager |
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
| `--output json` with `glci init` | `plain` |
| `--output json` with `glci includes why`, `glci includes pin` and `glci includes refresh` | `--json PATH` |
| `--junit` with a command that runs no checks | `glci check` |

## Environment variables

| Variable | Meaning |
|---|---|
| `GLCI_MASTER_PASSWORD` | master password of the secret store. It is visible in the environment of the process: use it in CI and containers, not on a shared machine |
| `GLCI_CACHE_DIR` | directory for the cache of checks and includes outside the working tree, for example under GitLab's `cache:` |
| `NO_COLOR` | no colour, as `--no-color` |
| `GITLAB_CI` | when `true`, glci takes the predefined `CI_*` variables of the surrounding pipeline from the environment, and ignores `password_command` and the password agent |
| `DOCKER_HOST` | endpoint of the container runtime, as for the Docker CLI |

## Variable precedence

From the highest to the lowest:

1. `--var`
2. `--var-file`, the last file wins
3. variables of the profile, or of the fixture
4. secrets from `.glci/secrets.enc` declared in `.glci/config.yml`. `rules`, `include` and `glci vars` see that
   the secret is defined, but not its value ([README.md](README.md#known-differences)); jobs get the value
5. `variables.<name>.default` of `.glci/config.yml`
6. `reports:dotenv` of the jobs a job depends on
7. `variables:` of the matching `rules:` entry
8. `variables:` of the job and of its `parallel:matrix` instance
9. global `variables:`, and `variables:` of the matching `workflow:rules` entry
10. the environment of the host, only with `--host-env`
11. predefined `CI_*` variables

Values on levels 1 to 5 expand references to other variables, as values of `variables:` do.
The environment of the host and predefined variables are taken as they are.

On a ref that is not protected, a variable or secret marked `protected: true` in
`.glci/config.yml` does not exist. `rules`, `workflow:rules`, `include`, references to it,
the jobs of `glci run` and child pipelines see neither its value nor a mask, and the next level
that defines the name wins. This covers levels 4 and 5 and a secret typed into the form of
`check` or `run`. `--var`, `--var-file` and the variables of the profile stay, because you state
them yourself. The mark is read per section: a name in both `variables:` and `secrets:` is judged
separately in each. Whether the ref is protected comes from `protected` of the profile, or from
the environment under `GITLAB_CI=true`; setting `CI_COMMIT_REF_PROTECTED` with `--var` or in the
variables of a profile does not change it. A secret that `gitlab.token_secret`,
`includes[].token_secret` or `@secret:` names is still sent, and a hidden secret value stays
masked in job logs.

A job can name a variable in `secrets:`. glci talks to no vault: `glci run` takes the value the
name has on levels 1 to 5 (a secret only if `.glci/config.yml` declares it) and passes it to the
job as the runner would, masked and with references not expanded. It is a file unless
`secrets:<name>:file` is `false`, whatever `type` `.glci/config.yml` states. A value that comes
from YAML or a dotenv report is left as it is.

Under `GITLAB_CI=true` the predefined variables that GitLab sets come from the environment of
the job glci runs in. A `CI_*` name that glci does not know as predefined stays undefined in
this mode as well. `CI_DISPOSABLE_ENVIRONMENT` and `CI_SHARED_ENVIRONMENT` do not come from there
either: they describe the container of the job, and glci creates that one itself.

Five names that the runner sets after the job variables (`CI_DISPOSABLE_ENVIRONMENT`,
`CI_RUNNER_VERSION`, `CI_RUNNER_REVISION`, `CI_RUNNER_EXECUTABLE_ARCH`,
`RUNNER_TEMP_PROJECT_DIR`) cannot be overridden in the environment of a job. `rules`,
`environment:name` and `resource_group` still see your value. `var.shadow` warns about a
definition of these names, and about a variable that overrides another predefined name.

A job and its services also get every feature flag (`FF_*`) of GitLab Runner 18.11, as `true` or
`false`. A variable from any level above sets the flag if its value is a boolean such as `1` or
`false`. With an empty value, or one that is no boolean, the flag keeps its default and the job
gets a warning. `rules` do not see the defaults of the flags: a flag is defined there only if a
variable of yours sets it, with the value you gave it.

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
| `gitlab.limits.ci_needs_size_limit` | integer | maximum number of `needs` of a job, default 50; `0` allows none |
| `gitlab.limits.ci_max_total_yaml_size_bytes` | integer | maximum total size of all included files |
| `gitlab.limits.max_yaml_size_bytes` | integer | maximum size of one YAML document in bytes, default 2097152 |
| `gitlab.limits.max_yaml_depth` | integer | maximum nesting depth of one YAML document, default 100 |
| `gitlab.limits.dotenv_variables` | integer | maximum number of variables in `reports:dotenv`, default 20; `0` allows none |
| `gitlab.limits.dotenv_size` | integer | maximum size of `reports:dotenv` in bytes, default 5120; `0` allows none |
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
`glci includes pin` and the input form of `glci check` write these rules for you. They do not
write `allow_secret_hosts`. For a host that is not listed, the form can allow the secret to go
there until `glci` exits. The form can also move a value written in `headers` to the secret store
and leave `@secret:NAME` in its place.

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
| `variables.<name>.default` | the value, on level 5 of the precedence. The input form of `glci check` does not write it |
| `variables.<name>.protected` | the variable is protected in GitLab: on a ref that is not protected its `default` is not used (see [variable precedence](#variable-precedence)), and `var.protected` reports it |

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
| `secrets[].name` | variable name of the secret; required and unique. A name that looks like a token is refused, and the message does not repeat it |
| `secrets[].description` | free text |
| `secrets[].type` | empty for a value, `file` for a file variable. A job that names the secret in `secrets:` decides by its own `file` |
| `secrets[].masked` | mask the value in job logs |
| `secrets[].protected` | the secret is protected in GitLab, as `variables.<name>.protected`. On a ref that is not protected `sec.missing` does not ask for it, unless `gitlab` or `includes` sends it |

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
| `profiles.<name>.tag` | the ref is a tag: `CI_COMMIT_TAG` is set and `CI_COMMIT_BRANCH` is not. Refused with `merge_request_event` and `external_pull_request_event` |
| `profiles.<name>.protected` | the ref is protected, so values marked `protected` are used. For a merge request it means that both branches are protected and the project setting that gives merge request pipelines protected variables is on. Otherwise leave it `false` and set `CI_MERGE_REQUEST_SOURCE_BRANCH_PROTECTED` or `CI_MERGE_REQUEST_TARGET_BRANCH_PROTECTED` in `variables` |
| `profiles.<name>.base_ref` | the same as `--base-ref` |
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
| `checks.network_ttl` | how long a fetched include and a successful answer of a network check stay fresh in the cache, default `15m`; `0s` asks the network on every run |
| `checks.fail_on` | default for `--fail-on`: `block` or `warn` |

## .glci/local.yml

Settings of one machine. Keep it out of git: a `local.yml` that git tracks is not read at all
and stops every command with code 3, because a file that arrives with a commit cannot grant
trust to the machine. Under `--no-git`, or when git cannot answer, glci cannot tell, so it
reads the file but ignores `password_command`, `allow_secret_hosts` and `allow_local_network`
with a warning.

```yaml
default_branch: main
project_id: 42
password_command: pass show glci/project
allow_secret_hosts:
  GITLAB_TOKEN: [gitlab.example.com]
  CORP_TOKEN: [gitlab.corp, raw.corp.local]
allow_local_network: true
```

| Key | Meaning |
|---|---|
| `default_branch` | `CI_DEFAULT_BRANCH` when git has no `refs/remotes/origin/HEAD` |
| `project_id` | `CI_PROJECT_ID`, a positive integer. Without it glci derives a stable made-up number from the project path |
| `password_command` | command that prints the master password, run by `glci run` only. It runs in the shell of the system; a non-zero exit or an empty output is an error. Ignored with a warning when `GITLAB_CI=true` |
| `allow_secret_hosts` | for each secret, the hosts it may be sent to. Exact host names, no wildcards |
| `allow_local_network` | let `include:remote` reach loopback and private addresses |

The master password comes from `--password-command` or `password_command` (for `run` only), then
`GLCI_MASTER_PASSWORD`, then the password agent, then the terminal. `glci run` takes it once: under the Run screen before the
screen opens, and the repeats with `r` and `R` use the same password. When `.glci/secrets.enc` exists
and none of these gives a password or a key, `glci run` starts no job and exits with code 5.

`glci agent start` starts a background process that keeps the key after you type the password once,
so `check`, `run` and `secrets` do not ask again. It keeps the key of the store, not the password,
and only for the directory where you typed it. A password from `GLCI_MASTER_PASSWORD` or from a
password command is not passed to it. It ends after 8 hours (`--ttl`) and forgets the keys when the
machine sleeps for a minute or more. Any program that runs as you can ask it for a key. With
`GITLAB_CI=true` it is not used. On Windows, stop it before you replace `glci.exe`.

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
| `cfg.rules` | B | block | every `rules:if` expression parses and its `when` is allowed there; `rules:if` tokens and `rules:exists` and `rules:changes` paths stay within GitLab's limits |
| `cfg.spec` | B | block | the `spec:` header and the `spec:inputs` declarations are valid: type, default, options, regex and rules, in GitLab's wording |
| `cfg.inputrefs` | B | warn | an input rule reads an undeclared input or one declared below it, or the rules of inputs form a cycle; GitLab accepts such a configuration |
| `cfg.interp` | B | block | every `$[[ inputs.NAME ]]` names a declared input and every function is known |
| `cfg.limits` | B | warn | the expansion of `parallel:matrix` and `needs` stays within glci's protective ceiling |
| `cfg.deprecated` | B | info | `only`/`except` and other deprecated keywords are reported |
| `cfg.duplicatepipelines` | B | warn | without `workflow:rules`, no job's last rule is a lone `when` other than `never` (GitLab's duplicate pipelines warning) |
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
| `var.file` | D | info | variables that become files, by `type: file` or `secrets:` of a job, and their container paths are listed |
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
| `pipe.rules` | E | block | the rules of the profile evaluate without a failure: a `compare_to` that names no commit, or an `if` or `only`/`except: variables` that raises, would make GitLab create no pipeline |
| `job.trigger` | E | warn | `trigger:` child pipelines are resolved but never run |
| `job.unsupported` | E | warn | keys that glci accepts without effect are used |
| `art.paths` | E | warn | artifact paths stay inside the working directory |
| `art.size` | E | warn | the estimated artifact archive of each job stays under `max_artifacts_size` |
| `cache.writable` | E | block | `.glci/cache` is writable |
| `res.concurrency` | E | info | jobs serialized by `resource_group` are listed |

(1) Needs a build with container runtime support; otherwise skipped as `not_implemented`.
(2) Not implemented in this release: skipped as `not_implemented`.

## Event stream

`--output json` prints the `glci.v1` event stream, and `--json PATH` writes it to a file
whatever `--output` says. The stream is NDJSON: one JSON object per line. It goes to stdout,
except for `glci dump`, `glci graph` and `glci profiles suggest`: they print a document on
stdout and the stream on stderr. `glci includes why`, `glci includes pin`, `glci includes refresh`
and `glci secrets export` write the stream only to the `--json` file, and `glci init` does not
write it. `--output json-brief` prints some of the lines of the stream; the last column of the
[events table](#events) says which.

Every line wraps the data of one event:

```json
{"schema":"glci.v1","event":"check_result","ts":"2026-07-27T10:00:00Z","data":{"id":"cfg.yaml","group":"B","severity":"block","status":"pass","reason":"","detail":"","duration_ms":0,"fixes":[]}}
```

| Key | Value |
|---|---|
| `schema` | `glci.v1`, on every line |
| `event` | the name of the event |
| `ts` | when the event was written: RFC 3339, UTC, whole seconds |
| `data` | an object with the fields of the event |

### Stream guarantees

- A run writes one stream. `run_started` is its first line and `pipeline_finished` its last.
- `--json PATH` overwrites the file. Two runs that append to one file leave two streams in it,
  and a reader may reject such a file. To collect several runs in one report, run once with
  `--fixtures`.
- One session of a full-screen view can run the command again: `c` on the Checks screen or the
  input form in `glci check`, `r` or `R` on the Run screen in `glci run`. `--json PATH` then holds
  one stream per run, one after another, `--junit` holds the last run, and the exit code is that of
  the last run.
- A reader must skip an event, a field or a value of an enumerated field it does not know:
  minor releases add them. A change that breaks a reader of `glci.v1` comes only with a new `schema`
  value, in a major release.
- The verdict of the run is `status` and `exit_code` of `pipeline_finished`. An `error` event
  does not mean the run failed: warnings and notes come as `error` too.
- A command that runs checks gives one `check_result` for every check of its groups, in plan
  order: group A to E, and within a group a check after the checks it depends on. The line is
  written as soon as that check and all the checks before it are done. `check_started` names the
  check the stream is waiting for; its `ts` is not the moment the check started. A check that
  is not implemented comes as `skip` with `not_implemented`, a check turned off by
  `--skip-checks` or `checks.skip` as `skip` with `user_skipped`. The counts in
  `checks_finished` therefore compare across the releases of one `X.Y` line. `--output
  json-brief` leaves out passed and skipped checks, so there only the counts compare.
- Under `--fixtures` the events of each fixture follow its `fixture_started` and carry its path
  in `fixture`. Diagnostics of the whole run, such as errors in `.glci/config.yml`, come once,
  before the first `fixture_started`, without `fixture`. One `pipeline_finished` ends the run
  with the worst exit code of the fixtures.
- In `glci matrix` and `glci diff` the events of each profile follow its `profile_started` and
  carry `profile`. `glci matrix` ends with a section for the whole set of profiles
  (`cfg.unreachable`), whose check events have no `profile`.
- In `glci run` every attempt of a job gives `job_started`, the `job_log` lines of its output
  and `job_finished`. Attempts of different jobs interleave. A retry is a new attempt with the
  same `name`. A trigger job is not run: it gives one `job_finished` with `resolved_not_run`
  and no `job_started`. A job of `jobs_selected` without `job_finished` did not run.
- A cancelled run (Ctrl-C, SIGTERM, `q`) ends with an `error` whose `code` is empty and whose
  message is `canceled`, then `pipeline_finished` with `failed` and exit code 3. Checks that
  finished come as `check_result`, but `checks_finished` does not come. An interrupted job
  attempt ends with a `canceled` `job_finished`; jobs that had not started give no events. A
  cancelled run is not compared with a baseline: no `baseline_diff` comes.
- An internal error after `run_started` ends the stream with an `error` whose `code` is empty
  and whose message starts with `internal error:`, then `pipeline_finished` with `failed`, exit
  code 5 and empty `counters`. An internal error before `run_started` leaves the stream empty.

### Events

| Event | When | In `json-brief` |
|---|---|---|
| `run_started` | first, once per run | yes |
| `fixture_started` | under `--fixtures`, before the events of each fixture | no |
| `profile_started` | `glci matrix` and `glci diff`: before the events of each profile. `glci baseline write`, `glci baseline check` and `glci diff --baseline` with two or more profiles and no fixtures: before each profile | no |
| `checks_planned` | commands that run checks (`check`, `tree`, `run`, `matrix`): before the first `check_started` or `check_result` of a section | no |
| `check_started` | commands that run checks: before the `check_result` of the same check, once all the checks before it have theirs (a cancelled run passes over the interrupted ones). A check skipped without running has none | no |
| `check_result` | one per check, in plan order | only with `status` `fail`, `warn` or `needs_input` |
| `checks_finished` | after the last `check_result` of a section | yes |
| `pipeline_resolved` | `list`, `show`, `graph`, `tree`, `check`, `run`, `matrix`, `diff`, `baseline write` and `baseline check`, once the pipeline of a profile is resolved; not when resolving stops with an error | no |
| `hidden_job_listed` | `list`, `tree`, `check` and `run` with `--as-template`: after `pipeline_resolved`, one per hidden job, by name | no |
| `job_shown` | `glci show`: after `pipeline_resolved`, one per instance of the job | yes |
| `variable_listed` | `glci vars`: one per variable, by name | yes |
| `profile_listed` | `glci profiles` and `glci profiles list`: one per profile, in the order of the set | yes |
| `profile_suggested` | `glci profiles suggest`: one per suggested profile, in the order of choice | yes |
| `branch_uncovered` | `glci profiles suggest`: after `profile_suggested`, one per branch that no suggested profile covers | yes |
| `profile_diff` | `glci diff A B`: once, after the events of both profiles, when both resolved | yes |
| `baseline_diff` | `glci check --check-baseline`, `glci baseline check` and `glci diff --baseline`: one per baseline entry that differs or is on one side only | yes |
| `path_removed` | `glci clean`: one per removed path | yes |
| `secret_listed` | `glci secrets list`: one per secret in the store, by name | yes |
| `include_listed` | `glci includes list`, `glci includes test` and `glci includes refresh`: one per row of the table, in load order | yes |
| `jobs_selected` | `glci run`: once, after `checks_finished` and before the first job; not when a check stops the run, `workflow:rules` create no pipeline or the selection fails | no |
| `job_started` | `glci run`: when an attempt of a job starts | no |
| `job_log` | `glci run`: one per line of job output | no |
| `job_finished` | `glci run`: the last event of an attempt | only with `status` `failed` or `canceled` |
| `error` | a diagnostic, blocking or not | yes |
| `pipeline_finished` | last, once per run | yes |

### Fields

A field marked "absent when ..." is left out of `data`, never written as `null`. "Text for
people" means the value may change in any release.

#### `run_started`

| Field | Type | Meaning |
|---|---|---|
| `version` | string | the version of `glci` |
| `command` | string | the command, with its subcommand, such as `check` or `baseline write` |
| `profile` | string | the profile of the run: the name of a profile from `profiles:`; `default` without `--source` and `--ref`; otherwise `src=<source>,ref=<ref>`, followed by `,tag` and `,prot` when they apply. Empty in `glci profiles`, `glci matrix`, `glci diff A B`, `glci clean`, `glci secrets` and `glci includes pin`, and in `glci diff --baseline` and `glci baseline` over several profiles without fixtures |
| `config_hash` | string | SHA-256 in hex of the configuration file that was read; empty when no single file was read, as with a glob or several files in `-f` |

#### `fixture_started`

| Field | Type | Meaning |
|---|---|---|
| `path` | string | the path of the fixture |
| `profile` | string | the profile of the fixture, in the form of `run_started.profile` |

#### `profile_started`

| Field | Type | Meaning |
|---|---|---|
| `profile` | string | the name of the profile |
| `resolve` | string | `run`: the configuration was read and merged for this profile; `fork`: that part was copied from the first profile |

#### `checks_planned`

| Field | Type | Meaning |
|---|---|---|
| `resources` | array of strings | what the planned checks will query, such as `git:context` or `image:alpine:3`, sorted; always an array |
| `fixture` | string | under `--fixtures`: the path of the fixture; absent otherwise |
| `profile` | string | `glci matrix`: the profile; absent in the section of the whole set and in other commands |

#### `check_started`

| Field | Type | Meaning |
|---|---|---|
| `id` | string | the check ID, see [Checks](#checks) |
| `group` | string | `A`, `B`, `C`, `D` or `E` |
| `fixture` | string | under `--fixtures`: the path of the fixture; absent otherwise |
| `profile` | string | `glci matrix`: the profile; absent in the section of the whole set and in other commands |

#### `check_result`

| Field | Type | Meaning |
|---|---|---|
| `id` | string | the check ID, see [Checks](#checks) |
| `group` | string | `A`, `B`, `C`, `D` or `E` |
| `severity` | string | `block`, `warn` or `info` |
| `status` | string | `pass`, `fail`, `warn`, `skip` or `needs_input` |
| `reason` | string | for `skip`: `depends_failed`, `not_applicable`, `offline`, `template_mode`, `not_implemented` or `user_skipped`; empty otherwise |
| `detail` | string | text for people |
| `long` | string | the details under `detail`, text for people, one or several lines; absent when empty |
| `duration_ms` | integer | how long the check ran, in milliseconds |
| `fixes` | array of objects | what would fix the check, the way `glci check` offers it in a terminal; always an array |
| `fixes[].kind` | string | `prompt_value` asks for a value, `prompt_secret` for a secret, `prompt_choice` offers a menu, `run_action` runs an action, `manual` is a step to take by hand |
| `fixes[].field` | string | the name of what the fix asks for, such as a variable; for `manual`, the place to change: `<file>:<line>:<column>` or a key of the configuration |
| `fixes[].label` | string | text for people |
| `fixes[].hint` | string | text for people |
| `fixes[].store` | string | where the answer goes: `config` (`.glci/config.yml`), `secrets` (`.glci/secrets.enc`), `local` (`.glci/local.yml`) or `session` (this run only) |
| `fixes[].choices` | array of objects | `prompt_choice` only: the options of the menu; absent when empty |
| `fixes[].choices[].value` | string | the value an option stands for |
| `fixes[].choices[].label` | string | text for people |
| `fixes[].choices[].hint` | string | text for people |
| `fixes[].choices[].fields` | array of objects | what the form asks for under this option |
| `fixes[].choices[].fields[].field` | string | the name of what is asked for |
| `fixes[].choices[].fields[].label` | string | text for people |
| `fixes[].choices[].fields[].hint` | string | text for people |
| `fixes[].choices[].fields[].required` | boolean | whether an answer is required |
| `fixture` | string | under `--fixtures`: the path of the fixture; absent otherwise |
| `profile` | string | `glci matrix`: the profile; absent in the section of the whole set and in other commands |

#### `checks_finished`

| Field | Type | Meaning |
|---|---|---|
| `pass` | integer | checks with `pass` |
| `fail` | integer | checks with `fail` |
| `warn` | integer | checks with `warn` |
| `skip` | integer | checks with `skip` |
| `needs_input` | integer | checks with `needs_input` |
| `unverified` | array of objects | skipped checks that had something to check: every `skip` except `not_applicable` and `template_mode`, in plan order; always an array |
| `unverified[].id` | string | the check ID |
| `unverified[].reason` | string | the reason of the `skip` |
| `fixture` | string | under `--fixtures`: the path of the fixture; absent otherwise |
| `profile` | string | `glci matrix`: the profile; absent in the section of the whole set and in other commands |

#### `pipeline_resolved`

| Field | Type | Meaning |
|---|---|---|
| `created` | boolean | whether `workflow:rules` creates the pipeline. With `false`, `stages` and `jobs` are empty and the exit code is 0 |
| `stages` | array of strings | the stages in effect, each once, `.pre` and `.post` included |
| `jobs` | array of objects | every job instance in the order of the configuration, with `parallel` expanded and excluded instances included |
| `jobs[].name` | string | the name of the instance, such as `build 1/2` |
| `jobs[].stage` | string | the stage |
| `jobs[].when` | string | the `when` in effect: `on_success`, `on_failure`, `always`, `manual`, `delayed` or `never`. An instance excluded by `only` or `except` keeps its `when`, so read `included` |
| `jobs[].included` | boolean | whether GitLab creates the job in this pipeline |
| `jobs[].bridge` | boolean | whether the job is a trigger job |
| `jobs[].needs` | array of strings | the jobs of this pipeline that the job needs, in the order written; needs on other projects and pipelines are left out; always an array |
| `jobs[].scheduling_type` | string | `stage`: the job waits for the jobs of the earlier stages; `dag`: it waits only for its `needs`, so a job with `needs: []` starts at once. A trigger job with `needs:pipeline` is `stage` |
| `jobs[].allow_failure` | boolean | the `allow_failure` in effect |
| `jobs[].allow_failure_exit_codes` | array of integers | `allow_failure:exit_codes`; absent when there are none |
| `jobs[].rule_decision` | object | what decided whether the job is created |
| `jobs[].rule_decision.kind` | string | `rules`, `only_except`, or `default` when the job has neither |
| `jobs[].rule_decision.matched` | boolean | whether a rule matched |
| `jobs[].rule_decision.index` | integer | the 0-based index of the rule that matched; `-1` when none matched, and always for `only_except` and `default` |
| `jobs[].downstream` | object | an included trigger job with `trigger:include` whose child pipeline was resolved; absent otherwise |
| `jobs[].downstream.summary` | string | `<target>: <summary>`, text for people |
| `jobs[].downstream.pipeline` | object | the child pipeline with `created`, `stages` and `jobs` as in this event, at most two levels deep; absent for `trigger:project`, an artifact, a deeper child and a child that did not resolve |
| `fixture` | string | under `--fixtures`: the path of the fixture; absent otherwise |
| `profile` | string | `glci matrix`, `glci diff`, and the baseline commands with two or more profiles and no fixtures: the profile; absent otherwise |

#### `hidden_job_listed`

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the name of the hidden job, with its leading `.` |
| `pos` | object | where the job is defined |
| `pos.file` | string | as in `error` |
| `pos.line` | integer | as in `error` |
| `pos.col` | integer | as in `error` |
| `fixture` | string | under `--fixtures`: the path of the section; absent otherwise |

#### `job_shown`

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the name of the instance |
| `job` | string | the name of the job in the configuration |
| `instance` | integer | the 1-based number of the `parallel` instance; `0` for a job without `parallel` |
| `total` | integer | the number of instances; `0` for a job without `parallel` |
| `stage` | string | as in `pipeline_resolved.jobs[]` |
| `included` | boolean | as in `pipeline_resolved.jobs[]` |
| `when` | string | as in `pipeline_resolved.jobs[]` |
| `allow_failure` | boolean | as in `pipeline_resolved.jobs[]` |
| `allow_failure_exit_codes` | array of integers | as in `pipeline_resolved.jobs[]` |
| `needs` | array of strings | as in `pipeline_resolved.jobs[]` |
| `start_in` | string | the delay of a `delayed` job, such as `30m0s`; absent otherwise |
| `interruptible` | boolean | the `interruptible` in effect; absent when the job does not set it |
| `error` | string | why the job is invalid, text for people; absent when it is valid |
| `config` | string | the job as YAML, the same text as its entry in `glci dump --form typed` |
| `origins` | array of objects | where each key of the job comes from, the same lines that `--explain` prints; always an array |
| `origins[].path` | string | the path of the key inside the job |
| `origins[].line` | integer | the 1-based line of the key in `config`; `0` when it is not found there |
| `origins[].kind` | string | `root`, `include:local`, `include:remote`, `include:template`, `include:project`, `extends`, `!reference`, `default`, `global`, `workflow:rules:variables`, `flag` or `env` |
| `origins[].where` | string | `file:line` the key comes from |
| `rule_decision` | object | as in `pipeline_resolved.jobs[]`, with the conditions and the values of their variables |
| `rule_decision.kind` | string | as in `pipeline_resolved.jobs[]` |
| `rule_decision.matched` | boolean | as in `pipeline_resolved.jobs[]` |
| `rule_decision.index` | integer | as in `pipeline_resolved.jobs[]` |
| `rule_decision.rules` | array of objects | `rules` only: one per rule, evaluated or not; absent otherwise |
| `rule_decision.rules[].index` | integer | the 0-based index of the rule |
| `rule_decision.rules[].evaluated` | boolean | whether the rule was evaluated; rules after the one that matched are not |
| `rule_decision.rules[].satisfied` | boolean | whether the rule matched |
| `rule_decision.rules[].condition` | string | the `if` expression |
| `rule_decision.rules[].clauses` | array of objects | one per clause of the rule; absent for a rule that was not evaluated |
| `rule_decision.rules[].clauses[].kind` | string | `if`, `changes` or `exists` |
| `rule_decision.rules[].clauses[].satisfied` | boolean | whether the clause holds |
| `rule_decision.rules[].clauses[].reason` | string | text for people; absent when empty |
| `rule_decision.rules[].clauses[].pattern` | string | `changes` and `exists`: the pattern that decided; absent when empty |
| `rule_decision.rules[].clauses[].path` | string | `changes` and `exists`: the file that decided; absent when empty |
| `rule_decision.rules[].variables` | array of objects | the variables and inputs the condition reads; absent when there are none |
| `rule_decision.rules[].variables[].name` | string | the name |
| `rule_decision.rules[].variables[].input` | boolean | whether it is an input of `spec:inputs` rather than a variable |
| `rule_decision.rules[].variables[].defined` | boolean | whether it is defined |
| `rule_decision.rules[].variables[].value` | string | the value; empty when it is undefined or masked |
| `rule_decision.rules[].variables[].masked` | boolean | whether the value is masked |
| `rule_decision.policy` | object | `only_except` only: the verdicts of `only` and `except`; absent otherwise |
| `rule_decision.policy.only` | array of objects | one per kind of `only` condition; always an array |
| `rule_decision.policy.only[].kind` | string | `refs`, `variables`, `changes` or `kubernetes` |
| `rule_decision.policy.only[].satisfied` | boolean | whether the condition holds |
| `rule_decision.policy.only[].match` | string | the entry that matched; absent when empty |
| `rule_decision.policy.only[].path` | string | `changes`: the file that matched; absent when empty |
| `rule_decision.policy.only[].reason` | string | text for people; absent when empty |
| `rule_decision.policy.only[].variables` | array of objects | as `rule_decision.rules[].variables` |
| `rule_decision.policy.except` | array of objects | the same for `except` |

#### `variable_listed`

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the name of the variable |
| `value` | string | the value as declared, references not expanded; empty when the variable is undefined or masked |
| `defined` | boolean | whether the variable is defined |
| `masked` | boolean | whether the value is masked |
| `level` | string | the level of [variable precedence](#variable-precedence) the value comes from: `--var`, `--var-file`, `profile`, `secret`, `config`, `dotenv`, `rules:variables`, `job`, `global`, `host environment` or `predefined` |
| `source` | string | where `glci` took the value from: `declared`, `constant`, `git`, `profile`, `flag`, `environment`, `local.yml`, `config`, `asked`, `default`, `derived`, `state`, `clock`, `job`, `synthetic`, `synthesized merge request`, `secrets.enc` or `dotenv report` |
| `origin` | string | where the value is declared, such as a file or `profile <name>`; text for people |
| `reason` | string | for a predefined variable: how the value was derived or why it is undefined. For a protected variable that no level defines: `protected, and the ref of the profile is not`. For a variable of the matching `workflow:rules` entry: `set by rule 2 of workflow:rules`, counted from 1. Text for people; absent when empty |

#### `profile_listed`

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the name of the profile |
| `source` | string | its `source` |
| `ref` | string | its `ref` |
| `unset` | integer | how many variables its `unset` removes |

#### `profile_suggested`

The fields that share a name with a key of `profiles.<name>` in `.glci/config.yml` hold the
value of that key.

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the name of the profile |
| `description` | string | text for people |
| `source` | string | the pipeline source |
| `ref` | string | the ref |
| `tag` | boolean | whether the ref is a tag |
| `protected` | boolean | whether the ref is protected |
| `base_ref` | string | the ref that `changes` is compared against |
| `changes` | array of strings | the changed files; `null` when not set, `[]` when set empty |
| `variables` | array of objects | the variables of the profile, in order |
| `variables[].name` | string | the name |
| `variables[].value` | string | the value |
| `unset` | array of strings | the variables the profile removes |
| `manual` | array of strings | the manual jobs treated as started |
| `covers` | array of objects | the branches of `rules` that the profile covers |
| `covers[].job` | string | the job the branch belongs to |
| `covers[].workflow` | boolean | whether the branch is in `workflow:rules` |
| `covers[].rule` | integer | the 1-based number of the rule; `0` for the branch where no rule matches |

#### `branch_uncovered`

| Field | Type | Meaning |
|---|---|---|
| `job` | string | as in `profile_suggested.covers[]` |
| `workflow` | boolean | as in `profile_suggested.covers[]` |
| `rule` | integer | as in `profile_suggested.covers[]` |

#### `profile_diff`

| Field | Type | Meaning |
|---|---|---|
| `a` | string | the first profile |
| `b` | string | the second profile |
| `rows` | array of objects | one per job instance that differs between the profiles; always an array |
| `rows[].name` | string | the name of the instance |
| `rows[].a` | object | the instance in the first profile |
| `rows[].a.present` | boolean | whether the profile has the instance. Without it, `created` still holds and the rest is zero |
| `rows[].a.created` | boolean | whether the profile creates the pipeline |
| `rows[].a.included` | boolean | as in `pipeline_resolved.jobs[]` |
| `rows[].a.when` | string | as in `pipeline_resolved.jobs[]` |
| `rows[].a.allow_failure` | boolean | as in `pipeline_resolved.jobs[]` |
| `rows[].a.rule_decision` | object | as in `pipeline_resolved.jobs[]`; absent when `present` is `false` |
| `rows[].b` | object | the same for the second profile |

#### `baseline_diff`

| Field | Type | Meaning |
|---|---|---|
| `baseline` | string | the baseline as it was given: a path, or a git revision for `glci diff --baseline` |
| `fixture` | string | under fixtures: the fixture of the entry; absent otherwise |
| `profile` | string | the profile of the entry |
| `pair` | string | `both`: the entry is in the run and in the baseline; `run_only`: in the run only; `baseline_only`: in the baseline only |
| `added` | array of objects | what the run has and the baseline does not; always an array |
| `added[].job` | string | the job; absent for `stages` |
| `added[].field` | string | `job`, `stages` or `needs` |
| `added[].value` | string | the stage, or the job that is needed; absent for `job` |
| `removed` | array of objects | what the baseline has and the run does not, with the fields of `added`; always an array |
| `changed` | array of objects | what differs; always an array |
| `changed[].job` | string | the job; absent for `stages` |
| `changed[].field` | string | `stages`, `stage`, `when`, `allow_failure`, `parallel`, `scheduling_type`, `needs.optional` or `needs.artifacts`. A baseline written without `scheduling_type` is not compared on it |
| `changed[].need` | string | `needs.optional` and `needs.artifacts`: the job that is needed; absent otherwise |
| `changed[].from` | string | the value in the baseline |
| `changed[].to` | string | the value in the run |

#### `path_removed`

| Field | Type | Meaning |
|---|---|---|
| `path` | string | the removed path: relative, with `/`, inside the repository; absolute under `GLCI_CACHE_DIR` |
| `kind` | string | `file` or `dir` |

#### `secret_listed`

The event never holds the value of the secret.

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the name of the secret |
| `type` | string | `env` or `file` |
| `updated_at` | string | when the secret was last written: RFC 3339, UTC |

#### `include_listed`

| Field | Type | Meaning |
|---|---|---|
| `depth` | integer | how deep the include is nested; `1` for an include of the root file. An include follows the one whose file holds it |
| `form` | string | `local`, `remote`, `project`, `template` or `component` |
| `address` | string | what is included, variables expanded and secrets masked |
| `strategy` | string | the strategy that loaded it, see `includes` in `.glci/config.yml`; empty for `local` |
| `rule` | integer | the 1-based number of the `includes` rule that matched; `0` when none did, and for `local` |
| `status` | string | `fetched`, `cache`, `stale`, `pinned`, `local_file`, `local`, `skipped` or `failed` |
| `detail` | string | for `failed` and `skipped`: the reason, text for people; empty otherwise |
| `cached_at` | string | when the cached copy was written: RFC 3339, UTC; absent when there is none |
| `pos` | object | where the include is written |
| `pos.file` | string | as in `error` |
| `pos.line` | integer | as in `error` |
| `pos.col` | integer | as in `error` |

#### `jobs_selected`

| Field | Type | Meaning |
|---|---|---|
| `jobs` | array of objects | the job instances of this run, in the order of `pipeline_resolved.jobs[]`; always an array |
| `jobs[].name` | string | the name of the instance |
| `jobs[].stage` | string | the stage |
| `jobs[].awaits_manual` | boolean | whether the job is manual and neither `--manual`, the profile nor the `R` key of the Run screen starts it, so it will not run. `false` does not promise that the job runs |

#### `job_started`

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the name of the instance |
| `instance` | integer | as in `job_shown` |
| `image` | string | the image, variables expanded and secrets masked; empty when the job could not be prepared |

#### `job_log`

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the name of the instance |
| `stream` | string | `output` |
| `text` | string | one line of output without the line break, masked |

#### `job_finished`

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the name of the instance |
| `status` | string | `success`, `failed`, `canceled`, or `resolved_not_run` for a trigger job, which is resolved and never run |
| `exit_code` | integer | the exit code of the job; `0` when there is none |
| `duration_ms` | integer | how long the attempt ran, in milliseconds |
| `log` | string | the log file of the job, relative to the project root, with `/`; attempts append to one file. Empty for `resolved_not_run` and when the file could not be opened |

#### `error`

| Field | Type | Meaning |
|---|---|---|
| `code` | string | the check ID of the diagnostic, see [Checks](#checks); empty for an internal error, a cancellation and the few notes that belong to no check |
| `message` | string | text for people |
| `severity` | string | `block`, `warn` or `info`: the weight of the finding for `--fail-on`, the severity `glci check` shows for it. A note may weigh less than its check. Absent when `code` is empty |
| `hint` | string | text for people; absent when there is none |
| `pos` | object | where the problem is; absent when the file is not known |
| `pos.file` | string | the file |
| `pos.line` | integer | the 1-based line; `0` together with `col` `0` means the file as a whole |
| `pos.col` | integer | the 1-based column |
| `fixture` | string | under `--fixtures`, for a diagnostic of a fixture: the path of the fixture; absent otherwise |
| `profile` | string | `glci matrix`, `glci diff`, and the baseline commands with two or more profiles and no fixtures: the profile; absent otherwise |

An `error` does not say whether it stopped resolving; the counters `errors` and `warnings` of
`pipeline_finished` do.

#### `pipeline_finished`

| Field | Type | Meaning |
|---|---|---|
| `status` | string | `success` or `failed` |
| `exit_code` | integer | the exit code of `glci` |
| `duration_ms` | integer | how long the run took, in milliseconds |
| `counters` | object | counts by name, see below; the names depend on the command |

| Counter | Meaning | Commands |
|---|---|---|
| `errors` | diagnostics that stopped resolving and give code 2, summed over fixtures and profiles. Commands that compare with a baseline also count each problem of the baseline file, and a failure to read or write it as one. `glci clean` counts paths it could not remove; `glci includes` also counts refused sources and a failure of the secret store. `glci secrets` counts `1` when the command fails | every command |
| `warnings` | diagnostics that did not stop resolving, whatever their `severity` | every command except `clean` and `secrets` |
| `jobs` | instances with `included: true` in `pipeline_resolved.jobs`: the jobs GitLab would create | `list`, `show`, `graph`, `tree`, `run`, `check`, without fixtures |
| `stages` | the length of `pipeline_resolved.stages` | `list`, `show`, `graph`, `tree`, `run`, `check`, without fixtures |
| `checks_failed` | checks that give code 4 at the `--fail-on` in effect; with `--fail-on warn` a `warn` counts as well | `check`, `tree`, `run`, `matrix` |
| `sections` | fixture sections | `check` and `tree` under `--fixtures`, once the set has started |
| `profiles` | profiles: the columns of `matrix` and `diff`, the profiles of the set, the profiles `suggest` chose | `matrix`, `diff A B`, `profiles list`, `profiles suggest` |
| `entries` | baseline entries in the run | `baseline write` once the baseline is written, `baseline check`, `diff --baseline` |
| `baseline_diffs` | `baseline_diff` events | `check --check-baseline`, `baseline check`, `diff --baseline` |
| `variables` | `variable_listed` events | `vars` |
| `removed` | `path_removed` events | `clean` |
| `branches_covered` | branches of `rules` that the suggested profiles cover | `profiles suggest` |
| `branches_total` | all branches of `rules` | `profiles suggest` |

A counter a command does not have is absent, not `0`. `jobs` and `stages` are `0` when
`created` is `false` or resolving stopped with an error. After an internal error `counters`
is `{}`.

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
`--help`), the free-text fields of events (`detail`, `long`, `message`, `hint`, the `reason` of
`variable_listed`, the labels of `fixes`), error texts, the content of what `glci graph` draws,
anything under `.glci/` beyond the files named above (caches and work directories may be reset
by a new version), timings, memory use, binary size and the Go packages of the module.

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
