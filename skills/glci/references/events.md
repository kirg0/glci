# glci.v1 events

`--output json` prints the `glci.v1` event stream on stdout, and `--json PATH` writes the full
stream to a file whatever `--output` says. `--output json-brief` prints only some of its lines;
the last column of the events table below says which. `glci dump`, `glci graph` and
`glci profiles suggest` print a document on stdout and the stream on stderr. `glci includes why`,
`glci includes pin` and `glci includes refresh` write the stream only to the `--json` file.

The stream is NDJSON, one JSON object per line:

```json
{"schema":"glci.v1","event":"check_result","ts":"2026-07-27T10:00:00Z","data":{"id":"cfg.yaml","group":"B","severity":"block","status":"pass","reason":"","detail":"","duration_ms":0,"fixes":[]}}
```

| Key | Value |
|---|---|
| `schema` | `glci.v1`, on every line |
| `event` | the name of the event |
| `ts` | when the event was written: RFC 3339, UTC, whole seconds |
| `data` | an object with the fields of the event |

How to read it:

- `run_started` is the first line and `pipeline_finished` the last.
- The verdict is `status` and `exit_code` of `pipeline_finished`, the same as the exit code of
  the process. An `error` line is not a verdict: notes and warnings come as `error` too.
- Skip any event, field or enumerated value you do not know. Minor releases add them.
- A field marked "absent when ..." is left out of `data`, never written as `null`.
- "Text for people" may change in any release, as may `detail`, `long`, `message`, `hint`, the
  `reason` of `variable_listed` and the labels of `fixes`. Read them, but do not parse them or match on their wording.
- Under `--fixtures` the events of each fixture carry its path in `fixture`. In `glci matrix`
  and `glci diff` the events of each profile carry `profile`.

The stream has more events and fields than the ones below. Skip those as well.

## Events

| Event | When | In `json-brief` |
|---|---|---|
| `run_started` | first, once per run | yes |
| `check_result` | one per check, in plan order | only with `status` `fail`, `warn` or `needs_input` |
| `checks_finished` | after the last `check_result` of a section | yes |
| `pipeline_resolved` | `list`, `show`, `graph`, `tree`, `check`, `run`, `matrix`, `diff`, `baseline write` and `baseline check`, once the pipeline of a profile is resolved; not when resolving stops with an error | no |
| `job_shown` | `glci show`: after `pipeline_resolved`, one per instance of the job | yes |
| `variable_listed` | `glci vars`: one per variable, by name | yes |
| `profile_listed` | `glci profiles` and `glci profiles list`: one per profile, in the order of the set | yes |
| `baseline_diff` | `glci check --check-baseline`, `glci baseline check` and `glci diff --baseline`: one per baseline entry that differs or is on one side only | yes |
| `secret_listed` | `glci secrets list`: one per secret in the store, by name | yes |
| `include_listed` | `glci includes list`, `glci includes test` and `glci includes refresh`: one per row of the table, in load order | yes |
| `job_finished` | `glci run`: the last event of an attempt | only with `status` `failed` or `canceled` |
| `error` | a diagnostic, blocking or not | yes |
| `pipeline_finished` | last, once per run | yes |

## Fields

#### `run_started`

| Field | Type | Meaning |
|---|---|---|
| `version` | string | the version of `glci` |
| `command` | string | the command, with its subcommand, such as `check` or `baseline write` |
| `profile` | string | the profile of the run: the name of a profile from `profiles:`; `default` without `--source` and `--ref`; otherwise `src=<source>,ref=<ref>`, followed by `,tag` and `,prot` when they apply. Empty in `glci profiles`, `glci matrix`, `glci diff A B`, `glci clean`, `glci secrets` and `glci includes pin`, and in `glci diff --baseline` and `glci baseline` over several profiles without fixtures |
| `config_hash` | string | SHA-256 in hex of the configuration file that was read; empty when no single file was read, as with a glob or several files in `-f` |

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

#### `profile_listed`

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the name of the profile |
| `source` | string | its `source` |
| `ref` | string | its `ref` |
| `unset` | integer | how many variables its `unset` removes |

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

A counter that a command does not have is absent, not `0`.

## Filters

These read a full stream written with `--json "$tmp/full.ndjson"`. With `jq`:

```sh
# the problems: errors, failed and warned checks, the verdict
jq -c 'select(.event=="error" or .event=="pipeline_finished"
  or (.event=="check_result" and (.data.status=="fail" or .data.status=="warn" or .data.status=="needs_input")))' "$tmp/full.ndjson"

# the jobs of the pipeline, one line each
jq -c 'select(.event=="pipeline_resolved") | .data.jobs[] | {name, stage, when, included}' "$tmp/full.ndjson"

# why one job is in or out
jq -c 'select(.event=="pipeline_resolved") | .data.jobs[] | select(.name=="deploy") | .rule_decision' "$tmp/full.ndjson"

# the checks that did not run
jq -c 'select(.event=="checks_finished") | .data.unverified' "$tmp/full.ndjson"

# the last 100 lines of output of one job under glci run
jq -r 'select(.event=="job_log" and .data.name=="test") | .data.text' "$tmp/full.ndjson" | tail -n 100

# the verdict
tail -n 1 "$tmp/full.ndjson"
```

Without `jq`, a grep pattern finds the same problem lines. It is a heuristic, because nothing
promises how the JSON is spaced, and the verdict is still the exit code:

```sh
grep -E '"event":"(error|pipeline_finished)"|"status":"(fail|warn|needs_input)"' "$tmp/full.ndjson"
```
