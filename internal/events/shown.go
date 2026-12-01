package events

type JobShown struct {
	Name                  string        `json:"name"`
	Job                   string        `json:"job"`
	Instance              int           `json:"instance"`
	Total                 int           `json:"total"`
	Stage                 string        `json:"stage"`
	Included              bool          `json:"included"`
	When                  string        `json:"when"`
	AllowFailure          bool          `json:"allow_failure"`
	AllowFailureExitCodes []int         `json:"allow_failure_exit_codes,omitempty"`
	Needs                 []string      `json:"needs"`
	StartIn               string        `json:"start_in,omitempty"`
	Interruptible         *bool         `json:"interruptible,omitempty"`
	Error                 string        `json:"error,omitempty"`
	Config                string        `json:"config"`
	Origins               []ShownOrigin `json:"origins"`
	RuleDecision          ShownDecision `json:"rule_decision"`
}

type ShownOrigin struct {
	Path  string `json:"path"`
	Line  int    `json:"line"`
	Kind  string `json:"kind"`
	Where string `json:"where"`
}

type ShownDecision struct {
	Kind    string       `json:"kind"`
	Matched bool         `json:"matched"`
	Index   int          `json:"index"`
	Rules   []ShownRule  `json:"rules,omitempty"`
	Policy  *ShownPolicy `json:"policy,omitempty"`
}

type ShownRule struct {
	Index     int             `json:"index"`
	Evaluated bool            `json:"evaluated"`
	Satisfied bool            `json:"satisfied"`
	Condition string          `json:"condition"`
	Clauses   []ShownClause   `json:"clauses,omitempty"`
	Variables []ShownVariable `json:"variables,omitempty"`
}

type ShownClause struct {
	Kind      string `json:"kind"`
	Satisfied bool   `json:"satisfied"`
	Reason    string `json:"reason,omitempty"`
	Pattern   string `json:"pattern,omitempty"`
	Path      string `json:"path,omitempty"`
}

type ShownVariable struct {
	Name    string `json:"name"`
	Input   bool   `json:"input"`
	Defined bool   `json:"defined"`
	Value   string `json:"value"`
	Masked  bool   `json:"masked"`
}

type ShownPolicy struct {
	Only   []ShownVerdict `json:"only"`
	Except []ShownVerdict `json:"except"`
}

type ShownVerdict struct {
	Kind      string          `json:"kind"`
	Satisfied bool            `json:"satisfied"`
	Match     string          `json:"match,omitempty"`
	Path      string          `json:"path,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Variables []ShownVariable `json:"variables,omitempty"`
}
