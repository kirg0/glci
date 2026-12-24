package resolve

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/rules"
)

type Strategy string

const (
	StrategyDirect    Strategy = "direct"
	StrategyLocalFile Strategy = "local_file"
	StrategyHTTP      Strategy = "http"
	StrategyGitLabAPI Strategy = "gitlab_api"
	StrategyProxy     Strategy = "proxy"
	StrategyMirror    Strategy = "mirror"
	StrategyPinned    Strategy = "pinned"
	StrategyCached    Strategy = "cached"
	StrategySkip      Strategy = "skip"
)

type IncludeRule struct {
	Match    string
	Strategy Strategy
	Path     string
	File     string
	SHA256   string
	Reason   string
}

type MatchKind string

const (
	MatchNone           MatchKind = ""
	MatchExact          MatchKind = "exact"
	MatchUnexpanded     MatchKind = "unexpanded"
	MatchGlob           MatchKind = "glob"
	MatchUnexpandedGlob MatchKind = "unexpanded_glob"
)

// Rule indexes the rule list the resolver was given, -1 when no rule matched; a network client is looked up by it
type Route struct {
	Strategy Strategy
	Rule     int
	Match    MatchKind
	Refresh  bool
}

func directRoute() Route {
	return Route{Strategy: StrategyDirect, Rule: -1}
}

func (r Route) CacheOnly() bool { return r.Strategy == StrategyCached }

func (r Route) Network() bool {
	switch r.Strategy {
	case StrategyHTTP, StrategyGitLabAPI, StrategyProxy, StrategyMirror:
		return true
	default:
		return false
	}
}

// A mirror and a local copy stand for one file: the other files of the project still come from where the form says
func (r Route) nested() Route {
	switch r.Strategy {
	case StrategyGitLabAPI, StrategyProxy, StrategyCached:
		r.Refresh = false

		return r
	default:
		return directRoute()
	}
}

type SkippedInclude struct {
	What   string
	Reason string
}

type RoutedInclude struct {
	Pos   errs.Position
	Form  Form
	What  string
	Match string
	Route Route
}

type UnfetchedInclude struct {
	Form Form
	// The include before its variables are expanded, the one string a config.yml rule may name it by without a value in it
	Match string
	Shown string
	Msg   string
	Diags int
}

func WithStrategies(list []IncludeRule) IncludeOption {
	return func(p *includePhase) { p.rules = slices.Clone(list) }
}

func WithRefresh(match func(addr, raw string) bool) IncludeOption {
	return func(p *includePhase) { p.refresh = match }
}

func (s Strategy) forms() []Form {
	switch s {
	case StrategyHTTP:
		return []Form{FormRemote}
	case StrategyGitLabAPI:
		return []Form{FormProject, FormComponent}
	default:
		return []Form{FormRemote, FormProject, FormTemplate, FormComponent}
	}
}

func (s Strategy) copied() bool {
	return s == StrategyLocalFile || s == StrategyPinned
}

func matchRule(list []IncludeRule, addr, raw string) (IncludeRule, Route) {
	for i, r := range list {
		if kind := matchKind(r.Match, addr, raw); kind != MatchNone {
			return r, Route{Strategy: r.Strategy, Rule: i, Match: kind}
		}
	}

	return IncludeRule{Strategy: StrategyDirect}, directRoute()
}

func matchKind(match, addr, raw string) MatchKind {
	switch {
	case match == addr:
		return MatchExact
	case match == raw:
		return MatchUnexpanded
	case rules.Fnmatch(match, addr):
		return MatchGlob
	case rules.Fnmatch(match, raw):
		return MatchUnexpandedGlob
	default:
		return MatchNone
	}
}

func (f *fetcher) strategy(d Directive, form Form, addr, shown, what string, env ConfigVariables) (IncludeRule, Route, bool) {
	rule, route := matchRule(f.rules, addr, d.raw)
	route.Refresh = f.refresh != nil && f.refresh(addr, d.raw)
	f.routed(route, rule.Match)
	if !slices.Contains(rule.Strategy.forms(), form) {
		before := f.diags.Len()
		f.diags.Add(errs.New(formCode(form), d.Pos,
			"strategy "+strconv.Quote(string(rule.Strategy))+" does not apply to include:"+string(form)+" "+strconv.Quote(shown)).
			WithHint("strategy " + string(rule.Strategy) + " applies to " + formList(rule.Strategy.forms())))
		f.unfetchable(d, form, shown, before)

		return rule, route, false
	}
	f.routes = append(f.routes, RoutedInclude{Pos: d.Pos, Form: form, What: what, Match: env.get().Mask(rule.Match), Route: route})
	if rule.Strategy == StrategySkip {
		reason := "skipped by strategy skip"
		if rule.Reason != "" {
			reason += ": " + rule.Reason
		}
		f.skipped(d.Pos, what, reason, env.get().Mask(what+" is "+reason))

		return rule, route, false
	}

	return rule, route, true
}

func formCode(form Form) string {
	return "inc." + string(form)
}

func formList(forms []Form) string {
	names := make([]string, len(forms))
	for i, form := range forms {
		names[i] = "include:" + string(form)
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}

	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func (f *fetcher) unfetchable(d Directive, form Form, shown string, before int) {
	added := f.diags.Len() - before
	if added <= 0 || d.raw == "" {
		return
	}
	f.unfetched = append(f.unfetched, UnfetchedInclude{Form: form, Match: d.raw, Shown: shown, Msg: f.diags.Errs[len(f.diags.Errs)-1].Msg, Diags: added})
}

func (f *fetcher) skipped(at errs.Position, what, reason, msg string) {
	f.warns.Add(errs.New("inc.skipped", at, msg))
	f.skips = append(f.skips, SkippedInclude{What: what, Reason: reason})
}

func (f *fetcher) ask(form Form) {
	if !slices.Contains(f.asked, form) {
		f.asked = append(f.asked, form)
	}
}

func (f *fetcher) storeClosed(form Form) {
	if !slices.Contains(f.closed, form) {
		f.closed = append(f.closed, form)
	}
}

func (f *fetcher) copyOf(d Directive, form Form, rule IncludeRule, what string) ([]byte, bool) {
	path := rule.copyPath()
	copyName := rule.copyName(what)
	_, src, err := f.loader.Load(path, "")
	switch {
	case errors.Is(err, ErrDirectory):
		f.diags.Addf(formCode(form), d.Pos, "%s does not exist", copyName)

		return nil, false
	case err != nil:
		f.diags.Addf(formCode(form), d.Pos, "%s cannot be read: %s", copyName, err)

		return nil, false
	case src == nil:
		f.diags.Addf(formCode(form), d.Pos, "%s does not exist", copyName)

		return nil, false
	}
	if rule.Strategy == StrategyPinned {
		sum := sha256.Sum256(src)
		if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, rule.SHA256) {
			f.diags.Addf(formCode(form), d.Pos, "%s has sha256 %s, config.yml expects %s", copyName, got, strings.ToLower(rule.SHA256))

			return nil, false
		}
	}

	return src, true
}

func (r IncludeRule) copyPath() string {
	if r.Strategy == StrategyPinned {
		return r.File
	}

	return r.Path
}

func (r IncludeRule) copyName(what string) string {
	return string(r.Strategy) + " copy " + strconv.Quote(r.copyPath()) + " of " + what
}

func refOrHead(ref string) string {
	if ref == "" {
		return "HEAD"
	}

	return ref
}
