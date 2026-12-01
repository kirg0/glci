package events

type tee []Sink

func Tee(sinks ...Sink) Sink {
	t := make(tee, 0, len(sinks))
	for _, s := range sinks {
		if s != nil {
			t = append(t, s)
		}
	}

	return t
}

func (t tee) Emit(ev Event) {
	for _, s := range t {
		s.Emit(ev)
	}
}
