package schema

import (
	"slices"
	"strconv"
	"strings"

	"github.com/kiril/glci/internal/gitlabver"
)

//go:generate go run ../../tools/schemagen -in keys.yaml -out keys_gen.go

const (
	SectionTop = "top"
	SectionJob = "job"
)

type State int

const (
	StateSupported State = iota + 1
	StateAccepted
)

func (s State) String() string {
	switch s {
	case StateSupported:
		return "supported"
	case StateAccepted:
		return "accepted"
	default:
		return "state(" + strconv.Itoa(int(s)) + ")"
	}
}

type Form uint8

const (
	FormScalar Form = 1 << iota
	FormSeq
	FormMap
)

func (f Form) String() string {
	var parts []string
	if f&FormScalar != 0 {
		parts = append(parts, "scalar")
	}
	if f&FormSeq != 0 {
		parts = append(parts, "seq")
	}
	if f&FormMap != 0 {
		parts = append(parts, "map")
	}
	return strings.Join(parts, "|")
}

type ValueText int

const (
	ValueOneOf ValueText = iota + 1
	ValuePullPolicy
	ValueUnknownValue
)

func (v ValueText) String() string {
	switch v {
	case ValueOneOf:
		return "one_of"
	case ValuePullPolicy:
		return "pull_policy"
	case ValueUnknownValue:
		return "unknown_value"
	default:
		return "value_text(" + strconv.Itoa(int(v)) + ")"
	}
}

type Key struct {
	Path         string
	State        State
	Forms        Form
	Since        gitlabver.Version
	DeprecatedIn gitlabver.Version
	RemovedIn    gitlabver.Version
	// Names one level below are the author's; Children describe the level under one such name: ADR-0098
	Freeform bool
	// The server's name for one item in a diagnostic location: "rule" in jobs:build:rules:rule
	Element   string
	Children  []*Key
	Values    []string
	ValueText ValueText
	Doc       string
	Note      string
}

func (k *Key) Name() string {
	if k == nil {
		return ""
	}
	_, rest, found := strings.Cut(k.Path, ".")
	if !found {
		rest = k.Path
	}
	return strings.ReplaceAll(rest, ".", ":")
}

func (k *Key) Section() string {
	if k == nil {
		return ""
	}
	section, _, _ := strings.Cut(k.Path, ".")
	return section
}

func (k *Key) Accepts(f Form) bool {
	if k == nil {
		return false
	}
	return k.Forms&f != 0
}

func (k *Key) AllowsValue(v string) bool {
	if k == nil {
		return false
	}
	if len(k.Values) == 0 {
		return true
	}
	return slices.Contains(k.Values, v)
}

func (k *Key) Child(name string) (*Key, bool) {
	if k == nil {
		return nil, false
	}
	want := k.Path + "." + name
	for _, c := range k.Children {
		if c.Path == want {
			return c, true
		}
	}
	return nil, false
}

func (k *Key) Gate() gitlabver.Key {
	if k == nil {
		return gitlabver.Key{}
	}
	return gitlabver.Key{
		Name:         k.Name(),
		Since:        k.Since,
		DeprecatedIn: k.DeprecatedIn,
		RemovedIn:    k.RemovedIn,
	}
}

type data struct {
	nodes []*Key
	roots []*Key
	index map[string]*Key
}

type Dict struct {
	data data
}

func New() *Dict {
	return &Dict{data: keyData()}
}

func (d *Dict) Lookup(path string) (*Key, bool) {
	if d == nil {
		return nil, false
	}
	k, ok := d.data.index[path]
	return k, ok
}

func (d *Dict) Keys() []*Key {
	if d == nil {
		return nil
	}
	return d.data.nodes
}

func (d *Dict) Root() []*Key {
	if d == nil {
		return nil
	}
	return d.data.roots
}

func (d *Dict) Section(name string) []*Key {
	if d == nil {
		return nil
	}
	out := make([]*Key, 0, len(d.data.roots))
	for _, k := range d.data.roots {
		if k.Section() == name {
			out = append(out, k)
		}
	}
	return out
}
