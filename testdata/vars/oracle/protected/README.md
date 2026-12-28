# Protected variables and merge request diffs: level 2 inputs

Each case is one real pipeline, or one refused merge request pipeline, of a GitLab CE project without
runners. `oracle-jobs.json` lists the jobs that survived, so a value is read from which probe job
survived. The golden is never written or edited by hand.

```
go run ./tools/oracle -level 2 -root testdata/vars/oracle/protected
```

A case has branches of its own, recreated on every take. `topology.json` says which of them are
protected (`source`, `target`) and, for an `mr` case, how they relate: `common` (both ahead of a
shared commit), `orphan` (no common ancestor), `same` (one commit), `behind` (the source is an
ancestor of the target). `protect_merge_request_pipelines` overrides the project setting for the case. `project-variables.json` and `group-variables.json` hold the variables
created for the case; a case with group variables runs in a project of a group.

`merge_request` in a golden tells what the merge request diff was based on, as a relation to the two
branch heads. `ORACLE_SOURCE_SHA` and `ORACLE_TARGET_SHA` are project variables with those heads.

## How glci is asked

`internal/cli/protectedprobes_test.go` maps a case onto one run. A project variable becomes a
protected `variables:` entry of `.glci/config.yml`. A group variable becomes `--host-env`: the next
unprotected level that `include` sees. `protected` of the profile means both branches are protected
and the project setting is on; otherwise the protected branch is stated by
`CI_MERGE_REQUEST_{SOURCE,TARGET}_BRANCH_PROTECTED` among the variables of the profile.

`mr.history-same` and `mr.history-behind` are accepted divergences: GitLab creates no pipeline for a
merge request without commits, glci resolves it.
