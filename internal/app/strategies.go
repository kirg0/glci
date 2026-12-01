package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kiril/glci/internal/check"
	"github.com/kiril/glci/internal/config"
	"github.com/kiril/glci/internal/errs"
	"github.com/kiril/glci/internal/fsguard"
)

type StrategyAnswer struct {
	Field  string
	Value  string
	Fields map[string]string
}

// Written indexes Answers; the config.yml a write is checked against is the one the run before this one read
type StrategyAnswers struct {
	Answers []StrategyAnswer
	Written []int

	seen  config.Snapshot
	known bool
	read  *config.Snapshot
	tried []int
}

func NewStrategyAnswers(prev *StrategyAnswers) *StrategyAnswers {
	s := &StrategyAnswers{}
	switch {
	case prev == nil:
	case prev.read != nil:
		s.seen, s.known = *prev.read, true
	default:
		s.seen, s.known = prev.seen, prev.known
	}

	return s
}

func (s *StrategyAnswers) noteRead(loaded config.Result) {
	if s == nil || loaded.ConfigFile == "" {
		return
	}
	snap := config.SnapshotOf(loaded.ConfigFound, loaded.ConfigSource)
	s.read = &snap
}

func saveStrategies(opts LintOptions, s *StrategyAnswers) errs.List {
	var warnings errs.List
	if s == nil || len(s.Answers) == 0 {
		return warnings
	}
	root, err := fsguard.ProjectRoot(opts.Root)
	if err != nil {
		return warnings
	}
	w := config.RuleWriter{Root: root, KnownCheckID: knownCheckID}
	for i, a := range s.Answers {
		if slices.Contains(s.tried, i) {
			continue
		}
		s.tried = append(s.tried, i)
		form, match, ok := check.ParseIncludeField(a.Field)
		if !ok {
			continue
		}
		rule, err := strategyRule(form, match, a)
		if err == nil && !s.known {
			err = errors.New("no earlier run read config.yml")
		}
		if err == nil {
			s.seen, err = w.Insert(s.seen, rule)
		}
		if err != nil {
			warnings.Addf("inc."+form, errs.Position{}, "strategy %q for include:%s %q is not written to config.yml: %s", a.Value, form, match, oneLine(err.Error()))

			continue
		}
		s.Written = append(s.Written, i)
	}

	return warnings
}

func strategyRule(form, match string, a StrategyAnswer) (config.Include, error) {
	if !slices.Contains([]string{"remote", "project", "component", "template"}, form) {
		return config.Include{}, fmt.Errorf("include:%s takes no strategy", form)
	}
	choices := check.StrategyChoices(form)
	at := slices.IndexFunc(choices, func(c check.Choice) bool { return c.Value == a.Value })
	if at < 0 {
		return config.Include{}, fmt.Errorf("strategy %q is not offered for include:%s", a.Value, form)
	}
	rule := config.Include{Match: match, Strategy: config.Strategy(a.Value)}
	for _, f := range choices[at].Fields {
		v := strings.TrimSpace(a.Fields[f.Field])
		switch f.Field {
		case "path":
			rule.Path = v
		case "url":
			rule.URL = v
		case "token_secret":
			rule.TokenSecret = v
		case "tls.ca_file":
			rule.TLS.CAFile = v
		case "proxy":
			rule.Proxy = v
		case "file":
			rule.File = v
		case "reason":
			rule.Reason = v
		}
	}

	return rule, nil
}

func oneLine(msg string) string {
	return strings.Join(strings.Fields(msg), " ")
}
