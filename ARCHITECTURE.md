# glci code architecture

This document describes how the glci code is organized: axes of evolution and where each change
goes, layers and the direction of dependencies, ports, the error model, registry tables, and
dependencies with their exit cost. It covers the contracts between packages, the extension
points, and the rules that tests and the linter check mechanically. References like `§5.3` point
to sections of this document.

**All code, comments, error messages and names are in English.**

## 1. What the architecture is for

GitLab CI/CD is a moving target. Over the life of the tool, all of these will happen:

| Kind of change | Frequency | Examples already known |
|---|---|---|
| new job or top-level key | every GitLab release | `run:` (17.4), `manual_confirmation` (17.0), `identity`, `pages:` as a key |
| new accepted form of an existing key | often | `cache:` object → list, `pull_policy` scalar → list, `image:docker:` |
| new form or option of `include` | less often | `include:component`, `inputs:`, `rules:` on include |
| new operator or literal in `rules:if` | rarely, but it breaks the lexer | unary `!` (18.11) |
| new predefined variable / new `CI_PIPELINE_SOURCE` | every release | `CI_MERGE_REQUEST_*`, new pipeline sources |
| new `$[[ ]]` interpolation function | rarely | `posix_escape`, `split` |
| new instance limit | rarely | `ci_max_includes`, `ci_needs_size_limit` |
| **semantics change without a syntax change** | rarely, but expensive | `!~` with a non-regex right side, `allow_failure` with `when: manual` |

Hence the requirement that everything else serves:

> **Every kind of change must have exactly one place to edit and exactly one test that turns red
> when that edit is missed.**

Anything that looks like "add a key, then fix the parser, the model, the validator, the dumper,
the TUI and the JSON" is an architectural defect, and it gets fixed before there are many keys.

### 1.1 How this is achieved: four techniques

1. **Data instead of code.** The key dictionary, the feature table, the check registry, the
   predefined table and the operator table are tables with a `since` field, not a `switch` over
   strings.
2. **Registries instead of branches.** Include loaders, executors, output formatters and resolver
   phases are registered in the one place where the object graph is assembled (`internal/app`),
   not through `init()` and not through a `switch` inside the logic.
3. **The version is a cross-cutting service, not a constant.** Any version-dependent behavior
   asks `gitlabver.Features`, and no other code compares versions.
4. **Code boundaries are test boundaries.** `depguard` enforces the layers; a coverage test over
   real configs enforces the key dictionary; a completeness test enforces the check registry.

### 1.2 What the architecture deliberately does not do

| Rejected | Why |
|---|---|
| plugins (Go plugin / WASM / Lua) | they extend the wrong thing: GitLab changes the **dictionary**, not the algorithm. Plugins bring an ABI, cross-compilation and a hole in the trust model for a task that one table row solves |
| a DI framework (wire/fx/dig) | the dependency graph is one assembly file of about 200 lines; a framework swaps an explicit call for an implicit one and gains nothing |
| reflective YAML-to-struct mapping as a way to validate | strictness does not carry into custom `UnmarshalYAML`, and errors arrive without a position. Validation walks the **tree**; typing is a separate step |
| a "universal" abstraction layer over CI systems (GitHub Actions and the like) | a non-goal. An abstraction for a second backend that will never exist makes every change to the first one more expensive |
| global state, `init()` registration, singletons | breaks parallel tests and the profile matrix, where several resolves live in one process |

## 2. Axes of evolution: where to edit what

The main table of the document. The "test" column names what turns red if the edit is forgotten.

| Change in GitLab | Place to edit | Test that turns red |
|---|---|---|
| new job key, no semantics needed | one entry in the key dictionary (`state: accepted`, `since: X.Y`) | test on real configs: the key must not be `unknown` |
| new key, semantics needed | dictionary entry (`supported`) + field in `model.Job` + branch in `typed.go` | golden resolve case + test "every model field is covered by the dictionary" |
| new form of an existing key | `Form` in the dictionary entry + `UnmarshalYAML` of the polymorphic type | table test of forms in `schema` |
| new `include` form | a new `include.Fetcher` + registration in `app` | golden case + completeness test of the form registry |
| new `rules:if` operator | a token in the token table + an AST node + a feature entry with `since` | `testdata/rules/cases.yaml` + test "operator behind a version gate" |
| new predefined variable | a row in the `vars/predefined` table + a column in the presence matrix | `testdata/presence/<source>.json`, recorded from a GitLab instance |
| new `CI_PIPELINE_SOURCE` | a value in `profile` + a presence matrix column | source completeness test |
| new `$[[ ]]` function | an entry in the interpolation function table + `since` | golden `spec:inputs` case |
| new instance limit | a field in `gitlabver.Limits` + a default signed with a version | test "a limit default has a source: instance or docs" |
| new check | an entry in the `check` registry + a `Run` function | registry completeness test, ID uniqueness test |
| semantics change on existing syntax | a golden case **before** the code change | parity test: divergences as a number |
| new target GitLab version | `since`/`deprecated_in` in the affected entries | test "severity and the set of IDs do not depend on the version" |
| child pipeline `trigger:include`, recursive resolve | `internal/app/downstream.go` (a hook on `PhaseGraph`/`PhaseTyped`, no new phases) | end-to-end `Lint` test of a child config, `internal/check/jobs_downstream_test.go` |
| new execution runtime | an `exec.Executor` implementation + registration | executor contract test (shared by all implementations; `internal/exec/exectest.Contract`) |

A change that fits no row needs its own architectural decision; do not scatter `if` statements
across phases for it.

## 3. Layers and the direction of dependencies

```
                    cmd/glci  ──────────────────────────────┐
                        │                                   │
                   internal/cli        (cobra, flags, exit codes)
                        │
                   internal/app        THE ONLY place the object graph is assembled
                        │
        ┌───────────────┼───────────────┬──────────────┬─────────────┐
        ▼               ▼               ▼              ▼             ▼
     check/          resolve/*       profile/        exec/*        tui/
   (depends on all)  │                  │              │             │
        │            ▼                  │              ▼             │
        │      schema, rules,           │        transfer/, docker/  │
        │      vars, graph, model       │                            │
        └────────────┬──────────────────┴──────────────┬─────────────┘
                     ▼                                 ▼
              yamlutil, provenance
                     ▼
              errs, gitlabver, fsguard, model
                     ▼
              standard library + ≤ 10 external modules
```

The base layer split into two floors. The lower floor (`errs`, `gitlabver`, `fsguard`, `model`)
imports nothing from `internal/`. The upper floor (`yamlutil` and `provenance`) stands on the
lower one and only on it: `yamlutil` puts diagnostics into `errs.List` and names `model.Origin`
in the signatures of its mutators, and `provenance` records `model.Position`. The alternative,
duplicating `errs.List` and the position inside `yamlutil`, replaces one dependency with two
copies that drift apart silently.

There are exactly two floors, and there must not be a third: the list of allowed imports in
`.golangci.yml` is a signal just like the exception list in `report/canon.go`. A reason to let
`yamlutil` in somewhere else moves the layer boundary and is decided as a boundary move.

Rules checked mechanically:

| Rule | How it is checked |
|---|---|
| **only** `internal/yamlutil` imports the YAML library | `depguard` `yaml-only-in-yamlutil` |
| **only** `internal/fsguard` imports `bmatcuk/doublestar/v4`, and only for `ArtifactGlob`/`ArtifactMatch` | `depguard` `doublestar-only-in-fsguard` |
| the lower base floor (`errs`, `gitlabver`, `fsguard`, `model`) does not import `internal/*` | `depguard` `base-layer-sees-stdlib-only`: bans `github.com/kirg0/glci/internal` inside these packages |
| from `internal/*`, `yamlutil` sees only `errs` and `model` | `depguard` `yamlutil-allowed-internal`: an allow list of two packages, a ban on the rest of `internal` |
| from `internal/*`, `fixtures` sees only `config`, `errs` and `fsguard` | `depguard` `fixtures-allowed-internal`: an allow list of three packages, a ban on the rest of `internal` |
| from `internal/*`, `transfer` (packing artifacts and cache) sees only `errs`, `fsguard` and `model` | `depguard` `transfer-allowed-internal`: an allow list of three packages, a ban on the rest of `internal` |
| from `internal/*`, `baseline` sees only `model`: a domain package on the `graph` floor (composition snapshot, baseline format, comparison); the file and the event stream stay in `app` | `depguard` `baseline-allowed-internal`: an allow list of one package, a ban on the rest of `internal` |
| from `internal/*`, `agent` (the password agent: socket, protocol, peer identity, lifetime) sees only `config` | `depguard` `agent-allowed-internal`: an allow list of one package, a ban on the rest of `internal` |
| from `internal/*`, `provenance` sees only `model` | `depguard` `provenance-allowed-internal`: an allow list of one package, a ban on the rest of `internal` |
| `resolve/*` knows nothing about Docker and takes the HTTP client as an interface | `depguard` `resolve-knows-no-runtime`: bans `internal/exec/...`, `net/http` outside the adapter |
| `exec/*` knows nothing about YAML | `depguard` `exec-knows-no-yaml`: bans `yamlutil`, `schema` |
| `tui/*` knows about neither: it receives models and an event channel | `depguard` `tui-receives-models-only`: an allow list of `model`, `report`, `check` (types; review keeps it to types), `profile`, `events` (the stream), `testfs` (test helper); bans the rest of `internal`, `net/http`, `os/exec` |
| **only** `internal/tui` imports the TUI stack (`charm.land/*`, §12.1) | `depguard` `charm-only-in-tui`: bans `charm.land` and `github.com/charmbracelet/colorprofile` outside `internal/tui/**` |
| **only** `internal/tui` and `internal/report` measure text width; other packages print tables through `report.Columns` | `depguard` `cell-width-in-tui-and-report`: bans `github.com/charmbracelet/x/ansi` and `text/tabwriter` (it counts runes, not terminal cells) outside `internal/tui/**`, `internal/report/**` and `tools/**` |
| **only** `internal/exec/docker` imports the Docker SDK (`github.com/moby/moby`) (§10) | `depguard` `docker-sdk-only-in-exec-docker`: bans `github.com/moby/moby`, `github.com/docker/docker` and `github.com/containerd/errdefs` (the SDK error taxonomy) outside `internal/exec/docker/**`; the rule does not check the `docker` build tag on adapter files, review does (untagged: the subpackages `pathmap`, `registryauth` and `aliases.go`) |
| `internal/events` is a port: it carries the stream and produces nothing in it | `depguard` `events-is-a-port`: bans `internal/*` inside `internal/events` |
| `internal/secrets` uses the stdlib, `golang.org/x/*` and `internal/yamlutil` (the `secrets.enc` format), and nothing else from `internal/*` | `depguard` `secrets-sees-yamlutil-only`: an allow list of one package, bans the rest of `github.com/kirg0/glci/internal` inside `internal/secrets` |
| `internal/cli` does not reach resolve, execution or checks directly, only through `internal/app` | `depguard` `cli-goes-through-app`: bans `resolve`, `exec`, `check`, `parser`, `schema`, `yamlutil`, `agent` inside `internal/cli`; `cli` may import the pure `internal/graph` (it imports only `model`) to render the graph with `graph.WriteDOT`/`WriteMermaid`/`WriteASCII`, and the rule does not change |
| nobody depends on `check/*` | review |
| `cmd/glci` contains nothing but a call to `cli.Execute` | a test in `internal/cli` over the import list of package `main` |
| no `init()` with side effects and no global state variables | `gochecknoinits`, `gochecknoglobals` in golangci-lint |
| test dependencies (`go-cmp`) and the test helpers `internal/testfs`, `internal/testnet` do not reach the binary (§12.1) | `depguard` `test-deps-stay-in-tests`; `testfs` instead of `t.TempDir` is review |
| the only door to paths from YAML is `fsguard.ResolveInRepo` | `depguard`: `os.Open`/`os.ReadFile`/`filepath.Abs` are banned everywhere except `fsguard`, `config` and `parser` (the last is the door from disk: it reads a path but does not decide which one) |
| the only door to the outside world for checks is `Env.Resource` | `depguard` `check-has-one-door-outside`: bans `net/http`, `os/exec` inside `check/*` |
| network from `internal/check` goes only through `Env.Resource`/`Env.Dialer` | `forbidigo` `check-reaches-network-through-env`: `internal/check` (and its tests) does not call `net.Dial*`/`Listen*`/`Lookup*`/`Resolve*Addr`, does not build `net.Dialer`/`net.Resolver`, and does not touch `net.DefaultResolver`; `depguard` allows package `net` for the `net.Conn` type in the `Dialer` port |
| only `internal/app` builds the `net/http` adapter; other packages take the port | `depguard` `network-only-through-app`: bans `net/http` in `**/internal/**` except `internal/app` and tests |
| `net/http/httptest` only in tests | `depguard` `network-test-server-stays-in-tests`: banned outside `$test`; separate from the previous rule because `pkg` in `depguard` is a prefix |

**Packages added to the package tree** (justified here):

| Package | Purpose | Why it did not fit an existing one |
|---|---|---|
| `internal/errs` | `List`, `Error{Code,Msg,Pos,Hint}`, aggregation | every layer needs errors, `model` included; there is nowhere lower in the graph to put them |
| `internal/app` | graph assembly: registries, ports, phase order | otherwise the wiring spreads across `cli` and `check`, and tests have to bring up cobra |
| `internal/events` | `Sink`, event types, NDJSON writer | `report/` formats the **result**, while the event stream is needed during the run and the TUI consumes it |
| `internal/agent` | the process that keeps store keys between commands, and its client | `secrets` may not start processes and knows no operating system; in `app` the protocol could not be tested without the object graph |
| `internal/ports` (interfaces only) | `Clock`, `HTTP`, `Runtime`, `Git`, `Terminal` | interfaces declared by the consumer; otherwise they get duplicated in four packages |

The diagram above is the target, not a snapshot of the tree. Of the five packages in the table,
`internal/errs` and `internal/agent` exist, and since the first vertical slice (`glci lint`) so do `internal/app` and
`internal/events`: there was something to assemble (phases 1 → 2 → 3a → 3d → 4 → 8) and something
to exchange (the event stream). `internal/ports` appears when the ports get a second consumer. The
`cli-goes-through-app` rule no longer works ahead of time and now describes the facts:
`internal/cli` depends on cobra with pflag, `golang.org/x/term` and `x/sys`, `internal/app`,
`internal/events`, `internal/report`, `internal/tui`, the leaf packages `internal/errs`,
`internal/config`, `internal/graph`, `internal/secrets` and `internal/vars`, and the standard
library, and on no resolver package.

## 4. The core of evolution: data instead of code

### 4.1 The key dictionary (`internal/schema`)

The central extensibility artifact. One entry is one GitLab key:

```go
// internal/schema/keys.go      types and API, written by hand
// internal/schema/keys_gen.go  data only: go:generate from keys.yaml, never edited by hand
type Key struct {
    Path         string      // "job.artifacts.reports.junit", "top.workflow.rules"
    State        State       // Supported | Accepted; unknown is the absence of an entry
    Forms        Form        // FormScalar | FormSeq | FormMap (bit mask)
    Since        Version     // "17.4", the gate of §4.2
    DeprecatedIn Version     // zero version if there is no boundary
    RemovedIn    Version
    Freeform     bool        // names one level below are the author's; Children describe the level under one such name
    Element      string      // the server's name for one item in a diagnostic location: "rule" in jobs:build:rules:rule
    Children     []*Key      // nested schema
    Values       []string    // closed list of values, if it is closed (when, pull_policy)
    ValueText    ValueText   // style of the server text on a miss: one_of/pull_policy/unknown_value/retry
    ValueType    ValueType   // type the server's shared validator checks: string, array_of_strings, nested_array_of_strings, array_of_strings_or_string, array_of_integers_or_integer
    Attribute    bool        // judged as an attribute of the parent: "<parent> <key> should be ...", not "<location> config should be ..."
    Bridge       bool        // a key of a bridge job (one with trigger: or needs: and no script: or run:), checked against the bridge list
    BridgeValues []string    // the values a bridge accepts where they differ from Values (when without delayed)
    MaxLength    int         // longest accepted string in characters, 0 for no limit (workflow:name, 255)
    Doc          string      // one line to help the error message
    Note         string      // where the number came from, or why the key is accepted
}
```

The code differs from the first edition of this block in two places. `State` holds **two**
values, not three: `unknown` is the absence of an entry and cannot be written in `keys.yaml`, and
a zero `State` does not mean `supported`; the generator rejects it (more on this below). `Note` is
no longer only an explanation for `accepted`: it carries the **provenance of a number**. The
generator and a test reject a `since` without a source, because a number taken from memory is
exactly the error the version gate exists to prevent. Otherwise the field set matches the code.

Properties that keep the dictionary cheap to maintain:

- **The source of truth is data, not Go.** `internal/schema/keys.yaml` → `tools/schemagen`
  (`go:generate`) → `keys_gen.go`; types and API stay in the hand-written `keys.go`. Diffs of
  edits are readable, adding a key needs no Go skills, and the generator builds indexes for fast
  lookup by path. A test that regenerates the dictionary and compares the result byte for byte
  catches any drift between `keys.yaml` and `keys_gen.go`.
- **Every entry has had `since` from day one.** Adding the field to a 300-key dictionary later
  means rewriting the dictionary.
- **Three states**: `supported` / `accepted` / absent from the dictionary = `unknown`. A new
  GitLab key is added as `accepted` by default: the tool stops lying the same day, and semantics
  come when there is time. That is why the type has two: the third state cannot be expressed by
  construction, and `Lookup` answers for it.
- **The dictionary stores versions but does not compare them.** `Key.Gate()` hands the boundaries
  to `gitlabver`, which also words the verdict (§4.2). Otherwise version comparison starts in a
  second package, and `depguard` no longer sees it through the `semver` import.
- **Validation is a tree walk**, not a decoder. One pass gives the full list of violations with
  positions; `KnownFields` is not used anywhere. Reachability of an entry is a walk too: a key
  found by path but not attached to a parent does not exist for the validator.
- **Coverage test on real configs**: every key met in real configs must be in the dictionary. A
  red test means a new GitLab shipped.

### 4.2 Feature gate (`internal/gitlabver`)

```go
type Feature int

const (
    FeatUnaryNot Feature = iota   // rules:if "!", 18.11
    FeatInputsArray               // spec:inputs type: array, 16.11
    FeatRulesNeeds                // 16.2 (16.0 behind a flag)
    FeatIncludeComponent          // 16.3 (16.0 behind a flag)
    FeatComponentLatest           // ~latest, 16.11
    FeatManualConfirmation        // 17.0
    FeatInterpPosixEscape         // 18.6
    FeatInterpSplit               // 19.2, the same release removed ci_interpolation_split_function
    FeatRunKeyword                // run:, 17.4
    FeatNeedsSameStage            // needs: on a job of the same stage, 14.2
    // ...
)

type Target struct {
    Version Version
    Limits  Limits          // defaults recorded from an instance, override from gitlab.limits
    Source  TargetSource    // Unset | Flag | Config | CIServerVersion | LatestKnown
}

func (t Target) Supports(f Feature) bool
func (t Target) Since(f Feature) Version         // for the error text
func (t Target) MatrixLimit() int                // a GitLab code constant, not a gitlab.limits key
```

Rules:

- **No package except `gitlabver` compares versions.** `depguard` bans the `semver` import outside
  the package. Otherwise version branches spread, and "support for 16.x" can be neither verified
  nor dropped.
- The gate words error messages uniformly:
  `run: is available since GitLab 17.4, target version is 16.11`, not "unknown key".
- **Limits are not constants.** The code holds only defaults signed with the instance version; the
  effective ones come from `gitlab.limits`. Test: every default has a stated source.
- **A feature without an established `since` does not gate**: the zero version means "no
  boundary", not "the oldest", and `Supports` answers `true`. A guessed boundary rejects a working
  config. All ten features in the table have numbers now, each named with its source; the rule
  stays alive for features that come later and for a dictionary entry with an empty `since`. The
  reverse rule holds too: **a refusal with no version boundary does not become a table row**. A
  forward `needs` reference across stages is rejected on every release, so there is nothing to
  gate, and the answer went into the constant severity of `cfg.needs`, not into `Since`.
  The `since` of a feature behind a flag is the release in which the flag was removed.
- `SeverityAt(version gitlabver.Version)` has existed on checks from the start in a degenerate
  form: the set of IDs and severities does **not** depend on the version, but the extension point
  is reserved and covered by a test. The argument is typed for that reason: otherwise version
  comparison would begin with parsing a string outside this package.

### 4.3 Check registry (`internal/check`)

The check contract (`Check`, `Result`, `Fix`, `Env.Resource`) is the public API of the tool: IDs,
`Severity` and the set of IDs in the JSON stream are frozen. The code has the registry as data
(`ids.go`, `types.go`, `catalog.go`), `Registry.Register`/`Build`/`Plan` and the scheduler
(`registry.go`, `scheduler.go`), and `Env` with `Resource`, an in-memory cache and a per-host limit
(`resource.go`, `cache.go`).
Cache persistence: the storage port is declared here, the disk adapter is `internal/config`,
assembly is `app.NewCheckEnvFor`, and loading and saving are explicit `Env` methods.
A `Fix` in `Result.Fixes` only describes what would help. `app` carries it out after the input
form has been answered, so a check writes nothing to disk.
Group D (`secrets.go`): `sec.perms`, `sec.missing`, `sec.weak` and opening the store in
`sec.store` read `EnvOptions.Secrets` (`SecretsState`: the file, `Vault`, the open error; `app`
assembles it, and `Wipe` erases the password) and the `EnvOptions.OwnerOnly` port; `app` reads the
known `serial` from `.glci/secrets.serial`, and `check` does not write it.
The name `Registry` separates the check table from whoever runs it. The registry contract:

```go
type Registry struct{ /* ordered, immutable after Build */ }

func (r *Registry) Register(c Check)          // only from internal/app
func (r *Registry) Plan(sel Selection) []Step // topological sort by DependsOn, groups A–E
```

- **Every check ID is present from the first release**; unimplemented ones return
  `Skip/not_implemented`. So the set of `check_result` in JSON is stable across versions and the
  counters are comparable.
- **`Run` is a pure function of `Env`.** A check does not open a socket, read a file or start a
  process: everything goes through `Env.Resource(ctx, key, probe)`, which holds the cache, TTL,
  `--offline`, deduplication and timeouts. This also makes checks testable without a network: a
  fake `Env` is substituted.
- **`Resources()` declares intent before the run**: the plan ("what will be touched") and the
  offline-readiness estimate are built from it.
- Scheduler: topological sort by `DependsOn`, parallelism `min(8, NumCPU)`, network checks ≤ 4 per
  host (the per-host limit lives in `Env.Resource`). A blocking failure suppresses its
  **dependents**, not the next group. The code is the files `registry.go`/`scheduler.go` in
  `internal/check`, not a subpackage; event order is plan order, not completion order;
  `user_skipped` does not suppress dependents.

Adding a check is one entry plus one function. Nothing in `cli`, `report` or `tui` changes: the
checklist, JSON and JUnit are built by walking the registry.

### 4.4 Other tables

| Table | Package | What it gives |
|---|---|---|
| predefined variables + presence matrix by source | `vars` | adding a variable is one row; the matrix is recorded from a GitLab instance into `testdata/presence/<source>.json` |
| names GitLab Runner sets itself: feature flags with their defaults, the names it puts over the job variables | `vars` (`runner.go`) | a flag is one row, without `since`: the table follows the runner of the reference version; `var.undefined`, `var.shadow` and `run` read the same table |
| `rules:if` tokens and operators | `rules` | operator = token + node + `Feature`; parsing is a port of the shunting-yard `parser.rb`, about 300 lines, not recursive descent |
| `$[[ ]]` interpolation functions | `resolve/interp` | function = an entry `{name, arity, since, fn}` |
| `include` forms | `resolve/include` | form = a `Fetcher` implementation + a registry entry |
| include strategies | `resolve/strategy` | selection by `match`, rule order is data; `internal/resolve/strategy.go` exists, `internal/app/includeroute.go` turns `config.Include` into rules, and `internal/app` does not select a second time |
| reserved job names and top-level keys | `schema` | two lists, not literals in the code |

## 5. Resolver

### 5.1 Pipeline

The order of phases 1–12 is fixed and **is code**, not a convention:

```go
// internal/resolve
type Phase interface {
    ID() PhaseID                                   // phases 1..12, stable
    Run(ctx context.Context, st *State) errs.List  // errors are aggregated, the first one is not returned
}

type Pipeline struct {
    phases []Phase                      // fixed order, assembled in internal/app
    hooks  []Hook                       // observers of phase boundaries
}

type Hook interface {
    AfterPhase(id PhaseID, st *State)   // --form merged snapshot, timings, tracing
}
```

`Pipeline.Run` stops after the phase during which ctx was cancelled; the hooks of that phase still
run.

**The shape arrived together with phase 7**:
`Phase`, `Pipeline`, `Hook` and `State` live in `internal/resolve` (`pipeline.go`, `state.go`).
`resolveRun` in `internal/app` assembles a pipeline of eight phases, 1–8 (phases 9–12 only when
`stopAfter` is past `PhaseTyped`; `Lint` and `Dump` stop at phase 8, `app.ListVariables` at phase 9;
`app.List` runs phases 9–12), and runs it. The `--form merged` snapshot is taken by
`internal/app.mergedSnapshot`, a `resolve.Hook` implementation that picks the seam by the name
`resolve.PhaseReference`;
`dump --form merged` also stops the pipeline there (`PipelineOptions.StopAfter`), so that phase 8
diagnostics do not turn a correct snapshot into exit code 2.
There are no adapters: each phase is a type with `New*Phase`, an ID and `Run(ctx, *State)` in the
file of its phase (`parse.go`, `anchors.go`, `include.go`, `extends.go`, `reference.go`,
`defaults.go`, `globals.go`, `typed.go`), and `pipeline.go` holds only `Phase`, `Hook`,
`PipelineOptions`, `Pipeline`, `NewPipeline`, `Run`. The input of a phase is the fields of
`State`; anything external that `State` does not own comes through the phase constructor. `Parse`
and `ExpandAnchors` remain exported document functions: phase 3 applies them to every included
file, phases 1 and 2 to the root one. A phase takes provenance from `State.Prov`, a concrete
`*provenance.Builder`.
Phase 3 is one phase named `PhaseMerge`: 3a–3d run in one pass, with no seam inside.
**Injection of the edge stages sits inside `Run` of phase 5**, after the references step, and
cannot become a separate phase: a hook fires on boundaries, an injection on the far side of the
phase 5 boundary would miss the snapshot, and on the server it happens inside `build_config`, that
is, inside the parity point.
**The phase 5/6 seam must stay where it is** through any refactoring: there is nothing between the
snapshot hook and the application of defaults, and nothing can slip in there unnoticed. In the
`resolve.Phases()` registry this is held by `TestTheParityPointSeamIsBetweenReferenceAndDefaults`,
and in the list that `resolveRun` assembles, by `resolve.NewPipeline` itself: it refuses to
assemble a phase list that is not a subsequence of the registry (a phase out of place, a repeat,
an unregistered ID), and every `lint` and `dump` run returns that refusal.

**`app` assembles `rules.Base`** in one place (`internal/app/profile.go`, `changesBase`):
`Source`/`Tag` come from the predefined synthesis, not straight from the flags (consistency with
phase 10); `Repo` is `gitctx.Differ`, `nil` under `--no-git`; one `*rules.Changes` serves phases 9
and 10.

What this gives:

- **The parity snapshot is taken by a hook on the phase 5/6 boundary**, so the comparison point
  cannot move unnoticed.
- Budgets are measured per phase without editing the phases.
- `--explain` and tracing are hooks, not conditional branches inside phases.
- A new phase (if GitLab ever adds a processing stage) is a slice element, not a tangle of calls.

**Phases are pure:** input `*State`, output `errs.List` and a state mutation. Network only in
phase 3 and only through `ports.HTTP`/`ports.GitLabAPI`; the file system only through `fsguard`.

### 5.2 State and profile invariance

```go
type State struct {
    Tree     *yamlutil.Tree       // until phase 8: tree with tags and positions
    Prov     *provenance.Builder  // written in phases 3–7, read in phase 4 (§5.3), cannot be retrofitted
    Spec     *model.Spec
    Typed    *model.Pipeline      // from phase 8; phase 9 mutates it (pipeline and job variables)
    Workflow *model.WorkflowResult // from phase 9: Evaluated/Created, When, Decision, Variables, Name
    Jobs     []model.ResolvedJob  // seeded by phase 10 (instances, in Typed.Order), decided by phase 11 (excluded: Included=false); nil before phase 10
    Graph    *graph.Graph         // filled by phase 12; nil before it, when Jobs == nil, and when workflow created no pipeline
    IncludeReads IncludeReads     // written by phase 3: variable names, and whether the repository was read, when deciding on inclusion
    // Prof  *profile.Profile     // phases 10–12 only; arrives with internal/profile and --profile/--source/--ref
    Diag     errs.List
    Warnings errs.List            // diagnostics that do not make the config invalid

    File    string                // the name positions are reported under
    Source  []byte                // config bytes as read; only phase 1 reads it
    Specs   *yamlutil.SpecHeader  // the spec: header found by phase 1; phase 3b reads it
    Target  gitlabver.Target      // target version and its limits
}
```

The second block is what `internal/app` carried between calls before the pipeline existed; with a
common phase signature, everything that survives a phase boundary has to be named as a field.
`Prof` is not in the code: a field with nothing to fill it would have to be explained to every
reader.

- **Phase 9 is written, `Prof` is not:** its input (config variables, `Strict`, `rules.Changes`,
  `rules.Exists`) is options of the `NewWorkflowPhase` constructor, as with phase 3. Phase 9
  **mutates `Typed`**: it adds the variables of the matching rule to the root and to the jobs, and
  does not touch the tree or `Prov`. The phase is not idempotent, so a multi-profile run copies
  `Typed` after phase 8: `State.Fork()` returns a deep copy of `Typed`, written by type rather than
  by reflection (`resolve/forkcopy.go`, gate `TestForkSharesNoMemoryWithTheOriginal`); shared
  pointers stay shared (`Typed.Spec == Spec`), `Workflow`/`Jobs`/`Graph` are `nil`, and
  `Tree`/`Prov`/`Spec` are shared, since nobody writes them after phase 8.
- **Phase 10 (matrix) seeds `State.Jobs`:** one `ResolvedJob` per instance in `Typed.Order` (a job
  without `parallel` has one, `Instance == 0`), with expanded copies of `EffectiveNeeds` and
  `EffectiveDependencies`; it does not touch `Typed` and works even when phase 9 created no
  pipeline. Input: `NewMatrixPhase()`, no options. Phase 10 runs before phase 11 as in GitLab:
  instances exist before rules select them. It is not wired into `Lint`/`Dump`; `app.List` runs it.
- **Phase 11 (jobrules) does not mutate `Typed`:** it decides the instances phase 10 seeded, the
  result is the same `State.Jobs`, and the phase is idempotent. Input: options of the constructor
  `NewJobRulesPhase(JobRulesOptions{Variables, Changes, Exists})`; it reads
  `Ref`/`Tag`/`Source`/`ProjectPath`/`KubernetesActive` from the config's collection, not from
  YAML. It is not wired into `Lint`/`Dump`; `app.List` runs it.
- **Phase 12 (graph) builds `State.Graph`:** the algorithm is the pure `internal/graph` (it
  imports only `model`), the phase is `resolve/graph.go`, `PhaseGraph`. Nodes are the included
  jobs; edges follow effective `needs` (a DAG node) or all earlier stages (the rest); it does not
  reject a forward reference. Checks run on the full config (`undefined need`, a cycle) and per
  profile (limit, `job.needs.excluded`). It is not wired into `Lint`/`Dump`; `app.List` runs it,
  and the `pipeline_resolved` event is built from `State.Jobs` and `State.Graph`.
- Phases 1–8 do not depend on the profile and are computed **once** if the resolve is invariant.
  The detector does not parse `include`; it reads `State.IncludeReads`, written by phase 3: the
  intersection of the names read with the names that differ between profiles.
  `app.ResolveProfiles` computes phases 1–8 for the first profile and gives the rest a `Fork`; if
  the resolve is not invariant, phases 1–8 run per profile. Any new place where phase 3 reads a
  variable must write to `IncludeReads`. Hence the matrix costs ≤ 1.5 × one `check`.
- The phase 8 result cache is keyed by the config hash (`ScopeResolve`), not by profile.

### 5.3 Provenance is written, not computed

The tree mutation point requires provenance at the signature level:

```go
// internal/yamlutil
func (t *Tree) Set(path Path, n Node, o model.Origin) error
func (t *Tree) Merge(path Path, src Node, o model.Origin, mode MergeMode) error
func (t *Tree) SetSequence(path Path, n Node, o model.Origin, origins []model.Origin) error
```

The compiler will not let anyone forget to record provenance. `--explain`, the Config tab in the
TUI and readable error messages rely on it: all six merging phases write `Origin` the same way.

`SetSequence` is a second point next to `Set`, not a replacement for it. It is needed where a list
is rebuilt from elements of different origin (injecting edge stages) and one `o` for the whole
node is not enough: `origins[i]` gives the kind of element `i`, and `o` stays the kind of the key
itself.

The provenance sink is declared as an interface here as well (`provenance.Builder` satisfies it).
The two sides of `MergeMode` differ only in direction, and records go along the nodes of the
planted subtree and only onto what changed. Phase 7 is **not** a consumer of `MergeUnder`: a global
variable goes into the job by name as a whole, through `Set`, while the recursive `MergeUnder`
would add subkeys of the object form.

**From phase 4 the table is two-way: it is also read.** A tree node knows its line and column but
not its file, and `extends` must name the file in which the parent is declared; by phase 4 that
knowledge has been recorded by phase 3d and lives only in the table. The phase reads it through a
**narrow lookup interface declared on the consumer side** (`internal/resolve`), not through
`OriginSink`: `yamlutil` knows nothing about reading. The invariant in the section title holds:
reading **quotes what was recorded** rather than inferring provenance from the shape of the tree.
A named degradation: a sink without lookup and a lookup miss give the same result, provenance
falls back to the name of the current file; the behavior is declared and covered by a test.

**The provenance type lives in `model`, not in `provenance`**, otherwise the signature is
unreachable: by §3, `yamlutil` sees only `errs` and `model` from `internal/`, and the requirement
"provenance in the signature of the mutation point" would collide with a ban on importing exactly
the package that declares it. `model.Origin` is a value (source + position); `provenance` is a
table of such values and everything done with it.

### 5.4 Determinism

Divergences from GitLab cannot be localized if the order floats:

- the order of keys and jobs is stored explicitly (`Order []string` in `model.Pipeline`);
- ranging over a `map` without sorting in `resolve/*`, `report/*`, `graph/*` is banned (lint rule
  + review); everywhere it is either `Order` or `slices.Sorted`;
- the resolver is **one goroutine**. There is parallelism in include loading (a bounded pool) and
  in checks, but the tree is assembled sequentially: reproducibility is worth more than a hundred
  milliseconds.

## 6. Error model

```go
// internal/errs
type Error struct {
    Code string    // "cfg.spec", "inc.local"; the same as the check ID
    Msg  string    // English, one line, no trailing period; exceptions are texts that repeat the GitLab runner or server word for word
    Pos  Position  // file:line:col; mandatory for everything that came from YAML
    Hint string    // what to do; "available since GitLab X.Y" goes here too
}

type List struct{ Errs []Error }
```

- **A phase returns `List`, not `error`**. The main property of the tool is showing everything at
  once; a "return on the first error" style would later have to be reworked in all eight phases,
  and that is the only reason the error model came first and not later.
- `Code` is the same identifier as the check's. `--skip-checks`, `--fail-on`, the `id` field in
  JSON and grouping in the checklist come from that for free. **An empty `Code` is a valid
  state**: diagnostics from loading `config.yml` and `local.yml` are not check results and carry
  no registry ID; otherwise `--skip-checks` could switch off the trust gate.
- The mapping to exit codes 0–6 with priority `5 → 3 → 2 → 1 → 4 → 6 → 0` is **one table in
  `internal/cli`**, covered by a test against the per-command exit code matrix. No command returns
  a code directly.
- Panics are not used for control flow; recover happens only at the top level of a command, with
  an `error` event and code 5. The one exception is the check scheduler: it recovers the panic of
  each check (`Fail`, `check panicked: …`) so that one check does not destroy the results of the
  others.

## 7. Ports and adapters

The outside world enters the code through explicit interfaces declared by the consumer
(`internal/ports`). Every one has a test double; otherwise there is nothing to measure the
"`check` offline, cold cache < 5 s" budget with.

| Port | Core methods | Adapter | Test double |
|---|---|---|---|
| `FS` | `ResolveInRepo(root, path)`, `GlobInRepo(root, pattern string) ([]string, error)`, `FilesInRepo(root, dir string) ([]string, error)`, `ArtifactGlob(root, pattern string) ([]string, error)` and `ArtifactMatch(pattern, rel string) bool`: Runner grammar, shared sandbox | `internal/fsguard` | `fstest.MapFS` + traversal fixtures |
| `HTTP` | no shared port yet: `include:remote` takes the consumer port `resolve.Remote{Get(ctx, RemoteRequest{URL, Route}) (RemoteResponse, error)}`, `RemoteResponse{Body, Hops []RemoteHop{Scheme, Host}}` with a typed `resolve.RemoteError{Failure, Status, Attempts, Limit, Err}`, wired by `resolve.WithRemote`; the second consumer is `resolve.Project{Get(ctx, ProjectRequest{Project, Ref, File, Route}) (ProjectAnswer{Body, SHA}, error)}` with a typed `ProjectFailure`, wired by `resolve.WithProject`, adapter `internal/app/includeproject.go`; the same port also serves `include:component`, since a component file is `project`/`ref`/`file`, and the instance FQDN arrives as the `resolve.WithInstanceFQDN` option; the third is `resolve.Template{Get(ctx, TemplateRequest{Name, Version, Route}) ([]byte, error)}` with a typed `TemplateError`, wired by `resolve.WithTemplate`, adapter `internal/app/includetemplate.go`; the cache of downloaded includes is the decorator `internal/app/includecache.go` over the three ports (`component` through `Project`), installed in `includeSession.build`, and the resolver does not know about it; `Get(ctx, RemoteRequest) (Body, ETag, error)` once `ETag` appears | `net/http` with timeouts: `internal/app/includehttp.go` (assembled only in `internal/app/lint.go`) | `httptest.Server`, a fake `resolve.Remote` |
| `GitLabAPI` | `File(ctx, proj, ref, path)`, `Lint(ctx, yaml)`, `Settings(ctx)`; for now declared by the consumer in `internal/app`: `GetJSON(ctx, addr, token)` for the `init` limits; `internal/ports` appears with the second consumer | REST v4 (`net/http`, `internal/app/gitlabhttp.go`) | recorded responses, `httptest.Server` |
| `Git` | `Run(ctx, dir, args...)` (`Runner`, a consumer port); typed answers: `gitctx.Reader.Read(ctx)` (`Shallow`, `Detached`), `Reader.Changes` (dirty) and `Reader.Ignored` (`check-ignore`) for group A; the `rules:changes` base is the narrow consumer interface `rules.Repo{Commit, MergeBase, Changed}` declared in `internal/rules`; the commit files for `rules:exists` are `rules.Tree{Files}` in the same place | `internal/gitctx.CLI` (`os/exec` around `git`); `gitctx.Differ` is the same `Runner` behind `rules.Repo` and `rules.Tree`; `Differ` and `app.gitTracker` get ctx as a field at assembly because `rules.Repo`, `rules.Tree` and the `config` tracker take no ctx; `CLI` is `exec.CommandContext` with `WaitDelay` | a fake `Runner` that counts calls |
| `Runtime` | `Ping`, `ImageExists`, `Create`, `Exec`, `Copy*`; for now declared by the consumer in `internal/check` (`check.Runtime`, field `EnvOptions.Runtime`) with two methods, `Ping(ctx, endpoint string) (RuntimePing, error)` and `Info(ctx, endpoint string) (RuntimeInfo, error)`; the endpoint is an argument because autodetection pings candidates in turn | `internal/exec/docker` (`Open`/`Ping`/`Close`; `CreateJob` → `Session` for execution, not wired to `run`), wiring in `internal/app/wire_docker.go` | contract fake |
| `ImageRegistry` | `Manifest`, `Login`, `RateLimit`; a consumer port in `internal/check` (the name `Registry` is taken by the check registry); `Runtime` is extended with `ImageInspect(ctx, endpoint, ref, platform) (RuntimeImage, error)` and `RuntimeInfo{OSType, Architecture}` | `internal/app/registryhttp.go`: registry v2 over `net/http`, HEAD of the manifest; `ImageInspect` is `docker.Client.LocalImage` | a fake with preset answers |
| `StateStore` | `Load`, `Save` of network resource records; merging is the adapter's job (a consumer port in `internal/check`); the optional extension `RuntimeStateStore { LoadRuntime; SaveRuntime }` is found by a type assertion, and the adapter `glci` assembles does not implement it | `internal/config`: `state.json` under `flock`/`CreateFile`, merging in the adapter; `StateFile.LoadRuntime`/`SaveRuntime` | in-memory |
| `Clock` | `Now`, `Since` | system | fixed time (cache TTL, `checked_at`) |
| `Terminal` | size, TTY, VT mode, password input; declared now: `IsTerminal`, `ReadPassword(prompt)`, a consumer port in `internal/secrets/prompt.go` | `x/term`: `secrets.StdTerminal(ctx)`; on cancellation `ReadPassword` restores the terminal mode and returns the cancellation error | non-TTY path |
| `SecretStore` | `Open`, `Get`, `Set` | `internal/secrets` | in-memory |
| `KeyAgent` | `Key(ctx, id) ([]byte, error)`, `Keep(ctx, id, key) error`; a consumer port in `internal/app`; nil means no agent | `internal/agent.Client` over an AF_UNIX socket | in-memory map |

Two port decisions:

- **git is an external binary, not a library.** `env.git` already requires git in PATH, the git
  version affects `merge-base`, and `go-git` adds a large dependency tree to the binary budget to
  reproduce what is already installed. The price is parsing output, isolated in `gitctx`.
- **Every network operation takes a `context` and a timeout from the config**. A missing timeout
  is a review error: `check` in CI has no right to hang.

## 8. Concurrency and cancellation

| Place | Model | Limit |
|---|---|---|
| resolver, phases 1–12 | single-threaded | determinism |
| include loading (phase 3a) | worker pool | ≤ 4 network requests per host |
| checks within a group | `errgroup` + semaphore | `min(8, NumCPU)`, network ≤ 4 |
| `Env.Resource` | singleflight-like deduplication | one probe per `ResourceKey` per run |
| job execution | DAG scheduler: `exec.Schedule` | `--concurrency N` |
| TUI | one bubbletea model goroutine | external events go through the `events.Sink` channel |
| password agent | one goroutine per connection, one request per connection | 2 s per exchange on both sides; a 10 s tick checks the lifetime and a sleep of the machine |

Cancellation: `context` runs from `cmd` to the Docker socket. The root is `signal.NotifyContext`
on `os.Interrupt` and `SIGTERM` in `cli.Execute`; after the first signal the handler is removed,
and a second signal ends the process through the OS handler. The TUI installs no handler of its own
(`tea.WithoutSignalHandler`): in raw mode Ctrl-C is the exit key, and cancelling the parent ctx
closes the screen without an error. Every exported `app` function that reaches resolve, checks,
network or git takes `ctx` as its first parameter; there is no `context.TODO()` outside tests. An
adapter behind a consumer interface without ctx gets it at assembly. Ctrl-C → context cancellation
→ containers, networks and temporary files removed within 2 s. Cleanup is `defer` plus a separate
shutdown context with its own short timeout (otherwise the cancelled context would not let the
container be removed).

## 9. Output: events as a port

One event stream, four consumers. This breaks the "logic → presentation" coupling that usually
forces a TUI edit when a check is added.

```go
// internal/events
type Sink interface{ Emit(Event) }   // returns no error: output does not affect logic

type Event struct {
    Schema string      // "glci.v1", in every line
    Type   Type        // run_started, check_result, pipeline_resolved, job_log, ...
    TS     time.Time
    Data   any         // a typed struct per event type
}
```

Consumers: `events.NDJSON` (stdout/`--json PATH`, overwrite, not append; behind the
`events.Brief` filter for `--output json-brief`), `report.Plain`, `report.Pretty`, `tui`
(through a channel), `report.JUnit` (an aggregator at the end).

Compatibility rules: the schema is versioned; after 0.1 it changes **only by adding fields**; a
consumer ignores unknown events; nothing structured goes to stderr. A golden test on the stream of
a whole run checks this.

## 10. Execution and the binary budget

The `Session` interface and the `Phase` type are declared in `internal/exec`: `Run` and `Close`.
`Executor`, `CopyIn` and `CopyOut` are not declared: artifacts are restored on the host, and these
will be declared with the first consumer inside a container. `run` executes a job through the port
`app.JobRunner func(ctx, *model.ResolvedJob) error`: a job failure wraps `exec.ErrJobFailed`, and
any other error is the environment's; the real runner under the `docker` tag is the next phase.
The Docker implementation is `docker.Client.CreateJob` and `docker.Session`; after the last stage
`internal/app` calls `docker.Session.ReclaimWorkspace`, which returns the workspace tree to the
owner of its root through a short container from the job image, before artifacts and cache are
collected on the host; the shared contract test is `internal/exec/exectest.Contract`. The first seam to the runtime is the `check.Runtime`
port (§7); it makes it possible to write group A checks and the graph scheduler before the
executor exists.

The scheduler is `exec.Schedule(ctx, g, Plan{Concurrency, Jobs, After, NoDelay}, run)`: plain Go
over `graph.Graph`, with `RunJob` coming from outside. The decision "start the descendant or not"
is the pure function `decide` (`when.go`), the single place to edit for the `when` table, and
`JobPolicies` builds the policies from `ResolvedJob`.

The Docker SDK is a heavy tree (otel, containerd/errdefs, go-winio). Binary size budgets: 25 MiB
without the SDK, 60 MiB with it. Hence:

```
internal/exec/docker/…               the adapter, the only importer of the SDK; files behind //go:build docker,
                                     except the subpackages pathmap and registryauth and the file aliases.go (alias occupancy; alias derivation is exec.ServiceAliases, shared by run and svc.ports): untagged, stdlib only
internal/app/wire_docker.go          //go:build docker    adapter of the check.Runtime port over exec/docker
internal/app/wire_nodocker.go        //go:build !docker   stub port: error
                                     "the container runtime is not implemented in this build"
internal/check/runtime_docker.go     //go:build docker    const runtimeInBuild = true
internal/check/runtime_nodocker.go   //go:build !docker   const runtimeInBuild = false
```

The tag exists in `internal/check` too, but the SDK is not imported there: the constant
`runtimeInBuild` sets `Implemented` of the `env.runtime` row in the catalog, because
`Builder.Build` requires "`Implemented` ⇔ has `Run`".

Releases 0.1–0.3 build without the `docker` tag and fit in 25 MiB; 0.4+ build with it. The
project's own CI measures the size on every commit, and growth of more than 10 % in one commit
fails the job: it is an early signal, and cheaper to notice on the first import than at release.

**There are exactly two build configurations, and no editions are made from them.** The build
without the `docker` tag is the "validator without an executor", and it ships as a CI image, not as
a second binary with a different name. A third tag (say, "without TUI") was rejected by
measurement: the TUI stack costs 1.94 MiB, the whole saving of such a build is 2.2 MiB on a binary
four times under its budget, and the price would be a third cell in the CI matrix, a second
artifact name and an exit code matrix that depends on the edition. The command tree does not
depend on the build configuration at all: it is always the same, and the difference between the
builds shows only in the refusal text, "not in this release" versus "not in this build".

Podman has no separate code: it is the same Docker-compatible API, with differences in the
endpoint and in special cases; the special cases live in one file, `quirks.go`.

## 11. Testing as part of the architecture

| Level | What | Tool |
|---|---|---|
| units | `rules:if` lexer/parser, `vars.expand`, `fsguard`, `schema` | table tests, `testdata/rules/cases.yaml` |
| resolve golden files | `testdata/resolve/<case>/{input,expected.yml,oracle.json}` | comparison of canonicalized trees (`report/canon.go`) |
| parity | `dump --form merged` against `merged_yaml` from `ci/lint` | **a metric as a number**: `N/M cases, K divergences` |
| CLI | 18 commands, flags, exit codes, per-command exit code matrix | table tests over `runCLI`, the cobra command tree in process |
| architectural invariants | imports, layers, registry completeness, ID uniqueness | ordinary `go test` over `go/packages` in the owning package |
| TUI | `View()` snapshots at 80/120/200 columns, color pinned by `Depth` | `teatest/v2` + `x/exp/golden` in `internal/tui`, `go test ./internal/tui -update` |
| budgets | start, P1–P8, check hot and cold, matrix ratio, peak memory on testdata/bench/big.yml; linear parse of a 200 000-key mapping against a 50 000-key one | gate tests in internal/bench, run by task metrics without the race detector |

Three properties set this suite apart:

1. **Expected outputs are generated, not written by hand**: they are recorded through `ci/lint` of
   a pinned GitLab instance. An expected output is signed with the instance version, and on a
   **different instance version** it is marked inapplicable instead of being compared silently.
   The comparison uses `gitlabver.OracleInstance()`, not the target version: expected outputs are
   recorded only on the pinned instance, so a gate on the target version made every one of them
   inapplicable.
2. **Parity is printed as a number.** Green/red hides degradation; `K divergences` in the CI log
   shows the direction of movement.
3. **Growth of the exception lists in `report/canon.go` signals that the comparison point has
   moved**. It is watched like the binary size.

Separately: `.gitattributes` (`* text=auto eol=lf`, `testdata/** -text`) is set up **before the
first golden file**. Development happens on Windows, and the project tests CRLF and BOM; without
it git normalizes golden files, and the `cfg.crlf`/`cfg.bom` tests lie both ways.

## 12. Dependencies

Checked against the module proxy on 2026-07-30; Go 1.26.3.

### 12.1 Accepted

| Module | Version | Role | Isolated in | Exit cost |
|---|---|---|---|---|
| `github.com/spf13/cobra` (+`pflag`) | v1.10.2 | 18 commands, flags, completion and man page generation **as a build target** | `internal/cli` | medium; no alternative with the same coverage |
| `github.com/goccy/go-yaml` | v1.19.2, patched copy in `third_party/go-yaml` through `replace` | phase 1: tree, custom tags, anchors, **positions with the file name**, document stream | `internal/yamlutil` | 1 day, same facade; the copy changes its parser and scanner (notes below), and `go install …@version` fails until upstream ships the fix and the `replace` goes |
| `golang.org/x/crypto` | v0.54.0 | `argon2` (Argon2id), `chacha20poly1305.NewX` | `internal/secrets/crypto.go` | no replacement, and none needed |
| `golang.org/x/term` | v0.45.0 | master password input without echo, terminal size, terminal check on the command's writer | `secrets/prompt.go`, `tui`, `cli` | low |
| `golang.org/x/sys` | v0.47.0 | `windows.CreateFile`, security descriptors, `GetNamedSecurityInfo`/`SetNamedSecurityInfo`, `GetTokenUser`: owner-only permissions on `secrets.enc` on Windows; `unix.Statfs` / `windows.GetDiskFreeSpaceEx`: free space on the volume (`env.disk`); `GetConsoleMode`/`SetConsoleMode`: console VT mode; owner of the process at the other end of the agent socket (`GetsockoptUcred`, `GetsockoptXucred`, `WSAIoctl`) | `internal/config/perms_windows.go`, `internal/config/freespace_*.go`, `internal/cli/vt_windows.go`, `internal/agent/peer_*.go` (already transitive through `x/term`) | medium; raw advapi32 calls through `syscall`, like `kdfmem_windows.go` |
| `golang.org/x/sync` | latest | `errgroup`, `semaphore` for the check scheduler | `check`, `resolve/include` | trivial (30 lines of our own) |
| `github.com/Masterminds/semver/v3` | v3.5.0 | comparing GitLab versions and semver tags of components; **zero dependencies** | `internal/gitlabver` | low |
| `charm.land/bubbletea/v2` | v2.0.8 | TUI | `internal/tui` | high, but the TUI is isolated anyway |
| `charm.land/bubbles/v2` | v2.1.1 | list, table, viewport, textinput, spinner, help, key | `internal/tui` | goes with bubbletea |
| `charm.land/lipgloss/v2` | v2.0.5 | styles, color degradation (`theme.go`) | `internal/tui` | goes with bubbletea |
| `github.com/charmbracelet/colorprofile` | v0.4.3 | the program's color profile is pinned from `Options.Depth` | `internal/tui` | goes with bubbletea |
| `github.com/charmbracelet/x/ansi` | v0.11.7 | visible text of a job log line: strips escape sequences with the parser the renderer uses; width of text in terminal cells | `internal/tui`, `internal/report` | goes with bubbletea; in `internal/report` it is one function |
| `github.com/moby/moby/client` (+`moby/moby/api`, `containerd/errdefs`: classifier of client errors, `cerrdefs.IsNotFound`) | v0.6.3 / v1.57.0 | Docker/Podman API (0.4+) | `internal/exec/docker` | medium; rolling back to `docker/docker/client` is one adapter file |
| `github.com/opencontainers/image-spec` | v1.1.1 | `specs-go/v1.Platform` for `ContainerCreateOptions.Platform` (direct; it used to come transitively with the moby client) | `internal/exec/docker` | low; zero binary cost |
| image `registry.gitlab.com/gitlab-org/gitlab-runner/gitlab-runner-helper:<arch>-v18.11.4` (not a module: pulled from the network by any `run` with services) | v18.11.4, constant `runnerVersion` | service readiness probe, `health-check` | `internal/exec/docker/healthcheck.go` | tied to the runner version and to `registry.gitlab.com`, drifts against the target GitLab version; leaving means writing our own probe and losing the runner's semantics |
| `github.com/google/go-cmp` | v0.7.0 | diffs in tests (**only `_test.go`**) | tests | trivial |
| `github.com/charmbracelet/x/exp/teatest/v2` | v2.0.0-20261101151554-27ecf3e4d454 | TUI snapshots at 80/120/200 columns (**only `_test.go`**; `x/exp`, no stability guarantees) | `internal/tui` (tests) | low; our own harness over `Update`/`View` already exists |
| `github.com/charmbracelet/x/exp/golden` | v0.0.0-20251109135125-8916d276318f | snapshot golden files, the `-update` flag (**only `_test.go`**) | `internal/tui` (tests) | low |

Notes on the table rows, and on one row that is no longer there:

- **goccy/go-yaml has zero external dependencies** (checked against its `go.mod`). That removes
  half the objections to replacing the archived `yaml.v3` and fits the binary budget. The spike
  passed on v1.19.2: the positions criterion decided it, the other five were a draw.
  The spike left the `yamlutil` facade four obligations: `parser.AllowDuplicateMapKey()` on every
  parse; **collapsing duplicates right in the parse**, so that one occurrence goes out, the last
  one, at its own position, and the dropped ones become diagnostics in `errs.List` with positions
  (otherwise every `mapGet` has to honor "the last one wins", and losing that guarantee fails no
  test); stripping the BOM **before** parsing; and our own limits: nesting counted on lexer tokens
  before `parser.Parse` (the parser builds a node path by concatenation and is quadratic in depth),
  plus depth and node count in phase 2, because the library does not protect against a YAML bomb
  and `deepCopy` over the expanded tree never ends. The node budget covers the whole
  configuration, the root file and all its includes together. Upstream `parseMap` called itself
  once per sibling key, so a mapping cost quadratic time and a stack as deep as its key count;
  the patched copy walks the siblings in a loop, and 200 000 keys parse in under half a second
  instead of about 20 seconds. The copy also changes how properties and keys are parsed
  (`parser.go`, `token.go`, `context.go`, `node.go` and `scanner/scanner.go`): a tag with no value
  stands on an empty node, a core tag is taken over a node of any kind, more than one tag and one
  anchor on a node is refused to bound recursion, an anchor before `<<` belongs to that key, and a
  block mapping goes on after an entry whose key is an alias. `NOTICE` lists the same changes.
- **The table no longer has a glob library for `include:local`, and size was not the reason; for
  artifacts it came back** (`doublestar/v4` v4.10.4, only in `fsguard`: Runner expands
  `artifacts:paths` with it too). `doublestar/v4` used to be listed here as a dependency of
  `fsguard` for `**`; implementing `GlobInRepo` showed that GitLab **has no glob matcher at all**:
  the pattern is translated into a regular expression, so any glob library is a foreign language
  here, and approximating it produces divergences instead of saving work. The translation is our
  own, and the dependency left `go.mod` with `task tidy`. The measurement taken while the
  dependency was in the table: 20,480 bytes (20 KiB) over the baseline, `linux/amd64`,
  `-trimpath -ldflags='-s -w'`, two programs that differ by one import.
- **Masterminds/semver v3.5.0.** The dependency arrives in `go.mod` together with
  `internal/gitlabver`, the only place where versions are compared (§4.2); the `depguard` rule
  `semver-only-in-gitlabver` keeps it there. Its binary cost was measured and depends on the
  baseline: the library pulls in `regexp`, so on a bare base it costs 376,832 bytes, while against
  a base that **already** contains `regexp` (unavoidable in glci because of `=~` in `rules:if`) it
  adds 81,920 bytes, 0.3 % of the 25 MiB budget. Our own code checks the form of a version:
  `semver.NewVersion` accepts `v17` and a bare `17`, which would mean gating on a version nobody
  named.
- **TUI stack: only the whole v2 line, and the module path is `charm.land`, not `github.com`.**
  `bubbles v1.0.0` pulls in `bubbletea v1.3.10` and `lipgloss v1.1.0`, and mixed major versions do
  not build. We take `bubbletea/v2` + `bubbles/v2` + `lipgloss/v2` and update the three in one
  commit. The path matters on its own: all three `go.mod` files declare the module as
  `charm.land/…/v2`, so a requirement on the old path `github.com/charmbracelet/…/v2` does not
  resolve on **any** v2 version, and `go get` fails with `module declares its path as`. The binary
  cost was measured the same way as for the neighboring rows: **+2,031,616 bytes (1.94 MiB) and
  +31 modules** over a base of cobra + `goccy/go-yaml` + `doublestar` + `semver`, the base of that
  day, which still had `doublestar`; the number describes the difference and does not change with
  its removal. This is the heaviest tree after the Docker SDK and the second largest contribution
  to the binary; no separate edition without it is made.
- **The secrets store crypto is cheap.** `x/crypto` (`argon2`, `chacha20poly1305.NewX`) together
  with `x/term` costs **+294,912 bytes (0.28 MiB) and +5 modules** over the same base, measured the
  same way. There is no replacement and none is needed; the number settles the question "what if
  we build without secrets".
- **Docker SDK: the choice was settled by measurement.** There were two candidates:
  `docker/docker`, which is `+incompatible` (no semantic versioning of the module), and
  `moby/moby/client v0.5.1`, a newly split module with a normal version but young; both pull in
  otel tracing. The measurement gave 7.32 versus 7.13 MiB, so size did not decide it; the module
  graph did, and `moby/moby/client` was taken. A thin HTTP client to the Docker API was rejected:
  it saves less than a megabyte, because any adapter pulls in `net/http`. The `Executor` interface
  does not depend on the choice, so a rollback costs one file.
- **`docker/cli` for auth was rejected.** Parsing `~/.docker/config.json` and calling a credential
  helper are ported from the runner onto the standard library
  (`internal/exec/docker/registryauth`): the `docker/cli` module is expensive in binary size and in
  exit cost.

### 12.2 Rejected

| Candidate | Why not |
|---|---|
| `expr-lang`, `google/cel-go` | `rules:if` has its own semantics: all operands are strings, there is a regex literal, there is no numeric literal, and the operator set moves with versions. Our own grammar is about 300 lines with precise control over errors |
| `dlclark/regexp2`, `go-re2` | GitLab's `=~` is RE2 and matches the standard `regexp` one to one. A rare piece of luck: no engine to port |
| `go-git/go-git` | a large tree for what is already in PATH and checked by `env.git`; the git version affects `merge-base` |
| `spf13/viper` | the config is a small typed file; viper pulls in the world for features we do not need and blurs where values come from |
| `stretchr/testify` | the standard `t.Errorf` + `go-cmp` are enough; the assert style hides the context of a failure in table tests |
| `zerolog`/`zap` | output is a contract (NDJSON with a fixed schema), not logging. A logger tempts you to write to stdout around the schema |
| `hashicorp/go-retryablehttp` | retries are needed in two places with different policies; 40 lines of our own code instead of a dependency in the budget |
| `gobwas/glob`; `bmatcuk/doublestar/v4` **for `include:local`** (accepted for artifacts) | GitLab has no glob matcher: `include:local` is translated into a regex and matched with it, and any library is a different language (bash globstar treats `**` as a path component, GitLab does not). The translation is our own and repeats GitLab's substitutions one to one |
| `adrg/xdg` | all temporary files of a project live inside `.glci/`, and the cache directory is set by `GLCI_CACHE_DIR`. The one per-user directory, the socket of the password agent, takes its place from the environment: 20 lines of our own |
| `goccy/go-json`, `klauspost/compress` | the standard `encoding/json`, `archive/tar`, `archive/zip`, `compress/gzip` are enough; profiling will show if they are not |
| `Microsoft/go-winio` as a direct dependency | a named pipe would be a second transport for the password agent; AF_UNIX works on every supported Windows and is in the standard library |

### 12.3 Dependency policy

1. Release 0.1 has **no more than ten** direct dependencies; each new one is justified in the PR
   with a line "what it does, where it is isolated, exit cost".
2. A dependency that reaches the binary requires a binary size measurement in the same PR.
3. Test dependencies are kept apart: they are not imported outside `_test.go` (checked by
   `depguard`).
4. Updates go in atomic groups (the charm stack, x/*), with a parity run: a YAML library can change
   the content of the `merged` snapshot silently.
5. `go.sum` in the repository, `GOFLAGS=-mod=readonly` in CI, `govulncheck` in the pipeline.
6. A dependency's license is checked for compatibility with Apache-2.0 **before** the first import:
   MIT, BSD, ISC and Apache-2.0 pass, copyleft (GPL, AGPL, MPL in the build) does not. Finding out
   after the code already depends on the library means rewriting a package instead of changing a
   line in `go.mod`.

## 13. What to do when GitLab ships a release

Expected cost of each scenario: hours, not days.

**Step zero for all six is the `LatestKnown()` literal** in `internal/gitlabver/version.go`
(currently 19.2): the last link in the chain that picks the target version, used to judge a config
when nobody named a version. Changing this literal is a decision, not an update: everything with a
`since` above the old number starts being accepted the same moment. There is one literal, and the
`gitlabver` test turns red in exactly one place, with a message that names what to change.

**A. New key without local semantics** (`identity:`, `pages:`, another server-side key)
1. a row in `keys.yaml`: `state: accepted`, `since: X.Y`, forms, `note: "no local semantics"`;
2. `go generate ./internal/schema`;
3. a golden case where the key appears;
4. the `cfg.accepted` check starts naming it automatically; reports need no edits.

**B. New key with semantics** (`run:`)
1. the same, but `state: supported`;
2. a field in `model.Job` + parsing in `typed.go` + a `jobKeys()` row (`report/typed.go`; nested
   reports use `reportKeys()`);
3. if the key affects execution, a branch in `exec`, behind a feature gate;
4. a golden case + a parity case on a config where the key combines with `extends`/`!reference`.

**C. New operator in `rules:if`**
1. a token in the token table, an AST node, an evaluation branch;
2. `Feature` + `since` in `gitlabver`;
3. cases in `testdata/rules/cases.yaml`, including "below the target version: a parse error with
   a hint";
4. a parity case: the truth of the expression is confirmed by `ci/lint` or a pipeline, not by
   reasoning.

**D. New predefined variable or new pipeline source**
1. a row in the `vars/predefined` table;
2. **re-record the presence matrix** from a GitLab instance into
   `testdata/presence/<source>.json`: which sources a variable is present in is recorded, not
   guessed;
3. the `var.undefined` check picks up the change by itself.

**E. Semantics changed without a syntax change**
1. first a golden case that reproduces the new behavior; it is red;
2. then the edit to the phase;
3. if the old behavior stays on old versions, a feature gate rather than an unconditional
   replacement.

**F. An instance limit changed**
1. a default in `gitlabver.Limits` with its source (instance or docs) and version;
2. the `testdata/limits/instance.json` expected output is re-recorded from the instance as a
   whole, not edited;
3. `glci init` already tells three sources apart: `ci_max_includes` comes from
   `application/settings`, `ci_needs_size_limit` is a plan limit from `application/plan_limits`
   (an admin token, otherwise a prompt), and the `parallel:matrix` combination limit is a GitLab
   code constant, that is, a "version → number" table row in `gitlabver`, not a `gitlab.limits`
   key.

A general rule for all six: **facts about GitLab are not taken from memory**. Checking against the
documentation and the `gitlab-org/gitlab` sources has already found nine errors. Anything
unconfirmed is marked as to be checked on a GitLab instance.

## 14. Invariants that break unnoticed

Each one is guarded by a test, not by vigilance.

| Invariant | Test |
|---|---|
| only `yamlutil` imports the YAML library | `depguard` |
| the `droppedKeys` exception list in `report/canon.go` does not grow silently | ratchet: a constant in the test changes in the same diff |
| the `wrappedScalars` path list in `report/canon.go` does not grow silently | ratchet (`wrappedScalarsRatchet = 4`, `internal/report/droppedkeys_test.go`): a constant in the test changes in the same diff |
| `os` calls on paths from YAML go through `fsguard` | `depguard` + traversal cases (`../`, an absolute path, a drive letter, a symlink pointing outside, `**/../../*`) |
| only `gitlabver` compares versions | `depguard` |
| the registry holds every check ID, and the IDs are unique | completeness + uniqueness test |
| severity and the set of IDs do not depend on the target version | test over a range of versions |
| every command returns only the codes in its row of the exit code matrix, and the code priority holds | table test over `runCLI` |
| NDJSON stream: `run_started` first, `pipeline_finished` last, `schema` in every line | golden test on the stream |
| `Provenance` is written in every merging phase | `--explain` test on a case where the value comes from `!reference` inside `extends` |
| a `local.yml` tracked by git is never read | a fixture with a committed `local.yml` |
| `password_command` is unavailable to reading commands and banned when `GITLAB_CI=true` | test of the "reading does not execute" invariant |
| only `glci agent start` starts the password agent; every other command at most talks to it | a gate over the callers of `SpawnAgent` and `ServeAgent`, and a test that the other commands leave no agent directory behind |
| the binary fits its budget, the resolve fits its time | a CI job with thresholds |
