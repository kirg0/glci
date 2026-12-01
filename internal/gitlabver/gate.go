package gitlabver

type GateKind int

const (
	GateSince GateKind = iota
	GateDeprecated
	GateRemoved
)

type GateError struct {
	Syntax string
	Kind   GateKind
	At     Version
	Target Version
}

func (e *GateError) Error() string {
	var verb string
	switch e.Kind {
	case GateRemoved:
		verb = " was removed in GitLab "
	case GateDeprecated:
		verb = " is deprecated since GitLab "
	case GateSince:
		verb = " is available since GitLab "
	default:
		verb = " is available since GitLab "
	}
	return e.Syntax + verb + e.At.String() + ", target version is " + e.Target.String()
}

func (t Target) Supports(f Feature) bool {
	since := f.Info().Since
	if since.IsZero() {
		return true
	}
	return t.Version.AtLeast(since)
}

func (t Target) Since(f Feature) Version { return f.Info().Since }

func (t Target) Require(f Feature) *GateError {
	if t.Supports(f) {
		return nil
	}
	return &GateError{Syntax: f.Info().Syntax, Kind: GateSince, At: f.Info().Since, Target: t.Version}
}

type Key struct {
	Name         string
	Since        Version
	DeprecatedIn Version
	RemovedIn    Version
}

type KeyState int

const (
	KeyAvailable KeyState = iota
	KeyTooNew
	KeyDeprecated
	KeyRemoved
)

func (t Target) State(k Key) KeyState {
	switch {
	case !k.RemovedIn.IsZero() && t.Version.AtLeast(k.RemovedIn):
		return KeyRemoved
	case !k.Since.IsZero() && !t.Version.AtLeast(k.Since):
		return KeyTooNew
	case !k.DeprecatedIn.IsZero() && t.Version.AtLeast(k.DeprecatedIn):
		return KeyDeprecated
	default:
		return KeyAvailable
	}
}

func (t Target) CheckKey(k Key) *GateError {
	switch t.State(k) {
	case KeyRemoved:
		return &GateError{Syntax: k.Name, Kind: GateRemoved, At: k.RemovedIn, Target: t.Version}
	case KeyTooNew:
		return &GateError{Syntax: k.Name, Kind: GateSince, At: k.Since, Target: t.Version}
	case KeyDeprecated:
		return &GateError{Syntax: k.Name, Kind: GateDeprecated, At: k.DeprecatedIn, Target: t.Version}
	case KeyAvailable:
		return nil
	default:
		return nil
	}
}
