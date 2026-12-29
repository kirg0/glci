package resolve

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/gitlabver"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/provenance"
	"github.com/kirg0/glci/internal/schema"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	checkSchema             = "cfg.schema"
	checkAccepted           = "cfg.accepted"
	checkDeprecated         = "cfg.deprecated"
	checkDuplicatePipelines = "cfg.duplicatepipelines"
	checkJobs               = "cfg.jobs"
	checkJobname            = "cfg.jobname"
	checkScript             = "cfg.script"
	checkDependencies       = "cfg.dependencies"
	checkDelayed            = "cfg.delayed"
	checkCachekey           = "cfg.cachekey"
	checkVarname            = "cfg.varname"
)

const (
	textUnknownKeys     = "config contains unknown keys: "
	textInvalidDataKeys = "config uses invalid data keys: "
	textBlank           = "config can't be blank"
	textNotAJob         = "config should implement the script:, run:, or trigger: keyword"
	textTogether        = "config these keys cannot be used together: "
	textBridgeNeeds     = "config should contain either a trigger or a needs:pipeline"
	textNoVisibleJob    = "config should contain at least one visible job"
	textNotInOptions    = "config value must be present in options"
	textHash            = "config should be a hash"
	textBoolOrStrings   = "should be a bool or array of strings"
	textCommands        = "config should be a string or a nested array of strings up to %d levels deep"
	textCommandsOneDeep = "config should be a string or an array containing strings and arrays of strings"
	textScriptBlank     = "can't be blank"
	textOneOf           = "should be one of: "
	textShouldBe        = "should be "
	textString          = "should be a string"
	textStringsOrString = "should be an array of strings or a string"
	textNestedStrings   = "should be an array of strings or a nested array of strings up to %d levels deep"
	textNotInList       = "is not included in the list"
	textUnknownValues   = "contains unknown values: "
	textUnknownValue    = "unknown value: "
	textRulesShape      = "should be an array containing hashes and arrays of hashes"
	textTooLong         = "is too long (maximum is %d characters)"
	textTooMany         = "config is too long (maximum is %d)"
	textTagsLimit       = "config must be less than the limit of %d tags"
	textWorkflowName    = "workflow:name must be a string"
	textArrayOfHashes   = "should be an array of hashes"
)

const hintWorkflowName = `GitLab answers any other value with an internal error ("Undefined error") and creates no pipeline; quote the value`

const (
	workflowNamePath      = schema.SectionTop + "." + workflowKey + "." + nameKey
	workflowRulesPath     = schema.SectionTop + "." + workflowKey + "." + rulesKey
	triggerIncludePath    = schema.SectionJob + "." + triggerKey + ".include"
	triggerIncludeMaximum = 3
	triggerRulesPath      = triggerIncludePath + "." + rulesKey
	triggerStrategyPath   = schema.SectionJob + "." + triggerKey + ".strategy"
	strategyMirror        = "mirror"
	tagsKey               = "tags"
	jobTagsPath           = schema.SectionJob + "." + tagsKey
	defaultTagsPath       = schema.SectionTop + "." + defaultKey + "." + tagsKey
)

// The rules of a trigger:include are Entry::Include::Rules, refused as cfg.rules like those of include:
func structureCheck(path string) string {
	if path == triggerRulesPath || strings.HasPrefix(path, triggerRulesPath+".") {
		return checkRules
	}

	return checkSchema
}

const nestedStringsLevels = 10

const hintHeader = "a spec: header must be a separate YAML document, followed by ---"

const hintBridgeKeys = "this job is a bridge (trigger: or needs:, no script: or run:), and a bridge does not take "

type TypedPhaseOptions struct {
	AllowUnknownKeys bool
	AsTemplate       bool
}

type typedPhase struct {
	opts TypedPhaseOptions
}

func NewTypedPhase(opts TypedPhaseOptions) Phase { return typedPhase{opts: opts} }

func (typedPhase) ID() PhaseID { return PhaseTyped }

func (p typedPhase) Run(_ context.Context, st *State) errs.List {
	pipe := &model.Pipeline{Jobs: make(map[string]*model.Job)}
	st.Typed = pipe

	body := st.Body()
	if body == nil {
		var diags errs.List
		if !p.opts.AsTemplate {
			diags.Add(noVisibleJob(st.File, body))
		}

		return diags
	}

	entries, ok := st.Files.Mapping(st.File, body)
	if !ok {
		var diags errs.List
		diags.Add(notAMapping(st.File, body))

		return diags
	}

	target := st.Target
	if target.Version.IsZero() {
		target, _ = gitlabver.Resolve(gitlabver.Sources{})
	}

	entryTree := newEntryTree()
	t := &typer{
		file:         st.File,
		files:        st.Files,
		dict:         schema.New(),
		target:       target,
		allowUnknown: p.opts.AllowUnknownKeys,
		asTemplate:   p.opts.AsTemplate,
		origins:      st.Prov,
		entries:      entryTree,
		jobsEntry:    entryTree.add(rootEntry, entryJobs),
		jobEntries:   make(map[string]int),
	}
	for _, entry := range entries {
		if t.root(pipe, entry) {
			continue
		}
		t.job(pipe, entry, p.opts.AsTemplate)
	}
	if !t.visible && !p.opts.AsTemplate {
		t.diags.addTo(t.jobsEntry, noVisibleJob(st.File, body))
	}
	leaveEntries := t.within(entryTree.add(rootEntry, entryProcessor))
	t.stages(pipe)
	if !p.opts.AsTemplate {
		t.processor(pipe)
	}
	leaveEntries()
	st.Warnings.Append(t.warns)
	if !p.opts.AsTemplate && st.Diag.IsEmpty() && (pipe.Workflow == nil || !pipe.Workflow.HasRules) {
		st.Warnings.Append(t.duplicatePipelines())
	}

	diags, held := t.diags.settle(t.entries)
	st.Withheld, st.WithheldByRefusal = held.first, held.refused

	return diags
}

type typer struct {
	file         string
	files        *yamlutil.Files
	dict         *schema.Dict
	target       gitlabver.Target
	allowUnknown bool
	asTemplate   bool
	origins      *provenance.Builder
	inJob        string
	bridge       bool
	foreign      string
	visible      bool
	jobFields    map[string]jobFieldTyper
	stagesList   *yamlutil.Entry
	stageAt      map[string]errs.Position
	entries      *entryTree
	jobsEntry    int
	jobEntries   map[string]int
	diags        ledger
	warns        errs.List
	loneWhens    []loneWhen
}

func (t *typer) root(pipe *model.Pipeline, entry yamlutil.Entry) bool {
	k, reserved := t.dict.RootKey(entry.Key)
	if !reserved {
		return false
	}
	if t.target.State(gateOf(k)) == gitlabver.KeyRemoved {
		return false
	}
	if jobShapedRootKey(t.file, entry) {
		return false
	}

	if !t.key(entry, k, "", false) {
		return true
	}

	switch entry.Key {
	case stagesKey:
		pipe.Stages = stageNames(entry.Value)
		t.stagesList = &entry
	case variablesKey:
		pipe.Variables = t.variablesAt(entry.Value, yamlutil.Path{yamlutil.Key(variablesKey)})
	case workflowKey:
		pipe.Workflow = t.workflow(entry)
	case defaultKey:
		if fields, isMapping := t.files.Mapping(t.file, entry.Value); isMapping {
			defer t.within(t.entries.child(t.entries.child(rootEntry, defaultKey), cacheKey))()
			t.cacheKeys(fields, defaultKey)
		}
	case cacheKey:
		defer t.within(t.entries.child(rootEntry, cacheKey))()
		t.cache(entry, "")
	}

	return true
}

// Only the eight keys Root#filter_jobs! reserves are never jobs: ADR-0197
func jobCandidateRootKeys() []string {
	return []string{defaultKey, workflowKey}
}

func jobShapedRootKey(file string, entry yamlutil.Entry) bool {
	if !slices.Contains(jobCandidateRootKeys(), entry.Key) {
		return false
	}
	fields, isMapping := yamlutil.Mapping(file, entry.Value)

	return isMapping && typedVisible(fields)
}

func (t *typer) job(pipe *model.Pipeline, entry yamlutil.Entry, asTemplate bool) {
	name := entry.Key
	if _, seen := pipe.Jobs[name]; seen {
		return
	}

	node := t.entries.add(t.jobsEntry, entryJob)
	t.jobEntries[name] = node
	defer t.within(node)()

	if strings.HasPrefix(name, ".") {
		t.hidden(pipe, entry, asTemplate)

		return
	}

	fields, isMapping := t.files.Mapping(t.file, entry.Value)
	if isMapping && typedVisible(fields) {
		t.visible = true
	}
	bridge := isMapping && bridgeOf(fields)
	if !bridge && (!isMapping || !runnable(fields)) {
		d := errs.New(checkScript, position(entry.Pos), serverText("jobs "+name, textNotAJob))
		switch hint := t.suggest(schema.SectionTop, name); {
		case schema.IsHeaderKey(name):
			d = d.WithHint(hintHeader)
		case hint != "":
			d = d.WithHint(hint)
		}
		t.diags.addTo(t.jobsEntry, d)

		return
	}

	loc := t.jobName(entry, bridge)
	owned := t.exclusive(fields, loc, entry.Pos)
	if bridge {
		owned = t.bridgeFields(fields)
	}
	t.inJob = name
	t.bridge = bridge
	t.mapping(fields, schema.SectionJob, loc, textUnknownKeys, false)
	t.inJob = ""
	t.bridge = false
	t.exclusiveAfter(fields, name, loc, entry.Pos)
	t.legacyPolicy(fields, loc)
	t.delayed(fields, loc)
	if !bridge {
		t.publishOutsidePages(name, fields, loc)
	}
	if !bridge && !t.handedToJob(name, cacheKey) {
		leave := t.within(t.entries.child(node, cacheKey))
		t.cacheKeys(fields, loc)
		leave()
	}

	job := &model.Job{Name: name, Pos: modelPos(entry.Pos)}
	t.typeJob(job, owned)
	leave := t.within(t.entries.child(node, parallelKey))
	at := keyPos(fields, parallelKey, entry.Pos)
	t.parallelBounds(fields, loc, at)
	t.parallelMatrix(fields, loc, at)
	if bridge {
		t.bridgeParallel(fields, loc, at)
	}
	leave()
	t.recordStage(name, fields)
	t.recordLoneWhen(name, node, fields)
	if _, trigger := writes(fields, triggerKey); bridge && !trigger && !t.upstreamNeed(fields) {
		t.diags.addTo(t.entries.add(node, entryBeside),
			errs.New(checkScript, position(entry.Pos), serverText(loc, textBridgeNeeds)))

		return
	}
	pipe.Jobs[name] = job
	pipe.Order = append(pipe.Order, name)
}

func (t *typer) hidden(pipe *model.Pipeline, entry yamlutil.Entry, asTemplate bool) {
	if blank(entry.Value) {
		t.diags.Add(errs.New(checkSchema, position(entry.Pos), serverText(locate("jobs", entry.Key), textBlank)))
	}
	if !asTemplate {
		return
	}

	pipe.Jobs[entry.Key] = &model.Job{Name: entry.Key, Pos: modelPos(entry.Pos)}
	pipe.Order = append(pipe.Order, entry.Key)
}

func noVisibleJob(file string, body yamlutil.Node) errs.Error {
	return errs.New(checkJobs, position(yamlutil.NodePos(file, body)), serverText("jobs", textNoVisibleJob))
}

func (t *typer) mapping(entries []yamlutil.Entry, parent, loc, text string, accepted bool) {
	var unknown []yamlutil.Entry
	var hints []string
	var refused []string
	bridge := t.bridge && parent == schema.SectionJob

	for _, entry := range entries {
		k, known := t.lookup(parent, entry.Key)
		switch {
		case t.foreign != "" && parent == schema.SectionJob && entry.Key == t.foreign:
			unknown = append(unknown, entry)
		case !known:
			unknown = append(unknown, entry)
			if hint := t.suggest(parent, entry.Key); hint != "" {
				hints = append(hints, hint)
			}
		case t.target.State(gateOf(k)) == gitlabver.KeyRemoved:
			unknown = append(unknown, entry)
			hints = append(hints, t.target.CheckKey(gateOf(k)).Error())
		case bridge && !k.Bridge && !t.handedToJob(t.inJob, entry.Key):
			unknown = append(unknown, entry)
			refused = append(refused, entry.Key)
		default:
			t.key(entry, k, loc, accepted)
		}
	}

	if len(refused) > 0 {
		hints = append([]string{hintBridgeKeys + strings.Join(refused, ", ")}, hints...)
	}
	t.unknown(unknown, parent, loc, text, hints)
}

func (t *typer) bridgeFields(fields []yamlutil.Entry) []yamlutil.Entry {
	out := make([]yamlutil.Entry, 0, len(fields))
	for _, field := range fields {
		if k, known := t.lookup(schema.SectionJob, field.Key); known && k.Bridge {
			out = append(out, field)
		}
	}

	return out
}

func (t *typer) key(entry yamlutil.Entry, k *schema.Key, loc string, underAccepted bool) bool {
	here := locate(loc, entry.Key)
	gate := gateOf(k)

	switch t.target.State(gate) {
	case gitlabver.KeyTooNew:
		defer t.labelled(ownUnknownKeys)()
		t.diags.Add(errs.New(structureCheck(k.Path), position(entry.Pos), t.target.CheckKey(gate).Error()))

		return false
	case gitlabver.KeyDeprecated:
		t.warns.Add(errs.New(checkDeprecated, position(entry.Pos), t.target.CheckKey(gate).Error()))
	case gitlabver.KeyAvailable, gitlabver.KeyRemoved:
	}

	defer t.within(t.entries.child(t.diags.at, entry.Key))()
	defer t.labelled(entry.Key)()

	accepted := underAccepted
	if k.State == schema.StateAccepted && !underAccepted {
		t.warns.Add(errs.Newf(checkAccepted, position(entry.Pos),
			"%s is accepted, but glci does not do what GitLab does for it", here))
		accepted = true
	}

	if t.handedOut(k) {
		return true
	}

	if boolOrStrings(k) {
		return t.boolOrStrings(entry, here)
	}
	if commands(k) {
		return t.commands(entry, k, loc, here)
	}
	if policyKey(k) {
		return t.policy(entry, k, loc, here, accepted)
	}
	if jobRulesKey(k) && !t.jobRulesShape(entry, loc) {
		return false
	}
	if k.Path == triggerRulesPath && !t.hashRules(entry, loc) {
		return false
	}
	if rulesEntry(k) && !t.rulesFilled(entry, k, loc) {
		return false
	}
	if imageEntry(k) && !t.image(entry, here) {
		return false
	}
	if existsEntry(k) && !t.exists(entry, k, here) {
		return false
	}
	if ruleNeedsEntry(k) && !t.ruleNeeds(entry, here) {
		return false
	}
	if jobNeedsEntry(k) && !t.jobNeeds(entry, here) {
		return false
	}
	if environmentEntry(k) && !t.environment(entry, here) {
		return false
	}
	if environmentName(k) || ruleChangesPaths(k) {
		return true
	}
	if ruleChanges(k) && !t.changes(entry, k, here) {
		return false
	}
	if matrixEntry(k) && !t.matrixForm(entry, here) {
		return false
	}
	if needMatrixEntry(k) {
		t.matrixVariables(entry, here)
	}
	if retryEntry(k) {
		return t.retry(entry, k, accepted)
	}
	if retryMaxEntry(k) {
		return t.retryMax(entry)
	}
	if jobAllowFailureEntry(k) && !t.jobAllowFailure(entry, loc) {
		return false
	}

	form, shaped := formOf(t.file, entry.Value)
	if !shaped {
		// Null passes: the server answers it per key, and a guess would refuse valid configurations
		return true
	}
	if form == schema.FormSeq && k.Path == schema.SectionJob+"."+parallelKey {
		return false
	}
	if k.ValueType != 0 {
		if !t.valueType(entry, k, loc, here) {
			if k.ValueText == schema.ValueRetry && form == schema.FormSeq ||
				k.ValueText == schema.ValueShouldBe && form == schema.FormScalar {
				t.values(entry, k, loc, here)
			}
			t.tagsLimit(entry, k, here)

			return false
		}
	} else if !k.Accepts(form) {
		t.diags.Add(errs.New(structureCheck(k.Path), position(entry.Pos), serverText(here, formText(k.Forms))))

		return false
	}
	if !t.length(entry, k, loc, here) || !t.triggerIncludes(entry, k, here) || !t.tagsLimit(entry, k, here) {
		return false
	}

	if ruleClause(k) && leaf(k) == ifKey {
		t.expression(entry, loc)
	}
	if pathsClause(k) {
		t.paths(entry, k, loc)
	}
	t.values(entry, k, loc, here)
	t.durationKey(entry, k, loc, here)
	t.below(entry.Value, k, here, accepted)

	return true
}

func (t *typer) below(value yamlutil.Node, k *schema.Key, here string, accepted bool) {
	if len(k.Children) == 0 {
		t.variableNames(value, k, here)

		return
	}

	if k.Freeform {
		names, isMapping := t.files.Mapping(t.file, value)
		if !isMapping {
			return
		}
		isVariable := leaf(k) == variablesKey
		text := textUnknownKeys
		if isVariable {
			text = textInvalidDataKeys
		}
		for _, name := range names {
			if isVariable {
				t.variableName(name, k, here)
				t.variableValue(name, k)
			}
			fields, isMapping := t.files.Mapping(t.file, name.Value)
			if !isMapping {
				continue
			}
			nameLoc := locate(here, name.Key)
			if isVariable {
				nameLoc = locate(here, variableKeyName(name, complexVariable))
			}
			t.mapping(fields, k.Path, nameLoc, text, accepted)
			if isVariable {
				t.options(fields, nameLoc, name.Pos)
			}
		}

		return
	}

	if fields, isMapping := t.files.Mapping(t.file, value); isMapping {
		if k.Path == triggerIncludePath {
			defer t.within(t.entries.item(t.diags.at, 0))()
			t.triggerArtifact(fields, here)
		}
		if ruleNeedsEntry(k) || jobNeedsEntry(k) {
			defer t.within(t.entries.item(t.diags.at, 0))()
			here = locate(here, needElement)
		}
		t.mapping(fields, k.Path, here, textUnknownKeys, accepted)

		return
	}

	itemLoc := here
	if k.Element != "" {
		itemLoc = locate(here, k.Element)
	}
	// No Element: not probed by the oracle, the sequence's location stands in

	items, _ := yamlutil.Sequence(value)
	for i, item := range items {
		fields, isMapping := t.files.Mapping(t.file, item)
		if isMapping {
			leave := t.within(t.entries.item(t.diags.at, i))
			if k.Path == triggerRulesPath && len(fields) == 0 {
				t.diags.Add(errs.New(checkRules, position(t.files.NodePos(t.file, item)), serverText(itemLoc, textBlank)))
			}
			if k.Path == triggerIncludePath {
				t.triggerArtifact(fields, itemLoc)
			}
			if k.Path == triggerRulesPath {
				fields = changesFirst(fields)
			}
			if t.delayedRules(k) {
				t.ruleDelayed(fields, itemLoc)
			}
			t.mapping(fields, k.Path, itemLoc, textUnknownKeys, accepted)
			leave()
		}
	}
}

func boolOrStrings(k *schema.Key) bool {
	return strings.HasPrefix(k.Path, schema.SectionJob+"."+inheritKey+".")
}

func (t *typer) boolOrStrings(entry yamlutil.Entry, here string) bool {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}

	sound := false
	switch v := v.(type) {
	case bool:
		sound = true
	case []any:
		sound = true
		for _, item := range v {
			if _, isString := item.(string); !isString {
				sound = false
			}
		}
	}
	if !sound {
		t.diags.Add(errs.New(checkSchema, position(entry.Pos), serverText(here, textBoolOrStrings)))
	}

	return sound
}

func commands(k *schema.Key) bool {
	switch k.Path {
	case schema.SectionJob + ".script",
		schema.SectionJob + ".before_script",
		schema.SectionJob + ".after_script",
		schema.SectionJob + ".hooks.pre_get_sources_script",
		schema.SectionTop + "." + defaultKey + ".before_script",
		schema.SectionTop + "." + defaultKey + ".after_script",
		schema.SectionTop + "." + defaultKey + ".hooks.pre_get_sources_script",
		schema.SectionTop + ".before_script",
		schema.SectionTop + ".after_script":
		return true
	}

	return false
}

func (t *typer) commands(entry yamlutil.Entry, k *schema.Key, loc, here string) bool {
	if t.handedOut(k) {
		return true
	}

	if t.scriptBlank(entry, k, loc) {
		return false
	}
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}
	limit := t.target.CommandsNestingLimit()
	if nestedStrings(v, limit) {
		return true
	}

	text := fmt.Sprintf(textCommands, limit)
	if limit <= gitlabver.CommandsNestedOnce {
		text = textCommandsOneDeep
	}
	t.diags.Add(errs.New(checkSchema, position(entry.Pos), serverText(here, text)))

	return false
}

func (t *typer) scriptBlank(entry yamlutil.Entry, k *schema.Key, loc string) bool {
	if k.Path != schema.SectionJob+"."+scriptKey || !railsBlank(entry.Value) {
		return false
	}

	t.diags.addTo(t.entries.parentOf(t.diags.at), errs.New(checkSchema, position(entry.Pos),
		entryText(loc, entry.Key, textScriptBlank)))

	return true
}

func jobRulesKey(k *schema.Key) bool {
	return k.Path == schema.SectionJob+"."+rulesKey
}

func rulesEntry(k *schema.Key) bool {
	return jobRulesKey(k) || k.Path == workflowRulesPath || k.Path == triggerRulesPath
}

func (t *typer) rulesFilled(entry yamlutil.Entry, k *schema.Key, loc string) bool {
	items, isSequence := yamlutil.Sequence(entry.Value)
	if !isSequence || len(items) > 0 {
		return true
	}
	t.diags.Add(errs.New(structureCheck(k.Path), position(entry.Pos), serverText(locate(loc, rulesKey), textBlank)))

	return false
}

// Entry::Include validates its rules attribute before the rules entry is composed
func (t *typer) hashRules(entry yamlutil.Entry, loc string) bool {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}
	items, hashes := v.([]any)
	for _, item := range items {
		if _, isHash := item.(map[string]any); !isHash {
			hashes = false
		}
	}
	if hashes {
		return true
	}
	t.diags.addTo(t.entries.parentOf(t.diags.at),
		errs.New(checkRules, position(entry.Pos), entryText(loc, rulesKey, textArrayOfHashes)))

	return false
}

// The validator's max_level is not measured and not enforced
func (t *typer) jobRulesShape(entry yamlutil.Entry, loc string) bool {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}
	if items, isArray := v.([]any); isArray && nestedHashes(items) {
		return true
	}

	t.diags.addTo(t.entries.parentOf(t.diags.at), errs.New(checkSchema, position(entry.Pos),
		entryText(loc, rulesKey, textRulesShape)))

	return false
}

func nestedHashes(items []any) bool {
	for _, item := range items {
		switch item := item.(type) {
		case map[string]any:
		case []any:
			if !nestedHashes(item) {
				return false
			}
		default:
			return false
		}
	}

	return true
}

func nestedStrings(v any, level int) bool {
	if _, isString := v.(string); isString {
		return true
	}
	if level <= 0 {
		return false
	}
	items, isArray := v.([]any)
	if !isArray {
		return false
	}
	for _, item := range items {
		if !nestedStrings(item, level-1) {
			return false
		}
	}

	return true
}

func (t *typer) handedOut(k *schema.Key) bool {
	rel, inJobSection := strings.CutPrefix(k.Path, schema.SectionJob+".")
	if t.inJob == "" || t.origins == nil || !inJobSection {
		return false
	}

	path := yamlutil.Path{yamlutil.Key(t.inJob)}
	for name := range strings.SplitSeq(rel, ".") {
		path = append(path, yamlutil.Key(name))
	}

	for len(path) > 1 {
		if o, found := t.origins.Lookup(path.String()); found {
			return o.Kind == model.OriginDefault || o.Kind == model.OriginGlobal
		}
		path = path[:len(path)-1]
	}

	return false
}

func (t *typer) values(entry yamlutil.Entry, k *schema.Key, loc, here string) {
	if len(k.Values) == 0 || t.handedOut(k) {
		return
	}

	switch k.ValueText {
	case schema.ValueOneOf:
		t.valueOneOf(entry, k, loc)
	case schema.ValuePullPolicy:
		t.valueList(entry, k, here+" config")
	case schema.ValueRetry:
		t.valueList(entry, k, parentLeaf(k)+" "+entry.Key)
	case schema.ValueUnknownValue:
		t.valueUnknown(entry, k, loc)
	case schema.ValueShouldBe:
		t.valueShouldBe(entry, k, loc)
	}
}

func (t *typer) valueOneOf(entry yamlutil.Entry, k *schema.Key, loc string) {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return
	}

	if _, isString := v.(string); !isString {
		t.diags.Add(errs.New(checkSchema, position(entry.Pos), entryText(loc, entry.Key, textString)))
	}

	values := k.Values
	if t.bridge && len(k.BridgeValues) > 0 {
		values = k.BridgeValues
	}
	text, _ := scalarText(entry.Value)
	if slices.Contains(values, text) {
		return
	}

	t.diags.Add(errs.New(checkSchema, position(entry.Pos),
		entryText(loc, entry.Key, textOneOf+strings.Join(values, ", "))))
}

func (t *typer) valueList(entry yamlutil.Entry, k *schema.Key, subject string) {
	items, isSeq := yamlutil.Sequence(entry.Value)
	if !isSeq {
		v, ok := yamlutil.Value(entry.Value)
		if !ok || v == nil {
			return
		}
		if text, _ := scalarText(entry.Value); k.AllowsValue(text) {
			return
		}

		t.diags.Add(errs.New(checkSchema, position(entry.Pos), serverText(subject, textNotInList)))

		return
	}

	var unknown []string
	for _, item := range items {
		text, isScalar := scalarText(item)
		if !isScalar {
			// A non-scalar item draws a sentence of its own, not yet taken from the oracle
			continue
		}
		if !k.AllowsValue(text) {
			unknown = append(unknown, text)
		}
	}
	if len(unknown) == 0 {
		return
	}

	t.diags.Add(errs.New(checkSchema, position(entry.Pos),
		serverText(subject, textUnknownValues+strings.Join(unknown, ", "))))
}

func (t *typer) valueType(entry yamlutil.Entry, k *schema.Key, loc, here string) bool {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}

	text, sound := judgeType(k.ValueType, v)
	if sound {
		return true
	}

	msg := serverText(here, "config "+text)
	if k.Attribute {
		msg = serverText(loc, strings.ReplaceAll(entry.Key, "_", " ")+" "+text)
	}
	t.diags.Add(errs.New(structureCheck(k.Path), position(entry.Pos), msg))

	return false
}

func judgeType(vt schema.ValueType, v any) (string, bool) {
	_, isString := v.(string)
	switch vt {
	case schema.TypeString:
		return textString, isString
	case schema.TypeArrayOfStrings:
		return textArrayOfStrings, stringItems(v)
	case schema.TypeNestedArrayOfStrings:
		_, isArray := v.([]any)
		return fmt.Sprintf(textNestedStrings, nestedStringsLevels), isArray && nestedStrings(v, nestedStringsLevels)
	case schema.TypeArrayOfStringsOrString:
		return textStringsOrString, isString || stringItems(v)
	case schema.TypeArrayOfIntegersOrInteger:
		_, isInteger := integerValue(v)
		return textIntegers, isInteger || integerItems(v)
	}

	return "", true
}

func stringItems(v any) bool {
	items, isArray := v.([]any)
	if !isArray {
		return false
	}
	for _, item := range items {
		if _, isString := item.(string); !isString {
			return false
		}
	}

	return true
}

func (t *typer) length(entry yamlutil.Entry, k *schema.Key, loc, here string) bool {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return true
	}
	text, isString := v.(string)
	if !isString && k.Path == workflowNamePath {
		t.diags.Add(errs.New(checkSchema, position(entry.Pos), textWorkflowName).WithHint(hintWorkflowName))

		return false
	}
	if k.MaxLength == 0 || !isString || utf8.RuneCountInString(text) <= k.MaxLength {
		return true
	}

	msg := serverText(here, "config "+fmt.Sprintf(textTooLong, k.MaxLength))
	if k.Attribute {
		msg = serverText(loc, strings.ReplaceAll(entry.Key, "_", " ")+" "+fmt.Sprintf(textTooLong, k.MaxLength))
	}
	t.diags.Add(errs.New(structureCheck(k.Path), position(entry.Pos), msg))

	return false
}

func (t *typer) triggerIncludes(entry yamlutil.Entry, k *schema.Key, here string) bool {
	if k.Path != triggerIncludePath {
		return true
	}
	items, isSequence := yamlutil.Sequence(entry.Value)
	if !isSequence || len(items) <= triggerIncludeMaximum {
		return true
	}

	t.diags.Add(errs.New(checkSchema, position(entry.Pos),
		serverText(here, fmt.Sprintf(textTooMany, triggerIncludeMaximum))))

	return false
}

func (t *typer) tagsLimit(entry yamlutil.Entry, k *schema.Key, here string) bool {
	if k.Path != jobTagsPath && k.Path != defaultTagsPath {
		return true
	}
	items, isSequence := yamlutil.Sequence(entry.Value)
	limit, limited := t.target.TagsLimit()
	if !isSequence || !limited || distinctTags(items) < limit {
		return true
	}

	t.diags.Add(errs.New(checkSchema, position(entry.Pos), serverText(here, fmt.Sprintf(textTagsLimit, limit))))

	return false
}

// Gitlab::Ci::Tags::Parser joins the list, splits it at the commas outside quotes and keeps each tag once
func distinctTags(items []yamlutil.Node) int {
	names := make([]string, 0, len(items))
	for _, item := range items {
		text, _ := scalarText(item)
		names = append(names, text)
	}
	rest := strings.Join(names, ", ")
	closing := map[byte]*regexp.Regexp{
		'"':  regexp.MustCompile(`"\s*(?:,|$)`),
		'\'': regexp.MustCompile(`'\s*(?:,|$)`),
	}

	seen := make(map[string]bool, len(items))
	for rest != "" {
		var tag string
		rest = strings.TrimLeft(rest, rubyWhitespace)
		if rest == "" {
			break
		}
		quote := rest[0]
		if end := closing[quote]; end != nil {
			if at := end.FindStringIndex(rest[1:]); at != nil {
				tag, rest = rest[1:1+at[0]], rest[1+at[1]:]
			} else {
				// A quote without its end from here on has none further on either: the scan stays linear
				delete(closing, quote)

				continue
			}
		} else {
			tag, rest, _ = strings.Cut(rest, ",")
		}
		if tag = strings.Trim(tag, rubyWhitespace); tag != "" {
			seen[tag] = true
		}
	}

	return len(seen)
}

func (t *typer) valueShouldBe(entry yamlutil.Entry, k *schema.Key, loc string) {
	text, isScalar := scalarText(entry.Value)
	if !isScalar {
		return
	}
	values := k.Values
	if k.Path == triggerStrategyPath {
		if gate := t.target.Require(gitlabver.FeatTriggerStrategyMirror); gate != nil {
			if text == strategyMirror {
				t.diags.Add(errs.New(checkSchema, position(entry.Pos), gate.Error()))

				return
			}
			values = slices.DeleteFunc(slices.Clone(values), func(v string) bool { return v == strategyMirror })
		}
	}
	if slices.Contains(values, text) {
		return
	}
	t.diags.Add(errs.New(checkSchema, position(entry.Pos), entryText(loc, entry.Key, textShouldBe+orList(values))))
}

func orList(values []string) string {
	if len(values) <= 2 {
		return strings.Join(values, " or ")
	}
	last := len(values) - 1

	return strings.Join(values[:last], ", ") + ", or " + values[last]
}

func (t *typer) valueUnknown(entry yamlutil.Entry, k *schema.Key, loc string) {
	v, ok := yamlutil.Value(entry.Value)
	if !ok || v == nil {
		return
	}

	text, _ := scalarText(entry.Value)
	if k.AllowsValue(text) {
		return
	}

	t.diags.Add(errs.New(valuesCheck(k), position(entry.Pos),
		entryText(loc, entry.Key, textUnknownValue+text)))
}

func (t *typer) options(fields []yamlutil.Entry, loc string, pos yamlutil.Pos) {
	var value string
	var hasValue bool
	var options []yamlutil.Node
	var hasOptions bool

	for _, field := range fields {
		switch field.Key {
		case "value":
			value, hasValue = scalarText(field.Value)
		case "options":
			options, hasOptions = yamlutil.Sequence(field.Value)
		}
	}
	if !hasValue || !hasOptions {
		return
	}

	for _, option := range options {
		if text, ok := scalarText(option); ok && text == value {
			return
		}
	}

	t.diags.Add(errs.New(checkSchema, position(pos), serverText(loc, textNotInOptions)))
}

func (t *typer) unknown(entries []yamlutil.Entry, parent, loc, text string, hints []string) {
	if len(entries) == 0 {
		return
	}

	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Key
	}

	d := errs.New(structureCheck(parent), position(entries[0].Pos), serverText(loc, text+strings.Join(names, ", ")))
	if len(hints) > 0 {
		d = d.WithHint(strings.Join(hints, "; "))
	}

	if t.allowUnknown {
		t.warns.Add(d)
		t.diags.lower()

		return
	}
	defer t.labelled(ownUnknownKeys)()
	t.diags.Add(d)
}

func (t *typer) lookup(parent, name string) (*schema.Key, bool) {
	if strings.Contains(name, ".") {
		return nil, false
	}

	return t.dict.Lookup(parent + "." + name)
}

func (t *typer) suggest(parent, name string) string {
	if strings.Contains(name, ".") {
		return ""
	}

	var names []string
	for _, k := range t.dict.Suggest(parent + "." + name) {
		if parent == schema.SectionTop {
			if _, root := t.dict.RootKey(leaf(k)); !root {
				continue
			}
		}
		if t.bridge && parent == schema.SectionJob && !k.Bridge {
			continue
		}
		names = append(names, leaf(k)+":")
	}
	if len(names) == 0 {
		return ""
	}

	return name + ": did you mean " + strings.Join(names, " or ") + "?"
}

func (t *typer) variablesOfJob(job string, n yamlutil.Node) model.Variables {
	return t.variablesAt(n, yamlutil.Path{yamlutil.Key(job), yamlutil.Key(variablesKey)})
}

func (t *typer) variables(n yamlutil.Node) model.Variables {
	return t.variablesAt(n, nil)
}

func (t *typer) variablesAt(n yamlutil.Node, at yamlutil.Path) model.Variables {
	entries, isMapping := t.files.Mapping(t.file, n)
	if !isMapping || len(entries) == 0 {
		return model.Variables{}
	}

	out := model.Variables{Values: make(map[string]model.Variable, len(entries))}
	for _, entry := range entries {
		if _, seen := out.Values[entry.Key]; seen {
			continue
		}

		v, ok := t.variable(entry)
		if !ok {
			continue
		}
		if at != nil {
			v.Pos.File = t.declaredIn(append(slices.Clone(at), yamlutil.Key(entry.Key)))
		}
		out.Values[entry.Key] = v
		out.Order = append(out.Order, entry.Key)
	}

	return out
}

func (t *typer) declaredIn(path yamlutil.Path) string {
	if t.origins == nil {
		return t.file
	}
	o, found := t.origins.Lookup(path.String())
	if !found || o.Position.File == "" {
		return t.file
	}

	return o.Position.File
}

func (t *typer) variable(entry yamlutil.Entry) (model.Variable, bool) {
	v := model.Variable{Pos: modelPos(entry.Pos)}

	if text, ok := scalarText(entry.Value); ok {
		v.Value = text

		return v, true
	}

	fields, isMapping := t.files.Mapping(t.file, entry.Value)
	if !isMapping {
		return v, false
	}

	for _, field := range fields {
		switch field.Key {
		case "value":
			v.Value, _ = scalarText(field.Value)
		case "description":
			v.Description, _ = scalarText(field.Value)
		case "expand":
			if b, ok := boolValue(field.Value); ok {
				v.Expand = &b
			}
		case "options":
			items, _ := yamlutil.Sequence(field.Value)
			for _, item := range items {
				if text, ok := scalarText(item); ok {
					v.Options = append(v.Options, text)
				}
			}
		}
	}

	return v, true
}

func stageNames(n yamlutil.Node) []string {
	if _, ok := yamlutil.Sequence(n); !ok {
		return nil
	}

	items := stageItems(n)
	out := make([]string, 0, len(items))
	for _, item := range items {
		name, ok := yamlutil.Scalar(item)
		if !ok {
			continue
		}
		out = append(out, name)
	}

	return out
}

func stageItems(n yamlutil.Node) []yamlutil.Node {
	items, _ := yamlutil.Sequence(n)
	out := make([]yamlutil.Node, 0, len(items))
	for _, item := range items {
		if _, nested := yamlutil.Sequence(item); nested {
			out = append(out, stageItems(item)...)

			continue
		}
		out = append(out, item)
	}

	return out
}

func serverText(loc, text string) string {
	return strings.ToLower(loc + " " + text)
}

func entryText(loc, key, text string) string {
	if loc == "" {
		return serverText(key, text)
	}

	return serverText(loc, key+" "+text)
}

// Only "should be a hash" is the server's: where the dictionary says scalar, the server says string, boolean or integer
func formText(f schema.Form) string {
	if f == schema.FormMap {
		return textHash
	}

	var shapes []string
	if f&schema.FormScalar != 0 {
		shapes = append(shapes, "a scalar")
	}
	if f&schema.FormSeq != 0 {
		shapes = append(shapes, "an array")
	}
	if f&schema.FormMap != 0 {
		shapes = append(shapes, "a hash")
	}

	return "config should be " + strings.Join(shapes, " or ")
}

func formOf(file string, n yamlutil.Node) (schema.Form, bool) {
	if _, ok := yamlutil.Mapping(file, n); ok {
		return schema.FormMap, true
	}
	if _, ok := yamlutil.Sequence(n); ok {
		return schema.FormSeq, true
	}
	if v, ok := yamlutil.Value(n); !ok || v == nil {
		return 0, false
	}

	return schema.FormScalar, true
}

func blank(n yamlutil.Node) bool {
	v, ok := yamlutil.Value(n)
	if !ok {
		return true
	}

	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case bool:
		return !v
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	default:
		return false
	}
}

// Visible is what find_type types as a Job or a Bridge, by the key and not its value; not a dotless name: ADR-0205
func typedVisible(fields []yamlutil.Entry) bool {
	if runnable(fields) {
		return true
	}
	_, needs := writes(fields, needsKey)

	return needs
}

func runnable(fields []yamlutil.Entry) bool {
	for _, field := range fields {
		switch field.Key {
		case scriptKey, runKey, triggerKey:
			return true
		}
	}

	return false
}

func scalarText(n yamlutil.Node) (string, bool) {
	if v, ok := yamlutil.Value(n); ok {
		if s, isString := v.(string); isString {
			return s, true
		}
	}

	return yamlutil.Scalar(n)
}

func boolValue(n yamlutil.Node) (bool, bool) {
	v, ok := yamlutil.Value(n)
	if !ok {
		return false, false
	}
	b, isBool := v.(bool)

	return b, isBool
}

func gateOf(k *schema.Key) gitlabver.Key {
	g := k.Gate()
	g.Name += ":"

	return g
}

func leaf(k *schema.Key) string {
	return k.Path[strings.LastIndexByte(k.Path, '.')+1:]
}

func parentLeaf(k *schema.Key) string {
	parent := k.Path[:max(strings.LastIndexByte(k.Path, '.'), 0)]

	return parent[strings.LastIndexByte(parent, '.')+1:]
}

func locate(loc, key string) string {
	if loc == "" {
		return key
	}

	return loc + ":" + key
}

func modelPos(p yamlutil.Pos) model.Position {
	return model.At(p.File, p.Line, p.Col)
}

func (t *typer) fileOf(n yamlutil.Node) string {
	return t.files.Of(n, t.file)
}
