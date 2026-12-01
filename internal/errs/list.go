package errs

import "strings"

type List struct {
	Errs []Error
}

func (l *List) Add(e Error) {
	l.Errs = append(l.Errs, e)
}

func (l *List) Addf(code string, pos Position, format string, args ...any) {
	l.Add(Newf(code, pos, format, args...))
}

func (l *List) Append(other List) {
	l.Errs = append(l.Errs, other.Errs...)
}

func (l List) Len() int {
	return len(l.Errs)
}

func (l List) IsEmpty() bool {
	return len(l.Errs) == 0
}

func (l List) Error() string {
	if l.IsEmpty() {
		return "no errors"
	}
	lines := make([]string, 0, len(l.Errs))
	for _, e := range l.Errs {
		lines = append(lines, e.Error())
	}
	return strings.Join(lines, "\n")
}

func (l List) ErrOrNil() error {
	if l.IsEmpty() {
		return nil
	}
	return l
}
