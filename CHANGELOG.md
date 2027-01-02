# Changelog

All notable changes to `glci` are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html). What the public API covers, and
which change needs a major, minor or patch release, is described in
[REFERENCE.md](REFERENCE.md#compatibility-and-versioning).

## [Unreleased]

## [1.6.0] - 2027-01-02

### Added

- The Run screen lists every job of the run from the start, with its stage. A job that has not
  started is `waiting`, a manual job that this run does not start is `manual`, and a job that never
  started is `not run` at the end. The header counts the jobs while the run goes.
- On the Run screen, after the run ends, `r` runs the same command line again and `R` runs the
  selected job with the jobs it depends on. `R` also starts a manual job. Rows and logs of the jobs
  that `R` did not run stay, marked `(earlier run)`. The exit code is that of the last run.
- The spinner of the Checks screen names the check that is running.
- `long` in `check_result`: the longer explanation of a check, which may have several lines. It is
  left out when empty.
- On the Checks screen, `Enter` shows the details of a check and `f` leaves only the problems. In
  `glci check`, `c` runs the checks again with the answers of the form; with `--non-interactive`
  there is no form and no such key.
- On the Log tab of the Job screen, `/` searches the log, `n` and `N` go to the next and the
  previous match, and `E` goes to the first error of the last attempt. Attempts of a retried job are
  separated, and the result of each stays in the log.
- On the Tree screen, the arrow keys select a job and `Enter` opens it on the Job screen: its config
  and the decision of its rules, in every command that has a Tree screen. In `glci show`, which
  resolves the details of one job, the screen names the command for the others. A graph wider than
  the terminal scrolls sideways with the selection.
- `glci run` takes the master password from `--password-command` or from `password_command` in
  `.glci/local.yml`, before `GLCI_MASTER_PASSWORD` and the terminal. With `GITLAB_CI=true` the flag is
  code 3 and the key is ignored with a warning.
- `glci run` in a full-screen terminal asks for the master password, once, before the screen opens.
  Until now only `GLCI_MASTER_PASSWORD` worked there.
- `glci agent start` keeps the key of the secret store between commands: the master password is
  typed once for `check`, `run` and `secrets`. `glci agent status` and `glci agent stop` show and
  end it.

### Changed

- `glci tree`, `glci profiles` and `glci diff --baseline` in a terminal open full screen: the
  pipeline tree, the list of profiles, the differences from the baseline. `--output plain` prints
  them as before, and outside a terminal nothing changes.
- `glci init` in a terminal opens full screen too: the steps at the top, the current question
  below them, passwords and tokens hidden. When the screen closes, the steps are printed as before.
  With `--non-interactive`, or when stdin is not a terminal, no screen opens. `--output tui` with
  `glci init` no longer stops with code 3.
- `glci init` canceled after the last question stops before the next file it would write. Until now
  it could still change `.gitignore`.
- The Profiles screen of a run without profiles, such as `glci check`, shows its jobs in one column.
  Until now it waited for profiles that never came.
- The Checks screen of `glci matrix` and `glci diff` shows the profile selected on the Profiles
  screen. Until now the output of all profiles was mixed together. When only other profiles have
  some of the diagnostics, the screen says which profiles and how many.
- The Tree screen of `glci check --as-template` lists the hidden jobs of the template.
- The Job screen keeps its job when you select another profile, and shows it in that profile. `[` and
  `]` go through the instances of that job only. In `glci run`, the Config and Rules tabs work.
- The Log tab opens at the end of the log and follows it while the last line is on the screen; `o`
  goes back to the end. The screens keep up to 16 MiB of job output, the oldest lines go first, and
  the log file stays complete.
- With `NO_COLOR`, with `--no-color` and on a Windows console without escape sequences, `--explain`
  prints `<-` instead of `←`.
- The texts of checks and of `reason` in `glci vars` are plain ASCII: `sec.egress` prints
  `TOKEN -> host`, and the references to an internal document are gone.
- `glci run` with a secret store and no master password exits with code 5 and starts no job. Until now
  it was code 4, or, in a full-screen terminal, a run without the secrets.

### Fixed

- `glci run` in two projects at the same time no longer removes the containers of the other project. It
  happened when the pipeline number and the name of a job were the same in both. The hash at the end of
  a container name is different now.
- On a heavily loaded machine an answer of git that glci read late no longer counts as a failure of git.
  It could make `rules:exists` true for a file that is not in the commit.
- Columns stay aligned when a job, a stage, a profile, a path or a value has wide characters, such as
  Chinese or emoji: in `glci list`, `vars`, `matrix`, `diff`, `profiles list` and `includes list`, in
  `--explain` and on the screens.
- When a run in a full-screen view does not start or breaks off, the screens say so instead of
  waiting for data, and the error is printed on exit.
- After an internal error in a second run from the Checks screen, the `--json` file gets the closing
  `error` and `pipeline_finished` events of that run. Until now its stream just stopped.
- `duration_ms` of the `pipeline_finished` event written after an internal error counts from
  `run_started`, not from the start of the process.
- A stage repeated in `stages:` appears once, at its first place, as in GitLab. Until now `glci tree`
  drew its column and jobs again for every repeat, and `pipeline_resolved.stages`, the `stages`
  counter and the composition baseline repeated it. A baseline written by an earlier release still
  matches.
- On the Log tab, an unfinished escape sequence in the output of a job no longer hides the lines after
  it, a color left on no longer spreads to other lines, and a color sequence with more than 32
  parameters no longer crashes the screen. Of the escape sequences, the tab keeps only colors.
- On a narrow terminal, the line of keys at the bottom of a screen always ends with `? help` and
  `q quit`. Until now they were cut off when the line was too long.
- `Esc` in a menu of the input form no longer submits the choice.
- Messages no longer show a masked value in two cases: when it has a quote, a backslash or a line
  break and stands inside a quoted value, such as the `compare_to` of a rule in `glci show`; and when
  it is part of an `include:project` path, which messages print in lower case. Messages therefore
  mask the lower-case form of every masked value.
- When `glci check` or `glci run` cannot open the `--junit` file, it stops with code 3 before the
  screen opens. Until now an empty screen opened first and stayed until you closed it.
- The Tree, Job and Profiles screens no longer wait for data after a run that failed without it. They
  say that the diagnostics are on the Checks screen, or which command shows the details of a job.
- A canceled `glci diff --baseline`, `glci baseline check` or `glci check --check-baseline` is not
  compared with the baseline. Canceled between two fixtures, it listed the jobs of the fixtures that
  had not run as missing.
- `var.shadow` and `var.empty` name the place of a variable from `--var` once: `in --var`, not
  `in --var --var`.
- After an internal error, the closing `error` and `pipeline_finished` events have the same `ts` on
  stdout and in the `--json` file. The two could differ by a second.

## [1.5.0] - 2026-12-31

### Added

- `check_started` in the `glci.v1` stream: the check that the run is waiting for. Like
  `check_result`, it comes in plan order.
- `jobs_selected` in the stream of `glci run`: the jobs picked by the arguments, `--stage` and
  `--no-needs`, before the first of them starts. `awaits_manual` marks the manual jobs that this
  run does not start.
- `jobs[].scheduling_type` in `pipeline_resolved`: `dag` or `stage`, as in GitLab. It tells a job
  with `needs: []`, which starts at once, from a job without `needs`, which waits for the earlier
  stages.
- `jobs[].scheduling_type` in the composition baseline, and `scheduling_type` as a value of
  `changed[].field` in `baseline_diff`. A change between `needs: []` and no `needs` is now a
  difference, with code 6. A baseline written by an earlier release is not compared on the field.
- `glci graph --format ascii`: the graph as a text list, a line per job with the jobs it waits
  for. The edges are the ones `dot` and `mermaid` draw.
- `--output json`, `--output json-brief` and `--json PATH` with `glci graph`. The graph stays on
  stdout, the stream goes to stderr, `--format` is still required.
- `--output json`, `--output json-brief` and `--json PATH` with `glci secrets`, and `secret_listed` in
  the stream of `glci secrets list`: the name, the type and the date of each secret, never the value.
  `glci secrets export` takes only `--json PATH`, because it prints the secrets to a terminal.
- `--output json` and `--output json-brief` with `glci includes list` and `glci includes test`, and
  `include_listed` in their stream and in the `--json` file of `glci includes refresh`: one event per
  row of the table, with the position of the include, the `includes` rule that matched and the reason
  why a file was skipped or not fetched.
- `hidden_job_listed` in the stream of `list`, `tree`, `check` and `run` with `--as-template`: the
  hidden jobs of the template, after `pipeline_resolved`.
- The input form of `glci check` can restrict `.glci/secrets.enc` to its owner when `sec.perms`
  warns. Nothing changes until you choose `Apply`.
- The input form can allow a secret to go to a host that is not in `allow_secret_hosts`, until
  `glci` exits. `.glci/local.yml` is not written.
- The input form of `glci check` can move a secret found in `headers` of an `includes` rule to
  `secrets.enc`. The rule then keeps `@secret:NAME`. Revoke the old value if `config.yml` was ever
  committed.
- `glci check` and `glci run` keep the successful answers of network checks in `state.json` for
  `checks.network_ttl`, 15 minutes by default, so a repeated run does not ask again. Failures and
  registry logins are not kept, and `docker login` or `docker logout` makes the kept answers void.
  The remaining Docker Hub rate limit is kept too, so a `reg.ratelimit` warning can repeat until the
  answer expires; `--recheck` asks again.
- `--recheck`: `glci check` and `glci run` ask the network again and keep the new answers. The cache
  of includes is not touched. Until now the flag stopped every command with code 3.
- `glci run` warns when `secrets:` of a job names a secret that `config.yml` does not declare. The
  job starts without the variable. `var.file` in `glci check` names it too, also with `file: false`.
- `art.paths` checks `artifacts:exclude`. A pattern outside the project directory excludes nothing.
- `sec.perms`, `sec.egress` and `sec.leak` list what would fix them in `fixes[]`. Steps that you
  take by hand have the kind `manual`.

### Changed

- `glci graph` says on stderr when `workflow:rules` created no pipeline. The empty graph and exit
  code 0 are the same.
- `glci init` takes all eight limits of `gitlab.limits` from the instance, including
  `max_artifacts_size`, `dotenv_variables` and `dotenv_size`.
- The hint of `sec.leak` tells you to revoke the value, and no longer suggests `@secret:NAME`
  for places where it has no effect.
- `check_result` is written as soon as its check and the checks before it are done. Until now all
  of them came together after the last check. The order is the same.

### Fixed

- Exit code 5 stays 5 when the `--json` file cannot be written. `glci includes` ended with code 3.
- The `error` event with code `sec.store` in the stream of `glci includes` has its `severity`.
- A secret typed in the input form of `glci check` now reaches the includes that need it.
  `sec.missing` passed, while the include still failed because the store did not hold the secret.
- `sec.egress` reads an IPv6 address in `gitlab.url`, and in `url` and `proxy` of an `includes`
  rule. List it in `allow_secret_hosts` without brackets, as `"::1"`. Such a host always failed.
- Security: a host with a letter outside ASCII could pass `allow_secret_hosts`. `gİtlab.corp`
  matched `gitlab.corp`, although the request goes to another host. A redirect to such a host
  also kept the headers that hold secrets.
- Security: a token written in `.glci/config.yml` where the name of a secret belongs is no longer
  printed. The messages about `token_secret` and `secrets[].name` repeated it, also in the
  `glci.v1` stream. They now give the key and the line. A name in `secrets:` that looks like a
  token stops every command that reads the file, with code 3. If a log holds such a token, revoke it.
- A trigger job with `needs:pipeline` waits for the earlier stages in `glci graph` and
  `glci run`, as in GitLab. It used to count as a `needs` job.
- `gitlab.limits.ci_needs_size_limit`, `dotenv_variables` and `dotenv_size` set to `0` allow
  nothing, as in GitLab. `0` used to mean the default.
- `trigger:strategy` accepts only `depend` and `mirror`, and `mirror` only from GitLab 18.2.
  Other values used to pass.
- `needs` written as a mapping, such as `needs: {job: build}`, is one need, also in
  `rules:needs` and `workflow:rules:needs`. `glci` used to refuse it.
- `workflow:rules:needs` refuses the entries that GitLab refuses, as `rules:needs` does. Any list
  used to pass.
- `art.paths` and `art.size` expand variables in artifact paths, as `glci run` does. `art.paths`
  used to report such a path as checked. A path whose variable has no value before the job runs is
  listed as not checked.
- `var.undefined` reads a heredoc in `script` as the shell does. Text under a quoted delimiter, such
  as `<<'EOF'`, holds no variables. An apostrophe in the text used to hide the rest of the script.
- `var.undefined` no longer reports a name in a global variable when every job that inherits the
  variable defines the name. When only some of them do, the check passes and lists the jobs.
- `reg.auth` and `reg.ratelimit` together take at most 30 seconds. Each registry that did not
  answer used to add its own timeout.
- `glci graph --format dot` and `--format mermaid` quote a job or stage name that holds a control
  character, as `ascii` does. Such a name could send escape codes to the terminal.

## [1.4.0] - 2026-12-28

### Added

- `project_id` in `.glci/local.yml`: the value of `CI_PROJECT_ID`, a positive integer. Without
  it glci still derives a stable made-up number from the project path.
- `CI_MERGE_REQUEST_DIFF_BASE_SHA` in a synthesized merge request: the merge base of `HEAD` and
  the base ref, or `origin/<default branch>` without one. It is undefined when a full clone
  shows that the histories do not meet, and unknown when git cannot tell.
- The jobs of `glci run` and their services get the feature flags of GitLab Runner 18.11 (`FF_*`)
  as `true` or `false`, and `RUNNER_TEMP_PROJECT_DIR`. A flag takes the value of your variable,
  so `"1"` reaches the job as `true`. With an empty value, or one that is no boolean, it keeps the
  default and the job gets a warning. Apart from `FF_MASK_ALL_DEFAULT_TOKENS`, the flags do not
  change how glci runs a job.
- `glci vars` lists the `variables:` of the matching `workflow:rules` entry, and `reason` names the
  rule. When `workflow:rules` create no pipeline, it says so and lists the rest.
- `workflow:rules:variables` in `origins[].kind` of `job_shown`, and the same label in the trace of
  `--explain`.

### Changed

- A variable or secret marked `protected: true` in `.glci/config.yml` no longer exists on a ref
  that is not protected, as in GitLab. This includes a local `main`, because glci takes a ref as
  protected only when the profile says so. `rules`, `include` and `glci run` stop seeing such
  values, so the jobs of a pipeline and the result of `glci baseline check` can change. To get the
  old behaviour, set `profiles.default.protected: true`. `--var`, `--var-file` and the variables
  of a profile are not affected. On such a ref `sec.missing` no longer asks for a protected secret,
  unless `gitlab` or `includes` sends it.
- In `glci run`, a name in `secrets:` of a job whose value comes from a flag, the profile or
  `.glci/` reaches that job as the runner would pass it: a file unless `secrets:<name>:file` is
  `false`, masked, with references not expanded. It used to follow `type` of `.glci/config.yml`.
- `var.file` also lists the names that `secrets:` of jobs turn into files.
- `glci run` masks every default token prefix in job logs, such as `glrt-` and `gldt-`, and not
  only `glpat-`, unless `FF_MASK_ALL_DEFAULT_TOKENS` is false. This is the default of the runner.
  An empty value or one that is no boolean now means true as well.
- In the environment of a job, `CI_DISPOSABLE_ENVIRONMENT`, `CI_RUNNER_VERSION`,
  `CI_RUNNER_REVISION`, `CI_RUNNER_EXECUTABLE_ARCH` and `RUNNER_TEMP_PROJECT_DIR` always have the
  value of the runner, whatever level defines them. `rules`, `environment:name` and
  `resource_group` still see your value.
- A tag together with the source `merge_request_event` or `external_pull_request_event` is
  refused with code 3, whether flags, a profile or a fixture state them: GitLab creates no such
  pipeline. When the environment of a CI job states one half and glci is told the other, the
  half from the environment is ignored. `profiles suggest` no longer proposes such a pair.
- `CI_MERGE_REQUEST_TARGET_BRANCH_NAME` in a synthesized merge request is a branch name. A base
  ref that names a tag, a SHA or a revision such as `HEAD~1` gives `CI_DEFAULT_BRANCH`, and
  `upstream/main` gives `main`; both used to be copied as written. A name git does not know
  (`--no-git`, an incomplete clone) is still copied as written.
- `glci vars` evaluates `workflow:rules` and exits with 2 when they cannot be evaluated, as
  `glci list` does.
- `--explain` of `matrix`, `diff` and `baseline` prints the trace of every profile. Profiles with the
  same trace share one copy, and when traces differ, each starts with the names of its profiles.

### Fixed

- `--explain` gave the global value for a variable that a `workflow:rules` entry replaces, and left
  out the names that only the rule sets. `origins` of `job_shown` had the same gap.
- A secret of `type: file` typed into the form of `glci run` reached the job as its value. The
  job now gets the path of a file.
- `var.file` promised a path for a `type: file` variable set with `--var`, `--var-file` or a
  profile, while the job got the value. It no longer lists such a variable.
- `var.undefined` names a global variable once. It used to repeat it for every job that inherits
  the variable.
- `var.undefined` places a name from a condition at `if:` and not at the first key of the rule. A
  name from `workflow:name` is placed at `name:`, also in the error of `--strict-vars`.
- `var.undefined` no longer reports the feature flags of the runner and `RUNNER_TEMP_PROJECT_DIR`
  in the fields of a job. In `rules`, `only` and `except` they are undefined, and it still
  reports them there.
- `var.file` prints the path a job gets, such as `/builds/group/project.tmp/KEY`. It used to print
  `$CI_PROJECT_DIR.tmp/KEY` even when the directory was known.
- `var.shadow` says that a definition of `CI_SHARED_ENVIRONMENT` shadows a predefined variable. It
  said that the definition has no effect, but the job does get it.
- Inside a CI job, `glci run` no longer hands `CI_SHARED_ENVIRONMENT` and
  `CI_DISPOSABLE_ENVIRONMENT` of that job on to its own jobs. They could get both names, while
  the runner sets one.
- The job logs of `glci run` could show a secret when its value contained a reference to another
  variable and the variables of the job formed a cycle, or when `environment:name` or
  `environment:url` used the secret. A secret of any value was shown when a variable of the same
  name overrode it and referred to it, as in `--var TOKEN='x$TOKEN'`. All of these are masked now.
- `glci run` masked secrets in job logs only. Its warnings and errors about the containers of a job
  and its services, the image in `job_started` and the test reports of the jobs in `--junit` could
  show one, for example in the name of an image that cannot be pulled. They are masked as the log is.

## [1.3.0] - 2026-12-26

### Added

- `cfg.inputrefs` (warn): a rule of a `spec:inputs` input reads an input that is not declared
  or is declared below it, or the rules of inputs form a cycle. GitLab accepts such a
  configuration, so these three messages are warnings.

### Changed

- The three messages about input rules (undeclared input, input declared below, cycle) are
  warnings under `cfg.inputrefs`; they were errors under `cfg.spec`.
- The limits on `rules:if` tokens and on `rules:exists` and `rules:changes` paths are errors
  under `cfg.rules` with GitLab's text, not warnings under `cfg.limits`.
- Errors in the `spec:` header and in input declarations use GitLab's text. When the header of
  a file has an error, the values passed to that file are not checked, as on the server.
- Interpolation limits (`$[[ inputs ]]` alone, more than five array indices, more than 10 000
  distinct blocks) give GitLab's text under `cfg.interp`.
- More than 20 inputs passed to a pipeline are refused with `There cannot be more than 20
  inputs`.
- `spec:include` in the body of a component is refused.
- A component whose project does not exist, or whose body is empty, is refused with GitLab's text.
- New refusals, with GitLab's text: `stage: ""` (a stage with an empty name), 50 or more `tags`
  in a job or in `default:` (counted as GitLab counts them: split at commas, quotes joined,
  repeats once), a bad `cache:key` in the deprecated root `cache:`, `allow_failure` that is
  neither a mapping nor a boolean, `publish` outside a pages job, and a `resource_group` that
  is not a string.
- `start_in: null` under `when: delayed` is now a duration error on `start_in`, not an error on
  `when`.
- An `include:` entry without a location key gives one error, in GitLab's text, and the resolve
  stops.
- The errors of one job come in the order GitLab validates them.
- An empty `script` (`""`, spaces, `null`, `false`, `{}`) gives one error, `script can't be blank`.
- A `cache:key` mapping with an error of its own no longer checks its children.
- The list of stages in the text of a refusal keeps repeats, as GitLab prints it.
- A bare leading unit in a duration (`hour`) is accepted as 1.
- `job.unsupported` no longer counts `pages: false`.
- YAML is read the way GitLab reads it: an explicit tag applies to a value and to a key, a tag
  that names a Ruby class is refused, a key that is not a string wins over a string key of the
  same text, `<<` merges mappings only, integers have no upper limit, `dump` quotes the keys
  GitLab would read as another type and writes a key longer than 1024 characters after `? `, and a
  load error of an included file names the file in the hint.
- New refusals, with GitLab's text: two tags or two anchors on one YAML node; a key without `?`
  longer than 1024 characters; a NUL byte in a file; `retry` outside 0 to 2 or with a wrong
  `max`, `when` or `exit_codes`; `parallel` that is a string, a boolean, a sequence or a float.
- New refusals, with GitLab's text: an `environment` name that is blank, has characters outside
  the allowed set or starts or ends with `/`; an `environment:action` outside the list;
  `allow_failure` of a trigger job that is not a boolean; `extends: ''` or a mapping; a wrong
  form of `changes` (in a job, `workflow:rules`, `include:rules` or `trigger:include`), `{}`
  and `paths` that is not a list of strings included; `artifact` without `job` in
  `trigger:include`.
- `parallel:matrix`, also under `needs`, accepts only strings, integers and lists of them as
  values, and refuses a key that is null, a boolean, a float or a collection, with GitLab's text.
- `[:a]` is refused as YAML syntax, as in GitLab.
- `$[[ inputs ]]` inside `!reference` is not interpolated, as in GitLab: such a reference could
  not be found.
- The first error of an `include:` entry or file is the only one and ends the resolve. A
  location that is blank, a list where a string is needed, a `.` or `..` segment in a local or
  project path, and an included file that is not a mapping are reported with GitLab's text.
- A string `include:` has its variables expanded twice, as on the server.
- A refused or blocked `include:remote` uses GitLab's text and is not retried.
- `CI_SERVER_VERSION` follows `--gitlab-version` or `gitlab.version`, else the environment
  inside CI, else 18.11.9.
- `CI_JOB_GROUP_NAME` drops index and `N/M` suffixes from any job name, with or without
  `parallel`.
- A variable that refers to itself (`A: "$A"`) is not a cycle: it takes the value of an earlier
  layer.
- Variable cycles are found across every definition of a name, file variables included, and are
  reported once.
- `CI_COMMIT_MESSAGE`, `CI_COMMIT_TITLE` and `CI_COMMIT_DESCRIPTION` are cut to 100 000 bytes,
  and `CI_COMMIT_MESSAGE_IS_TRUNCATED` tells it.
- A `compare_to` in `workflow:rules` that names no commit is a rule that does not match.
- `CI_ENVIRONMENT_URL` is expanded at the runner step.
- With `allow_local_network: true`, a host that does not resolve is reported as `URL is blocked:
  Host cannot be resolved or invalid!`.
- In a file with a `spec:` header a string or a key longer than 1 MiB is refused with `config
  node too large`.
- Interpolation limits cover the whole configuration, not one file: 500 000 values of arrays and
  mappings, and 64 MiB of text built from inputs. The limit of 8 MiB on the text of keys that are
  collections or aliases covers the whole configuration too.
- `dump` writes a long `!!binary` key with `?`, so its output is read back.
- `parallel: {matrix: null}` produces no job.
- The variables of a matching `workflow:rules` rule come in GitLab's order.
- An empty `compare_to` in `workflow:rules` creates no pipeline instead of failing under
  `pipe.rules`.
- A cycle of variables is named in GitLab's order.
- `cfg.deprecated` (info) reports root `image`, `services`, `cache`, `before_script` and
  `after_script` from GitLab 12.1.
- `cache:key:files_commits` requires GitLab 18.4, the limit of 50 tags applies from 14.3, and
  `script` allows ten levels of nesting from 13.9 and one before it.

### Fixed

- A sequence or a mapping used as a mapping key is read, as in GitLab, not refused as a YAML
  syntax error.
- A cycle closed only by `rules:variables` is no longer refused.
- A `trigger:include` entry that is already refused no longer reports errors inside its `rules`.
- An array input that is an item of a list is joined into the list instead of nested in it.
- A mapping inside an array input is inserted as a mapping, not as the text `map[...]`.
- Renames for `compare_to` are found whatever `diff.renameLimit` the user has set.

## [1.2.0] - 2026-12-22

### Added

- `cfg.duplicatepipelines` (warn): GitLab's warning that a job whose last rule is a lone `when`
  other than `never`, in a configuration without `workflow:rules`, may run in duplicate
  pipelines. `glci lint` and `glci check` report it with GitLab's text, at most 25 per
  configuration.

### Changed

- A failure to evaluate rules in a profile now stops the command with exit code 2 and the new check `pipe.rules`, because GitLab creates no pipeline in that case: a `compare_to` that names no commit, is `''` or is null, and an `if` or an `only`/`except: variables` that raises with the variables of the pipeline. glci used to report such a job as failed and carry on with exit code 0. `glci run` starts no job.
- `compare_to` diffs with rename detection, so a renamed file, with or without an edit, counts under its new name only. Without `compare_to` both names still count.
- `compare_to` must be a string: a number, a list or a boolean is refused when the configuration loads.
- The keys named in "config key may not be used with `rules`" follow the order they are written in the file.
- glci evaluates every `rules:if`, and every `only: variables` and `except: variables` expression, with no variables set when it loads the configuration, the way GitLab does, and refuses one that fails: exit code 2, `cfg.rules` (`cfg.schema` for `only`/`except`). For example `$E || "x" =~ true` is refused even when `E` is set in `variables:`, and a regular expression on the left of `==` or `!=` with anything but a regular expression on the right is refused. Hidden jobs are not checked.
- A mapping with many keys is parsed in linear time: 200 000 keys take a fraction of a second
  instead of about 20 seconds.
- The budget of nodes copied by YAML aliases (500 000) now covers the whole configuration, the
  root file and its includes together, instead of each file. Running out of it in an included
  file stops the resolve.
- `glci check` and `glci lint` now reject these value forms under `cfg.schema`, with the text
  GitLab prints for them:
  - a boolean or a number in `stage`, `stages`, `tags` and `default:tags`;
  - the wrong value type under `artifacts:reports`;
  - a value outside the closed list in `retry:when`;
  - the wrong form of `rules:exists`, and a hash without `paths`, or with `ref` but no `project`;
  - an element other than a job in `rules:needs`;
  - a sequence as the value of a variable;
  - an `environment` that is neither a string nor a hash, and a non-string `environment:name`.
- The same `rules:exists` errors under `include:rules` are reported as `cfg.rules`.
- `glci check` and `glci lint` now reject the following, with GitLab's message where GitLab gives
  one:
  - `run` together with `before_script` or `after_script`, reported as `cfg.script`;
  - `trigger:include` given as a list of more than three entries;
  - a `workflow:name` longer than 255 characters, or one that is not a string (GitLab fails on it
    with an internal error);
  - in a bridge job: a numeric `parallel`, `when: delayed`, and any key that bridge jobs do not
    accept. A job with only `needs:` is now checked as a bridge job.
- Empty and `null` values now follow GitLab:
  - an empty `rules: []` on a job or under `workflow:` is rejected under `cfg.schema`, with the
    server's "rules config can't be blank";
  - `rules: null` on a job or under `workflow:` now drops the default `only`, as GitLab does; the
    job's own `only` and `except` still apply;
  - `stages: []` leaves no stage at all, `.pre` and `.post` included, so every job is refused under
    `cfg.stages`;
  - `parallel: {}` is rejected with "missing required keys: matrix";
  - a nested `stages:` list is accepted and flattened, up to ten levels deep;
  - `parallel: {matrix: []}` is accepted and produces no job.
- `glci check` and `glci lint` now enforce GitLab's size limits:
  - under `cfg.yaml`, a document longer than `max_yaml_size_bytes` ("The provided YAML is too
    big"), and a document nested deeper than `max_yaml_depth` or with an estimated parsed size
    above `max_yaml_size_bytes` ("The parsed YAML is too big");
  - under `inc.limits`, an include list whose files, counted as 40 bytes each, add up to more
    than `ci_max_total_yaml_size_bytes`; the default limits never reach this;
  - under `comp.layout`, a `templates/` directory with more components than a CI/CD Catalog
    release accepts: 10, 30 from GitLab 16.9, 100 from 18.5.
- `gitlab.limits` accepts two new keys, `max_yaml_size_bytes` (default 2 097 152) and
  `max_yaml_depth` (default 100). `glci init` reads them from `application/settings`.
- `parallel` and `parallel:matrix` over the limit are now refused when the configuration loads, with GitLab's
  text, and `glci lint` reports them. The limit is 200, and 50 before GitLab 15.8. Such a job stays one instance
  without `parallel`.
- A need on a parallel job expands to every combination of its matrix, so a combination written twice is a
  duplicated need. A matrix entry with an empty list, such as `A: []`, produces no combination, and a matrix of
  such entries produces no job.
- Forms of `needs` that no GitLab edition accepts are refused with `needs:need has an unsupported type`: a
  `pipeline` need in a job that is not a trigger job, a `project` need in a trigger job, `{project, job}` without
  `ref`, `{project, ref}` without `job`, `{job, ref}` without `project` and `{optional: true}` without `job`.
  The same forms in `rules:needs` are refused too.
- The text of a dependency cycle follows GitLab: `The pipeline has circular dependencies: topological sort failed:
  ["a", "c", "b"]`, or `self-dependency: a` for a job that needs itself.
- A cycle closed only by `rules:needs` is no longer refused, because GitLab creates the pipeline. `glci run`
  runs the stages before the cycle and does not start the stage of the cycle or any later stage; their jobs
  are shown as blocked.
- A trigger job whose only `needs` are `{pipeline: …}` is run as a trigger job.
- A list of duplicated needs ends with a full stop, as in GitLab.

### Fixed

- `exists: [5]`, an array with an element that is not a string, is refused with GitLab's text, `config should be an array of strings`.
- A string made only of ASCII whitespace and NUL is blank in a `rules:if` condition; glci used to count other Unicode spaces such as U+00A0 and U+3000 as blank too.
- Two regular expressions in `rules:if` are equal when their sources and flags are, so `/ab/i == /(?i)ab/` is true.
- Arrays and mappings turned into text by `$[[ inputs.X ]]` or `=~` print their strings the way Ruby's `String#inspect` does.
- An error in the `if` of a spec input rule now starts with `` `name` input: ``, the input name as written, the way GitLab reports it.
- `rules:exists` given as a single string is read as one path; glci used to reject it.
- `artifacts:reports:codequality` accepts a mapping, as GitLab does; glci used to reject it.

## [1.1.1] - 2026-12-12

### Added

- Each release archive comes with an SPDX SBOM, `<archive>.sbom.json`, and a keyless cosign
  signature in a Sigstore bundle, `<archive>.sigstore.json`. The checksums file lists the SBOMs
  and is signed too. The image carries an SBOM for each platform and a cosign signature. The
  README shows how to verify both.

### Changed

- The release archives and the image are built with Go 1.26.12 instead of 1.26.3. Building
  from source needs Go 1.26.12 or later: the `go` directive of `go.mod` names it.

## [1.1.0] - 2026-12-10

### Added

- `--version` prints `glci <version>` and exits with code 0, after any command and without
  reading the configuration.
- `--output json-brief` prints a shorter `glci.v1` event stream for AI agents and scripts:
  the verdict and what failed, without `pipeline_resolved`, `job_log`, passed and skipped
  checks and a few other events. `--json PATH` still writes the full stream. Under `glci run`
  the output of jobs goes only to the job log files.
- `checks_finished` has an `unverified` field: the checks of the section that were skipped
  although there was something for them to check.
- `job_finished` has a `log` field: the path of the job's log file.
- `REFERENCE.md` describes the `glci.v1` event stream: every event with its fields, the values
  of enumerated fields, which events `--output json-brief` keeps, and the stream guarantees.
- An agent skill in `skills/glci` that tells AI agents how to validate, inspect and run
  GitLab CI/CD configuration with `glci` and how to read its output. Claude Code installs it
  as the plugin `glci@glci` from this repository; other clients use a copy of the directory.
  The plugin's version is the version of the `glci` release, updated together with the
  Homebrew formula and the Scoop manifest.

## [1.0.0] - 2026-12-06

### Added

- Resolution of `.gitlab-ci.yml` in GitLab's order: anchors, `include` (`local`, `project`,
  `remote`, `template`, `component`), `spec:inputs` and `$[[ inputs.* ]]`, `extends`,
  `!reference`, `default`, global keys, `workflow`, `parallel:matrix`, `rules` and `needs`.
- Profiles that describe a pipeline source, a ref and variables, so `rules` are evaluated the
  way a push, a merge request, a tag or a schedule would see them.
- A checklist of configuration, include, job, pipeline, component, secret and environment
  checks, each with a stable ID and severity, a `--fail-on` threshold and `--skip-checks`.
- Commands to inspect the result: `lint`, `dump`, `list`, `show`, `graph`, `tree`, `matrix`,
  `diff` and `vars`.
- Template and component mode: `--as-template` with fixtures checks a file that is not a
  pipeline on its own at every consumer.
- Composition baselines: `baseline write` records the jobs every fixture gets, and
  `baseline check` or `check --check-baseline` reports what changed.
- Include management: a local cache, pinned copies and the `includes` commands.
- An encrypted secret store with a master password and the `secrets` commands.
- `glci run`: runs the pipeline or the named jobs with their `needs` ancestors in Docker or
  Podman containers, with artifacts, caches and services.
- An interactive terminal view, plain text output, the `glci.v1` JSON event stream and a JUnit
  report.
- Release archives for Linux, macOS and Windows on amd64 and arm64, a container image for
  `linux/amd64` and `linux/arm64`, a Homebrew formula and a Scoop manifest.

[Unreleased]: https://github.com/kirg0/glci/compare/v1.6.0...HEAD
[1.6.0]: https://github.com/kirg0/glci/compare/v1.5.0...v1.6.0
[1.5.0]: https://github.com/kirg0/glci/compare/v1.4.0...v1.5.0
[1.4.0]: https://github.com/kirg0/glci/compare/v1.3.0...v1.4.0
[1.3.0]: https://github.com/kirg0/glci/compare/v1.2.0...v1.3.0
[1.2.0]: https://github.com/kirg0/glci/compare/v1.1.1...v1.2.0
[1.1.1]: https://github.com/kirg0/glci/compare/v1.1.0...v1.1.1
[1.1.0]: https://github.com/kirg0/glci/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/kirg0/glci/releases/tag/v1.0.0
