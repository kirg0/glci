package events

import "encoding/json"

type JobsSelected struct {
	Jobs []SelectedJob `json:"jobs"`
}

func (j JobsSelected) MarshalJSON() ([]byte, error) {
	type plain JobsSelected
	if j.Jobs == nil {
		j.Jobs = []SelectedJob{}
	}

	return json.Marshal(plain(j))
}

type SelectedJob struct {
	Name         string `json:"name"`
	Stage        string `json:"stage"`
	AwaitsManual bool   `json:"awaits_manual"`
}

type JobStarted struct {
	Name     string `json:"name"`
	Instance int    `json:"instance"`
	Image    string `json:"image"`
}

type JobLog struct {
	Name   string `json:"name"`
	Stream string `json:"stream"`
	Text   string `json:"text"`
}

type JobFinished struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	Log        string `json:"log"`
}

const (
	JobSuccess        = "success"
	JobFailed         = "failed"
	JobCanceled       = "canceled"
	JobResolvedNotRun = "resolved_not_run"
)
