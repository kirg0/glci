package config

import (
	"slices"
	"strings"
	"time"

	"github.com/kirg0/glci/internal/yamlutil"
)

// No secret values, password_command or host allowlist here: the file is committed, SPEC §24.1
type Config struct {
	Version    int                 `yaml:"version"`
	GitLab     GitLab              `yaml:"gitlab"`
	Includes   []Include           `yaml:"includes"`
	Runtime    Runtime             `yaml:"runtime"`
	Variables  map[string]Variable `yaml:"variables"`
	Secrets    []Secret            `yaml:"secrets"`
	IgnoreVars []string            `yaml:"ignore_vars"`
	Template   Template            `yaml:"template"`
	Profiles   map[string]Profile  `yaml:"profiles"`
	Checks     Checks              `yaml:"checks"`
}

type GitLab struct {
	URL         string `yaml:"url"`
	TokenSecret string `yaml:"token_secret"`
	Version     string `yaml:"version"`
	Limits      Limits `yaml:"limits"`
}

type Limits struct {
	CIMaxIncludes           int    `yaml:"ci_max_includes"`
	CINeedsSizeLimit        *int   `yaml:"ci_needs_size_limit"`
	CIMaxTotalYAMLSizeBytes int64  `yaml:"ci_max_total_yaml_size_bytes"`
	DotenvVariables         *int   `yaml:"dotenv_variables"`
	DotenvSize              *int64 `yaml:"dotenv_size"`
	MaxArtifactsSize        int    `yaml:"max_artifacts_size"`
	MaxYAMLSizeBytes        int64  `yaml:"max_yaml_size_bytes"`
	MaxYAMLDepth            int    `yaml:"max_yaml_depth"`
}

type Include struct {
	Match       string            `yaml:"match"`
	Strategy    Strategy          `yaml:"strategy"`
	Path        string            `yaml:"path"`
	URL         string            `yaml:"url"`
	TokenSecret string            `yaml:"token_secret"`
	Headers     map[string]string `yaml:"headers"`
	TLS         TLS               `yaml:"tls"`
	Proxy       string            `yaml:"proxy"`
	File        string            `yaml:"file"`
	SHA256      string            `yaml:"sha256"`
	Reason      string            `yaml:"reason"`
}

type TLS struct {
	CAFile string `yaml:"ca_file"`
}

type Strategy string

const (
	StrategyDirect    Strategy = "direct"
	StrategyLocalFile Strategy = "local_file"
	StrategyHTTP      Strategy = "http"
	StrategyGitLabAPI Strategy = "gitlab_api"
	StrategyProxy     Strategy = "proxy"
	StrategyMirror    Strategy = "mirror"
	StrategyPinned    Strategy = "pinned"
	StrategyCached    Strategy = "cached"
	StrategySkip      Strategy = "skip"
)

func Strategies() []Strategy {
	return []Strategy{
		StrategyDirect, StrategyLocalFile, StrategyHTTP, StrategyGitLabAPI,
		StrategyProxy, StrategyMirror, StrategyPinned, StrategyCached, StrategySkip,
	}
}

func (s Strategy) Valid() bool { return slices.Contains(Strategies(), s) }

type Runtime struct {
	Prefer      Prefer `yaml:"prefer"`
	Pull        Pull   `yaml:"pull"`
	Concurrency int    `yaml:"concurrency"`
}

type Prefer string

const (
	PreferAuto   Prefer = "auto"
	PreferDocker Prefer = "docker"
	PreferPodman Prefer = "podman"
)

func Prefers() []Prefer { return []Prefer{PreferAuto, PreferDocker, PreferPodman} }

func (p Prefer) Valid() bool { return slices.Contains(Prefers(), p) }

type Pull string

const (
	PullAlways  Pull = "always"
	PullMissing Pull = "missing"
	PullNever   Pull = "never"
)

func Pulls() []Pull { return []Pull{PullAlways, PullMissing, PullNever} }

func (p Pull) Valid() bool { return slices.Contains(Pulls(), p) }

type Variable struct {
	Description string `yaml:"description"`
	Required    bool   `yaml:"required"`
	Default     string `yaml:"default"`
	Protected   bool   `yaml:"protected"`
}

type Secret struct {
	Name        string     `yaml:"name"`
	Description string     `yaml:"description"`
	Type        SecretType `yaml:"type"`
	Masked      bool       `yaml:"masked"`
	Protected   bool       `yaml:"protected"`
}

type SecretType string

const SecretTypeFile SecretType = "file"

func SecretTypes() []SecretType { return []SecretType{SecretTypeFile} }

func (t SecretType) Valid() bool { return slices.Contains(SecretTypes(), t) }

type Template struct {
	AsTemplate bool           `yaml:"as_template"`
	Fixtures   []Fixture      `yaml:"fixtures"`
	Baseline   string         `yaml:"baseline"`
	Inputs     map[string]any `yaml:"inputs"`
}

type Fixture struct {
	Path      string        `yaml:"path"`
	Profile   string        `yaml:"profile"`
	Source    string        `yaml:"source"`
	Ref       string        `yaml:"ref"`
	Tag       *bool         `yaml:"tag"`
	Protected *bool         `yaml:"protected"`
	BaseRef   string        `yaml:"base_ref"`
	Changes   []string      `yaml:"changes"`
	Variables FlatVariables `yaml:"variables"`
}

type FlatVariables struct {
	Entries    []FlatVariable
	Nested     []string
	NotMapping bool
}

type FlatVariable struct {
	Name  string
	Value string
}

func (v *FlatVariables) UnmarshalYAML(src []byte) error {
	*v = FlatVariables{}
	text := make([]byte, 0, len(src)+1)
	text = append(append(text, src...), '\n')
	entries, ok := yamlutil.TextMapping(text)
	if !ok {
		v.NotMapping = true

		return nil
	}
	for _, e := range entries {
		if !e.Scalar {
			v.Nested = append(v.Nested, e.Key)

			continue
		}
		v.Entries = append(v.Entries, FlatVariable{Name: e.Key, Value: e.Value})
	}

	return nil
}

type Profile struct {
	Description string            `yaml:"description"`
	Source      string            `yaml:"source"`
	Ref         string            `yaml:"ref"`
	Tag         *bool             `yaml:"tag"`
	Protected   *bool             `yaml:"protected"`
	BaseRef     string            `yaml:"base_ref"`
	Changes     []string          `yaml:"changes"`
	Variables   map[string]string `yaml:"variables"`
	Unset       []string          `yaml:"unset"`
	Manual      []string          `yaml:"manual"`
	Extends     string            `yaml:"extends"`
}

type Checks struct {
	Skip       []string `yaml:"skip"`
	NetworkTTL string   `yaml:"network_ttl"`
	FailOn     FailOn   `yaml:"fail_on"`
}

func (c Checks) TTL() (time.Duration, bool) {
	if c.NetworkTTL == "" {
		return 0, false
	}
	d, err := time.ParseDuration(c.NetworkTTL)
	if err != nil || d < 0 {
		return 0, false
	}
	return d, true
}

type FailOn string

const (
	FailOnBlock FailOn = "block"
	FailOnWarn  FailOn = "warn"
)

func FailOns() []FailOn { return []FailOn{FailOnBlock, FailOnWarn} }

func (f FailOn) Valid() bool { return slices.Contains(FailOns(), f) }

func oneOf[T ~string](values []T) string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		out = append(out, string(v))
	}
	return strings.Join(out, ", ")
}
