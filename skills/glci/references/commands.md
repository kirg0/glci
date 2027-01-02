# glci commands and flags

The command line is `glci [command] [flags] [job...]`. A first word that names no command is
taken as a job name and goes to `glci run`, so `glci build` runs the job `build`. Put only a
command from the table below first. `glci --version` prints the version and runs nothing.

## Commands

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

What you may run on your own and what you may not:

- `glci run`: only when the user asked to run jobs (hard rule 1 in `SKILL.md`).
- `glci secrets`, `glci init` and `glci agent`: never (rule 2).
- `glci clean` and `glci includes pin`: only on request (rule 3).
- `glci baseline write`: to your own temporary path; a committed baseline only with consent (rule 4).
- Every other command only reads.

Notes:

- `glci lint` and `glci dump` stop before `workflow`, `parallel:matrix` and `rules`, so they do
  not depend on the profile. `glci dump --form merged` stops after `include`, `extends` and
  `!reference`; it is the form GitLab's `ci/lint` returns as `merged_yaml`.
- `glci dump` writes only the YAML document to stdout. Its events go to stderr.
- `glci tree` and `glci matrix` run only the schema checks plus `job.excluded`,
  `job.needs.excluded` and `pipe.empty`, and `glci matrix` adds `cfg.unreachable`. They touch
  neither the network nor the container runtime.
- `glci vars` prints each value as declared, without expanding the references inside it, and
  covers the pipeline level only: variables of jobs and of `rules` are not listed, those of the
  matching `workflow:rules` entry are.
- `glci run` starts no job if the configuration does not resolve, the secret store fails, or a
  check fails at the `--fail-on` level.
- Any command exits with 5 on an internal error.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | `glci run`: a job failed without `allow_failure` |
| 2 | the configuration does not resolve or does not validate |
| 3 | usage or environment error: bad flag, missing file, unreadable `.glci/config.yml`, no container runtime, cancelled |
| 4 | the configuration resolved, but checks failed at the `--fail-on` level |
| 5 | internal error, or a secret store that is broken or did not open; the result cannot be trusted |
| 6 | the pipeline composition differs from the baseline |

When several apply, the first of 5, 3, 2, 1, 4, 6, 0 wins.

## Flags

Every command lists every flag in `--help`, but not every command reads all of them. A flag
that a command does not read stops it with code 3 and `flag --NAME is not implemented in this
release`. Some commands also refuse flags that make no sense for them, with code 3 and
`flag --NAME does not apply to command "..."`:

| Command | Global flags it accepts |
|---|---|
| `glci clean` | `-C`, `--no-color`, `--output`, `--json` |
| `glci init` | `-C`, `-f`, `--non-interactive`, `--no-color`, `--output` |
| `glci secrets` and its subcommands | `-C`, `--non-interactive`, `--no-color`, `--output`, `--json` |
| `glci agent` and its subcommands | `--non-interactive`, `--no-color`, `--output` |
| `glci profiles`, `glci profiles list`, `glci profiles suggest` | all except `-p`, `--source`, `--ref`, `--base-ref`, `--changed` |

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

### Command flags

| Flag | Command | Meaning |
|---|---|---|
| `--format` | `glci graph` | `dot`, `mermaid` or `ascii`; required |
| `--form` | `glci dump` | `typed` (default) or `merged` |
| `--to` | `glci baseline write` | path to write the baseline to, relative to `-C` |
| `--from` | `glci baseline check` | path to read the baseline from, relative to `-C` |
| `--baseline` | `glci diff` | compare against this baseline file or git revision instead of two profiles |
| `--max` | `glci profiles suggest` | maximum number of profiles, the base one included; `0` is no limit |

### Flags that need the user's consent

- `--host-env`: never (rule 2).
- `--skip-checks`, `--allow-unknown-keys`, `--ignore-var`, and a `--fail-on` softer than the
  project's: only with consent, named in your report (rule 5).
- `--password-command`: never (rule 2).
- `--privileged`, `--workspace shared`, `--keep-containers`, `--pull always`: only on request,
  even when `glci run` is allowed (rule 6).

### Running jobs

These matter only when jobs run, and `glci run` itself needs the user's request (rule 1). The
"Read by" column names the commands that accept each flag.

| Flag | Read by | Meaning |
|---|---|---|
| `--stage` | `run` | run this stage only |
| `--no-needs` | `run` | ignore `needs` when selecting jobs |
| `--manual` | `run` | treat this manual job as started, repeatable. On the Run screen, `R` also starts the selected manual job |
| `--no-delay` | `run` | do not wait out `start_in` of `when: delayed` |
| `--concurrency` | `run` | maximum number of jobs at once; default `runtime.concurrency`, then the number of CPUs |
| `--workspace` | `run` | `isolated` (default): each job gets its own copy of the working tree; `shared`: jobs work in the checkout itself |
| `--workspace-source` | `run` | what an isolated workspace gets: `worktree` (default, uncommitted changes included) or `head` |
| `--pull` | `check`, `run` | image pull policy: `always`, `missing` (default) or `never`; `image:pull_policy` of a job wins over it, and it wins over `runtime.pull` |
| `--privileged` | `run` | run services privileged, which docker-in-docker needs |
| `--keep-containers` | `run` | keep the containers of a job after it ends |
| `--password-command` | `run` | command that prints the master password of the secret store; wins over `password_command` in `.glci/local.yml`. With `GITLAB_CI=true` it is code 3 |

`glci run`, `--pull` and `--privileged` need a build with container runtime support. The
release archives and the Homebrew and Scoop packages have it. The Docker image and
`go install` without `-tags docker` do not: there `glci run` exits with code 3, which says
nothing about the configuration.

## Not implemented in this release

These flags and values show in `--help`, but using them stops the command with code 3:

| Flag or value | Instead |
|---|---|
| `--runtime` | `--docker-host` or `DOCKER_HOST` name the runtime endpoint |
| `--output json` with `glci init` | `plain` |
| `--output json` with `glci includes why`, `glci includes pin` and `glci includes refresh` | `--json PATH` |
| `--junit` with a command that runs no checks | `glci check` |
