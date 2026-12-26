package profile

import (
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/rules"
)

const SuggestBudget = 1024

type RuleList struct {
	Job        string
	Workflow   bool
	Conditions []string
}

// Rule is 1-based; 0 is "no rule matched"
type Goal struct {
	Job      string
	Workflow bool
	Rule     int
}

func (g Goal) String() string {
	subject := g.Job
	if g.Workflow {
		subject = "workflow"
	}
	if g.Rule == 0 {
		return subject + " no rule"
	}

	return subject + " rule " + strconv.Itoa(g.Rule)
}

// Index is 0-based, as model.RuleDecision has it
type Decision struct {
	Matched bool
	Index   int
}

func (d Decision) rule() int {
	if !d.Matched {
		return 0
	}

	return d.Index + 1
}

type JobDecision struct {
	Job      string
	Decision Decision
}

// Workflow is nil when no decision was taken; Jobs counts only when the pipeline is Created
type Outcome struct {
	Workflow *Decision
	Created  bool
	Jobs     []JobDecision
}

type Variable struct {
	Name  string
	Value string
}

type Candidate struct {
	Source    string
	Ref       string
	Tag       bool
	Variables []Variable
	Unset     []string
}

func (c Candidate) key() string {
	var b strings.Builder
	b.WriteString(strconv.Quote(c.Source) + " " + strconv.Quote(c.Ref) + " " + strconv.FormatBool(c.Tag))
	for _, v := range c.Variables {
		b.WriteString(" " + strconv.Quote(v.Name) + "=" + strconv.Quote(v.Value))
	}
	b.WriteString(" unset")
	for _, name := range c.Unset {
		b.WriteString(" " + strconv.Quote(name))
	}

	return b.String()
}

func (c *Candidate) set(name, value string) {
	c.Unset = slices.DeleteFunc(c.Unset, func(n string) bool { return n == name })
	if i := slices.IndexFunc(c.Variables, func(v Variable) bool { return v.Name == name }); i >= 0 {
		c.Variables[i].Value = value

		return
	}
	c.Variables = append(c.Variables, Variable{Name: name, Value: value})
}

func (c *Candidate) unset(name string) {
	c.Variables = slices.DeleteFunc(c.Variables, func(v Variable) bool { return v.Name == name })
	if !slices.Contains(c.Unset, name) {
		c.Unset = append(c.Unset, name)
	}
}

type Suggestion struct {
	Candidate
	// Only the goals no earlier suggestion covers
	Covers []Goal
}

func (s Suggestion) Description() string {
	if len(s.Covers) == 0 {
		return "covers: nothing"
	}
	labels := make([]string, 0, len(s.Covers))
	for _, g := range s.Covers {
		labels = append(labels, g.String())
	}

	return "covers: " + strings.Join(labels, ", ")
}

type SuggestInput struct {
	Lists       []RuleList
	Base        Candidate
	BaseOutcome Outcome
	// The pipeline sources in the order of SPEC §7.2
	Sources       []string
	DefaultBranch string
	Defined       func(name string) bool
	NeverForTag   func(source string) bool
	Target        gitlabver.Target
	// The number of suggestions the search stops at, the base included; 0 is no limit
	Max int
}

type SuggestResult struct {
	Suggested []Suggestion
	Uncovered []Goal
	Covered   int
	Total     int
	Resolves  int
}

// Run resolves a candidate; false is a candidate that did not resolve and covers nothing
func Suggest(in SuggestInput, run func(Candidate) (Outcome, bool)) SuggestResult {
	cov := newCoverage(in.Lists)
	res := SuggestResult{Total: len(cov.goals)}
	res.Suggested = append(res.Suggested, Suggestion{Candidate: in.Base, Covers: cov.take(in.BaseOutcome)})

	dims := dimensionsOf(in)
	sizes := make([]int, len(dims))
	for i, d := range dims {
		sizes[i] = len(d.values)
	}
	seen := map[string]bool{}
	enumerate(sizes, func(picks []pick) bool {
		if cov.left == 0 || res.Resolves >= SuggestBudget || (in.Max > 0 && len(res.Suggested) >= in.Max) {
			return false
		}
		c, ok := apply(in, dims, picks)
		if !ok {
			return true
		}
		k := c.key()
		if seen[k] {
			return true
		}
		seen[k] = true
		res.Resolves++
		o, ok := run(c)
		if !ok {
			return true
		}
		if fresh := cov.take(o); len(fresh) > 0 {
			res.Suggested = append(res.Suggested, Suggestion{Candidate: c, Covers: fresh})
		}

		return true
	})

	for i, g := range cov.goals {
		if !cov.covered[i] {
			res.Uncovered = append(res.Uncovered, g)
		}
	}
	res.Covered = res.Total - cov.left

	return res
}

type coverage struct {
	goals   []Goal
	index   map[Goal]int
	covered []bool
	left    int
}

func newCoverage(lists []RuleList) *coverage {
	c := &coverage{index: map[Goal]int{}}
	add := func(g Goal) {
		if _, ok := c.index[g]; ok {
			return
		}
		c.index[g] = len(c.goals)
		c.goals = append(c.goals, g)
	}
	for _, l := range lists {
		for i := range l.Conditions {
			add(Goal{Job: l.Job, Workflow: l.Workflow, Rule: i + 1})
		}
		add(Goal{Job: l.Job, Workflow: l.Workflow})
	}
	c.covered = make([]bool, len(c.goals))
	c.left = len(c.goals)

	return c
}

func (c *coverage) take(o Outcome) []Goal {
	var reached []Goal
	if o.Workflow != nil {
		reached = append(reached, Goal{Workflow: true, Rule: o.Workflow.rule()})
	}
	if o.Created {
		for _, j := range o.Jobs {
			reached = append(reached, Goal{Job: j.Job, Rule: j.Decision.rule()})
		}
	}

	var fresh []int
	for _, g := range reached {
		i, ok := c.index[g]
		if !ok || c.covered[i] || slices.Contains(fresh, i) {
			continue
		}
		fresh = append(fresh, i)
	}
	slices.Sort(fresh)
	out := make([]Goal, 0, len(fresh))
	for _, i := range fresh {
		c.covered[i] = true
		out = append(out, c.goals[i])
	}
	c.left -= len(fresh)

	return out
}

type pick struct {
	dim, value int
}

func enumerate(sizes []int, visit func([]pick) bool) {
	for k := 1; k <= len(sizes); k++ {
		combo := make([]int, k)
		for i := range combo {
			combo[i] = i
		}
		for {
			if !product(sizes, combo, visit) {
				return
			}
			if !nextCombination(combo, len(sizes)) {
				break
			}
		}
	}
}

func nextCombination(c []int, n int) bool {
	k := len(c)
	i := k - 1
	for i >= 0 && c[i] == n-k+i {
		i--
	}
	if i < 0 {
		return false
	}
	c[i]++
	for j := i + 1; j < k; j++ {
		c[j] = c[j-1] + 1
	}

	return true
}

func product(sizes, combo []int, visit func([]pick) bool) bool {
	picks := make([]pick, len(combo))
	for i, d := range combo {
		picks[i] = pick{dim: d}
	}
	for {
		if !visit(picks) {
			return false
		}
		i := len(picks) - 1
		for ; i >= 0; i-- {
			picks[i].value++
			if picks[i].value < sizes[picks[i].dim] {
				break
			}
			picks[i].value = 0
		}
		if i < 0 {
			return true
		}
	}
}

func apply(in SuggestInput, dims []*dimension, picks []pick) (Candidate, bool) {
	base := in.Base
	c := Candidate{
		Source:    base.Source,
		Ref:       base.Ref,
		Tag:       base.Tag,
		Variables: slices.Clone(base.Variables),
		Unset:     slices.Clone(base.Unset),
	}
	tagged, tagRef := false, ""
	for _, p := range picks {
		d := dims[p.dim]
		v := d.values[p.value]
		switch d.kind {
		case dimSource:
			c.Source = v.text
		case dimRef:
			c.Ref = v.text
		case dimTag:
			tagged, tagRef = true, v.text
		case dimVariable:
			if v.unset {
				c.unset(d.name)
			} else {
				c.set(d.name, v.text)
			}
		}
	}
	if tagRef != "" {
		c.Ref = tagRef
	}
	if in.NeverForTag != nil && in.NeverForTag(c.Source) {
		c.Tag = false

		return c, !tagged
	}
	c.Tag = c.Tag || tagged

	return c, true
}

type dimKind int

const (
	dimSource dimKind = iota
	dimRef
	dimTag
	dimVariable
)

func kindOf(name string) dimKind {
	switch name {
	case "CI_PIPELINE_SOURCE":
		return dimSource
	case "CI_COMMIT_BRANCH", "CI_COMMIT_REF_NAME":
		return dimRef
	case "CI_COMMIT_TAG":
		return dimTag
	default:
		return dimVariable
	}
}

// For a tag the text is its ref, empty for the ref of the base
type dimValue struct {
	text  string
	unset bool
}

type dimension struct {
	kind     dimKind
	name     string
	values   []dimValue
	literals []string
	bare     bool
}

type collector struct {
	in    SuggestInput
	dims  []*dimension
	byKey map[string]*dimension
	pairs [][2]*dimension
}

func dimensionsOf(in SuggestInput) []*dimension {
	c := &collector{in: in, byKey: map[string]*dimension{}}
	for _, l := range in.Lists {
		for _, cond := range l.Conditions {
			if cond == "" {
				continue
			}
			if n, err := rules.ParseExpr(cond, in.Target); err == nil {
				c.walk(n)
			}
		}
	}

	return c.finish()
}

func (c *collector) dim(name string) *dimension {
	kind := kindOf(name)
	key := strconv.Itoa(int(kind))
	if kind == dimVariable {
		key += name
	}
	if d, ok := c.byKey[key]; ok {
		return d
	}
	d := &dimension{kind: kind, name: name}
	c.byKey[key] = d
	c.dims = append(c.dims, d)

	return d
}

func (c *collector) add(d *dimension, v dimValue) {
	if c.isBase(d, v) || slices.Contains(d.values, v) {
		return
	}
	d.values = append(d.values, v)
}

func (c *collector) isBase(d *dimension, v dimValue) bool {
	base := c.in.Base
	switch d.kind {
	case dimSource:
		return v.text == base.Source
	case dimRef:
		return v.text == base.Ref
	case dimTag:
		return base.Tag && (v.text == "" || v.text == base.Ref)
	default:
		if v.unset {
			return slices.Contains(base.Unset, d.name)
		}

		return slices.Contains(base.Variables, Variable{Name: d.name, Value: v.text})
	}
}

func (c *collector) walk(n *rules.Node) {
	if n == nil {
		return
	}
	switch n.Token.Kind {
	case rules.KindAnd, rules.KindOr:
		c.walk(n.Left)
		c.walk(n.Right)
	case rules.KindNot:
		c.walk(n.Operand)
	case rules.KindVariable:
		c.presence(n.Token.Value)
	case rules.KindEquals, rules.KindNotEquals:
		c.compare(n.Left, n.Right, n.Token.Kind == rules.KindNotEquals)
	case rules.KindMatches, rules.KindNotMatches:
		c.match(n.Left, n.Right, n.Token.Kind == rules.KindNotMatches)
	default:
	}
}

func variableOf(n *rules.Node) string {
	if n == nil || n.Token.Kind != rules.KindVariable {
		return ""
	}

	return n.Token.Value
}

func (c *collector) compare(left, right *rules.Node, negated bool) {
	a, b := variableOf(left), variableOf(right)
	switch {
	case a != "" && b != "":
		c.variables(a, b)
	case a != "":
		c.against(a, right, negated)
	case b != "":
		c.against(b, left, negated)
	}
}

func (c *collector) against(name string, operand *rules.Node, negated bool) {
	if operand == nil {
		return
	}
	switch operand.Token.Kind {
	case rules.KindString:
		text := operand.Token.Value
		c.literal(name, text)
		if d := c.dim(name); negated && d.kind == dimSource {
			c.firstSource(d, func(s string) bool { return s != text })
		}
	case rules.KindNull:
		c.null(name)
	default:
	}
}

func (c *collector) literal(name, text string) {
	d := c.dim(name)
	switch d.kind {
	case dimSource:
		if slices.Contains(c.in.Sources, text) {
			c.add(d, dimValue{text: text})
		}
	case dimRef, dimTag:
		if text != "" {
			c.add(d, dimValue{text: text})
		}
	case dimVariable:
		c.add(d, dimValue{text: text})
		d.literals = append(d.literals, text)
	}
}

func (c *collector) null(name string) {
	d := c.dim(name)
	if d.kind != dimVariable {
		return
	}
	if c.in.Defined != nil && c.in.Defined(name) {
		c.add(d, dimValue{unset: true})

		return
	}
	d.bare = true
}

func (c *collector) presence(name string) {
	d := c.dim(name)
	if d.kind == dimVariable {
		d.bare = true
	}
}

func (c *collector) variables(a, b string) {
	ka, kb := kindOf(a), kindOf(b)
	switch {
	case a == "CI_DEFAULT_BRANCH" && kb == dimRef:
		c.literal(b, c.in.DefaultBranch)
	case b == "CI_DEFAULT_BRANCH" && ka == dimRef:
		c.literal(a, c.in.DefaultBranch)
	case ka == dimVariable && kb == dimVariable:
		c.pairs = append(c.pairs, [2]*dimension{c.dim(a), c.dim(b)})
	}
}

func (c *collector) match(left, right *rules.Node, negated bool) {
	name := variableOf(left)
	if name == "" || right == nil || right.Token.Kind != rules.KindPattern {
		return
	}
	d := c.dim(name)
	if d.kind == dimSource {
		for _, s := range c.in.Sources {
			if matches(s, right) {
				c.add(d, dimValue{text: s})
			}
		}
		if negated {
			c.firstSource(d, func(s string) bool { return !matches(s, right) })
		}

		return
	}
	w, ok := witness(right.Token)
	if !ok || !matches(w, right) {
		return
	}
	if d.kind != dimVariable {
		if w != "" {
			c.add(d, dimValue{text: w})
		}

		return
	}
	c.add(d, dimValue{text: w})
	d.literals = append(d.literals, w)
}

// The first source of SPEC §7.2 that makes a negated atom true; the base already does when it is that source
func (c *collector) firstSource(d *dimension, holds func(string) bool) {
	for _, s := range c.in.Sources {
		if holds(s) {
			c.add(d, dimValue{text: s})

			return
		}
	}
}

func (c *collector) finish() []*dimension {
	literals := make(map[*dimension][]string, len(c.dims))
	for _, d := range c.dims {
		literals[d] = slices.Clone(d.literals)
	}
	for _, p := range c.pairs {
		for _, text := range literals[p[1]] {
			c.add(p[0], dimValue{text: text})
			p[0].literals = append(p[0].literals, text)
		}
		for _, text := range literals[p[0]] {
			c.add(p[1], dimValue{text: text})
			p[1].literals = append(p[1].literals, text)
		}
	}

	out := make([]*dimension, 0, len(c.dims))
	for _, d := range c.dims {
		switch {
		case d.kind == dimTag && len(d.values) == 0:
			c.add(d, dimValue{})
		case d.kind == dimVariable && d.bare && len(d.literals) == 0:
			c.add(d, dimValue{text: "true"})
		}
		if len(d.values) > 0 {
			out = append(out, d)
		}
	}

	return out
}

func matches(text string, pattern *rules.Node) bool {
	n := &rules.Node{
		Token: rules.Token{Kind: rules.KindMatches, Offset: pattern.Token.Offset},
		Left:  &rules.Node{Token: rules.Token{Kind: rules.KindString, Value: text}},
		Right: pattern,
	}
	v, err := rules.Eval(n, rules.MapEnv{})
	found, ok := v.(bool)

	return err == nil && ok && found
}

// A shortest string of the pattern's tree: the first branch of an alternation, the minimum of a repeat
func witness(tok rules.Token) (string, bool) {
	body := tok.Value
	if tok.Flags != "" {
		body = "(?" + tok.Flags + ")" + body
	}
	re, err := syntax.Parse(body, syntax.Perl)
	if err != nil {
		return "", false
	}
	var b strings.Builder
	if !shortest(&b, re) {
		return "", false
	}

	return b.String(), true
}

func shortest(b *strings.Builder, re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpLiteral:
		b.WriteString(string(re.Rune))
	case syntax.OpCharClass:
		if len(re.Rune) == 0 {
			return false
		}
		b.WriteRune(classRune(re.Rune))
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		b.WriteRune('0')
	case syntax.OpCapture, syntax.OpPlus, syntax.OpAlternate:
		return shortest(b, re.Sub[0])
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			if !shortest(b, sub) {
				return false
			}
		}
	case syntax.OpRepeat:
		for range re.Min {
			if !shortest(b, re.Sub[0]) {
				return false
			}
		}
	case syntax.OpStar, syntax.OpQuest, syntax.OpEmptyMatch,
		syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText,
		syntax.OpWordBoundary, syntax.OpNoWordBoundary:
	default:
		return false
	}

	return true
}

// The class's first character, skipping control and punctuation below '0' when the class reaches past them:
// a negated class starts at NUL
func classRune(ranges []rune) rune {
	for i := 0; i+1 < len(ranges); i += 2 {
		if ranges[i+1] >= '0' {
			return max(ranges[i], '0')
		}
	}

	return ranges[0]
}
