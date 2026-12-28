package vars

import (
	"hash/fnv"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/gitlabver"
)

type Source uint8

const (
	SourceUnknown Source = iota
	SourceDeclared
	SourceConst
	SourceGit
	SourceProfile
	SourceFlag
	SourceEnv
	SourceLocal
	SourceConfig
	SourceAsked
	SourceDefault
	SourceDerived
	SourceState
	SourceClock
	SourceJob
	SourceSynthetic
	SourceMergeRequest
	SourceSecrets
	SourceDotenv
)

func (s Source) String() string {
	names := [...]string{
		SourceUnknown:      "unknown",
		SourceDeclared:     "declared",
		SourceConst:        "constant",
		SourceGit:          "git",
		SourceProfile:      "profile",
		SourceFlag:         "flag",
		SourceEnv:          "environment",
		SourceLocal:        "local.yml",
		SourceConfig:       "config",
		SourceAsked:        "asked",
		SourceDefault:      "default",
		SourceDerived:      "derived",
		SourceState:        "state",
		SourceClock:        "clock",
		SourceJob:          "job",
		SourceSynthetic:    "synthetic",
		SourceMergeRequest: "synthesized merge request",
		SourceSecrets:      "secrets.enc",
		SourceDotenv:       "dotenv report",
	}
	if int(s) < len(names) {
		return names[s]
	}
	return "unknown"
}

type Predef struct {
	Name     string
	Value    string
	Defined  bool
	Masked   bool
	Expand   bool
	Source   Source
	Reason   string
	Warnings errs.List
}

func (p Predef) variable() Var {
	return Var{
		Name:   p.Name,
		Value:  p.Value,
		Raw:    !p.Expand,
		Masked: p.Masked,
		Level:  LevelPredefined,
		Source: p.Source,
		Origin: p.Source.String(),
	}
}

type Def struct {
	Name  string
	From  string
	build func(s *synth) Predef
}

const (
	zeroSHA       = "0000000000000000000000000000000000000000"
	fallbackMain  = "main"
	jobTokenUser  = "gitlab-ci-token"
	localJobToken = "glci-local-job-token"
	localRunner   = "local"

	environmentPrefix = "CI_ENVIRONMENT_"

	releaseDescription = "CI_RELEASE_DESCRIPTION"
	defaultConfigPath  = ".gitlab-ci.yml"
)

func Table() []Def {
	defs := []Def{
		{"CI", `"true"`, func(s *synth) Predef { return s.envOr("CI", constant("true")) }},
		{"GITLAB_CI", `"true"`, func(s *synth) Predef { return s.envOr("GITLAB_CI", constant("true")) }},

		{"CI_PROJECT_DIR", "the mount path inside the container", (*synth).projectDir},
		{"CI_PROJECT_PATH", "git remote get-url origin, or asked", (*synth).projectPath},
		{"CI_PROJECT_NAME", "git remote get-url origin, or asked", (*synth).projectName},
		{"CI_PROJECT_NAMESPACE", "git remote get-url origin, or asked", (*synth).projectNamespace},
		{"CI_PROJECT_ROOT_NAMESPACE", "CI_PROJECT_PATH", (*synth).projectRootNamespace},
		{"CI_PROJECT_PATH_SLUG", "CI_PROJECT_PATH, slugged like the ref", (*synth).projectPathSlug},
		{"CI_PROJECT_ID", "local.yml, else a stable id synthesised from CI_PROJECT_PATH", (*synth).projectID},
		{"CI_PROJECT_URL", "CI_SERVER_URL + CI_PROJECT_PATH", (*synth).projectURL},
		{"CI_REPOSITORY_URL", "CI_SERVER_URL + CI_PROJECT_PATH, with CI_JOB_TOKEN in the form GitLab uses", (*synth).repositoryURL},
		{"CI_API_V4_URL", "CI_SERVER_URL + /api/v4", func(s *synth) Predef { return s.serverSuffix("CI_API_V4_URL", "/api/v4") }},
		{"CI_API_GRAPHQL_URL", "CI_SERVER_URL + /api/graphql", func(s *synth) Predef { return s.serverSuffix("CI_API_GRAPHQL_URL", "/api/graphql") }},

		{"CI_COMMIT_SHA", "git rev-parse HEAD", func(s *synth) Predef { return s.envOr("CI_COMMIT_SHA", fromGit(s.f.Git.HeadSHA)) }},
		{"CI_COMMIT_SHORT_SHA", "the first eight characters of CI_COMMIT_SHA", func(s *synth) Predef { return s.envOr("CI_COMMIT_SHORT_SHA", fromGit(s.f.Git.ShortSHA)) }},
		{"CI_COMMIT_BEFORE_SHA", "git rev-parse HEAD~1, forty zeros on the first commit and by source", (*synth).beforeSHA},
		{"CI_COMMIT_REF_NAME", "profile ref, --ref, environment, git rev-parse --abbrev-ref HEAD", (*synth).refName},
		{"CI_COMMIT_REF_SLUG", "CI_COMMIT_REF_NAME, slugged", (*synth).refSlug},
		{"CI_COMMIT_BRANCH", "profile ref and tag, filtered by source", (*synth).branch},
		{"CI_COMMIT_TAG", "profile ref and tag, filtered by source", (*synth).tag},
		{"CI_COMMIT_REF_PROTECTED", "profile protected", (*synth).refProtected},
		{"CI_COMMIT_MESSAGE", "git log -1, the message, cut to its first 100000 bytes", (*synth).commitMessage},
		{"CI_COMMIT_TITLE", "git log -1, the first line of the message, cut to its first 100000 bytes", (*synth).commitTitle},
		{"CI_COMMIT_DESCRIPTION", "git log -1, after the first line, the whole message when the title is cut, cut to its first 100000 bytes", (*synth).commitDescription},
		{"CI_COMMIT_TIMESTAMP", "git log -1, the committer date (%cI)", func(s *synth) Predef { return s.envOr("CI_COMMIT_TIMESTAMP", fromGit(s.f.Git.Timestamp)) }},
		{"CI_COMMIT_AUTHOR", "git log -1, the author (%an <%ae>)", func(s *synth) Predef { return s.envOr("CI_COMMIT_AUTHOR", fromGit(s.f.Git.Author)) }},
		{"CI_DEFAULT_BRANCH", "git symbolic-ref refs/remotes/origin/HEAD, local.yml, asked, main", (*synth).defaultBranch},

		{"CI_PIPELINE_ID", "the counter of state.json", func(s *synth) Predef { return s.pipelineCounter("CI_PIPELINE_ID", s.f.PipelineID) }},
		{"CI_PIPELINE_IID", "the counter of state.json", func(s *synth) Predef { return s.pipelineCounter("CI_PIPELINE_IID", s.f.PipelineIID) }},
		{"CI_PIPELINE_SOURCE", "profile source", (*synth).pipelineSource},
		{"CI_PIPELINE_CREATED_AT", "the start of the run, RFC 3339 UTC", func(s *synth) Predef { return s.envOr("CI_PIPELINE_CREATED_AT", clock(s.f.Now)) }},
		{"CI_PIPELINE_URL", "CI_PROJECT_URL + /-/pipelines/ + CI_PIPELINE_ID", (*synth).pipelineURL},
		{"CI_PIPELINE_TRIGGERED", "source trigger", func(s *synth) Predef { return s.envOr("CI_PIPELINE_TRIGGERED", constant("true")) }},

		{"CI_JOB_ID", "the job", func(s *synth) Predef { return s.job("CI_JOB_ID", func(j *Job) string { return strconv.Itoa(j.ID) }) }},
		{"CI_JOB_NAME", "the job", func(s *synth) Predef { return s.job("CI_JOB_NAME", func(j *Job) string { return j.Name }) }},
		{"CI_JOB_NAME_SLUG", "the job name, slugged", func(s *synth) Predef { return s.job("CI_JOB_NAME_SLUG", func(j *Job) string { return Slug(j.Name) }) }},
		{"CI_JOB_STAGE", "the job", func(s *synth) Predef { return s.job("CI_JOB_STAGE", func(j *Job) string { return j.Stage }) }},
		{"CI_JOB_STARTED_AT", "the start of the job, RFC 3339 UTC", (*synth).jobStartedAt},
		{"CI_JOB_TOKEN", "a synthetic local token, masked", func(s *synth) Predef { return s.envOr("CI_JOB_TOKEN", synthetic(localJobToken)) }},
		{"CI_NODE_INDEX", "parallel, and only parallel", (*synth).nodeIndex},
		{"CI_NODE_TOTAL", "parallel, 1 without it", (*synth).nodeTotal},

		{"CI_ENVIRONMENT_NAME", "environment:name of the job", func(s *synth) Predef {
			return s.environment("CI_ENVIRONMENT_NAME", func(e Environment) string { return e.Name })
		}},
		{"CI_ENVIRONMENT_SLUG", "environment:name of the job, by the environment slug algorithm", func(s *synth) Predef {
			return s.environment("CI_ENVIRONMENT_SLUG", func(e Environment) string { return EnvironmentSlug(e.Name) })
		}},
		{"CI_ENVIRONMENT_URL", "environment:url of the job", (*synth).environmentURL},
		{"CI_ENVIRONMENT_TIER", "environment:deployment_tier of the job, else inferred from the name", (*synth).environmentTier},

		{"CI_SERVER_URL", "gitlab.url of config.yml", (*synth).serverURL},
		{"CI_SERVER_PROTOCOL", "gitlab.url of config.yml", func(s *synth) Predef {
			return s.serverPart("CI_SERVER_PROTOCOL", func(u *url.URL) string { return u.Scheme })
		}},
		{"CI_SERVER_HOST", "gitlab.url of config.yml", func(s *synth) Predef { return s.serverPart("CI_SERVER_HOST", (*url.URL).Hostname) }},
		{"CI_SERVER_PORT", "gitlab.url of config.yml", func(s *synth) Predef { return s.serverPart("CI_SERVER_PORT", serverPort) }},
		{"CI_SERVER_FQDN", "gitlab.url of config.yml", func(s *synth) Predef { return s.serverPart("CI_SERVER_FQDN", serverFQDN) }},

		{"CI_REGISTRY", "config", func(s *synth) Predef {
			return s.envOr("CI_REGISTRY", configured(s.f.Registry, "no registry is configured"))
		}},
		{"CI_REGISTRY_IMAGE", "config", func(s *synth) Predef {
			return s.envOr("CI_REGISTRY_IMAGE", configured(s.f.RegistryImage, "no registry image is configured"))
		}},
		{"CI_REGISTRY_USER", "gitlab-ci-token", func(s *synth) Predef { return s.envOr("CI_REGISTRY_USER", constant(jobTokenUser)) }},
		{"CI_REGISTRY_PASSWORD", "CI_JOB_TOKEN", func(s *synth) Predef { return s.envOr("CI_REGISTRY_PASSWORD", s.derived("CI_JOB_TOKEN")) }},

		{"CI_RUNNER_ID", "synthetic, local", func(s *synth) Predef { return s.envOr("CI_RUNNER_ID", synthetic("0")) }},
		{"CI_RUNNER_DESCRIPTION", "synthetic, local", func(s *synth) Predef { return s.envOr("CI_RUNNER_DESCRIPTION", synthetic("glci local runner")) }},
		{"CI_RUNNER_EXECUTABLE_ARCH", "the host", func(s *synth) Predef {
			return s.envOr("CI_RUNNER_EXECUTABLE_ARCH", synthetic(runtime.GOOS+"/"+runtime.GOARCH))
		}},
		{"CI_RUNNER_REVISION", "synthetic, local", func(s *synth) Predef { return s.envOr("CI_RUNNER_REVISION", synthetic(localRunner)) }},
		{"CI_RUNNER_SHORT_TOKEN", "synthetic, local", func(s *synth) Predef { return s.envOr("CI_RUNNER_SHORT_TOKEN", synthetic(localRunner)) }},
		{"CI_RUNNER_TAGS", "synthetic, local", func(s *synth) Predef { return s.envOr("CI_RUNNER_TAGS", synthetic("[]")) }},
		{"CI_RUNNER_VERSION", "synthetic, local", func(s *synth) Predef { return s.envOr("CI_RUNNER_VERSION", synthetic(localRunner)) }},

		{"CI_BUILDS_DIR", "CI_PROJECT_DIR without CI_PROJECT_PATH, else /builds", (*synth).buildsDir},
		{"CI_CONCURRENT_ID", "synthetic, local", func(s *synth) Predef { return s.envOr("CI_CONCURRENT_ID", synthetic("0")) }},
		{"CI_CONCURRENT_PROJECT_ID", "synthetic, local", func(s *synth) Predef { return s.envOr("CI_CONCURRENT_PROJECT_ID", synthetic("0")) }},
		{"CI_DISPOSABLE_ENVIRONMENT", "synthetic, local: every job runs in a container of its own", func(*synth) Predef { return synthetic("true") }},
		{"CI_SHARED_ENVIRONMENT", "synthetic, local: undefined, no job runs in a shared environment", func(*synth) Predef {
			return Predef{Source: SourceSynthetic, Reason: "every job runs in a container of its own, not in a shared environment"}
		}},
		{"CI_SERVER_TLS_CA_FILE", "the runner's TLS files for the server: none locally", func(s *synth) Predef { return s.runnerTLS("CI_SERVER_TLS_CA_FILE") }},
		{"CI_SERVER_TLS_CERT_FILE", "the runner's TLS files for the server: none locally", func(s *synth) Predef { return s.runnerTLS("CI_SERVER_TLS_CERT_FILE") }},
		{"CI_SERVER_TLS_KEY_FILE", "the runner's TLS files for the server: none locally", func(s *synth) Predef { return s.runnerTLS("CI_SERVER_TLS_KEY_FILE") }},

		{"CI_JOB_GROUP_NAME", "the job name without the suffix of parallel", func(s *synth) Predef { return s.job("CI_JOB_GROUP_NAME", jobGroupName) }},
		{"CI_JOB_IMAGE", "image: of the job, as written", (*synth).jobImage},
		{"CI_JOB_MANUAL", `profile, else "true" under when: manual or delayed`, (*synth).jobManual},
		{"CI_JOB_STARTED_AT_SLUG", "CI_JOB_STARTED_AT, slugged", (*synth).jobStartedAtSlug},
		{"CI_JOB_STATUS", `"running" while the script runs`, func(s *synth) Predef { return s.job("CI_JOB_STATUS", func(*Job) string { return "running" }) }},
		{"CI_JOB_TIMEOUT", "timeout: of the job, else one hour, the default of a project", (*synth).jobTimeout},
		{"CI_JOB_URL", "CI_PROJECT_URL + /-/jobs/ + CI_JOB_ID", (*synth).jobURL},
		{releaseDescription, "profile, environment: the description of the release of the tag", (*synth).releaseDescription},
		{"CI_ENVIRONMENT_ACTION", "environment:action of the job, start by default", (*synth).environmentAction},
		{"CI_ENVIRONMENT_ID", "environment:name of the job, a stable id synthesised from it", (*synth).environmentID},

		{"CI_CONFIG_PATH", "profile, environment, --file, .gitlab-ci.yml", (*synth).configPath},
		{"CI_PIPELINE_NAME", "workflow:name: the profile", func(s *synth) Predef {
			return s.stated("CI_PIPELINE_NAME", Predef{Source: SourceProfile, Reason: "workflow:name is not given to the synthesis"})
		}},
		{"CI_PIPELINE_SCHEDULE_DESCRIPTION", "profile with source schedule", func(s *synth) Predef {
			return s.stated("CI_PIPELINE_SCHEDULE_DESCRIPTION", unknown("the profile does not set it"))
		}},
		{"CI_OPEN_MERGE_REQUESTS", "profile: the open merge requests of the branch", func(s *synth) Predef {
			return s.stated("CI_OPEN_MERGE_REQUESTS", unknown("the profile does not set it"))
		}},
		{"CI_TRIGGER_SHORT_TOKEN", "profile with source trigger, masked", func(s *synth) Predef {
			return s.stated("CI_TRIGGER_SHORT_TOKEN", unknown("the profile does not set it"))
		}},
		{"TRIGGER_PAYLOAD", "profile with source trigger", func(s *synth) Predef {
			return s.stated("TRIGGER_PAYLOAD", unknown("the profile does not set it"))
		}},
		{"CHAT_CHANNEL", "profile with source chat", func(s *synth) Predef { return s.stated("CHAT_CHANNEL", unknown("the profile does not set it")) }},
		{"CHAT_INPUT", "profile with source chat", func(s *synth) Predef { return s.stated("CHAT_INPUT", unknown("the profile does not set it")) }},
		{"CHAT_USER_ID", "profile with source chat", func(s *synth) Predef { return s.stated("CHAT_USER_ID", unknown("the profile does not set it")) }},
		{"CI_UPSTREAM_JOB_ID", "profile of a downstream pipeline", func(s *synth) Predef {
			return s.stated("CI_UPSTREAM_JOB_ID", unknown("the profile does not set it"))
		}},
		{"CI_UPSTREAM_PIPELINE_ID", "profile of a downstream pipeline", func(s *synth) Predef {
			return s.stated("CI_UPSTREAM_PIPELINE_ID", unknown("the profile does not set it"))
		}},
		{"CI_UPSTREAM_PROJECT_ID", "profile of a downstream pipeline", func(s *synth) Predef {
			return s.stated("CI_UPSTREAM_PROJECT_ID", unknown("the profile does not set it"))
		}},
		{"GITLAB_USER_EMAIL", "profile: the user who started the pipeline", func(s *synth) Predef { return s.stated("GITLAB_USER_EMAIL", unknown("the profile does not set it")) }},
		{"GITLAB_USER_ID", "profile: the user who started the pipeline", func(s *synth) Predef { return s.stated("GITLAB_USER_ID", unknown("the profile does not set it")) }},
		{"GITLAB_USER_LOGIN", "profile: the user who started the pipeline", func(s *synth) Predef { return s.stated("GITLAB_USER_LOGIN", unknown("the profile does not set it")) }},
		{"GITLAB_USER_NAME", "profile: the user who started the pipeline", func(s *synth) Predef { return s.stated("GITLAB_USER_NAME", unknown("the profile does not set it")) }},

		{"CI_COMMIT_MESSAGE_IS_TRUNCATED", `"true" when CI_COMMIT_MESSAGE is longer than 100000 bytes, else "false"`, (*synth).commitMessageTruncated},
		{"CI_COMMIT_TAG_MESSAGE", "profile, environment, git for-each-ref: the message of the annotated tag CI_COMMIT_TAG", (*synth).tagMessage},
		{"CI_COMMIT_USER_LOGIN", "profile: a login of the instance", func(s *synth) Predef {
			return s.stated("CI_COMMIT_USER_LOGIN", unknown("the profile does not set it"))
		}},
		{"CI_DEFAULT_BRANCH_SLUG", "CI_DEFAULT_BRANCH, slugged", (*synth).defaultBranchSlug},

		{"CI_PROJECT_NAMESPACE_SLUG", "CI_PROJECT_NAMESPACE, slugged like the ref", func(s *synth) Predef {
			return s.fromPath("CI_PROJECT_NAMESPACE_SLUG", func(p string) string { return Slug(namespaceOf(p)) })
		}},
		{"CI_PROJECT_NAMESPACE_ID", "a stable id synthesised from CI_PROJECT_NAMESPACE", (*synth).projectNamespaceID},
		{"CI_PROJECT_DESCRIPTION", "profile: the description of the project", func(s *synth) Predef {
			return s.stated("CI_PROJECT_DESCRIPTION", unknown("the profile does not set it"))
		}},
		{"CI_PROJECT_TITLE", "profile: the title of the project", func(s *synth) Predef {
			return s.stated("CI_PROJECT_TITLE", unknown("the profile does not set it"))
		}},
		{"CI_PROJECT_VISIBILITY", "profile: the visibility of the project", func(s *synth) Predef {
			return s.stated("CI_PROJECT_VISIBILITY", unknown("the profile does not set it"))
		}},
		{"CI_PROJECT_TOPICS", "profile: the topics of the project", func(s *synth) Predef {
			return s.stated("CI_PROJECT_TOPICS", unknown("the profile does not set it"))
		}},
		{"CI_PROJECT_REPOSITORY_LANGUAGES", "profile: the languages GitLab detected", func(s *synth) Predef {
			return s.stated("CI_PROJECT_REPOSITORY_LANGUAGES", unknown("the profile does not set it"))
		}},
		{"CI_PAGES_DOMAIN", "CI_SERVER_HOST stands in for the pages domain", (*synth).pagesDomain},
		{"CI_PAGES_HOSTNAME", "CI_PROJECT_ROOT_NAMESPACE + . + CI_PAGES_DOMAIN", (*synth).pagesHostname},
		{"CI_PAGES_URL", "CI_SERVER_PROTOCOL + CI_PAGES_HOSTNAME + CI_PROJECT_NAME", (*synth).pagesURL},

		{"CI_GITLAB_FIPS_MODE", "profile: the instance runs in FIPS mode", func(s *synth) Predef { return s.provided("CI_GITLAB_FIPS_MODE") }},
		{"CI_KUBERNETES_ACTIVE", "profile: the project has a Kubernetes integration", func(s *synth) Predef { return s.provided("CI_KUBERNETES_ACTIVE") }},
		{"KUBECONFIG", "profile: the project has a Kubernetes integration", func(s *synth) Predef { return s.provided("KUBECONFIG") }},
		{"CI_DEPLOY_FREEZE", "profile: a deploy freeze is on", func(s *synth) Predef { return s.provided("CI_DEPLOY_FREEZE") }},
		{"CI_HAS_OPEN_REQUIREMENTS", "profile: the project has open requirements", func(s *synth) Predef { return s.provided("CI_HAS_OPEN_REQUIREMENTS") }},
		{"CI_PROJECT_CLASSIFICATION_LABEL", "profile: the project has a classification label", func(s *synth) Predef {
			return s.provided("CI_PROJECT_CLASSIFICATION_LABEL")
		}},
		{"CI_DEPLOY_USER", "profile: the project has the deploy token gitlab-deploy-token", func(s *synth) Predef { return s.provided("CI_DEPLOY_USER") }},
		{"CI_DEPLOY_PASSWORD", "profile: the project has the deploy token gitlab-deploy-token, masked", func(s *synth) Predef {
			return s.provided("CI_DEPLOY_PASSWORD")
		}},

		{"CI_SERVER", `"yes"`, func(s *synth) Predef { return s.envOr("CI_SERVER", constant("yes")) }},
		{"CI_SERVER_NAME", `"GitLab"`, func(s *synth) Predef { return s.envOr("CI_SERVER_NAME", constant("GitLab")) }},
		{"CI_SERVER_REVISION", "synthetic, local", func(s *synth) Predef { return s.envOr("CI_SERVER_REVISION", synthetic(localRunner)) }},
		{"CI_SERVER_VERSION", "the target version of --gitlab-version or gitlab.version, else the version of the pinned oracle instance, 18.11.9", func(s *synth) Predef { return s.serverVersion("CI_SERVER_VERSION", -1) }},
		{"CI_SERVER_VERSION_MAJOR", "CI_SERVER_VERSION", func(s *synth) Predef { return s.serverVersion("CI_SERVER_VERSION_MAJOR", 0) }},
		{"CI_SERVER_VERSION_MINOR", "CI_SERVER_VERSION", func(s *synth) Predef { return s.serverVersion("CI_SERVER_VERSION_MINOR", 1) }},
		{"CI_SERVER_VERSION_PATCH", "CI_SERVER_VERSION", func(s *synth) Predef { return s.serverVersion("CI_SERVER_VERSION_PATCH", 2) }},
		{"CI_SERVER_SHELL_SSH_HOST", "gitlab.url of config.yml, its host", func(s *synth) Predef {
			return s.serverPart("CI_SERVER_SHELL_SSH_HOST", (*url.URL).Hostname)
		}},
		{"CI_SERVER_SHELL_SSH_PORT", "22", func(s *synth) Predef {
			return s.envOr("CI_SERVER_SHELL_SSH_PORT", Predef{Value: "22", Defined: true, Source: SourceDefault,
				Reason: "the SSH port of the instance is not configured, 22 is assumed"})
		}},
		{"CI_TEMPLATE_REGISTRY_HOST", `"registry.gitlab.com"`, func(s *synth) Predef {
			return s.envOr("CI_TEMPLATE_REGISTRY_HOST", constant("registry.gitlab.com"))
		}},
		{"GITLAB_FEATURES", `"", the features of a Community Edition instance`, func(s *synth) Predef {
			return s.envOr("GITLAB_FEATURES", Predef{Defined: true, Source: SourceConst, Reason: "a Community Edition instance has no licensed features"})
		}},
		{"CI_DEPENDENCY_PROXY_SERVER", "CI_SERVER_HOST + : + CI_SERVER_PORT", func(s *synth) Predef {
			return s.serverPart("CI_DEPENDENCY_PROXY_SERVER", func(u *url.URL) string { return u.Hostname() + ":" + serverPort(u) })
		}},
		{"CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX", "CI_DEPENDENCY_PROXY_SERVER + CI_PROJECT_ROOT_NAMESPACE + /dependency_proxy/containers", func(s *synth) Predef {
			return s.dependencyProxyPrefix("CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX", "CI_PROJECT_ROOT_NAMESPACE")
		}},
		{"CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX", "CI_DEPENDENCY_PROXY_SERVER + CI_PROJECT_NAMESPACE + /dependency_proxy/containers", func(s *synth) Predef {
			return s.dependencyProxyPrefix("CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX", "CI_PROJECT_NAMESPACE")
		}},
		{"CI_DEPENDENCY_PROXY_USER", "gitlab-ci-token", func(s *synth) Predef {
			return s.envOr("CI_DEPENDENCY_PROXY_USER", constant(jobTokenUser))
		}},
		{"CI_DEPENDENCY_PROXY_PASSWORD", "CI_JOB_TOKEN, masked", func(s *synth) Predef {
			return s.envOr("CI_DEPENDENCY_PROXY_PASSWORD", s.derived("CI_JOB_TOKEN"))
		}},
	}

	have := map[string]bool{}
	for _, d := range defs {
		have[d.Name] = true
	}
	for _, r := range Matrix() {
		if have[r.Name] {
			continue
		}
		name := r.Name
		switch {
		case isMergeRequestVar(name):
			defs = append(defs, Def{name, "profile with source merge_request_event, else synthesized from the ref and the base ref, asked when missing", func(s *synth) Predef { return s.mergeRequest(name) }})
		case strings.HasPrefix(name, "CI_EXTERNAL_PULL_REQUEST_"):
			defs = append(defs, Def{name, "profile with source external_pull_request_event", func(s *synth) Predef { return s.provided(name) }})
		}
	}
	slices.SortFunc(defs, func(a, b Def) int { return strings.Compare(a.Name, b.Name) })
	return defs
}

func maskedName(name string) bool {
	switch name {
	case "CI_JOB_TOKEN",
		"CI_REGISTRY_PASSWORD",
		"CI_REPOSITORY_URL",
		"CI_TRIGGER_SHORT_TOKEN",
		"CI_DEPLOY_PASSWORD",
		"CI_DEPENDENCY_PROXY_PASSWORD":
		return true
	default:
		return false
	}
}

func Names() []string {
	defs := Table()
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Name)
	}
	return out
}

type Result struct {
	Vars     []Predef
	Column   Column
	Measured bool
	InsideCI bool
}

func (r Result) Lookup(name string) (Predef, bool) {
	i, ok := slices.BinarySearchFunc(r.Vars, name, func(p Predef, n string) int { return strings.Compare(p.Name, n) })
	if !ok {
		return Predef{}, false
	}
	return r.Vars[i], true
}

func (r Result) Put(s *Store) {
	for _, p := range r.Vars {
		if p.Defined {
			s.Set(p.variable())
		}
	}
}

func Synthesize(f Facts, moment Moment) (Result, errs.List) {
	s := newSynth(f)
	s.moment = moment
	filter := NewFilter(s.source(), s.isTag(), moment)
	res := Result{Column: filter.Column(), Measured: filter.Measured(), InsideCI: s.ciMode}
	for _, d := range Table() {
		// The row of the release says itself why a tag pipeline has none
		provided := d.Name == releaseDescription || s.provides(d.Name)
		if !filter.Allows(d.Name, provided) {
			res.Vars = append(res.Vars, Predef{
				Name:   d.Name,
				Source: SourceProfile,
				Reason: absentReason(filter, moment),
			})
			continue
		}
		p := s.get(d.Name)
		p.Name = d.Name
		res.Vars = append(res.Vars, p)
	}
	return res, s.list
}

func absentReason(f Filter, moment Moment) string {
	kind := f.source
	if kind == "" || kind == sourcePush {
		kind = string(f.Column())
	}
	article := "a "
	if strings.IndexAny(kind, "aeiou") == 0 {
		article = "an "
	}
	if moment == MomentRules {
		return "not defined in " + article + kind + " pipeline while rules are evaluated (SPEC §11.4)"
	}
	return "not defined in " + article + kind + " pipeline (SPEC §11.4)"
}

type synth struct {
	f      Facts
	moment Moment
	ciMode bool
	defs   map[string]Def
	built  map[string]Predef
	busy   map[string]bool
	list   errs.List
	// Guesses met so far by the name being built
	guesses errs.List
}

func newSynth(f Facts) *synth {
	// By the declared source, before the one of a child pipeline replaces it
	f.Env = f.Profile.environ(f.Env)
	if f.Downstream {
		f.Profile.Source = sourceParentPipeline
	}
	s := &synth{f: f, ciMode: InsideCI(f.Env), defs: map[string]Def{}, built: map[string]Predef{}, busy: map[string]bool{}}
	for _, d := range Table() {
		s.defs[d.Name] = d
	}
	return s
}

func (p Profile) environ(env Environ) Environ {
	if env == nil {
		return nil
	}
	return func(name string) (string, bool) {
		v, ok := env(name)
		if name == "CI_COMMIT_TAG" && NeverForTag(p.Source) || name == "CI_PIPELINE_SOURCE" && p.Tag && NeverForTag(v) {
			return "", false
		}
		return v, ok
	}
}

func (s *synth) get(name string) Predef {
	if p, ok := s.built[name]; ok {
		s.guessed(p.Warnings)
		return p
	}
	d, ok := s.defs[name]
	if !ok || s.busy[name] {
		return Predef{Name: name, Reason: "not a predefined variable"}
	}
	s.busy[name] = true
	outer := s.guesses
	s.guesses = errs.List{}
	p := d.build(s)
	p.Warnings, s.guesses = s.guesses, outer
	s.guessed(p.Warnings)
	s.busy[name] = false
	p.Name = name
	p.Masked = maskedName(name)
	s.built[name] = p
	return p
}

func (s *synth) guessed(list errs.List) {
	for _, e := range list.Errs {
		if !slices.ContainsFunc(s.guesses.Errs, func(g errs.Error) bool { return g.Msg == e.Msg }) {
			s.guesses.Add(e)
		}
	}
}

func (s *synth) warn(e errs.Error) {
	s.list.Add(e)
	s.guesses.Add(e)
}

func (s *synth) derived(name string) Predef {
	p := s.get(name)
	if p.Defined && p.Source != SourceUnknown {
		p.Source = SourceDerived
	}
	p.Name = ""
	return p
}

func InsideCI(env Environ) bool {
	if env == nil {
		return false
	}
	v, ok := env("GITLAB_CI")
	return ok && v == "true"
}

func (s *synth) lookupEnv(name string) (string, bool) {
	if s.f.Env == nil {
		return "", false
	}
	return s.f.Env(name)
}

func (s *synth) env(name string) (Predef, bool) {
	if !s.ciMode {
		return Predef{}, false
	}
	v, ok := s.lookupEnv(name)
	if !ok {
		return Predef{}, false
	}
	return Predef{Value: v, Defined: true, Source: SourceEnv}, true
}

func (s *synth) envOr(name string, otherwise Predef) Predef {
	if p, ok := s.env(name); ok {
		return p
	}
	return otherwise
}

func (s *synth) ask(name, why string) (Predef, bool) {
	if s.f.Asker == nil {
		return Predef{}, false
	}
	v, ok := s.f.Asker.Ask(name, why)
	if !ok {
		return Predef{}, false
	}
	return Predef{Value: v, Defined: true, Source: SourceAsked}, true
}

func (s *synth) provides(name string) bool {
	if _, ok := s.f.Profile.Variables[name]; ok {
		return true
	}
	_, ok := s.env(name)
	return ok
}

func (s *synth) source() string {
	if s.f.Profile.Source != "" {
		return s.f.Profile.Source
	}
	if p, ok := s.env("CI_PIPELINE_SOURCE"); ok {
		return p.Value
	}
	return sourcePush
}

func (s *synth) isTag() bool {
	if s.f.Profile.Tag {
		return true
	}
	if s.refDeclared() {
		return false
	}
	_, ok := s.env("CI_COMMIT_TAG")
	return ok
}

func (s *synth) refDeclared() bool {
	return s.profileRef() != "" || s.f.RefFlag != ""
}

func (s *synth) refEnv(name string) (Predef, bool) {
	if s.refDeclared() {
		return Predef{}, false
	}
	return s.env(name)
}

func (s *synth) profileRef() string {
	if r := s.f.Profile.Ref; r != "HEAD" {
		return r
	}
	return ""
}

func constant(v string) Predef {
	return Predef{Value: v, Defined: true, Source: SourceConst}
}

func synthetic(v string) Predef {
	return Predef{Value: v, Defined: true, Source: SourceSynthetic}
}

func unknown(reason string) Predef {
	return Predef{Defined: true, Source: SourceUnknown, Reason: reason}
}

func fromGit(v gitctx.Value) Predef {
	if v.OK() {
		return Predef{Value: v.Text, Defined: true, Source: SourceGit}
	}
	return unknown(v.Reason)
}

func (s *synth) pipelineCounter(name string, n int) Predef {
	if s.f.PipelineFlag > 0 {
		return Predef{Value: strconv.Itoa(s.f.PipelineFlag), Defined: true, Source: SourceFlag}
	}
	return s.envOr(name, counter(n))
}

func counter(n int) Predef {
	if n <= 0 {
		return unknown("the counter of state.json was not read")
	}
	return Predef{Value: strconv.Itoa(n), Defined: true, Source: SourceState}
}

func clock(t time.Time) Predef {
	if t.IsZero() {
		return unknown("the start time is not known yet")
	}
	return Predef{Value: t.UTC().Format(time.RFC3339), Defined: true, Source: SourceClock}
}

func configured(v, missing string) Predef {
	if v == "" {
		return unknown(missing)
	}
	return Predef{Value: v, Defined: true, Source: SourceConfig}
}

func (s *synth) refName() Predef {
	if r := s.profileRef(); r != "" {
		return Predef{Value: r, Defined: true, Source: SourceProfile}
	}
	if s.f.RefFlag != "" {
		return Predef{Value: s.f.RefFlag, Defined: true, Source: SourceFlag}
	}
	if p, ok := s.env("CI_COMMIT_REF_NAME"); ok {
		return p
	}
	if s.f.Git.Branch.OK() {
		return fromGit(s.f.Git.Branch)
	}
	return unknown("no ref: the profile names none, --ref was not given and git has no branch (" + s.f.Git.Branch.Reason + ")")
}

func (s *synth) refSlug() Predef {
	if p, ok := s.refEnv("CI_COMMIT_REF_SLUG"); ok {
		return p
	}
	p := s.derived("CI_COMMIT_REF_NAME")
	p.Value = Slug(p.Value)
	return p
}

func (s *synth) branch() Predef {
	if p, ok := s.refEnv("CI_COMMIT_BRANCH"); ok {
		return p
	}
	return s.derived("CI_COMMIT_REF_NAME")
}

func (s *synth) tag() Predef {
	if p, ok := s.refEnv("CI_COMMIT_TAG"); ok {
		return p
	}
	if !s.profileTagged() && s.f.Git.Tag.OK() {
		return fromGit(s.f.Git.Tag)
	}
	return s.derived("CI_COMMIT_REF_NAME")
}

func (s *synth) profileTagged() bool {
	return s.f.Profile.Tag && s.refDeclared()
}

func (s *synth) refProtected() Predef {
	if p, ok := s.refEnv("CI_COMMIT_REF_PROTECTED"); ok {
		return p
	}
	return Predef{Value: strconv.FormatBool(s.f.Profile.Protected), Defined: true, Source: SourceProfile}
}

func (s *synth) pipelineSource() Predef {
	if s.f.Profile.Source != "" {
		return Predef{Value: s.f.Profile.Source, Defined: true, Source: SourceProfile}
	}
	if p, ok := s.env("CI_PIPELINE_SOURCE"); ok {
		return p
	}
	return Predef{Value: sourcePush, Defined: true, Source: SourceDefault}
}

func (s *synth) beforeSHA() Predef {
	if p, ok := s.env("CI_COMMIT_BEFORE_SHA"); ok {
		return p
	}
	switch src := s.source(); src {
	case sourceMR, sourceSchedule, sourceWeb, sourceAPI, sourceTrigger:
		return Predef{Value: zeroSHA, Defined: true, Source: SourceProfile,
			Reason: "a " + src + " pipeline carries forty zeros whatever git says (SPEC §11.4)"}
	}
	before := s.f.Git.BeforeSHA
	if before.OK() {
		return fromGit(before)
	}
	if !s.isTag() && s.f.Git.Shallow.Has(gitctx.ShallowDepth) {
		s.warn(errs.New("", errs.Position{},
			"CI_COMMIT_BEFORE_SHA is forty zeros because the clone is shallow, GitLab takes it from the push event and may give a real sha").
			WithHint("fetch more history (git fetch --deepen) for rules that compare CI_COMMIT_BEFORE_SHA to match GitLab"))
	}
	if before.State == gitctx.ValueAbsent {
		return Predef{Value: zeroSHA, Defined: true, Source: SourceGit, Reason: before.Reason}
	}
	return Predef{Value: zeroSHA, Defined: true, Source: SourceDefault, Reason: before.Reason}
}

func (s *synth) defaultBranch() Predef {
	if p, _ := defaultBranchOf(s.f.Env, s.f.Git.DefaultBranch, s.f.Local.DefaultBranch); p.Defined {
		return p
	}
	if p, ok := s.ask(defaultBranchVar, "git does not know refs/remotes/origin/HEAD"); ok {
		return p
	}
	s.warn(errs.New("", errs.Position{}, "CI_DEFAULT_BRANCH could not be determined, assuming main").
		WithHint("set default_branch in .glci/local.yml"))
	return Predef{Value: fallbackMain, Defined: true, Source: SourceDefault,
		Reason: "git, local.yml and the user gave no default branch"}
}

func (s *synth) commitTitle() Predef {
	if p, ok := s.env("CI_COMMIT_TITLE"); ok {
		return p
	}
	p := fromGit(s.f.Git.Message)
	if p.Defined && p.Source == SourceGit {
		p.Value = truncateBytes(CommitTitle(p.Value))
	}
	return p
}

const commitMessageLimit = 100000

func truncateBytes(text string) string {
	if len(text) > commitMessageLimit {
		return text[:commitMessageLimit]
	}
	return text
}

func (s *synth) commitMessage() Predef {
	if p, ok := s.env("CI_COMMIT_MESSAGE"); ok {
		return p
	}
	p := fromGit(s.f.Git.Message)
	p.Value = truncateBytes(p.Value)
	return p
}

func (s *synth) commitMessageTruncated() Predef {
	if p, ok := s.env("CI_COMMIT_MESSAGE_IS_TRUNCATED"); ok {
		return p
	}
	msg := s.f.Git.Message
	if !msg.OK() {
		return constant("false")
	}
	return Predef{Value: strconv.FormatBool(len(msg.Text) > commitMessageLimit), Defined: true, Source: SourceGit}
}

func (s *synth) commitDescription() Predef {
	if p, ok := s.env("CI_COMMIT_DESCRIPTION"); ok {
		return p
	}
	msg := s.f.Git.Message
	if msg.State == gitctx.ValueAbsent {
		return Predef{Defined: true, Source: SourceGit, Reason: msg.Reason}
	}
	p := fromGit(msg)
	if p.Defined && p.Source == SourceGit {
		p.Value = truncateBytes(CommitDescription(p.Value))
	}
	return p
}

func (s *synth) projectPath() Predef {
	if p, ok := s.env("CI_PROJECT_PATH"); ok {
		return p
	}
	if s.f.Git.RemoteURL.OK() {
		if path := remotePath(s.f.Git.RemoteURL.Text); path != "" {
			return Predef{Value: path, Defined: true, Source: SourceGit}
		}
	}
	if p, ok := s.ask("CI_PROJECT_PATH", "the URL of origin names no project"); ok {
		return p
	}
	return unknown("the URL of origin names no project: " + s.f.Git.RemoteURL.Reason)
}

func (s *synth) fromPath(name string, part func(path string) string) Predef {
	if p, ok := s.env(name); ok {
		return p
	}
	p := s.derived("CI_PROJECT_PATH")
	if p.Value != "" {
		p.Value = part(p.Value)
	}
	return p
}

func (s *synth) projectName() Predef {
	return s.fromPath("CI_PROJECT_NAME", func(p string) string { return p[strings.LastIndexByte(p, '/')+1:] })
}

func (s *synth) projectNamespace() Predef {
	return s.fromPath("CI_PROJECT_NAMESPACE", namespaceOf)
}

func namespaceOf(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i]
	}
	return ""
}

func (s *synth) projectRootNamespace() Predef {
	return s.fromPath("CI_PROJECT_ROOT_NAMESPACE", func(p string) string {
		if i := strings.IndexByte(p, '/'); i >= 0 {
			return p[:i]
		}
		return p
	})
}

func (s *synth) projectPathSlug() Predef {
	return s.fromPath("CI_PROJECT_PATH_SLUG", Slug)
}

func (s *synth) projectID() Predef {
	if p, ok := s.env("CI_PROJECT_ID"); ok {
		return p
	}
	if id := s.f.Local.ProjectID; id != "" {
		return Predef{Value: id, Defined: true, Source: SourceLocal}
	}
	path := s.get("CI_PROJECT_PATH")
	if path.Value == "" {
		return unknown("no project id in local.yml and no project path to derive one from")
	}
	return synthetic(stableID(path.Value))
}

func stableID(text string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(text))
	return strconv.FormatUint(uint64(h.Sum32()%1_000_000_000)+1, 10)
}

func ProjectDir(f Facts) string {
	return newSynth(f).get("CI_PROJECT_DIR").Value
}

func (s *synth) projectDir() Predef {
	if p, ok := s.env("CI_PROJECT_DIR"); ok {
		return p
	}
	if s.f.ProjectDir != "" {
		return Predef{Value: s.f.ProjectDir, Defined: true, Source: SourceConfig}
	}
	path := s.get("CI_PROJECT_PATH")
	if path.Value == "" {
		return unknown("no mount path and no project path")
	}
	return Predef{Value: "/builds/" + path.Value, Defined: true, Source: SourceDefault}
}

func (s *synth) serverURL() Predef {
	if p, ok := s.env("CI_SERVER_URL"); ok {
		return p
	}
	if u, _ := serverBase(s.f.ServerURL); u != "" {
		return Predef{Value: u, Defined: true, Source: SourceConfig}
	}
	if p, ok := s.ask("CI_SERVER_URL", "gitlab.url is not set in config.yml"); ok {
		p.Value, _ = serverBase(p.Value)
		return p
	}
	return unknown("gitlab.url is not set in config.yml")
}

func (s *synth) serverSuffix(name, suffix string) Predef {
	if p, ok := s.env(name); ok {
		return p
	}
	p := s.derived("CI_SERVER_URL")
	if p.Value != "" {
		p.Value += suffix
	}
	return p
}

func (s *synth) serverPart(name string, part func(*url.URL) string) Predef {
	if p, ok := s.env(name); ok {
		return p
	}
	p := s.derived("CI_SERVER_URL")
	if p.Value == "" {
		return p
	}
	u, err := url.Parse(p.Value)
	if err != nil || u.Host == "" {
		return unknown("CI_SERVER_URL is not a URL")
	}
	p.Value = part(u)
	return p
}

func serverPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == "http" {
		return "80"
	}
	return "443"
}

func ServerFQDN(serverURL string) string {
	_, u := serverBase(serverURL)
	if u == nil {
		return ""
	}
	return serverFQDN(u)
}

// gitlab.url may carry user:password; no CI_SERVER_* value derived from it does
func serverBase(raw string) (string, *url.URL) {
	trimmed := strings.TrimRight(raw, "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return trimmed, nil
	}
	u.User = nil
	return strings.TrimRight(u.String(), "/"), u
}

func serverFQDN(u *url.URL) string {
	if p := u.Port(); p != "" && p != serverPort(&url.URL{Scheme: u.Scheme}) {
		return u.Hostname() + ":" + p
	}
	return u.Hostname()
}

func (s *synth) projectURL() Predef {
	if p, ok := s.env("CI_PROJECT_URL"); ok {
		return p
	}
	server, path := s.derived("CI_SERVER_URL"), s.get("CI_PROJECT_PATH")
	if server.Value == "" || path.Value == "" {
		return unknown("CI_SERVER_URL or CI_PROJECT_PATH is not known")
	}
	server.Value += "/" + path.Value
	return server
}

func (s *synth) repositoryURL() Predef {
	if p, ok := s.env("CI_REPOSITORY_URL"); ok {
		return p
	}
	server, path := s.get("CI_SERVER_URL"), s.get("CI_PROJECT_PATH")
	u, err := url.Parse(server.Value)
	if server.Value == "" || path.Value == "" || err != nil || u.Host == "" {
		return unknown("CI_SERVER_URL or CI_PROJECT_PATH is not known")
	}
	u.User = url.UserPassword(jobTokenUser, s.get("CI_JOB_TOKEN").Value)
	u.Path = strings.TrimRight(u.Path, "/") + "/" + path.Value + ".git"
	return Predef{Value: u.String(), Defined: true, Source: SourceDerived}
}

func (s *synth) pipelineURL() Predef {
	if p, ok := s.env("CI_PIPELINE_URL"); ok && s.f.PipelineFlag <= 0 {
		return p
	}
	project, id := s.derived("CI_PROJECT_URL"), s.get("CI_PIPELINE_ID")
	if project.Value == "" || id.Value == "" {
		return unknown("CI_PROJECT_URL or CI_PIPELINE_ID is not known")
	}
	project.Value += "/-/pipelines/" + id.Value
	return project
}

func (s *synth) job(name string, value func(*Job) string) Predef {
	if s.f.Job == nil {
		return Predef{Source: SourceJob, Reason: "no job: pipeline-level rules see no job variables"}
	}
	return Predef{Value: value(s.f.Job), Defined: true, Source: SourceJob}
}

func (s *synth) jobStartedAt() Predef {
	p := s.job("CI_JOB_STARTED_AT", func(*Job) string { return "" })
	if p.Source == SourceJob && p.Defined {
		p = clock(s.f.Job.StartedAt)
	}
	return p
}

func (s *synth) nodeIndex() Predef {
	if s.f.Job == nil || s.f.Job.NodeTotal <= 0 {
		return Predef{Source: SourceJob, Reason: "defined under parallel only"}
	}
	return Predef{Value: strconv.Itoa(s.f.Job.NodeIndex), Defined: true, Source: SourceJob}
}

func (s *synth) nodeTotal() Predef {
	return s.job("CI_NODE_TOTAL", func(j *Job) string {
		if j.NodeTotal <= 0 {
			return "1"
		}
		return strconv.Itoa(j.NodeTotal)
	})
}

func (s *synth) environment(name string, value func(Environment) string) Predef {
	if s.f.Job == nil || s.f.Job.Environment.Name == "" {
		return Predef{Source: SourceJob, Reason: "the job has no environment"}
	}
	return Predef{Value: value(s.f.Job.Environment), Defined: true, Source: SourceJob}
}

func (s *synth) environmentURL() Predef {
	p := s.environment("CI_ENVIRONMENT_URL", func(e Environment) string { return e.URL })
	if p.Source == SourceJob && p.Defined && p.Value == "" {
		return Predef{Source: SourceJob, Reason: "the environment has no url"}
	}
	return p
}

func (s *synth) environmentTier() Predef {
	p := s.environment("CI_ENVIRONMENT_TIER", func(e Environment) string { return e.Tier })
	if p.Source == SourceJob && p.Defined && p.Value == "" {
		if s.moment == MomentRules {
			return Predef{Source: SourceJob, Reason: "rules are evaluated before GitLab saves the environment the tier comes from"}
		}
		p.Value = EnvironmentTier(s.f.Job.Environment.Name)
		p.Source = SourceDerived
	}
	return p
}

func (s *synth) mergeRequest(name string) Predef {
	if p := s.provided(name); p.Defined {
		return p
	}
	if p, ok := s.synthesizedMR(name); ok {
		return p
	}
	if p, ok := s.ask(name, "the profile of a merge request pipeline does not set it"); ok {
		return p
	}
	return unknown("the profile does not set it")
}

func (s *synth) synthesizedMR(name string) (Predef, bool) {
	if s.f.Profile.Source != sourceMR {
		return Predef{}, false
	}
	switch name {
	case "CI_MERGE_REQUEST_SOURCE_BRANCH_NAME":
		return s.mrFrom("CI_COMMIT_REF_NAME", "the source branch is CI_COMMIT_REF_NAME")
	case "CI_MERGE_REQUEST_TARGET_BRANCH_NAME":
		return s.mrTargetBranch()
	case "CI_MERGE_REQUEST_DIFF_BASE_SHA":
		return s.mrDiffBase()
	case "CI_MERGE_REQUEST_ID", "CI_MERGE_REQUEST_IID", "CI_MERGE_REQUEST_DIFF_ID":
		return mrValue("1", "the counters of a made-up merge request are 1"), true
	case "CI_MERGE_REQUEST_REF_PATH":
		iid := s.get("CI_MERGE_REQUEST_IID")
		if !iid.Defined || iid.Source == SourceUnknown {
			return Predef{}, false
		}
		return mrValue("refs/merge-requests/"+iid.Value+"/head", "the head ref of CI_MERGE_REQUEST_IID"), true
	case "CI_MERGE_REQUEST_PROJECT_ID", "CI_MERGE_REQUEST_SOURCE_PROJECT_ID":
		return s.mrFrom("CI_PROJECT_ID", "the merge request is within this project")
	case "CI_MERGE_REQUEST_PROJECT_PATH", "CI_MERGE_REQUEST_SOURCE_PROJECT_PATH":
		return s.mrFrom("CI_PROJECT_PATH", "the merge request is within this project")
	case "CI_MERGE_REQUEST_PROJECT_URL", "CI_MERGE_REQUEST_SOURCE_PROJECT_URL":
		return s.mrFrom("CI_PROJECT_URL", "the merge request is within this project")
	case "CI_MERGE_REQUEST_EVENT_TYPE":
		return mrValue("detached", "a made-up merge request has a detached pipeline"), true
	case "CI_MERGE_REQUEST_SOURCE_BRANCH_SHA", "CI_MERGE_REQUEST_TARGET_BRANCH_SHA":
		return mrValue("", "a detached pipeline defines the branch SHAs empty"), true
	case "CI_MERGE_REQUEST_TITLE":
		return s.mrFrom("CI_COMMIT_TITLE", "the title is CI_COMMIT_TITLE")
	case "CI_MERGE_REQUEST_DESCRIPTION_IS_TRUNCATED":
		return mrValue("false", "a made-up merge request has an empty description"), true
	case "CI_MERGE_REQUEST_DRAFT":
		return mrValue("false", "a made-up merge request is not a draft"), true
	case "CI_MERGE_REQUEST_SQUASH_ON_MERGE":
		return mrValue("false", "a made-up merge request does not squash"), true
	case "CI_MERGE_REQUEST_SOURCE_BRANCH_PROTECTED", "CI_MERGE_REQUEST_TARGET_BRANCH_PROTECTED":
		return mrValue(strconv.FormatBool(s.f.Profile.Protected),
			"both branches follow the protection of the pipeline"), true
	}
	return Predef{}, false
}

func (s *synth) mrFrom(from, reason string) (Predef, bool) {
	p := s.get(from)
	if !p.Defined || p.Source == SourceUnknown {
		return Predef{}, false
	}
	return mrValue(p.Value, reason), true
}

const synthesizedMRPrefix = "synthesized for merge_request_event: "

func mrValue(v, reason string) Predef {
	return Predef{Value: v, Defined: true, Source: SourceMergeRequest, Reason: synthesizedMRPrefix + reason}
}

func (s *synth) mrTargetBranch() (Predef, bool) {
	base := s.f.Profile.BaseRef
	if base == "" {
		return s.mrFrom("CI_DEFAULT_BRANCH", "the target branch is CI_DEFAULT_BRANCH, no base ref was given")
	}
	name, asWritten := s.baseBranch(base)
	switch {
	case name == "":
		return s.mrFrom("CI_DEFAULT_BRANCH", "the target branch is CI_DEFAULT_BRANCH, the base ref "+strconv.Quote(base)+" names no branch")
	case asWritten:
		return mrValue(name, "the target branch is "+name+", the base ref as written: git does not know it"), true
	default:
		return mrValue(name, "the target branch is "+name+", the branch of the base ref"), true
	}
}

func (s *synth) baseBranch(base string) (name string, asWritten bool) {
	if isRevision(base) {
		return "", false
	}
	if strings.HasPrefix(base, "refs/") {
		return branchOfRef(base), false
	}
	if rest, ok := strings.CutPrefix(base, "origin/"); ok {
		return branchName(rest), false
	}
	if s.f.BaseRefName == nil {
		return base, true
	}
	switch full := s.f.BaseRefName(base); full.State {
	case gitctx.ValuePresent:
		return branchOfRef(full.Text), false
	case gitctx.ValueAbsent:
		return "", false
	default:
		return base, true
	}
}

func isRevision(ref string) bool {
	return ref == "HEAD" || ref == "@" || isFullSHA(ref) || strings.HasPrefix(ref, "-") ||
		strings.ContainsAny(ref, `~^:?*[\ `) || strings.Contains(ref, "..") || strings.Contains(ref, "@{") ||
		strings.ContainsFunc(ref, unicode.IsControl)
}

func branchOfRef(full string) string {
	if name, ok := strings.CutPrefix(full, "refs/heads/"); ok {
		return branchName(name)
	}
	remote, ok := strings.CutPrefix(full, "refs/remotes/")
	if !ok {
		return ""
	}
	_, name, _ := strings.Cut(remote, "/")
	return branchName(name)
}

func branchName(name string) string {
	if name == "HEAD" || isFullSHA(name) {
		return ""
	}
	return name
}

func (s *synth) mrDiffBase() (Predef, bool) {
	if s.f.DiffBase == nil {
		return Predef{}, false
	}
	base := "origin/" + s.f.Git.DefaultName.Text
	if ref := s.f.Profile.BaseRef; ref != "" {
		base = "the base ref " + strconv.Quote(ref)
	}
	switch sha := s.f.DiffBase(); sha.State {
	case gitctx.ValuePresent:
		return mrValue(sha.Text, "the merge base of "+base+" and HEAD"), true
	case gitctx.ValueAbsent:
		return Predef{Source: SourceMergeRequest, Reason: synthesizedMRPrefix + base + " and HEAD have unrelated histories"}, true
	default:
		why := "no merge base: " + sha.Reason
		if p, ok := s.ask("CI_MERGE_REQUEST_DIFF_BASE_SHA", why); ok {
			return p, true
		}
		return unknown(why), true
	}
}

func isFullSHA(text string) bool {
	if len(text) != 40 && len(text) != 64 {
		return false
	}
	for _, r := range text {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

func (s *synth) provided(name string) Predef {
	if v, ok := s.f.Profile.Variables[name]; ok {
		return Predef{Value: v, Defined: true, Source: SourceProfile}
	}
	if p, ok := s.env(name); ok {
		return p
	}
	return Predef{Source: SourceProfile, Reason: "the profile does not set it"}
}

func (s *synth) stated(name string, otherwise Predef) Predef {
	if p := s.provided(name); p.Defined {
		return p
	}
	return otherwise
}

func (s *synth) statedForTag(name string, otherwise func() Predef) Predef {
	if v, ok := s.f.Profile.Variables[name]; ok {
		return Predef{Value: v, Defined: true, Source: SourceProfile}
	}
	if p, ok := s.refEnv(name); ok {
		return p
	}
	return otherwise()
}

func (s *synth) releaseDescription() Predef {
	return s.statedForTag(releaseDescription, func() Predef {
		return Predef{Source: SourceProfile, Reason: "the releases of the project are not read, the profile sets it"}
	})
}

func (s *synth) tagMessage() Predef {
	p := s.statedForTag("CI_COMMIT_TAG_MESSAGE", func() Predef {
		tag := s.get("CI_COMMIT_TAG").Value
		if tag == "" || s.f.TagMessage == nil {
			return unknown("the message of the tag is not read from git and the profile does not set it")
		}
		return fromGit(s.f.TagMessage(tag))
	})
	p.Expand = true
	return p
}

func (s *synth) configPath() Predef {
	path := Predef{Value: s.f.ConfigPath, Defined: true, Source: SourceFlag}
	switch s.f.ConfigPath {
	case defaultConfigPath:
		path.Source = SourceDefault
	case "":
		path = Predef{Value: defaultConfigPath, Defined: true, Source: SourceDefault,
			Reason: "no file of the project is named as the configuration, " + defaultConfigPath + " is its default"}
	}
	return s.stated("CI_CONFIG_PATH", path)
}

func (s *synth) jobStated(name string, otherwise Predef) Predef {
	if v, ok := s.f.Profile.Variables[name]; ok {
		return Predef{Value: v, Defined: true, Source: SourceProfile}
	}
	return otherwise
}

func (s *synth) jobManual() Predef {
	p := s.job("CI_JOB_MANUAL", func(*Job) string { return "true" })
	if !p.Defined {
		return p
	}
	if !s.f.Job.Manual {
		p = Predef{Source: SourceJob, Reason: "the job is neither manual nor delayed"}
	}
	return s.jobStated("CI_JOB_MANUAL", p)
}

func (s *synth) jobImage() Predef {
	p := s.job("CI_JOB_IMAGE", func(j *Job) string { return j.Image })
	if !p.Defined {
		return p
	}
	if p.Value == "" {
		p = Predef{Source: SourceJob, Reason: "the job names no image"}
	}
	return s.jobStated("CI_JOB_IMAGE", p)
}

func (s *synth) jobStartedAtSlug() Predef {
	p := s.derived("CI_JOB_STARTED_AT")
	if p.Defined && p.Value != "" {
		p.Value = Slug(p.Value)
	}
	return p
}

func (s *synth) jobTimeout() Predef {
	p := s.job("CI_JOB_TIMEOUT", func(j *Job) string { return strconv.FormatInt(int64(j.Timeout/time.Second), 10) })
	if p.Defined && s.f.Job.Timeout == 0 {
		return Predef{Value: "3600", Defined: true, Source: SourceDefault, Reason: "the project timeout is not known, one hour is its default"}
	}
	return p
}

func (s *synth) jobURL() Predef {
	id := s.get("CI_JOB_ID")
	if !id.Defined {
		id.Name = ""
		return id
	}
	project := s.derived("CI_PROJECT_URL")
	if project.Value == "" || id.Value == "" {
		return unknown("CI_PROJECT_URL or CI_JOB_ID is not known")
	}
	project.Value += "/-/jobs/" + id.Value
	return project
}

var parallelSuffix = regexp.MustCompile(`(?:[\x08\s\v:]+(?:\[.*\]|\d+[\s\v:/\\]+\d+)){1,3}[\s\v]*\z`)

func jobGroupName(j *Job) string {
	name := j.Name
	if loc := parallelSuffix.FindStringIndex(name); loc != nil {
		name = name[:loc[0]]
	}
	return strings.Trim(name, "\x00\t\n\v\f\r ")
}

func (s *synth) environmentAction() Predef {
	p := s.environment("CI_ENVIRONMENT_ACTION", func(e Environment) string { return e.Action })
	if p.Source == SourceJob && p.Defined && p.Value != "" {
		return s.jobStated("CI_ENVIRONMENT_ACTION", p)
	}
	if p.Source == SourceJob && p.Defined {
		return s.jobStated("CI_ENVIRONMENT_ACTION", Predef{Value: "start", Defined: true, Source: SourceDefault,
			Reason: "the job context carries no environment:action, start is its default"})
	}
	return p
}

func (s *synth) environmentID() Predef {
	p := s.environment("CI_ENVIRONMENT_ID", func(e Environment) string { return stableID(e.Name) })
	if p.Source == SourceJob && p.Defined {
		p.Source = SourceSynthetic
	}
	return p
}

func (s *synth) buildsDir() Predef {
	if p, ok := s.env("CI_BUILDS_DIR"); ok {
		return p
	}
	dir, path := s.get("CI_PROJECT_DIR"), s.get("CI_PROJECT_PATH")
	if path.Value != "" {
		if base, ok := strings.CutSuffix(dir.Value, "/"+path.Value); ok && base != "" {
			return Predef{Value: base, Defined: true, Source: SourceDerived}
		}
	}
	return synthetic("/builds")
}

func (s *synth) runnerTLS(name string) Predef {
	return s.envOr(name, Predef{Source: SourceSynthetic, Reason: "the local runner has no TLS files for the server"})
}

func (s *synth) defaultBranchSlug() Predef {
	if p, ok := s.env("CI_DEFAULT_BRANCH_SLUG"); ok {
		return p
	}
	p := s.derived("CI_DEFAULT_BRANCH")
	if p.Value != "" {
		p.Value = Slug(p.Value)
	}
	return p
}

func (s *synth) projectNamespaceID() Predef {
	if p, ok := s.env("CI_PROJECT_NAMESPACE_ID"); ok {
		return p
	}
	ns := s.get("CI_PROJECT_NAMESPACE")
	if ns.Value == "" {
		return unknown("no project namespace to derive an id from")
	}
	return synthetic(stableID(ns.Value))
}

func (s *synth) pagesDomain() Predef {
	p := s.serverPart("CI_PAGES_DOMAIN", (*url.URL).Hostname)
	if p.Source == SourceDerived && p.Defined {
		p.Reason = "the pages domain of the instance is not configured, the server host stands in"
	}
	return p
}

func (s *synth) pagesHostname() Predef {
	if p, ok := s.env("CI_PAGES_HOSTNAME"); ok {
		return p
	}
	domain, root := s.derived("CI_PAGES_DOMAIN"), s.get("CI_PROJECT_ROOT_NAMESPACE")
	if domain.Value == "" || root.Value == "" {
		return unknown("CI_PAGES_DOMAIN or CI_PROJECT_ROOT_NAMESPACE is not known")
	}
	domain.Value = strings.ToLower(root.Value) + "." + domain.Value
	return domain
}

func (s *synth) pagesURL() Predef {
	if p, ok := s.env("CI_PAGES_URL"); ok {
		return p
	}
	host, proto, name := s.derived("CI_PAGES_HOSTNAME"), s.get("CI_SERVER_PROTOCOL"), s.get("CI_PROJECT_NAME")
	if host.Value == "" || proto.Value == "" || name.Value == "" {
		return unknown("CI_PAGES_HOSTNAME, CI_SERVER_PROTOCOL or CI_PROJECT_NAME is not known")
	}
	host.Value = proto.Value + "://" + host.Value + "/" + name.Value
	return host
}

func (s *synth) dependencyProxyPrefix(name, namespace string) Predef {
	if p, ok := s.env(name); ok {
		return p
	}
	server, ns := s.derived("CI_DEPENDENCY_PROXY_SERVER"), s.get(namespace)
	if server.Value == "" || ns.Value == "" {
		return unknown("CI_DEPENDENCY_PROXY_SERVER or " + namespace + " is not known")
	}
	server.Value += "/" + ns.Value + "/dependency_proxy/containers"
	return server
}

func (s *synth) serverVersion(name string, part int) Predef {
	if s.f.ServerVersion != "" {
		return Predef{Value: versionPart(s.f.ServerVersion, part), Defined: true, Source: SourceConfig}
	}
	if p, ok := s.env(name); ok {
		return p
	}
	if p, ok := s.env("CI_SERVER_VERSION"); ok {
		p.Value = versionPart(p.Value, part)
		return p
	}
	return Predef{Value: versionPart(gitlabver.OracleInstance().String(), part), Defined: true, Source: SourceDefault,
		Reason: "the version of the instance is not known, the version the predefined table is pinned to stands in"}
}

func versionPart(version string, part int) string {
	parts := strings.Split(version, ".")
	for len(parts) < 3 {
		parts = append(parts, "0")
	}
	if part >= 0 && part < len(parts) {
		return parts[part]
	}
	return strings.Join(parts[:3], ".")
}

func RemoteProjectPath(remote string) string {
	return remotePath(remote)
}

func remotePath(remote string) string {
	var path string
	switch {
	case strings.Contains(remote, "://"):
		u, err := url.Parse(remote)
		if err != nil || u.Host == "" {
			return ""
		}
		path = u.Path
	case strings.Contains(remote, ":") && !strings.HasPrefix(remote, "/") && !isDrive(remote):
		path = scpPath(remote)
	default:
		return ""
	}
	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	if !strings.Contains(path, "/") || strings.ContainsAny(path, "@:") {
		return ""
	}
	return path
}

func RemoteHost(remote string) string {
	switch {
	case strings.Contains(remote, "://"):
		u, err := url.Parse(remote)
		if err != nil {
			return ""
		}
		return u.Hostname()
	case strings.Contains(remote, ":") && !strings.HasPrefix(remote, "/") && !isDrive(remote):
		host, _ := scpSplit(remote)
		return host
	default:
		return ""
	}
}

func scpPath(remote string) string {
	_, path := scpSplit(remote)
	return path
}

func scpSplit(remote string) (host, path string) {
	head, _, _ := strings.Cut(remote, "/")
	rest := remote
	for at := strings.LastIndexByte(head, '@'); at >= 0; at = strings.LastIndexByte(head[:at], '@') {
		if strings.Contains(head[at+1:], ":") {
			rest = remote[at+1:]
			break
		}
	}

	if strings.HasPrefix(rest, "[") {
		end := strings.IndexByte(rest, ']')
		if end < 0 || !strings.HasPrefix(rest[end+1:], ":") {
			return "", ""
		}
		return rest[1:end], rest[end+2:]
	}
	sep := strings.IndexByte(rest, ':')
	if sep < 0 {
		return "", ""
	}
	return rest[:sep], rest[sep+1:]
}

func isDrive(remote string) bool {
	return len(remote) >= 3 && remote[1] == ':' && (remote[2] == '\\' || remote[2] == '/')
}
