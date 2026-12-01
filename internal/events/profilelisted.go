package events

type ProfileListed struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Ref    string `json:"ref"`
	Unset  int    `json:"unset"`
}
