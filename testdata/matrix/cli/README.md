# glci matrix

Fixtures of `glci matrix` (SPEC §7.4, ADR-0253), read by `internal/cli/profilematrix_test.go`.
`../cases.yaml` next to this directory is a different table: phase 10, `parallel:` and `parallel:matrix`.

- `cases.yaml` - the rows of `TestMatrixTable`; its header names the fields.
- One directory per golden case: the repository the run starts from. The goldens beside it are
  written by `go test ./internal/cli -run TestMatrixMatchesTheGolden -update` and never by hand.
  GitLab has no such table: they pin glci's own form, not a fact about GitLab.

| case | args | goldens | pins |
|---|---|---|---|
| `release_train` | `main mr nightly release` | `.glyphs.txt`, `.letters.txt`, `.ndjson` | four profiles of one invariant configuration: push to main, a merge request, a schedule, a tag |
