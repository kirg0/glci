package events

type HiddenJobListed struct {
	Name    string `json:"name"`
	Pos     Pos    `json:"pos"`
	Fixture string `json:"fixture,omitempty"`
}

type SecretListed struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	UpdatedAt string `json:"updated_at"`
}

type IncludeListed struct {
	Depth    int    `json:"depth"`
	Form     string `json:"form"`
	Address  string `json:"address"`
	Strategy string `json:"strategy"`
	Rule     int    `json:"rule"`
	Status   string `json:"status"`
	Detail   string `json:"detail"`
	CachedAt string `json:"cached_at,omitempty"`
	Pos      Pos    `json:"pos"`
}
