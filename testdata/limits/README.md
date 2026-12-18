# Instance limits: the eight defaults of SPEC §9.9, read off the pinned instance

Recorded here is what a **stock instance of the pinned version** answers for the eight keys of the
`gitlab.limits` section: `ci_max_includes`, `ci_needs_size_limit`, `ci_max_total_yaml_size_bytes`,
`dotenv_variables`, `dotenv_size` and `max_artifacts_size`
(SPEC §9.9, §9.3.1, the open question of SPEC §23 item 4). One file, no cases: the eight numbers come
from one run of two requests.

It is **not** the parity point. The P5/P6 snapshot lives in `testdata/resolve/`, is compared with
`merged_yaml` and goes through `report/canon.go`; nothing here is ever compared with `merged_yaml`,
and `canon.go` has no part in it. It is not a level 2 corpus either - `testdata/jobs/` and
`testdata/presence/` are about real pipelines, and no pipeline is created here at all: no ref is
pushed, no job is composed, nothing is scheduled.

`ci/lint` cannot answer this question in any form. The numbers live behind the **admin API** -
`GET /api/v4/application/settings` and `GET /api/v4/application/plan_limits` - and a linting
endpoint has no opinion about them. Both endpoints are administrative, which is why the token of
the oracle is the one of `root` (`docs/oracle-setup.md`). What a non-admin token gets there has not
been measured here and is not claimed - the reading was taken with an admin one, and a user who
cannot read the settings of their instance is exactly the case SPEC §9.9 leaves the manual
`gitlab.limits` entry for.

## Reading the limits

```
go run ./tools/oracle -limits
```

The instance is the pinned self-hosted `gitlab/gitlab-ce` of
[ADR-0061](../../docs/adr/0061-instans-orakula.md); coordinates come from `tools/oracle/.env`
([ADR-0074](../../docs/adr/0074-koordinaty-orakula-ne-v-local-yml.md)). `-limits` asks the instance
about itself, so it takes no `-case`, no `-source` and no ref.

## They stay defaults, and that is the whole point

`ci_max_includes` and `ci_needs_size_limit` are administrator settings: a hardcoded number lies on
every corporate instance ([ADR-0021](../../docs/adr/0021-tselevaya-versiya-gitlab.md), SPEC §9.9).
What lives in the code is therefore a **default** - what glci falls back to when the project stated
nothing - and the effective values come from `gitlab.limits` of `config.yml` (SPEC §6.1).

So this reading does not decide what glci enforces. It decides what a number in
`gitlabver.LimitDefaults()` is worth: before it, eight numbers copied from the documentation; after
it, eight numbers a live instance of a known version answered, each carrying the file and the
version in its provenance line (ARCHITECTURE §2). When the two disagree, the instance is the
authority (SPEC §18.1, [ADR-0046](../../docs/adr/0046-orakul-do-pervoy-fazy.md)) and **the
documented default is what gets fixed** - not this golden, not the test.

## The three classes of SPEC §9.9

| Class | What is in it | Where it comes from |
|---|---|---|
| `instance_setting` | `ci_max_includes`, `ci_max_total_yaml_size_bytes`, `max_artifacts_size`, `max_yaml_size_bytes`, `max_yaml_depth` | `GET /api/v4/application/settings`, one response for all of them |
| `plan_limit` | `ci_needs_size_limit`, `dotenv_variables`, `dotenv_size` | **a second request**, `GET /api/v4/application/plan_limits`; the field is absent from `application/settings` entirely |
| `code_constant` | the combination limit of `parallel:matrix`, 200 | no endpoint at all: the same on every instance of one version, so it is not a key of `gitlab.limits` and is **not a row of this golden** ([ADR-0021](../../docs/adr/0021-tselevaya-versiya-gitlab.md)) |

The middle row is the fact the specification itself got wrong before it was checked against the
sources, so the golden records the **endpoint that answered** next to the class. Waiting for
`ci_needs_size_limit` in the settings response means reading an empty value, and an empty value
arrives as a zero - which `gitlabver.Limits` reads as "not stated" and fills back in with the
number the instance may not use at all. `TestInstanceLimits` refuses a zero and refuses a
class/endpoint pair that cannot have happened.

## Layout

```
testdata/limits/README.md      this file: the corpus and its Limits table
testdata/limits/instance.json  the reading: eight keys, signed with the version of the instance
```

No `input/` directory and no per-key files: nothing is sent to the instance, and splitting the
eight keys across files would let two of them be read at different times on different instances.

```jsonc
{
  "signature": {
    "instance": {"version": "18.11.9", "revision": "7d3d034bc81"},
    "taken_at": "2026-08-17T00:00:00Z"
  },
  "limits": [
    {"key": "ci_max_includes", "class": "instance_setting",
     "endpoint": "/api/v4/application/settings", "value": 150},
    {"key": "ci_needs_size_limit", "class": "plan_limit",
     "endpoint": "/api/v4/application/plan_limits", "value": 50},
    {"key": "ci_max_total_yaml_size_bytes", "class": "instance_setting",
     "endpoint": "/api/v4/application/settings", "value": 314572800},
    {"key": "dotenv_variables", "class": "plan_limit",
     "endpoint": "/api/v4/application/plan_limits", "value": 20},
    {"key": "dotenv_size", "class": "plan_limit",
     "endpoint": "/api/v4/application/plan_limits", "value": 5120},
    {"key": "max_artifacts_size", "class": "instance_setting",
     "endpoint": "/api/v4/application/settings", "value": 100}
  ]
}
```

The keys are in the order SPEC §9.9 lists them, which is the order of `gitlabver.LimitDefaults()`.
Both sides write that order rather than iterating a map, because a golden that re-sorts itself on
every run has a diff nobody can read - and a diff here means the **instance changed**, which is the
only reason to look at one.

`taken_at` is the one field that identifies the run, and it is here on purpose: unlike the presence
matrix, whose answer follows from the version of GitLab, a limit is a setting an administrator can
change at any moment, so "as of when" is part of the claim. Nothing else about the run is recorded.

`instance.json` is never written or edited by hand (SPEC §18.1). A number written by hand proves
that the code says what its author meant, not what the instance answers
([ADR-0046](../../docs/adr/0046-orakul-do-pervoy-fazy.md)). A reading that has not been taken is
marked `TODO: oracle` in the table below, and `TestInstanceLimits` gives an explicit `t.Skip`
instead of comparing against a number somebody typed.

## Bytes

`.gitattributes` keeps `testdata/** -text`: git normalises nothing here, on `add` or on `checkout`.
`instance.json` is committed exactly as the tool wrote it - no reopening in an editor, no added
trailing newline, no re-encoding.

## The version gate

The reading is signed with the version of the instance. The test compares that signature with
`gitlabver.OracleInstance()` - the version of the **pinned instance** - and, on a mismatch, skips
with an explicit `t.Skip` naming both versions
([ADR-0021](../../docs/adr/0021-tselevaya-versiya-gitlab.md),
[ADR-0082](../../docs/adr/0082-geyt-primenimosti-po-versii-instansa.md)). It is not compared with
the target version `gitlabver.LatestKnown()`: a reading can only come from the pinned instance, so
gating it on how far glci has been written against GitLab would make every reading inapplicable.
Limits move between releases - `ci_max_total_yaml_size_bytes` changed in 17.3 - so changing the
instance version means reading them again.

## What the corpus checks

- **the file describes a reading that happened**: every key is a key of `gitlab.limits`, every class
  is one of the two read from an API, the endpoint matches the class, no key is answered twice, the
  rows are in the order of the code table, and no value is zero or negative;
- **the numbers agree with `gitlabver.LimitDefaults()`**: key, class and number, one row at a time.
  A key with no row is counted as unread rather than as agreement;
- **every default names its reading**: after the take, the `Source` line of each of the eight has to
  name `testdata/limits/instance.json` and the instance version, or "the default was taken from the
  oracle" is a claim with no trace (ARCHITECTURE §2).

The offline side is `TestInstanceLimits` in
[tools/corpus/limits_test.go](../../tools/corpus/limits_test.go). How many keys were compared is
printed, not written down here - `instance limits: N/M keys, K mismatches (S skipped)` - and a skip
is counted as a skip and never as a pass.

## Limits

**The table is the record of the state of this corpus, and this prose is not.** The `State` cell of
every row is held against the bytes by `TestEveryLimitIsListed`: while there is no `instance.json`
the cell must read `TODO: oracle`, and once there is one it must name the instance version the
signature carries ([ADR-0021](../../docs/adr/0021-tselevaya-versiya-gitlab.md),
[ADR-0082](../../docs/adr/0082-geyt-primenimosti-po-versii-instansa.md)). A sentence about how many
numbers are confirmed goes stale the day they are read and cannot be made to fail; a row that lies
fails the test.

The `Documented default` column is what the documentation says, which is what
`gitlabver.LimitDefaults()` holds until the reading replaces it. It is prose about the code and not
the record of the reading - the number that is compared is the one in `instance.json`.

| Key | Class | Endpoint | Documented default | State |
|---|---|---|---|---|
| `ci_max_includes` | `instance_setting` | `/api/v4/application/settings` | 150 files, not levels of nesting (SPEC §9.3) | taken, 18.11.9 |
| `ci_needs_size_limit` | `plan_limit` | `/api/v4/application/plan_limits` | 50 `needs` edges per job | taken, 18.11.9 |
| `ci_max_total_yaml_size_bytes` | `instance_setting` | `/api/v4/application/settings` | 314572800 = 2 MiB × 150, changed in 17.3 | taken, 18.11.9 |
| `dotenv_variables` | `plan_limit` | `/api/v4/application/plan_limits` | 20 variables per `artifacts:reports:dotenv` | taken, 18.11.9 |
| `dotenv_size` | `plan_limit` | `/api/v4/application/plan_limits` | 5120 bytes of the stored dotenv archive | taken, 18.11.9 |
| `max_artifacts_size` | `instance_setting` | `/api/v4/application/settings` | 100 megabytes of one job's artifacts | taken, 18.11.9 |
| `max_yaml_size_bytes` | `instance_setting` | `/api/v4/application/settings` | 2097152 = 2 MiB per YAML document, 1 MiB before 17.3 | taken, 18.11.9 |
| `max_yaml_depth` | `instance_setting` | `/api/v4/application/settings` | 100 levels of nesting per YAML document | taken, 18.11.9 |

## Adding a key

1. Add the key to `gitlabver.LimitDefaults()` with its class and its provenance, and a row to the
   table above in the state `TODO: oracle`. `TestEveryLimitIsListed` holds the two lists against
   each other, so a key in one and not the other is a red test.
2. Teach `tools/oracle -limits` which endpoint answers for it, if it is not one of the two already.
3. Run `go run ./tools/oracle -limits`; it rewrites `testdata/limits/instance.json`.
4. Edit nothing in the reading. Check that `git status` shows no line-ending changes and that the
   version in the signature matches the version of the pinned instance, or the whole reading is
   skipped: the keys stay in `M` and in `S`, but they stop counting towards `N`.
5. Change the `State` cell to `taken, <version>` and put the file and the version into the `Source`
   line of the default. Both are held to the bytes, so a row that keeps the mark over a reading, or
   a provenance that still says "to be confirmed", is a red test and not a stale sentence.
