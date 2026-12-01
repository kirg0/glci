package events

type BaselineDiff struct {
	Baseline string           `json:"baseline"`
	Fixture  string           `json:"fixture,omitempty"`
	Profile  string           `json:"profile"`
	Pair     string           `json:"pair"`
	Added    []BaselineItem   `json:"added"`
	Removed  []BaselineItem   `json:"removed"`
	Changed  []BaselineChange `json:"changed"`
}

type BaselineItem struct {
	Job   string `json:"job,omitempty"`
	Field string `json:"field"`
	Value string `json:"value,omitempty"`
}

type BaselineChange struct {
	Job   string `json:"job,omitempty"`
	Field string `json:"field"`
	Need  string `json:"need,omitempty"`
	From  string `json:"from"`
	To    string `json:"to"`
}
