# glci recipes

`$tmp` is a temporary directory of your own, such as `tmp=$(mktemp -d)`. On glci 1.0, replace
`--output json-brief` as `SKILL.md` describes under "Reading on glci 1.0".

## R1. Why is a job not in the merge request pipeline?

```sh
# expect: exit 0 in testdata/skill/pipeline
glci show deploy --source merge_request_event --ref feature/x --var CI_MERGE_REQUEST_TARGET_BRANCH_NAME=main --output json-brief; echo "exit=$?"
```

Read `job_shown`:

- `included`: whether GitLab creates the job in this pipeline; `when`: the `when` in effect.
- `rule_decision.kind`: `rules`, `only_except`, or `default` when the job has neither.
- `rule_decision.matched` and `rule_decision.index`: which rule matched; `-1` means none did.
- `rule_decision.rules[]`: every rule with `evaluated`, `satisfied`, its `condition` and the
  `variables[]` the condition read, with their values. Quote these in your answer.
- For `only` and `except`, the verdicts are in `rule_decision.policy`.

For the whole pipeline, run `glci list` (or `glci tree --non-interactive`) with the same flags and
`--output plain`. If `.glci/config.yml` has a profile for merge requests, `-p NAME` replaces
`--source`, `--ref` and `--var`; `glci profiles list --output json-brief` lists them.

## R2. Refactor without changing which jobs run

Before the edit:

```sh
# expect: exit 0 in testdata/skill/pipeline
glci baseline write --to "$tmp/before.json" --output json-brief; echo "exit=$?"
```

After the edit:

```sh
# expect: exit 0 in testdata/skill/pipeline
glci baseline check --from "$tmp/before.json" --output json-brief; echo "exit=$?"
```

- 0: the composition is the same. 6: it differs, and each `baseline_diff` line says how
  (`added`, `removed`, `changed`).
- An absolute path in `--to` and `--from` writes nothing into the repository.
- Repeat both commands with the same `-p` (or `--source` and `--ref`) for every pipeline source
  the change touches, with one file each.
- For a template, give both commands the same `--as-template`, `-f` and `--fixtures` as the
  check.

The baseline records the jobs with their stages, `needs`, `scheduling_type`, `when`, `allow_failure` and `parallel`,
but not `script`. To
compare scripts and the other keys, diff the typed dump:

```sh
# expect: exit 0 in testdata/skill/pipeline
glci dump --output json-brief > "$tmp/before.yml"
# ... edit ...
glci dump --output json-brief > "$tmp/after.yml"
diff "$tmp/before.yml" "$tmp/after.yml"
```

Hidden jobs are not in the typed dump. A pure `extends` refactoring changes only the `extends`
key of the jobs that inherit; any other line in the diff is a change of behaviour.

## R3. Check a template or a component

```sh
# expect: exit 0 in testdata/skill/component
glci check --as-template -f 'templates/*.yml' --fixtures 'fixtures/*.yml' --non-interactive --output json-brief; echo "exit=$?"
```

- Quote the globs: glci expands them itself, `**` included.
- A fixture is a consumer's `.gitlab-ci.yml` that includes the template with some inputs. The
  output has one section per template and per fixture; events of a fixture carry `fixture`,
  and the exit code is the worst of the sections.
- Do not run `glci check` on a template without `--as-template`: stages and `needs` targets live
  at the consumer, so it fails by construction.
- The template on its own has no consumer to pass its required inputs, so its section fails
  `inc.inputs` with code 2 until they are given. Without `--fixtures`, pass them with
  `--input KEY=VAL` (repeatable). With `--fixtures`, `--input` reaches every fixture too and
  fails `inc.inputs` in each one without a `spec:` header. Put them in `.glci/config.yml`
  instead, and tell the user you did:

```yaml
version: 1
template:
  inputs:
    image: alpine:3
```

## R4. Test `rules:changes`

```sh
# expect: exit 0 in testdata/skill/pipeline
glci show docs --changed doc/index.md --output json-brief; echo "exit=$?"
glci tree --base-ref origin/main --non-interactive --output plain; echo "exit=$?"
```

- `--changed PATH` (repeatable) names the changed files and skips git.
- `--base-ref REF` compares with a commit, which must exist in a full clone.
- Without either, and with no base glci can find, a `changes` rule counts as matched. The
  `clauses[]` of the rule in `glci show` say which file or which reason decided.
- `env.git.shallow` is about the clone, not about the configuration.

## R5. No network, or remote includes

- In a sandbox without network, add `--offline`: includes come from the cache, whatever their
  age.
- No cached copy: the `inc.*` checks fail or are skipped. Report the include as not verified;
  do not rewrite or remove the `include`.
- `--refresh-includes` fetches them again past the cache.
- A private GitLab instance needs a token, set through `gitlab.token_secret` in
  `.glci/config.yml` and the secret store. That is the user's business (hard rule 2).

## R6. Run a job (only under hard rule 1)

```sh
glci run test --non-interactive --output json-brief; echo "exit=$?"
```

- glci runs the named jobs and every job they need, in containers.
- Code 1: a `job_finished` line with `status` `failed` names the log file in `log`. Read its
  end, for example `tail -n 100` on that file.
- Code 3 from a build without container runtime (the Docker image, `go install` without
  `-tags docker`) says nothing about the configuration.
- A manual job runs only with `--manual NAME`.
- In a repository without an `origin` remote, glci cannot derive `CI_PROJECT_DIR` and stops
  with code 3 before any job starts. The `error` line says which `--var` to pass.

On glci 1.0, keep the text output in a file instead:

```sh
glci run test --non-interactive --output plain > "$tmp/run.txt" 2>&1; echo "exit=$?"
tail -n 100 "$tmp/run.txt"
```

## R7. Without installing glci

For the read-only commands, the image works without a local binary:

```sh
docker run --rm -v "$PWD:/repo" -w /repo ghcr.io/kirg0/glci:1 sh -c 'git config --global --add safe.directory /repo && glci check --non-interactive --output json-brief'; echo "exit=$?"
```

- `safe.directory` is needed because git refuses a checkout owned by another user, and the
  image runs as root.
- The exit code of `docker run` is glci's.
- `glci run` does not work in the image: it exits with code 3.
- Docker is an outside action too. Ask first, unless the user mentioned the image.

## R8. Monorepo

```sh
# expect: exit 0 in testdata/skill/monorepo
glci check -C services/api --non-interactive --output json-brief; echo "exit=$?"
```

`-C` sets the project root: includes, git and relative paths, `-f` included, are taken from it.
`--json PATH` is the exception: it is relative to the current directory.

## R9. The project already runs glci in CI

```sh
grep -rn 'glci ' --include='*.yml' --include='*.yaml' .
```

Find the job that runs glci and reuse its flags (`--fail-on`, `--as-template`, `-f`,
`--fixtures`, `--check-baseline`, `-p`), so that your local verdict matches the one in CI. If
it runs `glci check --check-baseline FILE`, that file is the committed baseline (hard rule 4).
