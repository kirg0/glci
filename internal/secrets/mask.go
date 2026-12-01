package secrets

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"slices"
	"strings"
)

const MaskText = "[MASKED]"

var errMaskWriterClosed = errors.New("secrets: write to closed mask writer")

func MaskPhrases(values []string) []string {
	var phrases []string
	for _, v := range values {
		if strings.TrimSpace(v) == "" {
			continue
		}
		phrases = append(phrases, maskForms(v)...)
	}
	out := phrases[:0]
	for _, p := range phrases {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		if c := cmp.Compare(len(b), len(a)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return slices.Clip(slices.Compact(out))
}

// Forms mirror gitlab.com/ajwalker/phrasestream addmask/encoder.go@3b0af7cb1452 (MIT, Copyright (c) 2025-present GitLab Inc.).
func maskForms(value string) []string {
	forms := []string{value}
	value = strings.NewReplacer("%0D", "\r", "%0A", "\n", "%25", "%").Replace(value)
	raw := []byte(value)
	forms = append(forms,
		shiftedBase64(raw, 0),
		shiftedBase64(raw, 1),
		shiftedBase64(raw, 2),
		strings.ReplaceAll(value, `"`, `\"`),
	)
	if buf, _ := json.Marshal(value); len(buf) > 2 {
		forms = append(forms, string(buf[1:len(buf)-1]))
	}
	forms = append(forms,
		strings.ReplaceAll(url.QueryEscape(value), "+", "%20"),
		xmlEscaped(raw),
	)
	if len(value) > 8 && strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) {
		forms = append(forms, value[1:len(value)-1])
	}
	slices.Sort(forms)
	return slices.Compact(slices.DeleteFunc(forms, func(f string) bool { return f == "" }))
}

func shiftedBase64(raw []byte, shift int) string {
	if len(raw) > shift {
		return base64.StdEncoding.EncodeToString(raw[shift:])
	}
	return ""
}

func xmlEscaped(raw []byte) string {
	var sb strings.Builder
	_ = xml.EscapeText(&sb, raw)
	return sb.String()
}

func MaskString(s string, values []string) string {
	for _, p := range MaskPhrases(values) {
		s = strings.ReplaceAll(s, p, MaskText)
	}
	return s
}

func NewMaskWriter(w io.Writer, values []string) io.WriteCloser {
	phrases := MaskPhrases(values)
	stages := make([]*maskStage, len(phrases))
	for i, p := range phrases {
		stages[i] = newMaskStage(p)
	}
	return &maskWriter{dst: w, stages: stages}
}

type maskWriter struct {
	dst    io.Writer
	stages []*maskStage
	err    error
	closed bool
}

func (m *maskWriter) Write(p []byte) (int, error) {
	if m.err != nil {
		return 0, m.err
	}
	if m.closed {
		return 0, errMaskWriterClosed
	}
	data := p
	for _, s := range m.stages {
		data = s.feed(data)
	}
	if err := m.emit(data); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (m *maskWriter) Close() error {
	if m.closed {
		return m.err
	}
	m.closed = true
	if m.err != nil {
		return m.err
	}
	var data []byte
	for _, s := range m.stages {
		data = s.flush(data)
	}
	return m.emit(data)
}

func (m *maskWriter) emit(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	n, err := m.dst.Write(data)
	if err == nil && n < len(data) {
		err = io.ErrShortWrite
	}
	m.err = err
	return err
}

type maskStage struct {
	phrase string
	fail   []int
	held   int
	out    []byte
}

func newMaskStage(phrase string) *maskStage {
	fail := make([]int, len(phrase))
	k := 0
	for i := 1; i < len(phrase); i++ {
		for k > 0 && phrase[i] != phrase[k] {
			k = fail[k-1]
		}
		if phrase[i] == phrase[k] {
			k++
		}
		fail[i] = k
	}
	return &maskStage{phrase: phrase, fail: fail}
}

func (s *maskStage) feed(in []byte) []byte {
	s.out = s.out[:0]
	j := s.held
	for _, c := range in {
		for j > 0 && s.phrase[j] != c {
			k := s.fail[j-1]
			s.out = append(s.out, s.phrase[:j-k]...)
			j = k
		}
		if s.phrase[j] != c {
			s.out = append(s.out, c)
			continue
		}
		j++
		if j == len(s.phrase) {
			s.out = append(s.out, MaskText...)
			j = 0
		}
	}
	s.held = j
	return s.out
}

func (s *maskStage) flush(in []byte) []byte {
	out := s.feed(in)
	out = append(out, s.phrase[:s.held]...)
	s.held = 0
	s.out = out
	return out
}
