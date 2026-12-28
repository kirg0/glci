package cli

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
)

type setTraces struct {
	traces []labelledTrace
}

type labelledTrace struct {
	labels []string
	text   []byte
}

func (s *setTraces) add(label string, text []byte) {
	if len(text) == 0 {
		return
	}
	i := slices.IndexFunc(s.traces, func(t labelledTrace) bool { return bytes.Equal(t.text, text) })
	if i < 0 {
		s.traces = append(s.traces, labelledTrace{labels: []string{label}, text: text})

		return
	}
	s.traces[i].labels = append(s.traces[i].labels, label)
}

func (s *setTraces) text() []byte {
	if len(s.traces) == 1 {
		return s.traces[0].text
	}
	blocks := make([][]byte, 0, len(s.traces))
	for _, t := range s.traces {
		blocks = append(blocks, append([]byte(strings.Join(t.labels, ", ")+":\n"), t.text...))
	}

	return bytes.Join(blocks, []byte("\n"))
}

func profileLabel(name string) string {
	return "profile " + strconv.Quote(name)
}
