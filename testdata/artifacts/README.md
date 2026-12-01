# Golden of the artifact archive composition

Each case directory holds `case.yaml` (the tree, the `artifacts` block, the untracked list) and
`expected.txt`: the composition of the tar archive that `CollectArtifacts` and `Pack` produce, plus
the warnings. The test is `internal/transfer/artifacts_test.go`;
`go test ./internal/transfer -run TestArtifactArchiveComposition -update` regenerates the goldens.
These are goldens of glci itself, not of the oracle. Cases with symlinks skip when `os.Symlink`
fails and are obligatory in the Linux CI job.

- `recursive_dir`
- `double_star`
- `star_not_across_slash`
- `braces`
- `exclude_dir_star`
- `exclude_dir`
- `untracked_with_paths_and_exclude`
- `overlap_dedup`
- `no_match`
- `outside_project`
- `dot_git`
- `untracked_empty`
- `symlink_file`
- `symlink_dir`
- `symlink_escape`
