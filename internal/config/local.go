package config

type Local struct {
	DefaultBranch string `yaml:"default_branch"`

	ProjectID *int64 `yaml:"project_id"`

	PasswordCommand string `yaml:"password_command"`

	AllowSecretHosts map[string][]string `yaml:"allow_secret_hosts"`

	AllowLocalNetwork bool `yaml:"allow_local_network"`
}

type LocalStatus uint8

const (
	LocalAbsent LocalStatus = iota
	LocalTrusted
	LocalDegraded
	LocalRefused
)

func (s LocalStatus) String() string {
	switch s {
	case LocalAbsent:
		return "absent"
	case LocalTrusted:
		return "trusted"
	case LocalDegraded:
		return "degraded"
	case LocalRefused:
		return "refused"
	default:
		return "unknown"
	}
}

func (s LocalStatus) Trusted() bool { return s == LocalTrusted }
