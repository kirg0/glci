# glci diff

Fixtures of `glci diff A B` (SPEC §7.4, ADR-0254), read by `internal/cli/profilediff_test.go`.

- `cases.yaml` - the rows of `TestDiffTable`; its header names the fields.
- The goldens run over a repository of `../../matrix/cli`, named in the table below, so that `diff`
  and `matrix` read one configuration. They are written by
  `go test ./internal/cli -run TestDiffMatchesTheGolden -update` and never by hand.
  GitLab has no such command: they pin glci's own form, not a fact about GitLab.

| golden | repository | args | pins |
|---|---|---|---|
| `release_train_main_mr` | `release_train` | `main mr` | a rule against no rule matched, allow_failure, delayed |
| `release_train_main_release` | `release_train` | `main release` | delayed against manual, each decided by its first rule |
