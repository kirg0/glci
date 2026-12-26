package resolve

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/fsguard"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/parser"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/vars"
	"github.com/kirg0/glci/internal/yamlutil"
)

type Form string

const (
	FormLocal     Form = "local"
	FormProject   Form = "project"
	FormRemote    Form = "remote"
	FormTemplate  Form = "template"
	FormComponent Form = "component"
)

func forms() []Form {
	return []Form{FormLocal, FormProject, FormRemote, FormTemplate, FormComponent}
}

type Directive struct {
	Form      Form
	Target    string
	Pos       errs.Position
	Inputs    yamlutil.Node
	InputsPos errs.Position
	entries   []yamlutil.Entry
	glob      bool
	short     bool
	listed    bool
	refusal   *errs.Error
	ref       string
	file      string
	raw       string
	secret    string
}

type File struct {
	Name       string
	Body       yamlutil.Node
	Specs      *yamlutil.SpecHeader
	Inputs     yamlutil.Node
	InputsPos  errs.Position
	IncludedAt errs.Position
	form       Form
	site       *projectSite
}

type Loader interface {
	// A missing target is name, nil, nil; a directory is name, nil, ErrDirectory; a target the sandbox refused is an error, SPEC §24.6
	Load(target, caller string) (name string, content []byte, err error)
}

var ErrDirectory = errors.New("the path names a directory")

type Expander interface {
	Expand(pattern string) (names []string, err error)
}

type LocalLoader struct {
	root string
}

func NewLocalLoader(root string) *LocalLoader {
	return &LocalLoader{root: root}
}

func (l *LocalLoader) Load(target, _ string) (string, []byte, error) {
	abs, err := fsguard.ResolveInRepo(l.root, target)
	if err != nil {
		return "", nil, err
	}
	name := l.nameOf(abs, target)
	if fsguard.IsDirectory(abs) {
		return name, nil, ErrDirectory
	}

	src, err := parser.ReadFile(abs)
	if err != nil {
		// Windows answers "invalid name", not "not found", for a literal "*": local: $X is a path, ADR-0163
		if errors.Is(err, fs.ErrNotExist) || (runtime.GOOS == "windows" && isPattern(target)) {
			return name, nil, nil
		}

		return "", nil, err
	}

	return name, src, nil
}

func (l *LocalLoader) Expand(pattern string) ([]string, error) {
	matches, err := fsguard.GlobInRepo(l.root, pattern)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(matches))
	for _, abs := range matches {
		names = append(names, l.nameOf(abs, pattern))
	}

	return names, nil
}

func (l *LocalLoader) nameOf(abs, target string) string {
	rel, err := filepath.Rel(l.root, abs)
	if err != nil {
		return target
	}

	return filepath.ToSlash(rel)
}

type InputSources func() ([]ValueSource, errs.List)

type IncludeVariables struct {
	Collection ConfigVariables
	Strict     bool
	// Nil is a pipeline without a diff
	Changes func() *rules.Changes
	// Nil, or nil returned: every exists: clause is true, with the reason
	Exists func() *rules.Exists
}

type includePhase struct {
	loader    Loader
	inputs    InputSources
	variables IncludeVariables
	template  bool
	remote    Remote
	project   Project
	templates Template
	fqdn      string
	rules     []IncludeRule
	pinned    bool
	refresh   func(addr, raw string) bool
	trigger   bool
}

type IncludeOption func(*includePhase)

func WithRemote(r Remote) IncludeOption {
	return func(p *includePhase) { p.remote = r }
}

// At the root level the child run is silent on rules: the parent's phase 8 checks them
func WithTriggerInclude() IncludeOption {
	return func(p *includePhase) { p.trigger = true }
}

func NewIncludePhase(loader Loader, inputs InputSources, variables IncludeVariables, opts ...IncludeOption) Phase {
	return includePhase{loader: loader, inputs: inputs, variables: variables}.with(opts)
}

func (p includePhase) with(opts []IncludeOption) includePhase {
	for _, o := range opts {
		o(&p)
	}

	return p
}

func (includePhase) ID() PhaseID { return PhaseMerge }

type ConfigVariables func() vars.Collection

func (c ConfigVariables) get() vars.Collection {
	if c == nil {
		return vars.Collection{}
	}

	return c()
}

func (c ConfigVariables) once() ConfigVariables {
	if c == nil {
		return nil
	}
	var (
		done bool
		memo vars.Collection
	)

	return func() vars.Collection {
		if !done {
			memo, done = c(), true
		}

		return memo
	}
}

func (p includePhase) Run(ctx context.Context, st *State) errs.List {
	diags, _ := p.include(ctx, st)

	return diags
}

func (p includePhase) include(ctx context.Context, st *State) (errs.List, []*File) {
	var diags errs.List
	var sources []ValueSource
	if p.inputs != nil {
		sources, diags = p.inputs()
	}

	f := &fetcher{
		loader:       p.loader,
		remote:       p.remote,
		project:      p.project,
		templates:    p.templates,
		fqdn:         p.fqdn,
		rules:        p.rules,
		pinned:       p.pinned,
		refresh:      p.refresh,
		trigger:      p.trigger,
		sink:         st.Sink(),
		target:       st.Target,
		strict:       p.variables.Strict,
		variables:    p.variables,
		max:          st.Target.Limits.WithDefaults().CIMaxIncludes,
		total:        st.Target.Limits.WithDefaults().CIMaxTotalYAMLSizeBytes,
		aliases:      st.aliasBudget(),
		interpolated: st.inputBudget(),
		parent:       -1,
		current:      -1,
		noted:        st.noted(),
	}

	env := p.variables.Collection.once()
	var spec *model.Spec
	body := st.Body()
	if p.template {
		f.template = &templateRoot{file: st.File, sources: sources}
	} else {
		rootSources, _ := splitAsked(sources)
		before := f.diags.Len()
		if st.Specs == nil {
			f.rootWithoutSpec(st.File, rootSources)
		}
		spec, body, _ = f.inputs(st.File, body, st.Specs, rootSources, errs.Position{}, env)
		f.refused = f.diags.Len() != before
	}

	if !f.refused {
		f.walk(ctx, st.File, body, env)
	}
	if f.template != nil {
		spec = f.template.spec
		st.MissingInputs = f.template.missing
	}
	merged := f.merge(st.File, body)

	f.dropEntryDiags()
	diags.Append(f.diags)
	st.Warnings.Append(f.warns)
	st.Spec = spec
	st.SetBody(merged)
	st.Files = filesOf(f.files)
	st.IncludeReads = f.includeReads()
	st.Skipped = f.skips
	st.Unfetched = f.unfetched
	st.Routes = f.routes
	st.Includes = f.nodes
	st.Asked = f.asked
	st.StoreClosed = f.closed
	st.PinnedChecked = f.pinnedChecked
	st.PinnedSources = f.refreshed
	if f.refused || (f.template != nil && !f.template.included) {
		st.Halt()
	}

	return diags, f.files
}

type fetcher struct {
	loader        Loader
	remote        Remote
	project       Project
	templates     Template
	fqdn          string
	rules         []IncludeRule
	skips         []SkippedInclude
	unfetched     []UnfetchedInclude
	routes        []RoutedInclude
	nodes         []IncludeNode
	attachedNodes []bool
	parent        int
	current       int
	asked         []Form
	closed        []Form
	within        *projectSite
	pinned        bool
	pinnedChecked bool
	refresh       func(addr, raw string) bool
	refreshed     []PinnedSource
	trigger       bool
	sink          yamlutil.OriginSink
	target        gitlabver.Target
	strict        bool
	variables     IncludeVariables
	changes       *rules.Changes
	exists        *rules.Exists
	existsSet     bool
	max           int
	total         int64
	expandset     []location
	aliases       *yamlutil.AliasBudget
	interpolated  *yamlutil.InputBudget
	halted        bool
	files         []*File
	refused       bool
	template      *templateRoot
	dict          *schema.Dict
	diags         errs.List
	entryDiags    []int
	warns         errs.List
	reads         map[string]bool
	commit        bool
	noted         map[string]bool
}

type location struct {
	form   Form
	path   string
	within string
}

func (f *fetcher) locationOf(d Directive) location {
	switch d.Form {
	case FormLocal:
		return location{form: d.Form, path: strings.TrimLeft(d.Target, "/"), within: f.within.key()}
	case FormProject:
		return location{form: d.Form, path: d.projectRequest().name()}
	default:
		return location{form: d.Form, path: d.Target}
	}
}

// Mapper order, v18.11.9-ee: every glob of the list expands before the first file enters expandset
func (f *fetcher) walk(ctx context.Context, file string, body yamlutil.Node, env ConfigVariables) {
	level := f.level(file, body, env)
	for _, d := range level {
		if !f.enter(d, env) {
			return
		}
	}
	n := int64(0)
	for _, d := range level {
		if f.halted || f.refused {
			return
		}
		idx, diags, skips := f.open(d), f.diags.Len(), len(f.skips)
		switch {
		case d.refusal != nil:
			f.diags.Add(*d.refusal)
		case d.Form == FormLocal && f.within != nil:
			f.fetchProjectLocal(ctx, file, d, env)
		case d.Form == FormLocal:
			f.fetch(ctx, file, d, env)
		case d.Form == FormRemote:
			f.fetchRemote(ctx, file, d, env)
		case d.Form == FormProject:
			f.fetchProject(ctx, file, d, env)
		case d.Form == FormTemplate:
			f.fetchTemplate(ctx, file, d, env)
		case d.Form == FormComponent:
			f.fetchComponent(ctx, file, d, env)
		default:
			f.skip(d, env)
		}
		f.close(idx, diags, skips)
		// An entry that failed is the only error of the server's processor: no entry after it is checked
		if !f.attachedNodes[idx] && f.diags.Len() != diags {
			f.refused = true

			return
		}
		if !f.attachedNodes[idx] || f.diags.Len() != diags {
			continue
		}
		n++
		if yamlutil.RubySlotBytes*n > f.total {
			f.diags.Add(errs.New("inc.limits", d.Pos,
				fmt.Sprintf("include: %s %s brings this include list to %d files, which GitLab counts as at least %d bytes, and ci_max_total_yaml_size_bytes is %d",
					d.Form, strconv.Quote(env.get().Mask(d.Target)), n, yamlutil.RubySlotBytes*n, f.total)).
				WithHint("GitLab refuses the pipeline: Total size of combined CI/CD configuration is too big"))
			f.halted, f.refused = true, true

			return
		}
	}
}

func (f *fetcher) skip(d Directive, env ConfigVariables) {
	shown := strconv.Quote(env.get().Mask(d.Target))
	f.skipped(d.Pos, "include: "+string(d.Form)+" "+shown, "this release does not fetch it",
		fmt.Sprintf("include: %s is not fetched in this release; the pipeline is resolved without %s", d.Form, shown))
}

func (f *fetcher) level(file string, body yamlutil.Node, env ConfigVariables) []Directive {
	var out []Directive
	for _, d := range f.directives(file, body, env) {
		if f.halted {
			return nil
		}
		if d.refusal != nil {
			out = append(out, d)

			continue
		}
		if d.Form == FormProject {
			if f.namesFile(d, env) {
				out = append(out, f.projectFiles(d, env)...)
			}

			continue
		}
		if d.refusal = f.formRefusal(d, env); d.refusal != nil {
			out = append(out, d)

			continue
		}
		if d.glob && f.within != nil {
			what := "local pattern " + strconv.Quote(env.get().Mask(d.Target)) + " of project " + strconv.Quote(env.get().Mask(f.within.project))
			f.skipped(d.Pos, what, "this release does not expand it", "include: "+what+" is not expanded in this release; the pipeline is resolved without it")

			continue
		}
		if d.glob {
			out = append(out, f.expand(d, env)...)

			continue
		}
		out = append(out, d)
	}

	return out
}

func (f *fetcher) enter(d Directive, env ConfigVariables) bool {
	f.expandset = append(f.expandset, f.locationOf(d))
	if len(f.expandset) <= f.max {
		return true
	}
	f.diags.Add(errs.New("inc.limits", d.Pos,
		fmt.Sprintf("include: %s %s is include %d and ci_max_includes is %d", d.Form, strconv.Quote(env.get().Mask(d.Target)), len(f.expandset), f.max)).
		WithHint("GitLab refuses the pipeline: Maximum of " + strconv.Itoa(f.max) + " nested includes are allowed!"))
	f.halted = true
	f.refused = true

	return false
}

func (f *fetcher) included(path string) bool {
	return slices.Contains(f.expandset, location{form: FormLocal, path: path})
}

func isPattern(target string) bool {
	return strings.Contains(target, "*")
}

// GitLab tests /.+\.(yml|yaml)$/i on File.basename; Ruby's $ also matches before every newline
func hasYAMLExtension(target string) bool {
	base := strings.TrimRight(target, "/")
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	for line := range strings.SplitSeq(base, "\n") {
		lower := strings.ToLower(line)
		for _, ext := range []string{".yml", ".yaml"} {
			if len(lower) > len(ext) && strings.HasSuffix(lower, ext) {
				return true
			}
		}
	}

	return false
}

// Entry validation refuses a project without file after the processor, so a refusal of the processor drops it
func (f *fetcher) namesFile(d Directive, env ConfigVariables) bool {
	if !blankFile(d.entries) {
		return true
	}
	text := "include config should be an array or a string"
	if d.listed {
		text = "include:include config must specify the file where to fetch the config from"
	}
	f.entryDiags = append(f.entryDiags, f.diags.Len())
	f.diags.Add(errs.New("inc.form", d.Pos,
		"include: project "+strconv.Quote(env.get().Mask(d.Target))+" names no file to fetch").
		WithHint(refusal(text)))

	return false
}

func (f *fetcher) dropEntryDiags() {
	if !f.refused || len(f.entryDiags) == 0 {
		return
	}
	kept := f.diags.Errs[:0]
	for i, e := range f.diags.Errs {
		if !slices.Contains(f.entryDiags, i) {
			kept = append(kept, e)
		}
	}
	f.diags.Errs = kept
}

func (f *fetcher) formRefusal(d Directive, env ConfigVariables) *errs.Error {
	if d.hides(d.Target) {
		return nil
	}
	var e errs.Error
	shown, server := func() string { return env.get().Mask(d.Target) }, func() string { return env.get().MaskAsServer(d.Target) }
	switch {
	case d.Form == FormComponent && !strings.Contains(d.Target, "@"):
		e = errs.New("inc.form", d.Pos, "include: component "+strconv.Quote(shown())+" names no version after @").
			WithHint(refusal("Component '" + server() + "' - the component path is not supported"))
	case d.Form == FormRemote && !hasYAMLExtension(d.Target):
		e = errs.New("inc.remote", d.Pos, "remote file "+strconv.Quote(shown())+" does not have a .yml or .yaml extension").
			WithHint(refusal("Included file `" + server() + "` does not have YAML extension!"))
	case d.Form == FormRemote && !validRemoteAddress(d.Target):
		e = errs.New("inc.form", d.Pos, "include: remote "+strconv.Quote(shown())+" is not an http, https, ssh or git URL").
			WithHint(refusal("Remote file `" + server() + "` does not have a valid address!"))
	default:
		return nil
	}

	return &e
}

// Ruby's blank?: false and whitespace-only text are blank too
func blankFile(entries []yamlutil.Entry) bool {
	for _, e := range entries {
		if e.Key != "file" {
			continue
		}
		if items, isSeq := yamlutil.Sequence(e.Value); isSeq {
			return len(items) == 0
		}
		if fields, isMapping := yamlutil.Mapping("", e.Value); isMapping {
			return len(fields) == 0
		}
		v, _ := yamlutil.Value(e.Value)
		switch v := v.(type) {
		case nil:
			return true
		case bool:
			return !v
		case string:
			return yamlutil.RubyBlank(v)
		default:
			return false
		}
	}

	return true
}

// Gitlab::UrlSanitizer.valid? asks Addressable for the scheme only: https:///ci.yml is an address, the URL guard refuses it
func validRemoteAddress(address string) bool {
	scheme, _, ok := strings.Cut(strings.TrimSpace(address), ":")

	return ok && slices.Contains([]string{"http", "https", "ssh", "git"}, scheme)
}

func (f *fetcher) expand(d Directive, env ConfigVariables) []Directive {
	exp, ok := f.loader.(Expander)
	if !ok {
		return []Directive{d}
	}

	names, err := exp.Expand(d.Target)
	if err != nil {
		f.diags.Addf("inc.local", d.Pos, "%s", env.get().Mask(err.Error()))

		return nil
	}
	if len(names) == 0 {
		f.diags.Addf("inc.local", d.Pos, "include: local pattern %s matched no files; GitLab accepts this silently", strconv.Quote(env.get().Mask(d.Target)))

		return nil
	}

	out := make([]Directive, 0, len(names))
	for _, name := range names {
		if f.included(name) {
			continue
		}
		target, secret := f.expandValue(name, d.Pos, env)
		out = append(out, Directive{
			Form:      FormLocal,
			Target:    target,
			Pos:       d.Pos,
			Inputs:    d.Inputs,
			InputsPos: d.InputsPos,
			raw:       d.Target,
			secret:    secret,
		})
	}

	return out
}

func (f *fetcher) fetch(ctx context.Context, caller string, d Directive, env ConfigVariables) {
	shown, server := func() string { return env.get().Mask(d.Target) }, func() string { return env.get().MaskAsServer(d.Target) }
	if d.secret != "" {
		f.refuseWithheld(FormLocal, d, d.secret, "local file "+strconv.Quote(shown()))

		return
	}
	if !hasYAMLExtension(d.Target) {
		f.diags.Add(errs.New("inc.local", d.Pos,
			"local file "+strconv.Quote(shown())+" does not have a .yml or .yaml extension").
			WithHint(refusal("Included file `" + server() + "` does not have YAML extension!")))

		return
	}
	if dotSegment(d.Target) {
		msg := "local file " + strconv.Quote(shown()) + " does not exist: GitLab does not resolve a . or .. path segment"
		if escapesLexically(d.Target) {
			if _, _, err := f.loader.Load(d.Target, caller); err != nil {
				msg = env.get().Mask(err.Error())
			}
		}
		f.diags.Add(errs.New("inc.local", d.Pos, msg).WithHint(refusal(localMissingText(server()))))

		return
	}
	name, src, err := f.loader.Load(d.Target, caller)
	if errors.Is(err, ErrDirectory) {
		src, err = []byte{}, nil
	}
	if err != nil {
		f.diags.Addf("inc.local", d.Pos, "%s", env.get().Mask(err.Error()))

		return
	}
	if src == nil {
		f.diags.Add(errs.New("inc.local", d.Pos,
			"local file "+strconv.Quote(env.get().Mask(name))+" does not exist").
			WithHint(refusal(localMissingText(server()))))

		return
	}
	if !f.hasContent(name, src, d.Pos, env) {
		return
	}
	f.attach(ctx, caller, name, strings.TrimLeft(name, "/"), src, d, env, nil)
}

func localMissingText(shown string) string {
	return "Local file `" + shown + "` does not exist!"
}

// The sandbox refuses such a path before it looks at the file system, so asking it reads nothing
func escapesLexically(target string) bool {
	clean := path.Clean(strings.TrimLeft(strings.ReplaceAll(target, `\`, "/"), "/"))

	return clean == ".." || strings.HasPrefix(clean, "../")
}

func dotSegment(target string) bool {
	for segment := range strings.SplitSeq(strings.TrimLeft(target, "/"), "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}

	return false
}

func (f *fetcher) attach(ctx context.Context, caller, name, place string, src []byte, d Directive, env ConfigVariables, site *projectSite) {
	limits := f.target.Limits.WithDefaults()
	if refusal, over := oversizedSource(name, src, limits); over {
		f.diags.Add(refusal)

		return
	}
	location := func() string { return env.get().MaskAsServer(place) }
	parsed, diags := parseFile(name, src, f.interpolated)
	f.warns.Append(parsed.Warnings)
	if !diags.IsEmpty() {
		hintPlace(diags, location, parsed.refusedAsServer)
		f.diags.Append(diags)

		return
	}

	body, diags := ExpandAnchors(name, parsed.Body, f.aliases)
	hintPlace(diags, location, false)
	exhausted := f.aliases.Exhausted()
	if exhausted {
		f.halted, f.refused = true, true
	}
	diags = expandedRefusal(name, parsed.Specs, body, diags, exhausted, limits)
	if exhausted || !diags.IsEmpty() {
		f.diags.Append(diags)

		return
	}
	if !f.attachable(name, location, body, d, env) {
		return
	}
	if !f.hasDocuments(name, body, d.Pos, env) {
		return
	}

	inc := &File{
		Name:       name,
		Body:       body,
		Specs:      parsed.Specs,
		Inputs:     d.Inputs,
		InputsPos:  d.InputsPos,
		IncludedAt: d.Pos,
		form:       d.Form,
		site:       site,
	}
	templated := f.template != nil && caller == f.template.file
	before := f.diags.Len()
	if parsed.Specs == nil {
		f.inputsWithoutSpec(inc)
		if templated {
			f.rootWithoutSpec(name, f.template.sources)
		}
	}
	sources, at := []ValueSource{IncludeInputs(inc)}, d.Pos
	if templated {
		sources, at = append(sources, f.template.sources...), errs.Position{}
	}
	spec, incBody, missing := f.inputs(name, body, parsed.Specs, sources, at, env)
	inc.Body = incBody
	if templated {
		f.template.spec, f.template.missing = spec, missing
	}
	if f.diags.Len() != before {
		return
	}
	if templated {
		f.template.included = true
	}

	self := f.current
	if self >= 0 {
		f.attachedNodes[self] = true
	}
	outer, parent := f.within, f.parent
	f.within, f.parent = site, self
	f.walk(ctx, name, inc.Body, nestedVariables(d.Form, env))
	f.within, f.parent, f.current = outer, parent, self

	f.files = append(f.files, inc)
}

func (f *fetcher) inputs(file string, body yamlutil.Node, specs *yamlutil.SpecHeader, sources []ValueSource, at errs.Position, env ConfigVariables) (*model.Spec, yamlutil.Node, MissingInputs) {
	if specs == nil {
		return nil, body, MissingInputs{}
	}

	declared, specDiags := Spec(specs, SpecOptions{Target: f.target})
	f.warns.Append(declared.Warnings)
	if declared.HeaderFailed {
		f.diags.Append(specDiags)

		return declared.Spec, body, MissingInputs{}
	}

	values, diags := Values(declared.Spec, ValuesOptions{Target: f.target, Sources: sources, At: at})
	if len(declared.findings) > 0 {
		specDiags, diags = joinLine(specDiags, diags, declared.findings, values)
	}
	f.diags.Append(specDiags)
	f.diags.Append(diags)
	f.warns.Append(values.Warnings)

	interp, diags := Interpolate(file, body, InterpOptions{
		Values: values.Values, Target: f.target, Variables: env, Budget: f.interpolated,
	})
	if f.interpolated.Exhausted() {
		f.halted, f.refused = true, true
	}
	f.diags.Append(diags)
	f.warns.Append(interp.Warnings)
	f.note(interp.Variables...)

	return declared.Spec, interp.Body, values.Missing
}

func (f *fetcher) inputsWithoutSpec(inc *File) {
	f.givenWithoutSpec(IncludeInputs(inc), inc.InputsPos, inc.Name)
}

func (f *fetcher) rootWithoutSpec(file string, sources []ValueSource) {
	for _, src := range sources {
		if src.Name != SourceInputFlag && src.Name != SourceInputFile {
			continue
		}
		if names := src.names(); len(names) > 0 {
			f.givenWithoutSpec(src, src.posOf(names[0]), file)
		}
	}
}

func (f *fetcher) givenWithoutSpec(src ValueSource, at errs.Position, file string) {
	if len(src.Values) == 0 {
		return
	}
	f.diags.Add(errs.New("inc.inputs", at,
		src.Name+" passes "+quoted(src.names())+", but "+strconv.Quote(file)+" has no spec:inputs header").
		WithHint("GitLab refuses the pipeline: Given inputs not defined in the `spec` section of the included configuration file"))
}

// The server names the file it could not load, a nested one by its own location; the text of glci itself gets no such line
func hintPlace(diags errs.List, place func() string, asServer bool) {
	for i, d := range diags.Errs {
		text, hinted := strings.CutPrefix(d.Hint, refusal(""))
		switch {
		case hinted:
		case asServer:
			text = d.Msg
		default:
			continue
		}
		diags.Errs[i] = d.WithHint(refusal(placed(place(), text)))
	}
}

func placed(place, text string) string {
	return "`" + place + "`: " + text
}

func (f *fetcher) attachable(name string, place func() string, body yamlutil.Node, d Directive, env ConfigVariables) bool {
	if body == nil {
		return true
	}
	if _, isMapping := yamlutil.Mapping(name, body); isMapping {
		return true
	}
	f.diags.Add(errs.New(formCode(d.Form), position(yamlutil.NodePos(name, body)),
		"included file "+strconv.Quote(env.get().Mask(name))+" is not a mapping of keys").
		WithHint(refusal(placed(place(), "Invalid configuration format"))))

	return false
}

func (f *fetcher) hasContent(name string, src []byte, at errs.Position, env ConfigVariables) bool {
	if !yamlutil.RubyBlank(string(src)) {
		return true
	}
	f.diags.Add(errs.New("inc.local", at,
		"local file "+strconv.Quote(env.get().Mask(name))+" is empty").
		WithHint(refusal("Local file `" + env.get().MaskAsServer(name) + "` is empty!")))
	f.refused = true

	return false
}

func (f *fetcher) hasDocuments(name string, body yamlutil.Node, at errs.Position, env ConfigVariables) bool {
	entries, isMapping := yamlutil.Mapping(name, body)
	if body != nil && (!isMapping || len(entries) > 0) {
		return true
	}
	f.diags.Add(errs.New("cfg.schema", at,
		"included file "+strconv.Quote(env.get().Mask(name))+" holds no document: every document in it is blank").
		WithHint(refusal("Included file `" + env.get().MaskAsServer(name) + "` does not have valid YAML syntax!")))
	f.refused = true

	return false
}

func (f *fetcher) merge(file string, body yamlutil.Node) yamlutil.Node {
	if len(f.files) == 0 {
		return body
	}

	tree := yamlutil.NewTree(file, nil, f.sink)
	for _, inc := range f.files {
		f.mergeOne(tree, inc.Body, model.Origin{
			Kind:     inc.originKind(),
			Position: model.Position{File: inc.Name},
		})
	}
	f.mergeOne(tree, body, model.Origin{
		Kind:     model.OriginRoot,
		Position: model.Position{File: file},
	})

	return tree.Root()
}

func (inc *File) originKind() model.OriginKind {
	switch {
	case inc.form == FormRemote:
		return model.OriginIncludeRemote
	case inc.form == FormTemplate:
		return model.OriginTemplate
	case inc.site != nil:
		return model.OriginIncludeProject
	default:
		return model.OriginIncludeLocal
	}
}

func filesOf(included []*File) *yamlutil.Files {
	files := yamlutil.NewFiles()
	for _, inc := range included {
		files.Add(inc.Name, inc.Body)
	}

	return files
}

func (f *fetcher) mergeOne(tree *yamlutil.Tree, body yamlutil.Node, o model.Origin) {
	if err := tree.Merge(nil, yamlutil.WithoutKey(body, "include"), o, yamlutil.MergeOver); err != nil {
		f.diags.Addf("inc.local", position(yamlutil.NodePos(o.Position.File, body)),
			"cannot merge %s: %s", strconv.Quote(o.Position.File), err)
	}
}

func (f *fetcher) directives(file string, body yamlutil.Node, env ConfigVariables) []Directive {
	node, ok := f.includeNode(file, body)
	if !ok {
		return nil
	}

	items, isSeq := yamlutil.Sequence(node)
	if !isSeq {
		items = []yamlutil.Node{node}
	}

	out := make([]Directive, 0, len(items))
	for _, item := range items {
		d, ok := f.directiveOf(file, item, env)
		if f.halted {
			return nil
		}
		if ok {
			d.listed = isSeq
			out = append(out, d)
		}
	}

	return f.expandVariables(out, env)
}

func (f *fetcher) includeNode(file string, body yamlutil.Node) (yamlutil.Node, bool) {
	entries, ok := yamlutil.Mapping(file, body)
	if !ok {
		return nil, false
	}
	for _, e := range entries {
		if e.Key == "include" {
			return e.Value, true
		}
	}

	return nil, false
}

func (f *fetcher) directiveOf(file string, item yamlutil.Node, env ConfigVariables) (Directive, bool) {
	pos := position(yamlutil.NodePos(file, item))

	if text, isScalar := yamlutil.Scalar(item); isScalar {
		return Directive{Form: FormLocal, Target: text, Pos: pos, short: true}, true
	}

	entries, isMapping := yamlutil.Mapping(file, item)
	if !isMapping {
		f.diags.Add(errs.New("inc.form", pos, "include: entry is neither a path nor a mapping"))

		return Directive{}, false
	}
	if !f.admitted(file, entries, env) {
		return Directive{}, false
	}

	found, reported := f.formsOf(file, entries, env)
	switch len(found) {
	case 0:
		return Directive{Pos: pos, entries: entries}, !reported
	case 1:
		d := found[0]
		d.Inputs, d.InputsPos = f.inputsOf(file, entries)
		d.entries = entries

		return d, true
	default:
		f.diags.Addf("inc.form", pos, "include: entry names %s and %s; one entry is one include", found[0].Form, found[1].Form)

		return Directive{}, false
	}
}

func (f *fetcher) inputsOf(file string, entries []yamlutil.Entry) (yamlutil.Node, errs.Position) {
	for _, e := range entries {
		if e.Key != "inputs" {
			continue
		}
		at := position(e.Pos)
		if isNull(e.Value) {
			return nil, at
		}
		if _, isMapping := yamlutil.Mapping(file, e.Value); !isMapping {
			f.diags.Add(errs.New("inc.inputs", at, "include: inputs is not a mapping of input names"))

			return nil, at
		}

		return e.Value, at
	}

	return nil, errs.Position{}
}

func (f *fetcher) formsOf(file string, entries []yamlutil.Entry, env ConfigVariables) (found []Directive, reported bool) {
	for _, e := range entries {
		form := Form(e.Key)
		if !slices.Contains(forms(), form) {
			continue
		}
		at := position(e.Pos)
		target, isScalar := yamlutil.Scalar(e.Value)
		switch {
		case !isScalar && (form == FormLocal || form == FormRemote || form == FormTemplate):
			found = append(found, f.notString(file, form, e.Value, at, env))
		case !isScalar:
			f.diags.Addf("inc.form", at, "include: %s takes a single value", form)
			reported = true
		case form == FormLocal && !isString(e.Value) && !isNull(e.Value):
			found = append(found, f.localNotString(e.Value, target, at, env))
		default:
			found = append(found, Directive{Form: form, Target: target, Pos: at})
		}
	}

	return found, reported
}

// File::Local looks a sequence up as a path, Remote and Template refuse it as a location that is not a string
func (f *fetcher) notString(file string, form Form, value yamlutil.Node, at errs.Position, env ConfigVariables) Directive {
	text := inspectNode(file, value)
	shown := env.get().Mask(text)
	e := notStringRefusal(errs.New(formCode(form), at, "include: "+string(form)+" "+shown+" is not a string"),
		"Included file `"+text+"` needs to be a string", env)
	if form == FormLocal {
		e = notStringRefusal(errs.New(formCode(form), at, "include: local "+shown+" is not a path"),
			"Included file `"+text+"` does not have YAML extension!", env)
	}

	return Directive{Form: form, Target: text, Pos: at, refusal: &e}
}

// Context#mask_variables_from calls gsub! on the location: with a masked variable declared, one that is not a string ends in HTTP 500
func notStringRefusal(e errs.Error, text string, env ConfigVariables) errs.Error {
	if env.get().HasSecrets() {
		e.Msg += "; with a masked variable declared GitLab answers it with HTTP 500"

		return e
	}

	return e.WithHint(refusal(text))
}

// false is blank, as a missing value; the server answers HTTP 500 to a number or true, so no text of it is repeated
func (f *fetcher) localNotString(value yamlutil.Node, target string, at errs.Position, env ConfigVariables) Directive {
	if v, _ := yamlutil.Value(value); v == false {
		return Directive{Form: FormLocal, Pos: at}
	}
	e := errs.New("inc.local", at, "include: local "+env.get().Mask(target)+" is not a string; GitLab answers it with HTTP 500")

	return Directive{Form: FormLocal, Target: target, Pos: at, refusal: &e}
}

func (f *fetcher) expandVariables(ds []Directive, env ConfigVariables) []Directive {
	out := ds[:0]
	for _, d := range ds {
		if d.Form == "" {
			f.noSubkey(d, env)

			return nil
		}
		if d.refusal != nil {
			out = append(out, d)

			continue
		}
		if d.short && validRemoteAddress(f.probe(d.Target, env)) {
			d.Form = FormRemote
		}
		if d.Form == FormLocal && isPattern(d.Target) {
			d.glob = true
			out = append(out, d)

			continue
		}
		d.raw = d.Target
		// The Normalizer expands a string include, the variables expander once more
		if d.short {
			d.Target, d.secret = f.expandValue(d.Target, d.Pos, env)
		}
		target, secret := f.expandValue(d.Target, d.Pos, env)
		d.Target, d.secret = target, cmp.Or(d.secret, secret)
		if d.unmatched() {
			f.noSubkey(d, env)

			return nil
		}
		out = append(out, d)
	}

	return out
}

// Matcher of v18.11.9-ee: a location blank by fast_blank, for local after its leading slashes, matches no file class
func (d Directive) unmatched() bool {
	if d.Form == FormLocal {
		return yamlutil.RubyBlank(strings.TrimLeft(d.Target, "/"))
	}

	return yamlutil.RubyBlank(d.Target)
}

// Normalizer of v18.11.9-ee expands a string include before it tells a URL from a local path; diagnostics wait for the real expansion
func (f *fetcher) probe(text string, env ConfigVariables) string {
	if len(vars.Refs(text, vars.SideInclude)) == 0 {
		return text
	}
	out, _, _ := vars.Expand(text, vars.SideInclude, f.lookup(env), vars.Options{})

	return out
}

func (f *fetcher) noSubkey(d Directive, env ConfigVariables) {
	f.halted, f.refused = true, true
	f.diags.Addf("inc.form", d.Pos, "`%s` does not have a valid subkey for include. Valid subkeys are: `local`, `project`, `remote`, `template`, `artifact`, `component`", f.locationJSON(d, env))
}

func (f *fetcher) locationJSON(d Directive, env ConfigVariables) string {
	c := env.get()
	expand := func(text string) string {
		if len(vars.Refs(text, vars.SideInclude)) == 0 {
			return c.Mask(text)
		}
		out, _, _ := vars.Expand(text, vars.SideInclude, f.lookup(env), vars.Options{})

		return c.Mask(out)
	}
	if d.entries == nil {
		return c.Mask("{" + jsonText(string(d.Form)) + ":" + jsonText(c.Mask(d.Target)) + "}")
	}

	var b strings.Builder
	b.WriteByte('{')
	for i, e := range d.entries {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(jsonText(c.Mask(e.Key)))
		b.WriteByte(':')
		switch {
		case isString(e.Value):
			text, _ := yamlutil.Scalar(e.Value)
			b.WriteString(jsonText(expand(text)))
		default:
			items, isSeq := yamlutil.Sequence(e.Value)
			if !isSeq {
				b.WriteString(nodeJSON(e.Value, c.Mask))

				continue
			}
			b.WriteByte('[')
			for j, item := range items {
				if j > 0 {
					b.WriteByte(',')
				}
				if isString(item) {
					text, _ := yamlutil.Scalar(item)
					b.WriteString(jsonText(expand(text)))

					continue
				}
				b.WriteString(nodeJSON(item, c.Mask))
			}
			b.WriteByte(']')
		}
	}
	b.WriteByte('}')

	return c.Mask(b.String())
}

func isString(n yamlutil.Node) bool {
	v, ok := yamlutil.Value(n)
	if !ok {
		return false
	}
	_, is := v.(string)

	return is
}

func nodeJSON(n yamlutil.Node, mask func(string) string) string {
	if entries, ok := yamlutil.Mapping("", n); ok {
		var b strings.Builder
		b.WriteByte('{')
		for i, e := range entries {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(jsonText(mask(e.Key)) + ":" + nodeJSON(e.Value, mask))
		}
		b.WriteByte('}')

		return b.String()
	}
	if items, ok := yamlutil.Sequence(n); ok {
		parts := make([]string, 0, len(items))
		for _, item := range items {
			parts = append(parts, nodeJSON(item, mask))
		}

		return "[" + strings.Join(parts, ",") + "]"
	}
	v, _ := yamlutil.Value(n)
	if text, isText := v.(string); isText {
		return jsonText(mask(text))
	}

	return mask(jsonText(v))
}

func jsonText(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return strconv.Quote(fmt.Sprint(v))
	}

	return strings.TrimSuffix(b.String(), "\n")
}

func (f *fetcher) expandValue(text string, pos errs.Position, env ConfigVariables) (expanded, secret string) {
	refs := vars.Refs(text, vars.SideInclude)
	if len(refs) == 0 {
		return text, ""
	}
	out, _, diags := vars.Expand(text, vars.SideInclude, f.lookup(env), vars.Options{Strict: f.strict, Pos: pos})
	f.diags.Append(diags)

	return out, withheldRef(refs, env.get())
}

func (f *fetcher) ruleChanges() *rules.Changes {
	if f.changes == nil && f.variables.Changes != nil {
		f.changes = f.variables.Changes()
	}
	if f.changes == nil {
		f.changes = rules.NewChanges(rules.Base{})
	}

	return f.changes
}

func (f *fetcher) ruleExists() *rules.Exists {
	if !f.existsSet && f.variables.Exists != nil {
		f.exists = f.variables.Exists()
	}
	f.existsSet = true

	return f.exists
}

func nestedVariables(form Form, env ConfigVariables) ConfigVariables {
	switch form {
	case FormRemote, FormTemplate:
		return nil
	default:
		return env
	}
}

func position(p yamlutil.Pos) errs.Position {
	return errs.At(p.File, p.Line, p.Col)
}
