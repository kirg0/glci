package events

import (
	"encoding/json"
	"slices"
)

type ChecksPlanned struct {
	Resources []string `json:"resources"`
	Fixture   string   `json:"fixture,omitempty"`
	Profile   string   `json:"profile,omitempty"`
}

func (c ChecksPlanned) MarshalJSON() ([]byte, error) {
	type plain ChecksPlanned
	c.Resources = append([]string{}, c.Resources...)
	slices.Sort(c.Resources)

	return json.Marshal(plain(c))
}

type CheckStarted struct {
	ID      string `json:"id"`
	Group   string `json:"group"`
	Fixture string `json:"fixture,omitempty"`
	Profile string `json:"profile,omitempty"`
}

type CheckResult struct {
	ID         string `json:"id"`
	Group      string `json:"group"`
	Severity   string `json:"severity"`
	Status     string `json:"status"`
	Reason     string `json:"reason"`
	Detail     string `json:"detail"`
	Long       string `json:"long,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Fixes      []Fix  `json:"fixes"`
	Fixture    string `json:"fixture,omitempty"`
	Profile    string `json:"profile,omitempty"`
}

func (c CheckResult) MarshalJSON() ([]byte, error) {
	type plain CheckResult
	if c.Fixes == nil {
		c.Fixes = []Fix{}
	}

	return json.Marshal(plain(c))
}

func (c CheckResult) Problem() bool {
	return c.Status != checkPass && c.Status != checkSkip
}

const (
	FixPromptValue  = "prompt_value"
	FixPromptSecret = "prompt_secret"
	FixPromptChoice = "prompt_choice"
	FixRunAction    = "run_action"
	FixManual       = "manual"
)

const (
	StoreConfig  = "config"
	StoreSecrets = "secrets"
	StoreLocal   = "local"
	StoreSession = "session"
)

type Fix struct {
	Kind    string      `json:"kind"`
	Field   string      `json:"field"`
	Label   string      `json:"label"`
	Hint    string      `json:"hint"`
	Store   string      `json:"store"`
	Choices []FixChoice `json:"choices,omitempty"`
}

type FixChoice struct {
	Value  string     `json:"value"`
	Label  string     `json:"label"`
	Hint   string     `json:"hint"`
	Fields []FixField `json:"fields"`
}

type FixField struct {
	Field    string `json:"field"`
	Label    string `json:"label"`
	Hint     string `json:"hint"`
	Required bool   `json:"required"`
}

type ChecksFinished struct {
	Pass       int               `json:"pass"`
	Fail       int               `json:"fail"`
	Warn       int               `json:"warn"`
	Skip       int               `json:"skip"`
	NeedsInput int               `json:"needs_input"`
	Unverified []UnverifiedCheck `json:"unverified"`
	Fixture    string            `json:"fixture,omitempty"`
	Profile    string            `json:"profile,omitempty"`
}

func (c ChecksFinished) MarshalJSON() ([]byte, error) {
	type plain ChecksFinished
	if c.Unverified == nil {
		c.Unverified = []UnverifiedCheck{}
	}

	return json.Marshal(plain(c))
}

type UnverifiedCheck struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}
