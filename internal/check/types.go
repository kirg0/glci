package check

import "time"

type Severity uint8

const (
	SeverityBlock Severity = iota
	SeverityWarn
	SeverityInfo
)

func (s Severity) String() string {
	switch s {
	case SeverityBlock:
		return "block"
	case SeverityWarn:
		return "warn"
	case SeverityInfo:
		return "info"
	default:
		return "unknown"
	}
}

type Status uint8

const (
	StatusPass Status = iota + 1
	StatusFail
	StatusWarn
	StatusSkip
	StatusNeedsInput
)

func (s Status) String() string {
	switch s {
	case StatusPass:
		return "pass"
	case StatusFail:
		return "fail"
	case StatusWarn:
		return "warn"
	case StatusSkip:
		return "skip"
	case StatusNeedsInput:
		return "needs_input"
	default:
		return "unknown"
	}
}

type SkipReason uint8

const (
	SkipReasonNone SkipReason = iota
	SkipReasonDependsFailed
	SkipReasonNotApplicable
	SkipReasonOffline
	SkipReasonTemplateMode
	SkipReasonNotImplemented
	SkipReasonUserSkipped
)

func (r SkipReason) String() string {
	switch r {
	case SkipReasonNone:
		return ""
	case SkipReasonDependsFailed:
		return "depends_failed"
	case SkipReasonNotApplicable:
		return "not_applicable"
	case SkipReasonOffline:
		return "offline"
	case SkipReasonTemplateMode:
		return "template_mode"
	case SkipReasonNotImplemented:
		return "not_implemented"
	case SkipReasonUserSkipped:
		return "user_skipped"
	default:
		return "unknown"
	}
}

type Group uint8

const (
	GroupEnvironment Group = iota
	GroupConfiguration
	GroupConnections
	GroupData
	GroupRunnable
)

func (g Group) String() string {
	switch g {
	case GroupEnvironment:
		return "A"
	case GroupConfiguration:
		return "B"
	case GroupConnections:
		return "C"
	case GroupData:
		return "D"
	case GroupRunnable:
		return "E"
	default:
		return "?"
	}
}

func (g Group) Title() string {
	switch g {
	case GroupEnvironment:
		return "Environment"
	case GroupConfiguration:
		return "Configuration"
	case GroupConnections:
		return "Connections"
	case GroupData:
		return "Data"
	case GroupRunnable:
		return "Runnable"
	default:
		return "Unknown"
	}
}

type Scope uint8

// ScopeProfile is the zero value on purpose: a row missing its Scope caches nothing
const (
	ScopeProfile Scope = iota
	ScopeResolve
	ScopeGlobal
	ScopeSet
)

func (s Scope) String() string {
	switch s {
	case ScopeSet:
		return "set"
	case ScopeGlobal:
		return "global"
	case ScopeResolve:
		return "resolve"
	case ScopeProfile:
		return "profile"
	default:
		return "unknown"
	}
}

type FixKind uint8

const (
	FixPromptValue FixKind = iota + 1
	FixPromptSecret
	FixPromptChoice
	FixRunAction
	FixManual
)

func (k FixKind) String() string {
	switch k {
	case FixPromptValue:
		return "prompt_value"
	case FixPromptSecret:
		return "prompt_secret"
	case FixPromptChoice:
		return "prompt_choice"
	case FixRunAction:
		return "run_action"
	case FixManual:
		return "manual"
	default:
		return "unknown"
	}
}

type StoreTarget uint8

const (
	StoreConfig StoreTarget = iota + 1
	StoreSecrets
	StoreLocal
	StoreSession
)

func (t StoreTarget) String() string {
	switch t {
	case StoreConfig:
		return "config"
	case StoreSecrets:
		return "secrets"
	case StoreLocal:
		return "local"
	case StoreSession:
		return "session"
	default:
		return "unknown"
	}
}

type Fix struct {
	Kind    FixKind
	Field   string
	Label   string
	Hint    string
	Store   StoreTarget
	Choices []Choice
}

type Choice struct {
	Value  string
	Label  string
	Hint   string
	Fields []ChoiceField
}

type ChoiceField struct {
	Field    string
	Label    string
	Hint     string
	Required bool
}

type Result struct {
	Status   Status
	Reason   SkipReason
	Detail   string
	Long     string
	Fixes    []Fix
	Duration time.Duration
}

const notImplementedDetail = "not implemented in this release"

func NotImplemented() Result {
	return Result{
		Status: StatusSkip,
		Reason: SkipReasonNotImplemented,
		Detail: notImplementedDetail,
	}
}
