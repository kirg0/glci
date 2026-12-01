# Presence matrix: which predefined variables are defined when `rules:if` is evaluated

Measured here is **presence at rule evaluation time** - the moment phase 10 has to reproduce
offline - and not the environment of a runner, which is wider by the job-only variables and is
never what a rule sees. `$CI_COMMIT_BRANCH == null` is true in a merge request pipeline and false
in a push pipeline, and a resolver that does not know that picks a different set of jobs than the
user gets (SPEC §11.4, [ADR-0019](../../docs/adr/0019-prisutstvie-predefined.md)).

The matrix is taken by the **level 2 oracle** from real pipelines of the runner-less service
project (SPEC §18.1.2, [ADR-0017](../../docs/adr/0017-orakul-urovnya-2.md)), but it is not the
level 2 corpus: `testdata/jobs/` answers "what is a pipeline of this case made of", this one
answers "which variables existed while that was being decided". One file per source, no cases.

It is **not** the parity point either. The P5/P6 snapshot lives in `testdata/resolve/`, is
compared with `merged_yaml` and goes through `report/canon.go`; nothing here is ever compared with
`merged_yaml`, and `canon.go` has no part in it. `ci/lint` cannot answer this question at all:
`dry_run` has no way to say `merge_request_event`, `schedule`, `api` or `web`, and those are
exactly the columns where the answer differs.

## Taking a matrix

```
go run ./tools/oracle -level 2 -presence                  # every source
go run ./tools/oracle -level 2 -presence -source mr,push  # some of them
```

`-presence` asks a different question of the same machinery: it takes the matrix instead of the
case goldens of `testdata/jobs`. `-case` together with `-presence` is a usage error, and so is
`-presence` with `-level 1`.

The instance is the pinned self-hosted `gitlab/gitlab-ce` of
[ADR-0061](../../docs/adr/0061-instans-orakula.md), coordinates come from `tools/oracle/.env`
([ADR-0074](../../docs/adr/0074-koordinaty-orakula-ne-v-local-yml.md)). The refs are the flat
per-source refs of the level 2 run ([ADR-0080](../../docs/adr/0080-ploskie-imena-vetok-urovnya-2.md)),
reused rather than duplicated: the generated probe config replaces whatever stood at the root of
the branch, the same way the next case of a source replaces the previous one.

## Three probes per variable, exactly one survivor

The project has **no runners** by construction, so a job that prints its environment prints
nothing: presence is read from the **composition** of the pipeline, never from a job's output. Per
variable the tool generates three probe jobs, of which rule evaluation lets exactly one through:

| Job | Rule | Verdict recorded |
|---|---|---|
| `probe:<VAR>:null` | `$<VAR> == null` | `undefined` |
| `probe:<VAR>:empty` | `$<VAR> == ""` | `empty` |
| `probe:<VAR>:value` | `$<VAR>` | `value` |

The three are mutually exclusive and cover every state: `$VAR == null` is true only for an
undefined variable, a variable defined as `""` is not `null`, and the bare `$VAR` form is
documented as "defined and not empty". A job whose rules all fail is not created at all - it is
absent from `GET /pipelines/:pid/jobs` rather than present as `skipped`.

**Why three and not the single `== null`.** With one probe, "job absent" means "the variable is
defined" *or* "the measurement did not happen" - a config rejected, a pipeline truncated by the
instance's job limit - and the two are indistinguishable in the file. With the triad, exactly one
of three has to be present per variable; the tool enforces that per run and
`TestPresenceMatrix` enforces the shape it implies per golden. It also answers in data the
distinction §11.4 states in words: «нет» означает **не определена**, а не «пустая».

The config is generated from the variable table rather than written by hand: the question is
mechanical and the file is three hundred jobs long. Every probe carries `script: ["true"]`,
because `script:` is mandatory even for a job that can never run. One anchor job per pipeline
(`probe:anchor`, gated on `$CI_PIPELINE_SOURCE == "<ci_source>"`) confirms the pipeline exists and
is the source that was asked for - and, for `mr`, is what makes GitLab create a merge request
pipeline at all.

## The matrix was taken with an object of a given content

Presence is a function of **two** axes, not one: the source of the pipeline and what the object
the pipeline runs for actually carries. `app/models/merge_request.rb#predefined_variables` adds
`CI_MERGE_REQUEST_LABELS` under `if labels.present?`, `_MILESTONE` under `if milestone`,
`_ASSIGNEES` under `if assignees.present?` and `_APPROVED` under `if approved?` - the variable is
not put into the collection at all, so a merge request with no labels leaves it **undefined**
rather than empty. The documentation says the same in words: "Only available if the merge request
has at least one label". A column of a source cannot decide those cells, and the corpus counts
them as **conditional** instead of comparing them (ADR-0085).

What the fixture holds is therefore part of the answer. The measurement above was taken with:

- a **service merge request with nothing filled in**: no labels, no milestone, no assignee, no
  description, no approval. Hence `CI_MERGE_REQUEST_LABELS`, `_MILESTONE`, `_ASSIGNEES`,
  `_APPROVED` and `_DESCRIPTION` are `undefined` even in the `mr` column, and the first four are
  the conditional cells of SPEC §11.4;
- a **one-line commit message**, so `CI_COMMIT_DESCRIPTION` is `empty` in all nine scenarios: GitLab
  defines it as everything after the first line, which here is the empty string. That is a
  statement about the fixture and not about the source;
- **probe jobs with no `environment:`**, so all six `CI_ENVIRONMENT_*` (`_NAME`, `_ACTION`, `_ID`, `_SLUG`, `_TIER`, `_URL`) are
  undefined everywhere. They depend on the job, not on the source; what `environment:` makes visible to
  `rules:if` is the job composition case `push.environment-rules` in `testdata/jobs/`
  ([ADR-0386](../../docs/adr/0386-okruzhenie-dzhoby-v-rules-if-kejs-sostava-dzhob-a-ne-presence.md)), not a column here.

Re-taking the matrix against a merge request that carries labels would flip four cells from
`undefined` to `value` without any behaviour having changed - which is exactly why those cells are
not compared to the spec, and why they are still **printed as a number** rather than dropped.

One more thing the matrix does not claim: it is about the moment `rules` are evaluated, not about
the environment of a runner, which is wider. `CI_RUNNER_*`, `CI_JOB_ID`, `CI_JOB_TOKEN`,
`CI_PIPELINE_ID` and `CI_REGISTRY*` are measured undefined in all nine scenarios; that is the
expected answer for this question and not a gap in the measurement.

## Layout

```
testdata/presence/README.md      this file: the corpus and its Sources table
testdata/presence/<source>.json  the matrix of one source
```

No `input/` directory: the config is generated, and the variable list plus the `kinds` inside the
file say exactly what was asked. SPEC §17 lists `presence/<source>.json` and nothing else here.

```jsonc
{
  "signature": {
    "source": "mr",                     // scenario key, = the file name
    "ci_source": "merge_request_event",  // CI_PIPELINE_SOURCE as GitLab reports it
    "ref": "oracle-mr-src",
    "instance": {"version": "18.11.9", "revision": "7d3d034bc81"}
  },
  "kinds": ["null", "empty", "value"],
  "variables": [
    {"name": "CI_COMMIT_BRANCH", "state": "undefined"},
    {"name": "CI_COMMIT_DESCRIPTION", "state": "empty"},
    {"name": "CI_COMMIT_REF_NAME", "state": "value"}
  ]
}
```

Sorted by name. No timestamp, no pipeline id, no sha: they identify the run and not the answer,
and a golden that rewrites itself on every run has a diff nobody reads. A diff here therefore
means the **behaviour changed**, which is the only reason to look at one.

`<source>.json` is never written or edited by hand (SPEC §18.1). A matrix written by hand proves
that the code does what its author meant, not what GitLab does
([ADR-0046](../../docs/adr/0046-orakul-do-pervoy-fazy.md)). A source whose matrix has not been
taken is marked `TODO: oracle` in the table below and its test gives an explicit `t.Skip`.

## Bytes

`.gitattributes` keeps `testdata/** -text`: git normalises nothing here, on `add` or on
`checkout`. `<source>.json` is committed exactly as the tool wrote it - no reopening in an editor,
no added trailing newline, no re-encoding.

## The version gate

Every matrix is signed with the version of the instance. The test compares that signature with
`gitlabver.OracleInstance()` - the version of the pinned instance - and, on a mismatch, **skips
the source with an explicit `t.Skip`** naming both versions
([ADR-0021](../../docs/adr/0021-tselevaya-versiya-gitlab.md),
[ADR-0082](../../docs/adr/0082-geyt-primenimosti-po-versii-instansa.md)). It is not compared with
the target version `gitlabver.LatestKnown()`: a matrix can only come from the pinned instance, so
gating it on how far glci has been written against GitLab would make every matrix inapplicable.
Change the instance version - re-take the matrices.

## What the corpus checks besides the consumer

The consumer of the matrix is `internal/vars/presence.go`: the presence filter that `vars.Synthesize`
applies to the full set of predefined variables (ADR-0019), and every applicable matrix is
compared with what it produces, cell by cell. Three things are checked on top of that comparison,
and none of them needs the consumer:

- **the file describes the measurement it claims**: the signature names the source of its own file
  name, `ci_source` and `ref` follow from that source, the `kinds` are the full triad, the names
  are sorted and unique and every state is one of the three verdicts;
- **the sources agree with each other**: the set of probed names must be identical in every matrix
  taken. A different set means the variable table changed between runs and the matrix on disk is
  glued together from two different questions;
- **SPEC §11.4 agrees with the instance**: the ten rows of that table are an assertion about
  GitLab written before any matrix existed, and a matrix is the only thing that can contradict
  them. When they disagree the instance is right by construction (SPEC §18.1) - **the table in the
  spec is what gets fixed**, not the test and not the golden. The two starred rows are checked by
  the names they expand to, since a probe measures a name and not a pattern; the
  `CI_COMMIT_BEFORE_SHA` row is checked as "defined", because there the source decides the
  **value** - forty zeros - and not the presence, and a presence matrix cannot see the difference.
  The four cells the content of the merge request decides are **counted and not compared**, in the
  `mr` column only: outside a merge request pipeline there is no object to carry a label, so those
  cells are «нет» like any other and are held to it.

## Sources

**The table is the record of the state of this corpus, and this prose is not.** The `State` cell of
every row is held against the bytes by `TestEveryPresenceSourceIsListed`: a source without
`<source>.json` must be marked `TODO: oracle`, and a source with one must name the instance version
its signature carries ([ADR-0021](../../docs/adr/0021-tselevaya-versiya-gitlab.md),
[ADR-0082](../../docs/adr/0082-geyt-primenimosti-po-versii-instansa.md)). A sentence counting
matrices goes stale the day one is taken and cannot be made to fail; a row that lies fails the test.

Nine scenarios cover eight of the nineteen sources of SPEC §7.2 and every column of the table
of SPEC §11.4: a tag pipeline reports `CI_PIPELINE_SOURCE=push`, so `tag` is a scenario told
apart by its ref, not a source of its own. `trigger`, `parent_pipeline`, `pipeline` and `web` are
measured on a branch only: on a tag ref they count as not measured. The other eleven sources
have no matrix by decision (ADR-0017), not by omission, and SPEC §11.4 says an unmeasured source
is marked as imprecise and `glci vars` prints a line about it.

| Source | CI_PIPELINE_SOURCE | Ref | What its column answers | State |
|---|---|---|---|---|
| `push` | `push` | `oracle-push` | the baseline column: `CI_COMMIT_BRANCH` defined, `CI_COMMIT_TAG` not | taken, 18.11.9 |
| `tag` | `push` | `oracle-t-*` | that a tag pipeline drops `CI_COMMIT_BRANCH` and gains `CI_COMMIT_TAG` while still reporting source `push` | taken, 18.11.9 |
| `mr` | `merge_request_event` | `oracle-mr-src` | the column `dry_run` cannot reach: `CI_MERGE_REQUEST_*` defined, `CI_COMMIT_BRANCH` not | taken, 18.11.9 |
| `schedule` | `schedule` | `oracle-schedule` | that a scheduled pipeline keeps `CI_COMMIT_BRANCH` and defines no merge request variables | taken, 18.11.9 |
| `api` | `api` | `oracle-api` | the `web / api` column of SPEC §11.4, and that `CI_PIPELINE_TRIGGERED` is undefined outside `source: trigger` | taken, 18.11.9 |
| `trigger` | `trigger` | `oracle-trigger` | that `CI_PIPELINE_TRIGGERED`, `CI_TRIGGER_SHORT_TOKEN` and `TRIGGER_PAYLOAD` are defined only here; a pipeline started with a trigger token | taken, 18.11.9 |
| `parent_pipeline` | `parent_pipeline` | `oracle-parent` | that `CI_UPSTREAM_PIPELINE_ID`, `CI_UPSTREAM_PROJECT_ID` and `CI_UPSTREAM_JOB_ID` are defined in a child pipeline (`trigger: include:`) | taken, 18.11.9 |
| `pipeline` | `pipeline` | `oracle-pipeline` | the same three `CI_UPSTREAM_*` for a multi-project downstream (`trigger: project:`), taken in a second project of the stand | taken, 18.11.9 |
| `web` | `web` | `oracle-web` | the other half of the `web / api` column: the Run pipeline form, taken through a signed-in session of a throwaway user | taken, 18.11.9 |

The offline side is `TestPresenceMatrix` in
[tools/corpus/presence_test.go](../../tools/corpus/presence_test.go). How many sources are taken
and how many cells of the spec were held against them is printed, not written down here -
`presence matrix: N/M sources, K mismatches (S skipped); SPEC §11.4: C cells checked, D
disagreements, X conditional cells, U unprobed rows` - and a skip is counted as a skip and never
as a pass. `X` counts the cells the content of the object decides: measured, deliberately not
compared, and never silently missing from the metric.

## Adding a source

1. Add the scenario key to `presenceSources` in `tools/corpus/presence_test.go` and a row to the
   table above, in the state `TODO: oracle`.
2. Teach `tools/oracle` how to create a pipeline of that source, if it does not know already.
3. Run `go run ./tools/oracle -level 2 -presence -source <source>`; it writes
   `testdata/presence/<source>.json`.
4. Edit nothing in the matrix. Check that `git status` shows no line-ending changes and that the
   version in the signature matches the version of the pinned instance, or the source will be
   skipped: it stays in `M` and in `S`, but it stops counting towards `N`.
5. Change the `State` cell to `taken, <version>`. `TestEveryPresenceSourceIsListed` holds the cell
   against the bytes both ways, so a row that keeps the mark over a matrix, or names another
   version than the signature, is a red test and not a stale sentence.
6. Extend the column of `specPresenceTable` if the new source is a column of SPEC §11.4; if it is
   not, the row of the spec table has no cell for it and the test says so.
