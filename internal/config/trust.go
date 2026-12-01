package config

type TrackState uint8

const (
	TrackUnknown TrackState = iota
	TrackTracked
	TrackUntracked
)

func (s TrackState) String() string {
	switch s {
	case TrackUnknown:
		return "unknown"
	case TrackTracked:
		return "tracked"
	case TrackUntracked:
		return "untracked"
	default:
		return "invalid"
	}
}

type GitTracker interface {
	Tracked(root, path string) (TrackState, error)
}
