package events

type PathRemoved struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

const (
	KindFile = "file"
	KindDir  = "dir"
)
