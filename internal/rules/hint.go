package rules

type Hint int

const (
	HintNone Hint = iota
	HintRelational
	HintNumber
	HintReference
)

const (
	hintRelationalText = "GitLab does not support comparing values in rules:if; compare strings with == or !=, or move the condition into script"
	hintNumberText     = "GitLab has no number literal in rules:if; quote the value"
	hintReferenceText  = "a variable in rules:if is referenced only as $VAR; ${VAR} and %VAR% are not references"
)

func (h Hint) String() string {
	switch h {
	case HintRelational:
		return "relational"
	case HintNumber:
		return "number"
	case HintReference:
		return "reference"
	default:
		return ""
	}
}

func (h Hint) text() string {
	switch h {
	case HintRelational:
		return hintRelationalText
	case HintNumber:
		return hintNumberText
	case HintReference:
		return hintReferenceText
	default:
		return ""
	}
}

func classify(expr string, pos int) Hint {
	c := expr[pos]
	next := byte(0)
	if pos+1 < len(expr) {
		next = expr[pos+1]
	}
	switch {
	case c == '<' || c == '>':
		return HintRelational
	case isDigit(c), (c == '-' || c == '+') && isDigit(next):
		return HintNumber
	case c == '$' && next == '{', c == '%' && isWordByte(next):
		return HintReference
	default:
		return HintNone
	}
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isWordByte(c byte) bool {
	return isDigit(c) || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}
