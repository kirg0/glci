package events

type PipelineResolved struct {
	Created bool          `json:"created"`
	Stages  []string      `json:"stages"`
	Jobs    []ResolvedJob `json:"jobs"`
	Fixture string        `json:"fixture,omitempty"`
	Profile string        `json:"profile,omitempty"`
}

type ResolvedJob struct {
	Name                  string       `json:"name"`
	Stage                 string       `json:"stage"`
	When                  string       `json:"when"`
	Included              bool         `json:"included"`
	Bridge                bool         `json:"bridge"`
	Needs                 []string     `json:"needs"`
	SchedulingType        string       `json:"scheduling_type"`
	AllowFailure          bool         `json:"allow_failure"`
	AllowFailureExitCodes []int        `json:"allow_failure_exit_codes,omitempty"`
	RuleDecision          RuleDecision `json:"rule_decision"`
	Downstream            *Downstream  `json:"downstream,omitempty"`
}

const (
	SchedulingStage = "stage"
	SchedulingDAG   = "dag"
)

type Downstream struct {
	Summary  string            `json:"summary"`
	Pipeline *PipelineResolved `json:"pipeline,omitempty"`
}

const (
	DecisionRules      = "rules"
	DecisionOnlyExcept = "only_except"
	DecisionDefault    = "default"
)

// No condition text, no variable values: nothing here to mask, SPEC §16.1
type RuleDecision struct {
	Kind    string `json:"kind"`
	Matched bool   `json:"matched"`
	Index   int    `json:"index"`
}
