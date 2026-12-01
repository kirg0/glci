package events

type VariableListed struct {
	Name    string `json:"name"`
	Value   string `json:"value"`
	Defined bool   `json:"defined"`
	Masked  bool   `json:"masked"`
	Level   string `json:"level"`
	Source  string `json:"source"`
	Origin  string `json:"origin"`
	Reason  string `json:"reason,omitempty"`
}
