package model

import (
	"slices"
	"time"
)

type ResolvedJob struct {
	*Job
	// Shadows Job.Name on purpose: the instance, "build 2/3", SPEC §13.3
	Name          string
	Instance      int
	Total         int
	Matrix        Variables
	Included      bool
	Decision      RuleDecision
	Policy        *PolicyDecision
	EffectiveWhen When
	// ExitCodes shares the typed job's backing array: read-only
	EffectiveAllowFailure AllowFailure
	// Shared read-only by the job's instances; phase 11 builds on it, so it runs once per phase 10 seeding
	EffectiveNeeds []Need
	// Shared read-only by the job's instances
	EffectiveDependencies []string
	EffectiveStartIn      time.Duration
	// The rule's or the job's own pointer: never write through it
	EffectiveInterruptible *bool
	// May be the typed job's own block, Values map included: never mutate it
	Env Variables
	Err error
}

// A need on an upstream pipeline keeps a bridge in stage order
func (rj *ResolvedJob) DAG() bool {
	if rj.EffectiveNeeds == nil {
		return false
	}

	return !rj.Bridge() || !slices.ContainsFunc(rj.EffectiveNeeds, func(n Need) bool {
		return n.Pipeline != "" && n.Job == ""
	})
}

type RuleDecision struct {
	Matched     bool
	Index       int
	Rule        *Rule
	Evaluations []RuleEvaluation
}

type RuleEvaluation struct {
	Index     int
	Condition string
	Variables []ConditionVariable
	Clauses   []ClauseVerdict
	Satisfied bool
}

type ConditionVariable struct {
	Name    string
	Input   bool
	Defined bool
	Value   string
	Masked  bool
}

type ClauseVerdict struct {
	Kind      ClauseKind
	Satisfied bool
	Reason    string
	Pattern   string
	Path      string
}

type ClauseKind uint8

const (
	ClauseIf ClauseKind = iota + 1
	ClauseChanges
	ClauseExists
)

func (k ClauseKind) String() string {
	switch k {
	case ClauseIf:
		return "if"
	case ClauseChanges:
		return "changes"
	case ClauseExists:
		return "exists"
	}
	return "unknown"
}

type PolicyDecision struct {
	Included    bool
	DefaultOnly bool
	Only        []PolicyVerdict
	Except      []PolicyVerdict
}

type PolicyVerdict struct {
	Kind      PolicyKind
	Satisfied bool
	Match     string
	Path      string
	Reason    string
	Variables []ConditionVariable
}

type PolicyKind uint8

const (
	PolicyRefs PolicyKind = iota + 1
	PolicyVariables
	PolicyChanges
	PolicyKubernetes
)

func (k PolicyKind) String() string {
	switch k {
	case PolicyRefs:
		return "refs"
	case PolicyVariables:
		return "variables"
	case PolicyChanges:
		return "changes"
	case PolicyKubernetes:
		return "kubernetes"
	}
	return "unknown"
}

type WorkflowResult struct {
	Evaluated bool
	Created   bool
	When      When
	Decision  RuleDecision
	Variables Variables
	// The names each job took from Variables: not all of them, a job's own value and inherit: stay above
	JobVariables map[string][]string
	// Unmasked: it is the value of CI_PIPELINE_NAME, and masking is the display's job
	Name    string
	HasName bool
	Err     error
}
