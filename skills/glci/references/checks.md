# glci checks

`glci check`, `glci tree`, `glci matrix` and `glci run` report one `check_result` per check. A
check that fails does so at its severity: `block` gives exit code 4, `warn` gives code 4 only
with `--fail-on warn`, and `info` never does. In the event, a failed check has `status` `fail`
whatever its severity. `warn` is a status of its own: the check found something to warn about
without failing, such as an unknown key under `--allow-unknown-keys`. It gives code 4 only under
`--fail-on warn`, and never for an `info` check. The same problem usually also comes as an
`error` line whose `code` is the check ID, with `pos` and `hint`.

A skipped check carries a reason:

- `not_applicable`, `template_mode`: there was nothing to check. Ignore.
- `depends_failed`: a check it depends on failed. Fix that one first.
- `offline`: it needed the network and did not get it. Not verified; say so.
- `not_implemented`: this build cannot run it, see (1) and (2) below. Not verified; say so.
- `user_skipped`: `--skip-checks` or `checks.skip` turned it off. Name it in your report.

`checks_finished.unverified` lists every skip except `not_applicable` and `template_mode`.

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

## What to do, by group

### A, environment

These are about the machine and the clone, not about the configuration. Do
not edit CI files to fix them. Tell the user what failed: no git or no commit (`env.git`,
`env.git.head`), a shallow clone (`env.git.shallow`), a container runtime that is not running
(`env.runtime*`). `env.git.remote` and `env.git.shallow` are expected in a fresh local
repository. `env.gitignore` asks for glci's local files to be ignored by git; the usual fix is
two lines in `.gitignore`, `.glci/*` and `!.glci/config.yml`. Propose it rather than adding it
on your own.

### B, configuration

This is where edits go. The matching `error` line has `pos` and `hint`; fix
the file there and run `glci lint` again. An unknown key (`cfg.schema`) is fixed in the YAML,
not with `--allow-unknown-keys`. `cfg.version` only says that no target GitLab version was
given; ask the user which version their instance runs before you set `--gitlab-version` or
`gitlab.version`. `comp.*` apply to templates and components checked with `--as-template`.

### C, includes and network

`inc.remote`, `inc.project`, `inc.template` and `inc.component` need
the network and, for private projects, a token that is the user's business. When they fail or
are skipped as `offline`, report the include as not verified; do not rewrite or remove the
`include`. `inc.inputs` means a required input is missing or wrong: pass it (recipe R3).
`inc.local` means a local include is missing, matches no file, or points outside the repository.
`sec.store` and `sec.egress` concern secrets: stop and report, and do not add the host to
`allow_secret_hosts` yourself.

### D, variables and secrets

`var.undefined` often names a variable defined in the GitLab
project settings, which glci cannot see. Ask the user for a value, or report it; do not hide
it with `--ignore-var` or `ignore_vars` (hard rule 5). For a single run you may pass a value
the user gave you with `--var KEY=VAL`. `sec.*` checks concern the secret store: report them
and never touch the store.

### E, jobs of a profile

These depend on the pipeline source and ref, so read them for each
profile you check. `job.excluded` is information: `rules` left those jobs out. `job.needs.excluded`
means a job needs a job that `rules` excluded in this profile; fix the `rules`, or make the need
`optional: true` only if that is what the author meant. `pipe.empty` means `workflow:rules` or
the job `rules` create no pipeline for this source; that may be intended, so ask. `img.*` and
`svc.*` need the container runtime.
