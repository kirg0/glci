package events

import "time"

const Schema = "glci.v1"

type Type string

const (
	TypeRunStarted       Type = "run_started"
	TypeFixtureStarted   Type = "fixture_started"
	TypeChecksPlanned    Type = "checks_planned"
	TypeCheckStarted     Type = "check_started"
	TypeCheckResult      Type = "check_result"
	TypeChecksFinished   Type = "checks_finished"
	TypePipelineResolved Type = "pipeline_resolved"
	TypeHiddenJobListed  Type = "hidden_job_listed"
	TypeBaselineDiff     Type = "baseline_diff"
	TypeJobsSelected     Type = "jobs_selected"
	TypeJobStarted       Type = "job_started"
	TypeJobLog           Type = "job_log"
	TypeJobFinished      Type = "job_finished"
	TypePipelineFinished Type = "pipeline_finished"
	TypeError            Type = "error"
	TypeJobShown         Type = "job_shown"
	TypeVariableListed   Type = "variable_listed"
	TypeProfileStarted   Type = "profile_started"
	TypeProfileDiff      Type = "profile_diff"
	TypeProfileListed    Type = "profile_listed"
	TypeProfileSuggested Type = "profile_suggested"
	TypeBranchUncovered  Type = "branch_uncovered"
	TypePathRemoved      Type = "path_removed"
	TypeSecretListed     Type = "secret_listed"
	TypeIncludeListed    Type = "include_listed"
)

func Types() []Type {
	return []Type{
		TypeRunStarted,
		TypeFixtureStarted,
		TypeChecksPlanned,
		TypeCheckStarted,
		TypeCheckResult,
		TypeChecksFinished,
		TypePipelineResolved,
		TypeHiddenJobListed,
		TypeBaselineDiff,
		TypeJobsSelected,
		TypeJobStarted,
		TypeJobLog,
		TypeJobFinished,
		TypePipelineFinished,
		TypeError,
		TypeJobShown,
		TypeVariableListed,
		TypeProfileStarted,
		TypeProfileDiff,
		TypeProfileListed,
		TypeProfileSuggested,
		TypeBranchUncovered,
		TypePathRemoved,
		TypeSecretListed,
		TypeIncludeListed,
	}
}

type Event struct {
	Schema string
	Type   Type
	TS     time.Time
	Data   any
}

// No error: output must not change the exit code of the run, ADR-0056
type Sink interface {
	Emit(Event)
}

type Emitter struct {
	sink Sink
	now  func() time.Time
}

func NewEmitter(sink Sink, now func() time.Time) *Emitter {
	if now == nil {
		now = time.Now
	}

	return &Emitter{sink: sink, now: now}
}

// The events of the section carry the fixture; run_started is the run's own and comes once, ahead of every section
func (e *Emitter) ForFixture(path string) *Emitter {
	return e.forSection(sectionSink{fixture: path})
}

func (e *Emitter) ForProfile(name string) *Emitter {
	return e.forSection(sectionSink{profile: name})
}

func (e *Emitter) forSection(s sectionSink) *Emitter {
	if e == nil || e.sink == nil {
		return e
	}
	s.next = e.sink

	return &Emitter{sink: s, now: e.now}
}

type sectionSink struct {
	next    Sink
	fixture string
	profile string
}

func (s sectionSink) Emit(ev Event) {
	switch d := ev.Data.(type) {
	case RunStarted:
		return
	case ChecksPlanned:
		d.Fixture, d.Profile = s.fixture, s.profile
		ev.Data = d
	case CheckStarted:
		d.Fixture, d.Profile = s.fixture, s.profile
		ev.Data = d
	case CheckResult:
		d.Fixture, d.Profile = s.fixture, s.profile
		ev.Data = d
	case ChecksFinished:
		d.Fixture, d.Profile = s.fixture, s.profile
		ev.Data = d
	case PipelineResolved:
		d.Fixture, d.Profile = s.fixture, s.profile
		ev.Data = d
	case HiddenJobListed:
		d.Fixture = s.fixture
		ev.Data = d
	case Error:
		d.Fixture, d.Profile = s.fixture, s.profile
		ev.Data = d
	}
	s.next.Emit(ev)
}

func (e *Emitter) Emit(t Type, data any) {
	if e == nil || e.sink == nil {
		return
	}
	e.sink.Emit(Event{Schema: Schema, Type: t, TS: e.now(), Data: data})
}

type RunStarted struct {
	Version    string `json:"version"`
	Command    string `json:"command"`
	Profile    string `json:"profile"`
	ConfigHash string `json:"config_hash"`
}

type FixtureStarted struct {
	Path    string `json:"path"`
	Profile string `json:"profile"`
}

type ProfileStarted struct {
	Profile string `json:"profile"`
	Resolve string `json:"resolve"`
}

const (
	ResolveRun  = "run"
	ResolveFork = "fork"
)

type PipelineFinished struct {
	Status     string         `json:"status"`
	ExitCode   int            `json:"exit_code"`
	DurationMS int64          `json:"duration_ms"`
	Counters   map[string]int `json:"counters"`
}

type Error struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Severity string `json:"severity,omitempty"`
	Hint     string `json:"hint,omitempty"`
	Pos      *Pos   `json:"pos,omitempty"`
	Fixture  string `json:"fixture,omitempty"`
	Profile  string `json:"profile,omitempty"`
}

type Pos struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Col  int    `json:"col"`
}
