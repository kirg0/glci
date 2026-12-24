# What a variable value turns into, measured on both GitLab-side seams

This corpus asks what a value written in `variables:` has become by the time a rule looks at it. It
asks that with two questions, because two different things can happen to a value, and GitLab does
them in two different places:

- **the chain** `A: hello / B: $A / C: $B` (SPEC §11.2) — what happens to a reference **inside** a
  value, and whether the order the variables are declared in matters;
- **the escape** `X: hello / D: a$$X` (SPEC §23 item 14) — what happens to the two dollars that are
  supposed to mean one literal one.

Each question is asked at the seam it can be asked at. The GitLab side of §11.2 is two collections,
not one, and the same three variables have different values depending on which is read:

- the **raw** collection, which `rules:if` compares against, holds the **text of the declaration**:
  `$C` is `"$B"` in both orders. Nothing is expanded there at all, so there is no order for an
  order to matter to;
- the **expanded** collection, which a `rules:exists` pattern is expanded through, holds `hello` in
  both orders — and the reverse order is what proves it is the graph: there the surviving value was
  predicted by `graph` alone. On that same collection `D` stays `a$$X`: the escape is recognised and
  neither folded into one dollar nor allowed to glue `$X` into a reference.

That the two seams disagree is the result, not a discrepancy. See *What was measured* below.

The corpus is taken by the **level 2 oracle** (SPEC §18.1.2,
[ADR-0017](../../docs/adr/0017-orakul-urovnya-2.md)) and is not the level 2 corpus:
`testdata/jobs/` answers "what is a pipeline of this case made of", `testdata/presence/` answers
"which variables existed while that was being decided", `testdata/slug/` answers "what value did a
predefined one have", and this one answers "what does a value written by hand turn into, and
where". It is **not** the parity point either: nothing here is compared with `merged_yaml` and
`report/canon.go` has no part in it. `ci/lint` cannot answer it at all — it resolves a config, it
does not evaluate rules against a ref.

## Taking the corpus

```
go run ./tools/oracle -level 2 -chain                          # all eight cases
go run ./tools/oracle -level 2 -chain -case reverse            # raw seam, reverse order
go run ./tools/oracle -level 2 -chain -case forward-exists     # expanded seam, forward order
go run ./tools/oracle -level 2 -chain -case reverse-exists     # expanded seam, reverse order
go run ./tools/oracle -level 2 -chain -case dollar-exists      # expanded seam, the escape
```

`-chain` asks a fourth question of the machinery of level 2: the same staging commit, the same push
trigger, the same wait for a settled composition. A case of the expanded seam stages marker files
beside its config in the same commit. `-chain` with `-level 1` is a usage error, and so is `-chain`
together with `-presence`, `-slug` or `-limits`, or with `-root`.

The instance is the pinned self-hosted `gitlab/gitlab-ce` of
[ADR-0061](../../docs/adr/0061-instans-orakula.md), coordinates come from `tools/oracle/.env`
([ADR-0074](../../docs/adr/0074-koordinaty-orakula-ne-v-local-yml.md)).

## Why probes, and what a probe can see

The service project has **no runners** by construction (ADR-0017), so a job that echoes `$C` echoes
nothing, and no API hands the value of a variable over. What the API does hand over is the
**composition** of a pipeline, so the value is read from which job survived rule evaluation — the
measurement of `testdata/slug/`, applied to a variable the config declares itself.

A probe is a rule, and a rule can be asked in two ways. That is what makes two seams reachable from
a project without runners:

- a **condition**, `rules: - if: '$C == "<value>"'`. GitLab builds the expression from the **raw**
  variable collection (`Clause::If` → `context.variables_hash` at `v18.11.0-ee`);
- a **pattern**, `rules: - exists: '<path with $C>'`. That one is expanded through the other
  collection — `variables_hash_expanded`, the `sort_and_expand_all` SPEC §11.2 cites — before it is
  matched (`Clause::Exists#expand_value_nested` → `ExpandVariables.expand_existing`), and it is the
  same collection that travels to the runner.

So the golden says which of the two answered, in a field of its own:

```jsonc
"measured": "C", "seen_by": "rules:if",     "value": "$B"      // forward.json, reverse.json
"measured": "C", "seen_by": "rules:exists", "value": "hello"   // forward-exists.json, reverse-exists.json
```

The distinction is not pedantry: the same three variables have two different values depending on
which collection is read. A file that said "the value of `C` is `$B`" without naming the seam would
be read as a statement about the runner payload too, and no pipeline in a project without runners
can make that statement ([ADR-0090](../../docs/adr/0090-etalon-nazyvaet-shov-izmereniya.md)).

Two mechanisms have to be kept apart on the raw seam. The reference in the **condition** always
resolves — `$C` is replaced by the value of `C`, which is what every probe in this corpus and in
`testdata/presence/` rests on. What the raw collection changes is the reference **inside a value**:
it stays text.

The pattern matcher of the expanded seam is `File.fnmatch?` with
`FNM_PATHNAME | FNM_DOTMATCH | FNM_EXTGLOB` and no `FNM_CASEFOLD`, resolved from the root of the
repository at the ref of the pipeline. Three of its properties are load-bearing here and stated
nowhere in the config: `$` is not a metacharacter of fnmatch, so an unexpanded pattern is matched as
the literal text it is; a leading dot matches, so the empty value is a probeable candidate and not a
hole in the family; and case is not folded, so a marker is found by the bytes of the value.

**A directory per candidate, not one shared pattern**
([ADR-0093](../../docs/adr/0093-vtoroy-shov-katalog-na-kandidata.md)). One pattern for the whole
case — `exists: 'marker/$C.txt'` in every probe, with one marker file per candidate in one
directory — is the *same string* in every probe of the case, so the probes survive or die all
together: that composition says "the variable is defined", not "the value is this one", and the
invariant of exactly one survivor becomes "all survived". With `marker/<i>/$C.txt` the pattern is
the same question in every probe while the tree answers it differently: only the directory of the
candidate whose value `C` actually expanded to holds a file by that name, so exactly one probe
survives and its index is the answer.

### Probes of the raw seam (`forward`, `reverse`)

| Job | Rule | Must be | What falls apart without it |
|---|---|---|---|
| `probe:anchor` | `if: $CI_PIPELINE_SOURCE == "push"` | present | the composition read belongs to some other pipeline |
| `probe:a` | `if: $A == "hello"` | present | "no candidate survived" also reads as "the variables block never reached rule evaluation" |
| `probe:quoted` | `if: "$A" == "hello"` | absent | a `$` inside a string literal might be expanded, and the candidates that carry one would silently ask a different question |
| `probe:c:null` | `if: $C == null` | absent | "no candidate survived" also reads as "`C` is not defined here" |
| `probe:candidate:<i>` | `if: $C == "<value>"` | exactly one survives | — it is the answer |

### Probes of the expanded seam (`forward-exists`, `reverse-exists`)

| Job | Rule | Must be | What falls apart without it |
|---|---|---|---|
| `probe:anchor` | `if: $CI_PIPELINE_SOURCE == "push"` | present | the composition read belongs to some other pipeline |
| `probe:a` | `exists: marker/a/$A.txt`, marker committed | present | "no candidate survived" also reads as "a pattern is not expanded at all" |
| `probe:c:null` | `if: $C == null` | absent | the empty candidate is indistinguishable from an undefined `C` — both expand to the path `marker/<i>/.txt` |
| `probe:none` | `exists: marker/none/$A.txt`, no such directory | absent | `exists` might be true vacuously, and a surviving candidate would only mean "some rule of this shape is true" |
| `probe:raw` | `exists: marker/raw/$C.txt`, file literally named `marker/raw/$C.txt` committed | absent | "the pattern was expanded and matched nothing" is indistinguishable from "the pattern was taken literally" |
| `probe:candidate:<i>` | `exists: marker/<i>/$C.txt`, marker `marker/<i>/<value>.txt` committed | exactly one survives | — it is the answer |

`probe:a` and `probe:c:null` are [ADR-0084](../../docs/adr/0084-tri-zonda-na-peremennuyu.md) carried
from presence over to a value: without them "no candidate survived" would read the same as "the
variables block never arrived" and as "`C` is not defined here". The `defined` half of the slug pair
cannot be reused, because the empty string is a legitimate candidate here and a bare `$C` is false
for it — measured, `CI_COMMIT_DESCRIPTION` in `testdata/presence/`.

### Probes of the escape case (`dollar-exists`)

The same seam, so the same shape of probe — a path pattern and a directory per candidate — but the
variables the fixed probes name belong to the question, not to the seam: this case declares `X` and
`D`, and a probe asserting about `$A` would name a variable that is not there.

| Job | Rule | Must be | What falls apart without it |
|---|---|---|---|
| `probe:anchor` | `if: $CI_PIPELINE_SOURCE == "push"` | present | the composition read belongs to some other pipeline |
| `probe:x` | `exists: marker/a/$X.txt`, marker committed | present | "no candidate survived" also reads as "a pattern is not expanded at all" |
| `probe:d:null` | `if: $D == null` | absent | an undefined `D` would expand the pattern to `marker/<i>/.txt` and answer for a value nobody declared |
| `probe:none` | `exists: marker/none/$X.txt`, no such directory | absent | `exists` might be true vacuously |
| `probe:raw` | `exists: marker/raw/$D.txt`, file literally named `marker/raw/$D.txt` committed | absent | "the pattern was expanded and matched nothing" is indistinguishable from "the pattern was taken literally" — and here that matters twice, because three of the four candidates carry a dollar themselves |
| `probe:candidate:<i>` | `exists: marker/<i>/$D.txt`, marker `marker/<i>/<value>.txt` committed | exactly one survives | — it is the answer |

## Candidates: a family of readings, not one expectation

The values probed for are not one guess ([ADR-0089](../../docs/adr/0089-kandidaty-semeystvo-variantov.md)),
and which guesses are on the list depends on the question. A case therefore carries a **family** of
readings as well as a declaration and a seam ([ADR-0095](../../docs/adr/0095-semeystvo-kandidatov-chast-keysa.md)):
the escape is not a fifth probe added to the chain cases, because the chain asks about declaration
order and this one asks about one character, and the readings of one are not readings of the other.

Family `chain`, measured variable `C`, literal `A`:

| Variant | What it does |
|---|---|
| `graph` | expands recursively by the graph of references; declaration order not significant — the server side of SPEC §11.2 |
| `one-pass-empty` | one pass in declaration order, a reference to a variable not yet set becomes the empty string — the runner side of SPEC §11.2 |
| `one-pass-literal` | one pass in declaration order, a reference to a variable not yet set is left as written |
| `no-expand` | does not expand values at all: the raw text of the declaration |

Family `dollar`, measured variable `D`, literal `X`:

| Variant | Value of `D` | What it does |
|---|---|---|
| `raw` | `a$$X` | the escape is recognised and returned as written, so `$X` after it is not glued into a reference |
| `expanded` | `a$$hello` | the escape is left alone but `X` is substituted anyway |
| `glued` | `a$hello` | the escape is folded into one dollar and `X` is substituted |
| `eaten` | `ahello` | the escape disappears and `X` is substituted |

Readings that agree share one probe, and the golden keeps them together on that candidate: the file
then says which mechanisms the case **cannot** tell apart, instead of silently picking one. The
forward order of the chain is exactly such a case — `graph` and both one-pass readings all predict
`hello` there — which is why each seam is measured in both orders and why the reverse order is
where the answer comes from.

## What was measured

On 18.11.9 (`7d3d034bc81`), one run, 5/5 cases, 0 retries; the three reference cases (`undefined-exists`, `self-exists`, `self-project-exists`) in a later run, 3/3, 0 retries.

**Raw seam** (`forward.json`, `reverse.json`): both orders gave the same answer, `$C` in `rules:if`
is `"$B"`, the text of the declaration. Only the `no-expand` reading predicts it in both cases at
once: on the reverse order `one-pass-literal` predicts the same value, and it is the forward case
that rules that reading out.

`probe:quoted` did not survive either, which is a measurement of its own: a string literal in a
condition is not interpolated, so `"$B"` on the right-hand side was compared as text and the answer
above means what it says. It matches `Expression::Lexeme::String#evaluate` at `v18.11.0-ee`, which
returns the literal untouched. SPEC §12.2 states it as a rule of the expression language now, next
to the one saying that language knows a single form of reference, `$VAR`.

**Expanded seam, the chain** (`forward-exists.json`, `reverse-exists.json`): both orders gave
`hello`, and the discriminating case is the reverse one. There the surviving candidate is predicted
by **`graph` alone** — `one-pass-empty` (the empty string, which SPEC §11.2 expected of a single
pass) and `one-pass-literal` (`"$B"`) both had their own probe and both stayed absent. On the
forward order `graph` and both one-pass readings share one candidate, so that case on its own would
have proved nothing; the pair is what makes the statement.

**Expanded seam, the escape** (`dollar-exists.json`): `D` is `a$$X` — the reading `raw`, and it is
the only one that predicted it. The pipeline held `probe:anchor`, `probe:x` and
`probe:candidate:0`, and nothing else: `expanded` (`a$$hello`), `glued` (`a$hello`) and `eaten`
(`ahello`) each had a probe and a marker file of its own, and all three stayed absent. So on this
collection the server neither folds `$$` into one dollar nor lets it glue the next name into a
reference — the two characters survive and stop the substitution, which is what the `$$` first in
`Collection::Item::VARIABLES_REGEXP` does at `v18.11.0-ee`. Measured, not read out of the sources.

`probe:none` and `probe:raw` stayed absent in all three expanded-seam cases, so every surviving
pattern was expanded and matched a real file rather than being true vacuously or taken literally.

So the recursive expansion by the graph is measured rather than reasoned about, and declaration
order is not significant on either seam — but for two different reasons: on the expanded seam
because the expansion follows the graph, on the raw seam because nothing is expanded there at all.

What the corpus does **not** say, and must not be read as saying:

- what the runner receives. The runner makes its own single pass over its own set, no probe can be
  written for it in a project without runners, and "the expansion is done only once, so nested
  variables may or may not work" stays documentation until glci executes jobs. That holds for `$$`
  as well: the fold `$$` → `$` is not something the server does anywhere measured here, and where
  it happens instead is not a question this corpus can ask;
- that the chain is useless. `C` reaches `rules:exists` — and the runner payload — as `hello`; it is
  comparisons in `rules:if` that see the raw text.

## Layout

```
testdata/chain/README.md      this file: the corpus and its Cases table
testdata/chain/<case>.json    the value measured for one declaration order at one seam
```

**The file name is the case, and a case is a declaration, a seam and a family together.** The
layout is flat: `forward.json` and `reverse.json` are the raw seam, `forward-exists.json` and
`reverse-exists.json` the same chain at the expanded one, and `dollar-exists.json` the escape at
that same expanded seam. The suffix is a name and carries no authority — what the file is
authoritative about is the `seen_by` field, which is why the second seam was added by a field
rather than by a move into per-seam directories (ADR-0090, ADR-0093, ADR-0095).

No `input/` directory: the config, and on the expanded seam the marker tree, are generated from the
declaration and the candidate list, and the file states exactly what was asked. All eight cases are pushes
onto the flat `oracle-push` branch of level 2
([ADR-0018](../../docs/adr/0018-raskladka-keysov-orakula.md),
[ADR-0080](../../docs/adr/0080-ploskie-imena-vetok-urovnya-2.md)): unlike `testdata/slug/`, where the
branch name is the input ([ADR-0088](../../docs/adr/0088-imya-vetki-vkhod-izmereniya.md)), here the
input is what the variables are written as and the seam they are read through, and both travel in
the staged case.

```jsonc
{
  "signature": {
    "case": "reverse-exists",           // = the file name
    "branch": "oracle-push",            // layout, not input
    "ci_source": "push",
    "instance": {"version": "18.11.9", "revision": "7d3d034bc81"}
  },
  "chain": [                            // the input: the declaration, in order
    {"name": "C", "value": "$B"},
    {"name": "B", "value": "$A"},
    {"name": "A", "value": "hello"}
  ],
  "measured": "C",
  "seen_by": "rules:exists",            // the seam, see above
  "value": "hello",                     // the candidate that survived
  "candidates": [
    {"value": "",       "variants": ["one-pass-empty"],                          "survived": false},
    {"value": "$B",     "variants": ["no-expand", "one-pass-literal"],           "survived": false},
    {"value": "hello",  "variants": ["graph"],                                   "survived": true}
  ]
}
```

`reverse.json` is the same case at the other seam, and it differs in three fields: `seen_by`,
`value` (`"$B"`), and which candidate carries `"survived": true`. `dollar-exists.json` has the same
shape and a different question in it: `chain` holds two variables rather than three, `measured` is
`D`, and the four candidates are the readings of the escape.

Candidates sorted by value, variants sorted by name. No timestamp, no pipeline id, no sha: they
identify the run and not the answer, and a golden that rewrites itself on every run has a diff
nobody reads. Re-running an unchanged case rewrites nothing, so a diff here means the **behaviour
changed**.

`<case>.json` is never written or edited by hand (SPEC §18.1): a value written by hand proves that
the code does what its author meant, not what GitLab does
([ADR-0046](../../docs/adr/0046-orakul-do-pervoy-fazy.md)).

## Bytes

`.gitattributes` keeps `testdata/** -text`: git normalises nothing here, on `add` or on `checkout`.
`<case>.json` is committed exactly as the tool wrote it — no reopening in an editor, no added
trailing newline, no re-encoding.

## The version gate

Every golden is signed with the version of the instance. The test compares that signature with
`gitlabver.OracleInstance()` and, on a mismatch, **skips the case with an explicit `t.Skip`** naming
both versions ([ADR-0021](../../docs/adr/0021-tselevaya-versiya-gitlab.md),
[ADR-0082](../../docs/adr/0082-geyt-primenimosti-po-versii-instansa.md)). Change the instance
version — re-take the corpus. The raw seam is a first candidate for that: an open issue asks GitLab
to expand nested variables in `rules:if`, and the day it is closed the value of `forward` and
`reverse` changes and stops differing from the expanded seam.

## Cases

**The table is the record of the state of this corpus, and this prose is not.** The `State` cell of
every row is held against the bytes by `TestEveryChainCaseIsListed`: a case without `<case>.json`
must be marked `TODO: oracle`, and a case with one must name the instance version its signature
carries, exactly as `taken, <version>`.

| Case | Declaration | Seam | Family | What it establishes | State |
|---|---|---|---|---|---|
| `forward` | `A`, `B`, `C` | `rules:if` | `chain` | the chain as SPEC §11.2 writes it, read as a condition. It separates `no-expand` from the three expanding readings and nothing else — they all predict `hello` here | taken, 18.11.9 |
| `reverse` | `C`, `B`, `A` | `rules:if` | `chain` | the order the question was about: `graph` predicts `hello`, a single pass predicts the empty string, and the surviving probe says which — or, as it turned out, that neither runs on this collection | taken, 18.11.9 |
| `forward-exists` | `A`, `B`, `C` | `rules:exists` | `chain` | the same chain read as a path pattern. It separates `no-expand` from the rest and confirms that a pattern is expanded at all; on this order the three expanding readings agree | taken, 18.11.9 |
| `reverse-exists` | `C`, `B`, `A` | `rules:exists` | `chain` | the case the second seam exists for: only `graph` predicted the surviving value, so the recursive expansion is measured and `one-pass-empty` is ruled out | taken, 18.11.9 |
| `dollar-exists` | `X`, `D` | `rules:exists` | `dollar` | the escape, on the collection that expands: whether `$$` is folded, eaten, or recognised and left alone. Four readings, four distinct values, one probe each — nothing shares a candidate here | taken, 18.11.9 |
| `undefined-exists` | `L`, `B` | `rules:exists` | `undefined` | `B: $A` with no `A` declared anywhere: a reference to a variable nothing defines expands to the empty string, and is not left as written | taken, 18.11.9 |
| `self-exists` | `L`, `A` | `rules:exists` | `self` | `A: $A` with no earlier `A`: a variable that refers to itself is not a cycle, it expands to the empty string | taken, 18.11.9 |
| `self-project-exists` | `L`, `A` | `rules:exists` | `self-project` | `A: $A` with the project variable `A=hello` before it: the reference reads the earlier value | taken, 18.11.9 |

The offline side is `TestChainExpansion` in
[tools/corpus/chain_test.go](../../tools/corpus/chain_test.go). How many cases are taken and how
many disagree is printed rather than written down here — `chain expansion: N/M cases, K mismatches
(S skipped)` — and a skip is counted as a skip and never as a pass. Two more gates live beside it:
`TestEveryChainCaseIsADeclarationASeamAndAFamily` holds the case table to the shape a case has, and
`TestPairedDeclarationsAgreeWithinASeamAndTheSeamsDisagree` states the pair of results above — one
value per seam across both orders of the chain, and two different values across the seams. The
escape case is deliberately outside that pairing: it has no reversed twin, and demanding one would
assert a symmetry its question does not have.

## Adding a case

1. Decide what the case varies. A case is a **declaration**, a **seam** and a **family** of
   readings. A new declaration of an existing question is the cheap case; a new seam is an entry in
   `chainSeams()` in `tools/oracle/chain.go` — how a probe is written, what the case stages beside
   its config, and what the composition has to look like for the run to be an answer at all; a new
   **question** is an entry in `chainFamilies()` — the measured variable, the literal one, the two
   probes that name them, the shape check and the candidate readings
   ([ADR-0095](../../docs/adr/0095-semeystvo-kandidatov-chast-keysa.md)).
2. Add the case to `chainCases` in `tools/oracle/chain.go`. The declaration is checked before
   anything is created, by the check of its own family: the `chain` family refuses a value that is
   neither a literal nor a bare `$NAME`, because its four readings are built for those two shapes
   only, and a value like `a$$X` belongs to the `dollar` family and to no other.
3. Add a row to the table above, in the state `TODO: oracle`, naming the declaration, the seam and
   the family.
4. Add the case to `chainCorpusCases` in `tools/corpus/chain_test.go` — name, declaration, seam,
   family — or the golden will never enter the metric. A new family also needs a row in the
   `chainFamilies()` of that file, naming the reading that must predict the surviving value at each
   seam; without it the case is judged by nothing, or worse, by the other question's expectation.
5. Run `go run ./tools/oracle -level 2 -chain -case <case>`; it writes `testdata/chain/<case>.json`.
6. Edit nothing in the golden. Check that `git status` shows no line-ending changes and that the
   version in the signature matches the version of the pinned instance, or the case will be skipped:
   it stays in `M` and in `S`, but it stops counting towards `N`.
7. Change the `State` cell to `taken, <version>`. The gate holds the cell against the bytes both
   ways, so a row that keeps the mark over a golden, or names another version than the signature, is
   a red test and not a stale sentence.
