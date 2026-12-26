package vars

import (
	"slices"
	"strings"
)

type Column string

const (
	ColumnPush     Column = "push"
	ColumnTag      Column = "tag"
	ColumnMR       Column = "mr"
	ColumnSchedule Column = "schedule"
	ColumnAPI      Column = "api"
)

func Columns() []Column {
	return []Column{ColumnPush, ColumnTag, ColumnMR, ColumnSchedule, ColumnAPI}
}

type Moment uint8

const (
	MomentRules Moment = iota + 1
	MomentJob
)

type Presence uint8

const (
	Defined Presence = iota + 1
	Undefined
	IfContent
	AtJob
	IfTrigger
	IfExternalPR
	IfChat
	IfDownstream
	IfFeature
)

func cellOf(c byte) Presence {
	switch c {
	case 'y':
		return Defined
	case 'n':
		return Undefined
	case 'c':
		return IfContent
	case 'j':
		return AtJob
	case 't':
		return IfTrigger
	case 'x':
		return IfExternalPR
	case 'h':
		return IfChat
	case 'd':
		return IfDownstream
	case 'f':
		return IfFeature
	default:
		return 0
	}
}

type Row struct {
	Name  string
	Cells string
}

func (r Row) Cell(c Column) Presence {
	i := slices.Index(Columns(), c)
	if i < 0 || i >= len(r.Cells) {
		return 0
	}
	return cellOf(r.Cells[i])
}

// y on rows testdata/presence has undefined: their build needs a key the probe lacked, SPEC §11.4
func Matrix() []Row {
	return []Row{
		{"CHAT_CHANNEL", "hhhhh"},
		{"CHAT_INPUT", "hhhhh"},
		{"CHAT_USER_ID", "hhhhh"},
		{"CI", "yyyyy"},
		{"CI_API_GRAPHQL_URL", "yyyyy"},
		{"CI_API_V4_URL", "yyyyy"},
		{"CI_BUILDS_DIR", "jjjjj"},
		{"CI_COMMIT_AUTHOR", "yyyyy"},
		{"CI_COMMIT_BEFORE_SHA", "yyyyy"},
		{"CI_COMMIT_BRANCH", "ynnyy"},
		{"CI_COMMIT_DESCRIPTION", "yyyyy"},
		{"CI_COMMIT_MESSAGE", "yyyyy"},
		{"CI_COMMIT_MESSAGE_IS_TRUNCATED", "yyyyy"},
		{"CI_COMMIT_REF_NAME", "yyyyy"},
		{"CI_COMMIT_REF_PROTECTED", "yyyyy"},
		{"CI_COMMIT_REF_SLUG", "yyyyy"},
		{"CI_COMMIT_SHA", "yyyyy"},
		{"CI_COMMIT_SHORT_SHA", "yyyyy"},
		{"CI_COMMIT_TAG", "nynnn"},
		{"CI_COMMIT_TAG_MESSAGE", "nynnn"},
		{"CI_COMMIT_TIMESTAMP", "yyyyy"},
		{"CI_COMMIT_TITLE", "yyyyy"},
		{"CI_COMMIT_USER_LOGIN", "yyyyy"},
		{"CI_CONCURRENT_ID", "jjjjj"},
		{"CI_CONCURRENT_PROJECT_ID", "jjjjj"},
		{"CI_CONFIG_PATH", "yyyyy"},
		{"CI_DEFAULT_BRANCH", "yyyyy"},
		{"CI_DEFAULT_BRANCH_SLUG", "yyyyy"},
		{"CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX", "yyyyy"},
		{"CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX", "yyyyy"},
		{"CI_DEPENDENCY_PROXY_PASSWORD", "jjjjj"},
		{"CI_DEPENDENCY_PROXY_SERVER", "yyyyy"},
		{"CI_DEPENDENCY_PROXY_USER", "jjjjj"},
		{"CI_DEPLOY_FREEZE", "fffff"},
		{"CI_DEPLOY_PASSWORD", "fffff"},
		{"CI_DEPLOY_USER", "fffff"},
		{"CI_DISPOSABLE_ENVIRONMENT", "jjjjj"},
		{"CI_ENVIRONMENT_ACTION", "yyyyy"},
		{"CI_ENVIRONMENT_ID", "jjjjj"},
		{"CI_ENVIRONMENT_NAME", "yyyyy"},
		{"CI_ENVIRONMENT_SLUG", "jjjjj"},
		{"CI_ENVIRONMENT_TIER", "yyyyy"},
		{"CI_ENVIRONMENT_URL", "yyyyy"},
		{"CI_EXTERNAL_PULL_REQUEST_IID", "xxxxx"},
		{"CI_EXTERNAL_PULL_REQUEST_SOURCE_BRANCH_NAME", "xxxxx"},
		{"CI_EXTERNAL_PULL_REQUEST_SOURCE_BRANCH_SHA", "xxxxx"},
		{"CI_EXTERNAL_PULL_REQUEST_SOURCE_REPOSITORY", "xxxxx"},
		{"CI_EXTERNAL_PULL_REQUEST_TARGET_BRANCH_NAME", "xxxxx"},
		{"CI_EXTERNAL_PULL_REQUEST_TARGET_BRANCH_SHA", "xxxxx"},
		{"CI_EXTERNAL_PULL_REQUEST_TARGET_REPOSITORY", "xxxxx"},
		{"CI_GITLAB_FIPS_MODE", "fffff"},
		{"CI_HAS_OPEN_REQUIREMENTS", "fffff"},
		{"CI_JOB_GROUP_NAME", "yyyyy"},
		{"CI_JOB_ID", "jjjjj"},
		{"CI_JOB_IMAGE", "jjjjj"},
		{"CI_JOB_MANUAL", "yyyyy"},
		{"CI_JOB_NAME", "yyyyy"},
		{"CI_JOB_NAME_SLUG", "yyyyy"},
		{"CI_JOB_STAGE", "yyyyy"},
		{"CI_JOB_STARTED_AT", "jjjjj"},
		{"CI_JOB_STARTED_AT_SLUG", "jjjjj"},
		{"CI_JOB_STATUS", "jjjjj"},
		{"CI_JOB_TIMEOUT", "jjjjj"},
		{"CI_JOB_TOKEN", "jjjjj"},
		{"CI_JOB_URL", "jjjjj"},
		{"CI_KUBERNETES_ACTIVE", "fffff"},
		{"CI_MERGE_REQUEST_APPROVED", "nncnn"},
		{"CI_MERGE_REQUEST_ASSIGNEES", "nncnn"},
		{"CI_MERGE_REQUEST_DESCRIPTION", "nncnn"},
		{"CI_MERGE_REQUEST_DESCRIPTION_IS_TRUNCATED", "nnynn"},
		{"CI_MERGE_REQUEST_DIFF_BASE_SHA", "nnynn"},
		{"CI_MERGE_REQUEST_DIFF_ID", "nnynn"},
		{"CI_MERGE_REQUEST_DRAFT", "nnynn"},
		{"CI_MERGE_REQUEST_EVENT_TYPE", "nnynn"},
		{"CI_MERGE_REQUEST_ID", "nnynn"},
		{"CI_MERGE_REQUEST_IID", "nnynn"},
		{"CI_MERGE_REQUEST_LABELS", "nncnn"},
		{"CI_MERGE_REQUEST_MILESTONE", "nncnn"},
		{"CI_MERGE_REQUEST_PROJECT_ID", "nnynn"},
		{"CI_MERGE_REQUEST_PROJECT_PATH", "nnynn"},
		{"CI_MERGE_REQUEST_PROJECT_URL", "nnynn"},
		{"CI_MERGE_REQUEST_REF_PATH", "nnynn"},
		{"CI_MERGE_REQUEST_SOURCE_BRANCH_NAME", "nnynn"},
		{"CI_MERGE_REQUEST_SOURCE_BRANCH_PROTECTED", "nnynn"},
		{"CI_MERGE_REQUEST_SOURCE_BRANCH_SHA", "nnynn"},
		{"CI_MERGE_REQUEST_SOURCE_PROJECT_ID", "nnynn"},
		{"CI_MERGE_REQUEST_SOURCE_PROJECT_PATH", "nnynn"},
		{"CI_MERGE_REQUEST_SOURCE_PROJECT_URL", "nnynn"},
		{"CI_MERGE_REQUEST_SQUASH_ON_MERGE", "nnynn"},
		{"CI_MERGE_REQUEST_TARGET_BRANCH_NAME", "nnynn"},
		{"CI_MERGE_REQUEST_TARGET_BRANCH_PROTECTED", "nnynn"},
		{"CI_MERGE_REQUEST_TARGET_BRANCH_SHA", "nnynn"},
		{"CI_MERGE_REQUEST_TITLE", "nnynn"},
		{"CI_NODE_INDEX", "yyyyy"},
		{"CI_NODE_TOTAL", "yyyyy"},
		// c, not n, on the branch columns: a branch with an open merge request carries it, ADR-0160
		{"CI_OPEN_MERGE_REQUESTS", "cnycc"},
		{"CI_PAGES_DOMAIN", "yyyyy"},
		{"CI_PAGES_HOSTNAME", "yyyyy"},
		{"CI_PAGES_URL", "jjjjj"},
		{"CI_PIPELINE_CREATED_AT", "jjjjj"},
		{"CI_PIPELINE_ID", "jjjjj"},
		{"CI_PIPELINE_IID", "yyyyy"},
		// y is oracle-open: whether rules see workflow:name is not measured
		{"CI_PIPELINE_NAME", "yyyyy"},
		{"CI_PIPELINE_SCHEDULE_DESCRIPTION", "nnnyn"},
		{"CI_PIPELINE_SOURCE", "yyyyy"},
		{"CI_PIPELINE_TRIGGERED", "ttttt"},
		{"CI_PIPELINE_URL", "jjjjj"},
		{"CI_PROJECT_CLASSIFICATION_LABEL", "fffff"},
		{"CI_PROJECT_DESCRIPTION", "yyyyy"},
		{"CI_PROJECT_DIR", "jjjjj"},
		{"CI_PROJECT_ID", "yyyyy"},
		{"CI_PROJECT_NAME", "yyyyy"},
		{"CI_PROJECT_NAMESPACE", "yyyyy"},
		{"CI_PROJECT_NAMESPACE_ID", "yyyyy"},
		{"CI_PROJECT_NAMESPACE_SLUG", "yyyyy"},
		{"CI_PROJECT_PATH", "yyyyy"},
		{"CI_PROJECT_PATH_SLUG", "yyyyy"},
		{"CI_PROJECT_REPOSITORY_LANGUAGES", "yyyyy"},
		{"CI_PROJECT_ROOT_NAMESPACE", "yyyyy"},
		{"CI_PROJECT_TITLE", "yyyyy"},
		{"CI_PROJECT_TOPICS", "yyyyy"},
		{"CI_PROJECT_URL", "yyyyy"},
		{"CI_PROJECT_VISIBILITY", "yyyyy"},
		{"CI_REGISTRY", "jjjjj"},
		{"CI_REGISTRY_IMAGE", "jjjjj"},
		{"CI_REGISTRY_PASSWORD", "jjjjj"},
		{"CI_REGISTRY_USER", "jjjjj"},
		{"CI_RELEASE_DESCRIPTION", "ncnnn"},
		{"CI_REPOSITORY_URL", "jjjjj"},
		{"CI_RUNNER_DESCRIPTION", "jjjjj"},
		{"CI_RUNNER_EXECUTABLE_ARCH", "jjjjj"},
		{"CI_RUNNER_ID", "jjjjj"},
		{"CI_RUNNER_REVISION", "jjjjj"},
		{"CI_RUNNER_SHORT_TOKEN", "jjjjj"},
		{"CI_RUNNER_TAGS", "jjjjj"},
		{"CI_RUNNER_VERSION", "jjjjj"},
		{"CI_SERVER", "jjjjj"},
		{"CI_SERVER_FQDN", "yyyyy"},
		{"CI_SERVER_HOST", "yyyyy"},
		{"CI_SERVER_NAME", "yyyyy"},
		{"CI_SERVER_PORT", "yyyyy"},
		{"CI_SERVER_PROTOCOL", "yyyyy"},
		{"CI_SERVER_REVISION", "yyyyy"},
		{"CI_SERVER_SHELL_SSH_HOST", "yyyyy"},
		{"CI_SERVER_SHELL_SSH_PORT", "yyyyy"},
		{"CI_SERVER_TLS_CA_FILE", "jjjjj"},
		{"CI_SERVER_TLS_CERT_FILE", "jjjjj"},
		{"CI_SERVER_TLS_KEY_FILE", "jjjjj"},
		{"CI_SERVER_URL", "yyyyy"},
		{"CI_SERVER_VERSION", "yyyyy"},
		{"CI_SERVER_VERSION_MAJOR", "yyyyy"},
		{"CI_SERVER_VERSION_MINOR", "yyyyy"},
		{"CI_SERVER_VERSION_PATCH", "yyyyy"},
		{"CI_SHARED_ENVIRONMENT", "jjjjj"},
		{"CI_TEMPLATE_REGISTRY_HOST", "yyyyy"},
		{"CI_TRIGGER_SHORT_TOKEN", "ttttt"},
		{"CI_UPSTREAM_JOB_ID", "ddddd"},
		{"CI_UPSTREAM_PIPELINE_ID", "ddddd"},
		{"CI_UPSTREAM_PROJECT_ID", "ddddd"},
		{"GITLAB_CI", "yyyyy"},
		{"GITLAB_FEATURES", "yyyyy"},
		{"GITLAB_USER_EMAIL", "yyyyy"},
		{"GITLAB_USER_ID", "yyyyy"},
		{"GITLAB_USER_LOGIN", "yyyyy"},
		{"GITLAB_USER_NAME", "yyyyy"},
		{"KUBECONFIG", "fffff"},
		{"TRIGGER_PAYLOAD", "ttttt"},
	}
}

const (
	sourcePush           = "push"
	sourceMR             = "merge_request_event"
	sourceSchedule       = "schedule"
	sourceAPI            = "api"
	sourceWeb            = "web"
	sourceTrigger        = "trigger"
	sourceExternalPR     = "external_pull_request_event"
	sourceChat           = "chat"
	sourcePipeline       = "pipeline"
	sourceParentPipeline = "parent_pipeline"
)

func ColumnOf(source string, tag bool) (Column, bool) {
	switch source {
	case "", sourcePush:
		if tag {
			return ColumnTag, true
		}
		return ColumnPush, true
	case sourceMR:
		return ColumnMR, !tag
	case sourceSchedule:
		if tag {
			return ColumnTag, false
		}
		return ColumnSchedule, true
	case sourceAPI, sourceWeb:
		if tag {
			return ColumnTag, false
		}
		return ColumnAPI, true
	case sourceTrigger, sourcePipeline, sourceParentPipeline:
		if tag {
			return ColumnTag, false
		}
		return ColumnPush, true
	default:
		if tag {
			return ColumnTag, false
		}
		return ColumnPush, false
	}
}

func NeverForTag(source string) bool {
	return source == sourceMR || source == sourceExternalPR
}

type Filter struct {
	source   string
	column   Column
	measured bool
	moment   Moment
	rows     map[string]Row
}

func NewFilter(source string, tag bool, moment Moment) Filter {
	col, measured := ColumnOf(source, tag)
	rows := map[string]Row{}
	for _, r := range Matrix() {
		rows[r.Name] = r
	}
	return Filter{source: source, column: col, measured: measured, moment: moment, rows: rows}
}

func (f Filter) Column() Column { return f.column }

func (f Filter) Measured() bool { return f.measured }

func (f Filter) Allows(name string, provided bool) bool {
	r, ok := f.rows[name]
	if !ok {
		return true
	}
	switch r.Cell(f.column) {
	case Defined:
		return true
	case IfContent:
		return provided
	case AtJob:
		return f.moment == MomentJob
	case IfTrigger:
		return f.source == sourceTrigger
	case IfExternalPR:
		return f.source == sourceExternalPR
	case IfChat:
		return f.source == sourceChat
	case IfDownstream:
		return f.source == sourcePipeline || f.source == sourceParentPipeline
	case IfFeature:
		return provided
	default:
		return false
	}
}

func (f Filter) Listed(name string) bool {
	_, ok := f.rows[name]
	return ok
}

func isMergeRequestVar(name string) bool {
	return strings.HasPrefix(name, "CI_MERGE_REQUEST_")
}
