package rules

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/gitctx"
	"github.com/kirg0/glci/internal/model"
)

const MaxPatternComparisons = 50_000

const (
	compareToInvalid = "rules:changes:compare_to is not a valid ref"
	compareToNull    = "rules:changes:compare_to is null"
)

const originRefs = "refs/remotes/origin/"

func diffSource(source string) bool {
	switch source {
	case "push", "merge_request_event", "external_pull_request_event", "parent_pipeline":
		return true
	default:
		return false
	}
}

type ChangeSource uint8

const (
	ChangeSourceNone ChangeSource = iota
	ChangeSourceProfile
	ChangeSourceFlag
	ChangeSourceBaseRef
	ChangeSourceMergeBase
	ChangeSourceParent
	ChangeSourceCompareTo
)

func (s ChangeSource) String() string {
	switch s {
	case ChangeSourceNone:
		return "none"
	case ChangeSourceProfile:
		return "profile"
	case ChangeSourceFlag:
		return "--changed"
	case ChangeSourceBaseRef:
		return "--base-ref"
	case ChangeSourceMergeBase:
		return "merge-base"
	case ChangeSourceParent:
		return "HEAD~1"
	case ChangeSourceCompareTo:
		return "compare_to"
	default:
		return "unknown"
	}
}

type Repo interface {
	Commit(ref string) gitctx.Value
	MergeBase(a, b string) gitctx.Value
	Changed(base, head string, renames bool) ([]string, error)
}

type Base struct {
	Source  string
	Tag     bool
	Profile []string
	Changed []string
	BaseRef string
	Git     gitctx.Context
	Repo    Repo
}

type ChangesDecision struct {
	Satisfied bool
	Source    ChangeSource
	Base      string
	Changed   []string
	Pattern   string
	Path      string
	Reason    string
}

type CompareToError struct {
	Ref  string
	Null bool
}

func (e *CompareToError) Error() string {
	if e.Null {
		return compareToNull
	}

	return compareToInvalid
}

type Expander func(string) string

type Changes struct {
	base  Base
	chain *changeSet
	byRef map[string]changeSet
}

type changeSet struct {
	source ChangeSource
	base   string
	paths  []string
	reason string
	err    error
}

func NewChanges(b Base) *Changes {
	return &Changes{base: b, byRef: map[string]changeSet{}}
}

func (c *Changes) Eval(clause model.Changes, expand Expander) (ChangesDecision, error) {
	if expand == nil {
		expand = func(s string) string { return s }
	}
	set := c.source(clause, expand)
	if set.err != nil {
		return ChangesDecision{}, set.err
	}
	d := ChangesDecision{Source: set.source, Base: set.base, Changed: set.paths, Reason: set.reason}
	if set.source == ChangeSourceNone {
		d.Satisfied = true
		return d, nil
	}

	globs := make([]string, 0, len(clause.Paths))
	seen := make(map[string]bool, len(clause.Paths))
	for _, p := range clause.Paths {
		if g := expand(p); !seen[g] {
			seen[g] = true
			globs = append(globs, g)
		}
	}
	if n := len(set.paths) * len(globs); n > MaxPatternComparisons {
		d.Satisfied = true
		d.Reason = fmt.Sprintf("%s; changes is true without matching: %d changed paths times %d patterns is over GitLab's limit of %d comparisons",
			set.reason, len(set.paths), len(globs), MaxPatternComparisons)
		return d, nil
	}
	for _, path := range set.paths {
		for _, glob := range globs {
			if Fnmatch(glob, path) {
				d.Satisfied, d.Pattern, d.Path = true, glob, path
				return d, nil
			}
		}
	}
	return d, nil
}

func (c *Changes) EvalPolicy(globs []string) ChangesDecision {
	set := c.source(model.Changes{Paths: globs}, func(s string) string { return s })
	d := ChangesDecision{Source: set.source, Base: set.base, Changed: set.paths, Reason: set.reason}
	if set.source == ChangeSourceNone {
		d.Satisfied = true
		return d
	}
	for _, path := range set.paths {
		for _, glob := range globs {
			if Fnmatch(glob, path) {
				d.Satisfied, d.Pattern, d.Path = true, glob, path
				return d
			}
		}
	}
	return d
}

func (c *Changes) source(clause model.Changes, expand Expander) changeSet {
	stated := clause.CompareTo != nil
	switch {
	case clause.CompareToNull:
		return changeSet{err: &CompareToError{Null: true}}
	case stated && *clause.CompareTo == "":
		return changeSet{err: &CompareToError{}}
	case !stated && c.base.Tag:
		return none("a tag pipeline has no changed paths")
	case !stated && c.base.Source != "" && !diffSource(c.base.Source):
		return none("pipeline source " + strconv.Quote(c.base.Source) + " has no changed paths")
	case c.base.Profile != nil:
		return changeSet{source: ChangeSourceProfile, paths: c.base.Profile, reason: "the profile lists the changed paths"}
	case len(c.base.Changed) > 0:
		return changeSet{source: ChangeSourceFlag, paths: c.base.Changed, reason: "--changed lists the changed paths"}
	case stated:
		ref := expand(*clause.CompareTo)
		set, ok := c.byRef[ref]
		if !ok {
			set = c.compareTo(ref)
			c.byRef[ref] = set
		}
		return set
	default:
		if c.chain == nil {
			set := c.gitChain()
			c.chain = &set
		}
		return *c.chain
	}
}

func (c *Changes) compareTo(ref string) changeSet {
	label := "compare_to " + strconv.Quote(ref)
	head, why := c.base.head()
	if why != "" {
		return none(label + " was not compared: " + why)
	}
	commit := lookup(c.base.Repo, ref)
	switch commit.State {
	case gitctx.ValuePresent:
	case gitctx.ValueAbsent:
		if c.base.Git.Shallow.Incomplete == gitctx.FlagNo {
			return changeSet{err: &CompareToError{Ref: ref}}
		}
		return none(label + " names no commit in this clone, which is not known to be complete" +
			c.base.incomplete() + ", so it may exist on the server")
	default:
		return none(label + " was not resolved: " + commit.Reason)
	}
	mb := c.base.Repo.MergeBase(commit.Text, head)
	if mb.State == gitctx.ValueAbsent && c.base.Git.Shallow.Incomplete == gitctx.FlagNo {
		return changeSet{
			source: ChangeSourceCompareTo,
			reason: label + " and HEAD have unrelated histories: GitLab compares nothing and the clause is false",
		}
	}
	set, failed := c.diff(ChangeSourceCompareTo, label, mb, head)
	if failed != "" {
		return none(failed + c.base.incomplete())
	}
	return set
}

func (c *Changes) gitChain() changeSet {
	head, why := c.base.head()
	if why != "" {
		return none("no base to compare with: " + why)
	}
	var failed []string
	step := func(source ChangeSource, label string, commit gitctx.Value) (changeSet, bool) {
		if !commit.OK() {
			failed = append(failed, label+": "+commit.Reason)
			return changeSet{}, false
		}
		set, fail := c.diff(source, label, c.base.Repo.MergeBase(commit.Text, head), head)
		if fail != "" {
			failed = append(failed, fail)
			return changeSet{}, false
		}
		if len(failed) > 0 {
			set.reason += " (passed over: " + strings.Join(failed, "; ") + ")"
		}
		return set, true
	}

	if ref := c.base.BaseRef; ref != "" {
		return c.baseRef(ref, head)
	}
	if def := c.base.Git.DefaultName; def.OK() {
		if set, ok := step(ChangeSourceMergeBase, "origin/"+def.Text, c.base.Repo.Commit(originRefs+def.Text)); ok {
			return set
		}
	} else {
		failed = append(failed, "origin/<default>: "+def.Reason)
	}
	parent := c.base.Repo.Commit(head + "~1")
	if parent.State == gitctx.ValueAbsent {
		parent = gitctx.Absent("HEAD has no parent here: it is the first commit, or the clone stops at it")
	}
	if set, ok := step(ChangeSourceParent, "HEAD~1", parent); ok {
		return set
	}
	return none("no base to compare with: " + strings.Join(failed, "; ") + c.base.incomplete())
}

func (c *Changes) baseRef(ref, head string) changeSet {
	label := "--base-ref " + strconv.Quote(ref)
	commit := lookup(c.base.Repo, ref)
	switch commit.State {
	case gitctx.ValuePresent:
	case gitctx.ValueAbsent:
		if c.base.Git.Shallow.Incomplete == gitctx.FlagNo {
			return none(label + " names no commit in this clone")
		}
		return none(label + " names no commit in this clone, which is not known to be complete" +
			c.base.incomplete() + ", so it may exist on the server")
	default:
		return none(label + " was not resolved: " + commit.Reason)
	}
	mb := c.base.Repo.MergeBase(commit.Text, head)
	if mb.State == gitctx.ValueAbsent && c.base.Git.Shallow.Incomplete == gitctx.FlagNo {
		return changeSet{
			source: ChangeSourceBaseRef,
			reason: label + " and HEAD have unrelated histories, so nothing is compared and the clause is false",
		}
	}
	set, failed := c.diff(ChangeSourceBaseRef, label, mb, head)
	if failed != "" {
		return none(failed + c.base.incomplete())
	}
	return set
}

func (c *Changes) diff(source ChangeSource, label string, mb gitctx.Value, head string) (changeSet, string) {
	if !mb.OK() {
		return changeSet{}, label + ": " + mb.Reason
	}
	paths, err := c.base.Repo.Changed(mb.Text, head, source == ChangeSourceCompareTo)
	if err != nil {
		return changeSet{}, label + ": " + err.Error()
	}
	return changeSet{
		source: source,
		base:   mb.Text,
		paths:  paths,
		reason: "the changed paths are the diff from the merge base of " + label + " and HEAD",
	}, ""
}

func lookup(repo Repo, ref string) gitctx.Value {
	if strings.HasPrefix(ref, "-") {
		return gitctx.Absent("git has no commit named " + strconv.Quote(ref))
	}
	commit := repo.Commit(ref)
	if commit.State != gitctx.ValueAbsent || strings.HasPrefix(ref, "refs/") {
		return commit
	}
	if remote := repo.Commit(originRefs + ref); remote.OK() {
		return remote
	}
	return commit
}

func (b Base) BaseRefMissing() bool {
	if b.BaseRef == "" || b.Profile != nil || len(b.Changed) > 0 || b.Repo == nil ||
		!b.Git.HeadSHA.OK() || b.Git.Shallow.Incomplete != gitctx.FlagNo {
		return false
	}
	return lookup(b.Repo, b.BaseRef).State == gitctx.ValueAbsent
}

// DiffBase is Absent only when the clone is complete and the histories do not meet. The base is the one
// rules:changes of a merge request compares with, whatever Profile and Changed list
func (b Base) DiffBase() gitctx.Value {
	head, why := b.head()
	if why != "" {
		return gitctx.Unknown(why)
	}
	var label string
	var commit gitctx.Value
	switch def := b.Git.DefaultName; {
	case b.BaseRef != "":
		label, commit = "the base ref "+strconv.Quote(b.BaseRef), lookup(b.Repo, b.BaseRef)
	case def.OK():
		label, commit = "origin/"+def.Text, b.Repo.Commit(originRefs+def.Text)
	default:
		label, commit = "origin/<default>", def
	}
	if !commit.OK() {
		return gitctx.Unknown(label + ": " + commit.Reason + b.incomplete())
	}
	mb := b.Repo.MergeBase(commit.Text, head)
	if mb.OK() || mb.State == gitctx.ValueAbsent && b.Git.Shallow.Incomplete == gitctx.FlagNo {
		return mb
	}
	return gitctx.Unknown(label + ": " + mb.Reason + b.incomplete())
}

func BaseRefName(nameOf func(ref string) gitctx.Value, ref string) gitctx.Value {
	name := nameOf(ref)
	if name.State != gitctx.ValueUnknown || strings.HasPrefix(ref, "refs/") {
		return name
	}
	if remote := nameOf(originRefs + ref); remote.OK() {
		return remote
	}
	return name
}

func (b Base) head() (string, string) {
	switch {
	case !b.Git.HeadSHA.OK():
		return "", "HEAD: " + b.Git.HeadSHA.Reason
	case b.Repo == nil:
		return "", "git is not asked"
	default:
		return b.Git.HeadSHA.Text, ""
	}
}

func (b Base) incomplete() string {
	sh := b.Git.Shallow
	if sh.Incomplete != gitctx.FlagYes {
		return ""
	}
	signs := make([]string, len(sh.Signs))
	for i, s := range sh.Signs {
		signs[i] = s.String()
	}
	return " (the clone is incomplete: " + strings.Join(signs, ", ") + "; give --base-ref, or run git fetch --unshallow)"
}

func none(reason string) changeSet {
	return changeSet{source: ChangeSourceNone, reason: "changes is true: " + reason}
}
