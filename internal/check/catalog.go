package check

import "github.com/kirg0/glci/internal/gitlabver"

type Spec struct {
	ID          ID
	Title       string
	Group       Group
	Severity    Severity
	Scope       Scope
	Implemented bool

	DependentsNote string
}

func (s Spec) SeverityAt(version gitlabver.Version) Severity {
	// Unused on purpose: the signature is frozen with the registry, ADR-0049
	_ = version
	return s.Severity
}

func Find(id ID) (Spec, bool) {
	for _, s := range Catalog() {
		if s.ID == id {
			return s, true
		}
	}
	return Spec{}, false
}

func SeverityOf(code string) (Severity, bool) {
	if code == "" {
		return 0, false
	}
	spec, ok := Find(ID(code))
	if !ok {
		return 0, false
	}

	return effectiveSeverity(spec), true
}

func IDs() []ID {
	catalog := Catalog()
	ids := make([]ID, 0, len(catalog))
	for _, s := range catalog {
		ids = append(ids, s.ID)
	}
	return ids
}

func Catalog() []Spec {
	// env.privileged, env.pathlen, sec.leak, job.unsupported and art.paths are Resolve against their family: they read the configuration, SPEC §5.9.4.
	// cfg.unreachable is Set against its family: it reads phase 11 of every profile of the set
	return []Spec{
		{ID: EnvGit, Group: GroupEnvironment, Severity: SeverityBlock, Scope: ScopeGlobal, Implemented: true, Title: "git is on PATH and the working directory is a repository"},
		{ID: EnvGitHead, Group: GroupEnvironment, Severity: SeverityBlock, Scope: ScopeGlobal, Implemented: true, Title: "HEAD resolves and the repository has at least one commit"},
		{ID: EnvGitRemote, Group: GroupEnvironment, Severity: SeverityWarn, Scope: ScopeGlobal, Implemented: true, Title: "an origin remote exists and CI_PROJECT_* can be derived from it"},
		{ID: EnvGitDirty, Group: GroupEnvironment, Severity: SeverityInfo, Scope: ScopeGlobal, Implemented: true, Title: "the working tree has uncommitted changes, so CI_COMMIT_SHA does not match the bind mount"},
		{ID: EnvGitShallow, Group: GroupEnvironment, Severity: SeverityWarn, Scope: ScopeGlobal, Implemented: true, Title: "the clone is shallow or lacks the default branch, so a merge base cannot be computed"},
		{ID: EnvGitDetached, Group: GroupEnvironment, Severity: SeverityInfo, Scope: ScopeGlobal, Implemented: true, Title: "HEAD is detached, so the branch name comes from the profile and not from git"},
		{ID: EnvCi, Group: GroupEnvironment, Severity: SeverityInfo, Scope: ScopeGlobal, Implemented: true, Title: "glci itself runs inside CI, so part of CI_* comes from the environment"},
		{ID: EnvRuntime, Group: GroupEnvironment, Severity: SeverityBlock, Scope: ScopeGlobal, Implemented: runtimeInBuild, Title: "the Docker or Podman API answers /_ping"},
		{ID: EnvRuntimeMachine, Group: GroupEnvironment, Severity: SeverityBlock, Scope: ScopeGlobal, Implemented: runtimeInBuild, Title: "the runtime virtual machine is running on Windows and macOS"},
		{ID: EnvRuntimeVersion, Group: GroupEnvironment, Severity: SeverityWarn, Scope: ScopeGlobal, Implemented: runtimeInBuild, Title: "the runtime API version is at least the supported minimum"},
		{ID: EnvPrivileged, Group: GroupEnvironment, Severity: SeverityBlock, Scope: ScopeResolve, Implemented: runtimeInBuild, Title: "privileged containers are available, for configurations that use docker-in-docker"},
		{ID: EnvDisk, Group: GroupEnvironment, Severity: SeverityWarn, Scope: ScopeGlobal, Implemented: true, Title: "free disk space covers the estimate for images, artifacts and cache"},
		{ID: EnvNetwork, Group: GroupEnvironment, Severity: SeverityWarn, Scope: ScopeGlobal, Implemented: true, Title: "the network is reachable, unless --offline was given"},
		{ID: EnvGitignore, Group: GroupEnvironment, Severity: SeverityWarn, Scope: ScopeGlobal, Implemented: true, Title: ".glci/secrets.enc and the rest of the local state are ignored by git"},
		{ID: EnvPathlen, Group: GroupEnvironment, Severity: SeverityWarn, Scope: ScopeResolve, Implemented: true, Title: "artifact paths stay under 260 characters on Windows"},

		{ID: CfgFile, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: ".gitlab-ci.yml is found and readable", Implemented: true},
		{ID: CfgBom, Group: GroupConfiguration, Severity: SeverityWarn, Scope: ScopeResolve, Title: "the file does not start with a UTF-8 BOM", Implemented: true},
		{ID: CfgCrlf, Group: GroupConfiguration, Severity: SeverityInfo, Scope: ScopeResolve, Title: "CRLF line endings were found and normalized automatically", Implemented: true},
		{ID: CfgYaml, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "the YAML syntax is valid, with the position of the error", Implemented: true},
		{ID: CfgSchema, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "no unknown keys and no wrong types", Implemented: true},
		{ID: CfgAccepted, Group: GroupConfiguration, Severity: SeverityInfo, Scope: ScopeResolve, Title: "keys accepted without any local effect are listed", Implemented: true},
		{ID: CfgStages, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "every stage used by a job is declared; duplicate and unused stages are noted", Implemented: true},
		{ID: CfgExtends, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "extends targets exist, form no cycle and nest at most 11 deep", Implemented: true},
		// No depth in the Title: !reference has no nesting limit, the script one is cfg.schema's, ADR-0122
		{ID: CfgReference, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "!reference arguments are paths, the paths resolve and no chain of them is circular", Implemented: true},
		{ID: CfgInherit, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "no inheritable key is declared both at the top level and inside default:"},
		{ID: CfgNeeds, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "needs targets exist, sit in the same or an earlier stage, form no cycle and stay under the needs limit", Implemented: true},
		// Two server layers: a job need when needs: is non-empty, the stage order otherwise, ADR-0198
		{ID: CfgDependencies, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "with needs, every dependency is a job need; otherwise it exists in the same or an earlier stage", Implemented: true},
		{ID: CfgDupes, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "no mapping holds a duplicate key, naming both the discarded and the winning position", Implemented: true},
		{ID: CfgCachekey, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "cache:key holds no slash and is neither . nor ..", Implemented: true},
		{ID: CfgVarname, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "variable keys are strings or integers", Implemented: true},
		{ID: CfgDelayed, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "start_in and when: delayed appear only together", Implemented: true},
		{ID: CfgDuration, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "timeout, delayed start_in and expire_in are durations within their limits", Implemented: true},
		{ID: CfgJobs, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "the configuration holds at least one visible job: a mapping with script, run, trigger or needs", Implemented: true},
		{ID: CfgJobname, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "every visible job is named by a non-blank string of at most 255 characters", Implemented: true},
		{ID: CfgScript, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "every job has exactly one of script, trigger or run", Implemented: true},
		{ID: CfgRules, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "every rules:if expression parses and its when is allowed in that context; rules:if tokens and rules:exists and rules:changes paths stay within GitLab's limits", Implemented: true},
		{ID: CfgSpec, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "the spec: header and the spec:inputs declarations are valid: type, default, options, regex and rules, in GitLab's wording", Implemented: true},
		{ID: CfgInputrefs, Group: GroupConfiguration, Severity: SeverityWarn, Scope: ScopeResolve, Title: "the rules of every input read only declared inputs above it and form no cycle", Implemented: true},
		{ID: CfgInterp, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Title: "every $[[ inputs.NAME ]] names a declared input and every interpolation function is known", Implemented: true},
		{ID: CfgLimits, Group: GroupConfiguration, Severity: SeverityWarn, Scope: ScopeResolve, Title: "the expansion of parallel:matrix and needs stays within glci's protective ceiling", Implemented: true},
		{ID: CfgDeprecated, Group: GroupConfiguration, Severity: SeverityInfo, Scope: ScopeResolve, Title: "only/except and other deprecated keywords are reported", Implemented: true},
		{ID: CfgDuplicatepipelines, Group: GroupConfiguration, Severity: SeverityWarn, Scope: ScopeResolve, Title: "no job may run in duplicate pipelines: with no workflow:rules, no job's last rule is a lone when other than never", Implemented: true},
		{ID: CfgUnreachable, Group: GroupConfiguration, Severity: SeverityWarn, Scope: ScopeSet, Implemented: true, Title: "jobs unreachable under every known profile are reported"},
		{ID: CfgVersion, Group: GroupConfiguration, Severity: SeverityInfo, Scope: ScopeResolve, Title: "no target GitLab version was given, so the newest known specification is used", Implemented: true},

		{ID: CompLayout, Group: GroupConfiguration, Severity: SeverityBlock, Scope: ScopeResolve, Implemented: true, Title: "the component sits at templates/<name>.yml or templates/<name>/template.yml, with no rival file"},
		{ID: CompSpec, Group: GroupConfiguration, Severity: SeverityWarn, Scope: ScopeResolve, Implemented: true, Title: "the component has a spec: document and every input carries a description"},
		{ID: CompVersion, Group: GroupConfiguration, Severity: SeverityWarn, Scope: ScopeResolve, Implemented: true, Title: "the version referenced by the README and the fixtures exists as a git tag GitLab accepts"},
		{ID: CompReadme, Group: GroupConfiguration, Severity: SeverityWarn, Scope: ScopeResolve, Implemented: true, Title: "README.md is present in the repository root, as the CI/CD catalog requires"},

		{ID: IncLocal, Group: GroupConnections, Severity: SeverityBlock, Scope: ScopeResolve, Title: "include:local files exist, globs expand to at least one file and every path stays inside the repository", Implemented: true},
		{ID: IncLimits, Group: GroupConnections, Severity: SeverityBlock, Scope: ScopeResolve, Title: "the include tree holds at most ci_max_includes entries, counting a file once for every time it is included", Implemented: true},
		{ID: IncForm, Group: GroupConnections, Severity: SeverityBlock, Scope: ScopeResolve, Title: "the include form is complete: file for project, a version for component, an absolute URL for remote", Implemented: true},
		{ID: SecStore, Group: GroupConnections, Severity: SeverityBlock, Scope: ScopeGlobal, Implemented: true, Title: "secrets.enc opens and its format version is supported", DependentsNote: "private includes not checked: secrets store is closed"},
		{ID: IncRemote, Group: GroupConnections, Severity: SeverityBlock, Scope: ScopeResolve, Title: "the include:remote URL answers and its TLS is valid", Implemented: true},
		{ID: IncProject, Group: GroupConnections, Severity: SeverityBlock, Scope: ScopeResolve, Title: "the API answers, the token is valid and carries read_api, and the project, ref and file exist", Implemented: true},
		{ID: IncTemplate, Group: GroupConnections, Severity: SeverityBlock, Scope: ScopeResolve, Title: "the include:template file exists among GitLab's templates at the target version, with the .gitlab-ci.yml suffix", Implemented: true},
		{ID: IncComponent, Group: GroupConnections, Severity: SeverityBlock, Scope: ScopeResolve, Title: "the component resolves and the requested version exists", Implemented: true},
		{ID: IncInputs, Group: GroupConnections, Severity: SeverityBlock, Scope: ScopeResolve, Title: "required inputs are passed, their types match, their values pass options and regex, and none is undeclared", Implemented: true},
		{ID: IncStrategy, Group: GroupConnections, Severity: SeverityWarn, Scope: ScopeResolve, Title: "includes attached with a strategy other than direct are listed", Implemented: true},
		{ID: IncSkipped, Group: GroupConnections, Severity: SeverityWarn, Scope: ScopeResolve, Title: "an include is attached with the skip strategy, so the pipeline is incomplete", Implemented: true},
		{ID: IncCache, Group: GroupConnections, Severity: SeverityInfo, Scope: ScopeResolve, Title: "a valid cache exists for the includes that cannot be reached", Implemented: true},
		{ID: IncPinned, Group: GroupConnections, Severity: SeverityWarn, Scope: ScopeResolve, Title: "the pinned copy still matches its source when the source is reachable", Implemented: true},
		{ID: SecEgress, Group: GroupConnections, Implemented: true, Severity: SeverityBlock, Scope: ScopeResolve, Title: "no secret is sent to a host outside the allowlist of local.yml"},
		{ID: RegAuth, Group: GroupConnections, Severity: SeverityWarn, Scope: ScopeResolve, Implemented: true, Title: "the image registry is reachable with the available credentials"},
		{ID: RegRatelimit, Group: GroupConnections, Severity: SeverityInfo, Scope: ScopeResolve, Implemented: true, Title: "the anonymous Docker Hub rate limit is close to exhaustion"},

		{ID: SecPerms, Group: GroupData, Implemented: true, Severity: SeverityWarn, Scope: ScopeGlobal, Title: "the secret store is readable by its owner only"},
		{ID: SecMissing, Group: GroupData, Implemented: true, Severity: SeverityBlock, Scope: ScopeProfile, Title: "every secret the configuration declares is present in the store"},
		{ID: SecWeak, Group: GroupData, Implemented: true, Severity: SeverityWarn, Scope: ScopeGlobal, Title: "no secret is shorter than 8 characters or outside the base64 alphabet, which would make masking unreliable"},
		{ID: SecLeak, Group: GroupData, Implemented: true, Severity: SeverityBlock, Scope: ScopeResolve, Title: "config.yml holds nothing that looks like a secret"},
		{ID: VarUndefined, Group: GroupData, Implemented: true, Severity: SeverityWarn, Scope: ScopeProfile, Title: "variables used by the configuration but defined nowhere are reported"},
		{ID: VarEmpty, Group: GroupData, Implemented: true, Severity: SeverityInfo, Scope: ScopeProfile, Title: "variables that are defined but empty are reported"},
		{ID: VarFile, Group: GroupData, Implemented: true, Severity: SeverityInfo, Scope: ScopeProfile, Title: "type: file variables and the container paths they are written to are listed"},
		{ID: VarShadow, Group: GroupData, Implemented: true, Severity: SeverityWarn, Scope: ScopeProfile, Title: "a user variable shadows a predefined CI_* one"},
		{ID: VarProtected, Group: GroupData, Implemented: true, Severity: SeverityInfo, Scope: ScopeProfile, Title: "a variable is marked protected while the ref of the profile is not"},
		{ID: VarExpand, Group: GroupData, Implemented: true, Severity: SeverityBlock, Scope: ScopeProfile, Title: "the variables of every included job expand with no circular reference"},

		{ID: ImgPresent, Group: GroupRunnable, Severity: SeverityBlock, Scope: ScopeProfile, Implemented: runtimeInBuild, Title: "job images are present locally or can be pulled"},
		{ID: ImgPlatform, Group: GroupRunnable, Severity: SeverityWarn, Scope: ScopeProfile, Implemented: runtimeInBuild, Title: "the architecture of an image matches the host"},
		{ID: SvcImages, Group: GroupRunnable, Severity: SeverityBlock, Scope: ScopeProfile, Implemented: runtimeInBuild, Title: "service images are available"},
		{ID: SvcReady, Group: GroupRunnable, Severity: SeverityWarn, Scope: ScopeProfile, Implemented: runtimeInBuild, Title: "a service image declares ExposedPorts, without which readiness is waited for blindly"},
		{ID: SvcPorts, Group: GroupRunnable, Severity: SeverityWarn, Scope: ScopeProfile, Implemented: true, Title: "two services of one job do not share a network alias"},
		{ID: JobTags, Group: GroupRunnable, Severity: SeverityInfo, Scope: ScopeProfile, Implemented: true, Title: "jobs carrying tags are listed, as tags are ignored locally"},
		{ID: JobManual, Group: GroupRunnable, Severity: SeverityInfo, Scope: ScopeProfile, Implemented: true, Title: "jobs with when: manual are listed, as they need --manual"},
		{ID: JobExcluded, Group: GroupRunnable, Severity: SeverityInfo, Scope: ScopeProfile, Implemented: true, Title: "jobs excluded by rules in this profile are listed with the rule that fired"},
		{ID: JobNeedsExcluded, Group: GroupRunnable, Severity: SeverityBlock, Scope: ScopeProfile, Implemented: true, Title: "no job needs a job excluded by rules in this profile without optional: true"},
		{ID: PipeEmpty, Group: GroupRunnable, Severity: SeverityBlock, Scope: ScopeProfile, Implemented: true, Title: "a pipeline is created: workflow:rules let it through and at least one job survives"},
		{ID: PipeRules, Group: GroupRunnable, Severity: SeverityBlock, Scope: ScopeProfile, Implemented: true, Title: "workflow:rules and the rules and only/except of every job evaluate without an error in this profile"},
		{ID: JobTrigger, Group: GroupRunnable, Severity: SeverityWarn, Scope: ScopeProfile, Implemented: true, Title: "trigger: child pipelines are resolved but never executed"},
		{ID: JobUnsupported, Group: GroupRunnable, Severity: SeverityWarn, Scope: ScopeResolve, Implemented: true, Title: "keys in the accepted state are taken without effect"},
		{ID: ArtPaths, Group: GroupRunnable, Severity: SeverityWarn, Scope: ScopeResolve, Implemented: true, Title: "artifact paths stay inside the working directory"},
		{ID: ArtSize, Group: GroupRunnable, Severity: SeverityWarn, Scope: ScopeProfile, Implemented: true, Title: "the estimated artifact archive of each job stays under max_artifacts_size"},
		{ID: CacheWritable, Group: GroupRunnable, Severity: SeverityBlock, Scope: ScopeGlobal, Implemented: true, Title: ".glci/cache is writable"},
		{ID: ResConcurrency, Group: GroupRunnable, Severity: SeverityInfo, Scope: ScopeProfile, Implemented: true, Title: "jobs serialized by resource_group are listed"},
	}
}
