package vars

import (
	"time"

	"github.com/kirg0/glci/internal/gitctx"
)

type Asker interface {
	Ask(name, why string) (string, bool)
}

type Environ func(name string) (string, bool)

type Facts struct {
	Git                     gitctx.Context
	Profile                 Profile
	Downstream              bool
	RefFlag                 string
	Env                     Environ
	Local                   Local
	Asker                   Asker
	ServerURL               string
	ServerVersion           string
	Registry, RegistryImage string
	ProjectDir              string
	ConfigPath              string
	TagMessage              func(tag string) gitctx.Value
	BaseRefName             func(ref string) gitctx.Value
	DiffBase                func() gitctx.Value
	PipelineID, PipelineIID int
	PipelineFlag            int
	Now                     time.Time
	Job                     *Job
}

type Profile struct {
	Name      string
	Source    string
	Ref       string
	Tag       bool
	Protected bool
	BaseRef   string
	Variables map[string]string
}

type Local struct {
	DefaultBranch string
	ProjectID     string
}

type Job struct {
	ID          int
	Name, Stage string
	StartedAt   time.Time
	NodeIndex   int
	NodeTotal   int
	Manual      bool
	Image       string
	Timeout     time.Duration
	Environment Environment
}

type Environment struct {
	Name, URL, Tier, Action string
}
