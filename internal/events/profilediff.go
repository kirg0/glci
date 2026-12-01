package events

type ProfileDiff struct {
	A    string           `json:"a"`
	B    string           `json:"b"`
	Rows []ProfileDiffRow `json:"rows"`
}

type ProfileDiffRow struct {
	Name string      `json:"name"`
	A    ProfileSide `json:"a"`
	B    ProfileSide `json:"b"`
}

type ProfileSide struct {
	Present      bool          `json:"present"`
	Created      bool          `json:"created"`
	Included     bool          `json:"included"`
	When         string        `json:"when"`
	AllowFailure bool          `json:"allow_failure"`
	RuleDecision *RuleDecision `json:"rule_decision,omitempty"`
}
