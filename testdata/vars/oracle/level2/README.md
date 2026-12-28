# Variables as a rule sees them: level 2 inputs

Each case is one real pipeline of the oracle project. Its golden, `oracle-jobs.json`, is the list of
jobs that survived rule evaluation, so a value that has no other way out of a project without
runners is read from which probe job survived.

```
go run ./tools/oracle -level 2 -root testdata/vars/oracle/level2
go run ./tools/oracle -level 2 -root testdata/vars/oracle/level2 -case push.job-group-name
```

The golden is never written or edited by hand.

## Case layout

```
<source>.<name>/
  input/                  .gitlab-ci.yml and the marker files its rules:exists patterns look for
  commit-message.txt      optional, push cases: the message of the staging commit, byte for byte
  merge-request.json      optional, mr cases: {"description": ..., "assignee_usernames": [...]}
  variables.env           optional, api and trigger cases: KEY=value, KEY:raw=value, KEY:expand=value
  project-variables.json  optional: [{"key", "value", "masked", "raw"}], created before the case, deleted after
  oracle-jobs.json        the composition, with the pipeline object (name, before_sha, web_url)
```

`<source>` is `push`, `mr`, `api`, `schedule`, `trigger` or `web`. A case without `merge-request.json`
gets a merge request with no description (`null`, which is not `""`) and no assignees.

## Probe names

A variable `V` is asked about with three jobs, `V:null` (`$V == null`), `V:empty` (`$V == ""`) and
`V:value` (bare `$V`), because "no candidate survived" otherwise reads the same as "`V` is not
defined here". Candidate values are jobs named `V:eq:<value>` (equality) or `V:match:<what>`
(regular expression). `probe:anchor` is the source check that keeps the composition from being empty.

A case that asks about the expanded value of a variable, and not the text of its declaration, uses
`rules:exists` with one directory of marker files per candidate: `marker/<V>/<i>/$V.txt` is looked
for, and only the directory of the candidate the variable expanded to holds a file by that name.
`probe:<V>:raw` holds a file literally named `$V.txt`, which an unexpanded pattern would find.

## Predictions written into the inputs

- `push.job-group-name`: the expected group names follow the suffix pattern
  `([\b\s:]+((\[.*\])|(\d+[\s:/\\]+\d+))){1,3}\s*\z` that GitLab strips from a job name: up to three
  suffixes, separators space, colon, slash and backslash. `g 1/2 3/4 5/6 7/8` keeps `g 1/2`.
- `push.server-values`: `localhost:8929` is the address of the pinned oracle instance; a different
  instance needs different candidates.
- `push.environment-tier`: environment names carry `$CI_PIPELINE_IID`, so a re-take never meets an
  environment that already exists.
- `mr.description-*`: the long description is 250 blocks of `0123456789` and a final `x`
  (2501 characters), so the cut point is read from the last characters.
- `push.commit-message-*`: the message is `x` repeated 100000 and 100001 times, with no newline.

## Cases

| Case | Source | What it answers | State |
|---|---|---|---|
| `api.before-sha` | api | `CI_COMMIT_BEFORE_SHA` of a pipeline created by the API: forty zeros or a real sha | taken, 18.11.9 |
| `schedule.before-sha` | schedule | the same for a played schedule | taken, 18.11.9 |
| `trigger.before-sha` | trigger | the same for a pipeline created by a trigger token | taken, 18.11.9 |
| `web.before-sha` | web | the same for a pipeline created by Run pipeline in the UI | taken, 18.11.9 |
| `push.server-version` | push | what `CI_SERVER_VERSION` and its `_MAJOR`, `_MINOR`, `_PATCH` are, including an edition suffix trap | taken, 18.11.9 |
| `push.server-values` | push | the SSH host and port and the dependency proxy variables, which are defined or not, and their values | taken, 18.11.9 |
| `push.job-group-name` | push | which suffixes of a job name `CI_JOB_GROUP_NAME` drops, with and without `parallel` | taken, 18.11.9 |
| `push.environment-tier` | push | `CI_ENVIRONMENT_TIER` by environment name and by `deployment_tier` | taken, 18.11.9 |
| `push.commit-message-bare` | push | `CI_COMMIT_MESSAGE` of a commit whose message has no trailing newline | taken, 18.11.9 |
| `push.commit-message-newline` | push | the same with a trailing newline | taken, 18.11.9 |
| `push.commit-message-100000` | push | `CI_COMMIT_MESSAGE_IS_TRUNCATED` at the largest message that is kept | taken, 18.11.9 |
| `push.commit-message-100001` | push | the same one byte over | taken, 18.11.9 |
| `mr.description-empty` | merge_request_event | `CI_MERGE_REQUEST_DESCRIPTION` and its truncation flag of a merge request with an empty description (set by the tool, not unset) | taken, 18.11.9 |
| `mr.description-short` | merge_request_event | the same with a short description | taken, 18.11.9 |
| `mr.description-long` | merge_request_event | the same with a description of 2501 characters: where it is cut | taken, 18.11.9 |
| `mr.assignees` | merge_request_event | `CI_MERGE_REQUEST_ASSIGNEES` of a merge request assigned to `root` | taken, 18.11.9 |
| `api.variables-raw` | api | what a variable sent with `raw` and `expand` forms and with the default form is when it refers to another one: the text on `rules:if`, the value on `rules:exists` | taken, 18.11.9 |
| `trigger.variables-raw` | trigger | what `B=$A` sent with a trigger expands to; no `:raw`/`:expand` lines, since the trigger API takes only a map of strings (`lib/api/ci/triggers.rb`) | taken, 18.11.9 |
| `push.workflow-name-undef` | push | the name of a pipeline whose `workflow:name` refers to an undefined variable | taken, 18.11.9 |
| `push.workflow-name-dollar` | push | the name when it holds `$$` before a defined variable | taken, 18.11.9 |
| `push.workflow-name-spaces` | push | the name with leading, trailing and doubled spaces | taken, 18.11.9 |
| `push.workflow-name-255` | push | a name of 255 characters | taken, 18.11.9 |
| `push.workflow-priority-project` | push | which of `workflow:rules:variables` and a project variable of the same name a rule sees | taken, 18.11.9 |
| `trigger.workflow-priority` | trigger | the same against a variable sent with the trigger | taken, 18.11.9 |
| `api.workflow-rules-failure` | api | what a `workflow:rules` that fails while it is evaluated does to the pipeline | taken, 18.11.9 |
