package events

type ProfileSuggested struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Ref         string `json:"ref"`
	Tag         bool   `json:"tag"`
	Protected   bool   `json:"protected"`
	BaseRef     string `json:"base_ref"`
	// Null when the profile states none: an empty list is a stated "nothing changed"
	Changes   []string            `json:"changes"`
	Variables []SuggestedVariable `json:"variables"`
	Unset     []string            `json:"unset"`
	Manual    []string            `json:"manual"`
	Covers    []Branch            `json:"covers"`
}

type SuggestedVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Rule is 1-based; 0 is the branch where no rule matched
type Branch struct {
	Job      string `json:"job"`
	Workflow bool   `json:"workflow"`
	Rule     int    `json:"rule"`
}

type BranchUncovered Branch
