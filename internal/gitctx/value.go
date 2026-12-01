package gitctx

type ValueState uint8

const (
	ValueUnknown ValueState = iota
	ValuePresent
	ValueAbsent
)

func (s ValueState) String() string {
	switch s {
	case ValueUnknown:
		return "unknown"
	case ValuePresent:
		return "present"
	case ValueAbsent:
		return "absent"
	default:
		return "invalid"
	}
}

type Value struct {
	Text   string
	State  ValueState
	Reason string
}

func Present(text string) Value {
	return Value{Text: text, State: ValuePresent}
}

func Absent(reason string) Value {
	return Value{State: ValueAbsent, Reason: reason}
}

func Unknown(reason string) Value {
	return Value{State: ValueUnknown, Reason: reason}
}

func (v Value) OK() bool {
	return v.State == ValuePresent
}

func (v Value) String() string {
	return v.Text
}

type Flag uint8

const (
	FlagUnknown Flag = iota
	FlagYes
	FlagNo
)

func (f Flag) String() string {
	switch f {
	case FlagUnknown:
		return "unknown"
	case FlagYes:
		return "yes"
	case FlagNo:
		return "no"
	default:
		return "invalid"
	}
}
