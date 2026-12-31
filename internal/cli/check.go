package cli

import (
	"crypto/sha256"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui"
	"github.com/kirg0/glci/internal/vars"
)

func runCheck(cmd *cobra.Command, _ []string) (err error) {
	// Before the output files: a usage error must not truncate the report of the previous run
	flags, err := checkFlags(cmd)
	if err != nil {
		return err
	}
	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}

	patterns, err := fixturesFlag(cmd)
	if err != nil {
		return err
	}
	flag, err := baselineFlag(cmd, "check-baseline")
	if err != nil {
		return err
	}
	src, problems := app.BaselineSourceFor(cmd.Context(), opts, flag)
	if !problems.IsEmpty() {
		return errors.New(problems.Error())
	}

	sink, stream, screen, err := checkScreenSink(cmd, tui.ScreenChecks)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	opened, err := junitReport(cmd, "check")
	if err != nil {
		return err
	}
	defer opened.discard()
	nextReport := junitReports(cmd, "check", opened)

	ctx := screen.runContext(cmd)
	term := app.StdTerminal(ctx)
	// The screen owns the terminal, so the run never prompts there, ADR-0282
	if screen != nil {
		term = nil
		flags.Prompt = !flags.NonInteractive
		screen.opts.SecretsStore = flags.Prompt && app.SecretsStorePresent(opts)
	}
	written := savedDigests{}
	rules := &writtenRules{digests: savedDigests{}}
	run := func(answers []tui.Answer) error {
		opts := opts
		opts.Vars = append(slices.Clone(opts.Vars), sessionVars(answers)...)
		opts.AskedInputs = sessionInputs(answers)
		opts.AskedHosts = sessionHosts(answers)
		flags := flags
		flags.Session = written.session(answers)
		defer written.mark(flags.Session)
		flags.Strategies = rules.pending(answers)
		flags.Strategies.Late = screen.answeredLate()
		defer rules.mark(flags.Strategies)
		flags.RestrictStore = slices.ContainsFunc(answers, func(a tui.Answer) bool {
			return a.Store == events.StoreSecrets && a.Field == app.SecretsPermsField && a.Value == tui.ActionApply
		})
		junit, err := nextReport()
		if err != nil {
			return err
		}
		defer junit.discard()
		if patterns == nil && opts.Files == nil && !app.HasConfiguredFixtures(ctx, opts) {
			return runChecked(cmd, sink, junit, src, func(em *events.Emitter) (app.CheckResult, error) {
				return app.Check(ctx, opts, flags, term, em)
			})
		}

		return runFixtures(cmd, sink, junit, src, func(em *events.Emitter) app.CheckSuite {
			return app.CheckFixtures(ctx, opts, flags, patterns, term, em)
		})
	}
	switch {
	case screen == nil:
		return run(nil)
	case flags.NonInteractive:
		return screen.run(cmd, func() error { return run(nil) })
	default:
		return screen.rerun(cmd, run)
	}
}

// Session answers stand beside --var: a prompted name is undefined, so the two never meet.
// A value to be saved works in the session too: until the store opens it is nowhere else
func sessionVars(answers []tui.Answer) []vars.Var {
	var out []vars.Var
	for _, a := range answers {
		if (a.Store != events.StoreSession && a.Store != events.StoreSecrets) || !vars.ValidName(a.Field) {
			continue
		}
		v := vars.Var{
			Name:   a.Field,
			Value:  a.Value,
			Level:  vars.LevelCLI,
			Source: vars.SourceAsked,
			Origin: a.Store,
		}
		if a.Secret != nil {
			v.Value, v.Masked = string(a.Secret), true
		}
		out = append(out, v)
	}

	return out
}

// A string as --input KEY=VAL gives it: phase 3b decodes the text for a typed input and refuses what is not one, ADR-0297
func sessionInputs(answers []tui.Answer) map[string]string {
	var out map[string]string
	for _, a := range answers {
		name, isInput := strings.CutPrefix(a.Field, app.InputFieldPrefix)
		if a.Store != events.StoreSession || !isInput || name == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[name] = a.Value
	}

	return out
}

func sessionHosts(answers []tui.Answer) map[string][]string {
	var out map[string][]string
	for _, a := range answers {
		secret, host, ok := app.ParseEgressField(a.Field)
		if !ok || a.Store != events.StoreSession || a.Value != app.EgressAllow {
			continue
		}
		if out == nil {
			out = map[string][]string{}
		}
		out[secret] = append(out[secret], host)
	}

	return out
}

// Each value goes to secrets.enc once a session: the digest of what was written, not the value
type savedDigests map[[sha256.Size]byte]bool

func (d savedDigests) session(answers []tui.Answer) *app.SessionSecrets {
	s := &app.SessionSecrets{}
	for _, a := range answers {
		switch {
		case a.Store == events.StoreSession && a.Field == app.MasterPasswordField:
			s.Password = a.Secret
		case a.Store == events.StoreSecrets && vars.ValidName(a.Field):
			value := a.Secret
			if value == nil {
				value = []byte(a.Value)
			}
			if !d[savedDigest(a.Field, value)] {
				s.Save = append(s.Save, app.SessionSecret{Name: a.Field, Value: value})
			}
		}
	}

	return s
}

func (d savedDigests) mark(s *app.SessionSecrets) {
	for _, e := range s.Save {
		if slices.Contains(s.Saved, e.Name) {
			d[savedDigest(e.Name, e.Value)] = true
		}
	}
}

// Each strategy goes to config.yml once a session; the run after a write checks its own config.yml, not the first one
type writtenRules struct {
	digests savedDigests
	last    *app.StrategyAnswers
}

func (w *writtenRules) pending(answers []tui.Answer) *app.StrategyAnswers {
	s := app.NewStrategyAnswers(w.last)
	for _, a := range answers {
		if m, ok := leakMove(a); ok {
			s.Moves = append(s.Moves, m)

			continue
		}
		if a.Store != events.StoreConfig || w.digests[ruleDigest(a)] {
			continue
		}
		fields := make(map[string]string, len(a.Fields))
		for _, f := range a.Fields {
			fields[f.Field] = f.Value
		}
		s.Answers = append(s.Answers, app.StrategyAnswer{Field: a.Field, Value: a.Value, Fields: fields})
	}

	return s
}

func leakMove(a tui.Answer) (app.LeakMoveAnswer, bool) {
	_, _, ok := app.ParseLeakField(a.Field)
	if !ok || a.Store != events.StoreSecrets || a.Value != app.LeakMove {
		return app.LeakMoveAnswer{}, false
	}
	m := app.LeakMoveAnswer{Field: a.Field}
	for _, f := range a.Fields {
		if f.Field == app.LeakNameField {
			m.Name = strings.TrimSpace(f.Value)
		}
	}

	return m, true
}

func (w *writtenRules) mark(s *app.StrategyAnswers) {
	for _, i := range s.Written {
		a := s.Answers[i]
		fields := make([]tui.AnswerField, 0, len(a.Fields))
		for _, name := range slices.Sorted(maps.Keys(a.Fields)) {
			fields = append(fields, tui.AnswerField{Field: name, Value: a.Fields[name]})
		}
		w.digests[ruleDigest(tui.Answer{Store: events.StoreConfig, Field: a.Field, Value: a.Value, Fields: fields})] = true
	}
	w.last = s
}

func ruleDigest(a tui.Answer) [sha256.Size]byte {
	fields := slices.Clone(a.Fields)
	slices.SortFunc(fields, func(x, y tui.AnswerField) int { return strings.Compare(x.Field, y.Field) })
	value := []byte(a.Value)
	for _, f := range fields {
		value = append(value, 0)
		value = append(value, f.Field...)
		value = append(value, 0)
		value = append(value, f.Value...)
	}

	return savedDigest(a.Field, value)
}

func savedDigest(name string, value []byte) [sha256.Size]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(name))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(value)

	var sum [sha256.Size]byte
	h.Sum(sum[:0])

	return sum
}

// Nil when the flag is absent, so that template.fixtures applies
func fixturesFlag(cmd *cobra.Command) ([]string, error) {
	if !cmd.Flags().Changed("fixtures") {
		return nil, nil
	}
	return nonEmptyArrayFlag(cmd, "fixtures", "a glob of consumer fixtures")
}

func checkSink(cmd *cobra.Command) (events.Sink, *streamFile, error) {
	form, err := outputForm(cmd)
	if err != nil {
		return nil, nil, err
	}
	sink, err := checklistSink(cmd, form)
	if err != nil {
		return nil, nil, err
	}

	return withStreamFile(cmd, sink)
}

// Plain is the checklist alone, without the job listing report.Plain prints for list; the stream keeps every event
func checklistSink(cmd *cobra.Command, form string) (events.Sink, error) {
	sink, err := sinkFor(cmd, form, cmd.OutOrStdout())
	if err != nil {
		return nil, err
	}
	if linear(form) {
		sink = withoutResolved{next: sink}
	}

	return sink, nil
}

func checkScreenSink(cmd *cobra.Command, start tui.ScreenID) (events.Sink, *streamFile, *screenRun, error) {
	form, err := screenForm(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	if form != "tui" {
		sink, err := checklistSink(cmd, form)
		if err != nil {
			return nil, nil, nil, err
		}
		sink, stream, err := withStreamFile(cmd, sink)

		return sink, stream, nil, err
	}

	screen, err := newScreenRun(cmd, cmd.OutOrStdout(), start)
	if err != nil {
		return nil, nil, nil, err
	}
	sink, stream, err := withStreamFile(cmd, screen)

	return sink, stream, screen, err
}

type withoutResolved struct {
	next events.Sink
}

func (s withoutResolved) Emit(ev events.Event) {
	if _, ok := ev.Data.(events.PipelineResolved); ok {
		return
	}
	s.next.Emit(ev)
}

func runChecked(cmd *cobra.Command, sink events.Sink, junit *junitFile, src app.BaselineSource, run func(*events.Emitter) (app.CheckResult, error)) error {
	return runCheckedWith(cmd, sink, junit, src, func(em *events.Emitter) (app.CheckResult, checkedExtra, error) {
		res, err := run(em)

		return res, checkedExtra{}, err
	})
}

type checkedExtra struct {
	outcomes   []Outcome
	testSuites []report.JobSuite
}

func runCheckedWith(cmd *cobra.Command, sink events.Sink, junit *junitFile, src app.BaselineSource, run func(*events.Emitter) (app.CheckResult, checkedExtra, error)) error {
	em := events.NewEmitter(events.Tee(sink, junit.sink()), nil)

	started := time.Now()
	res, extra, runErr := run(em)

	explainErr := writeExplain(cmd, res.Explain)
	verdict, cmpErr := app.CompareBaseline(cmd.Context(), src, res.Compositions(), em)
	junit.addJobSuites(extra.testSuites)
	writeErr := errors.Join(explainErr, junit.write(app.CheckResultCrossesAsked(res.FailOn, res.Asked), app.BaselineDiffDrifts(verdict), res.Mask))

	outcomes := append(checkOutcomes(res, runErr), extra.outcomes...)
	if writeErr != nil {
		outcomes = append(outcomes, OutcomeEnvironment)
	}
	counters := listCounters(res.ListResult)
	counters["checks_failed"] = checksFailed(res)
	outcomes = append(outcomes, baselineOutcomes(verdict, cmpErr, counters)...)
	outcome := CombinedOutcome(outcomes...)

	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(outcome),
		ExitCode:   ExitCode(outcome),
		DurationMS: time.Since(started).Milliseconds(),
		Counters:   counters,
	})

	switch {
	case writeErr != nil:
		return writeErr
	case outcome == OutcomeSuccess:
		return nil
	default:
		return ReportedError{Outcome: outcome}
	}
}

func runOutcome(err error) Outcome {
	var escape app.EscapeError
	if errors.As(err, &escape) {
		return OutcomeConfigInvalid
	}

	return OutcomeEnvironment
}

func checkOutcomes(res app.CheckResult, runErr error) []Outcome {
	var outcomes []Outcome
	if runErr != nil {
		outcomes = append(outcomes, runOutcome(runErr))
	}
	if res.Failed() {
		outcomes = append(outcomes, OutcomeConfigInvalid)
	}
	if app.CrossesThresholdAsked(res.Checks, res.FailOn, res.Asked) {
		outcomes = append(outcomes, OutcomeThreshold)
	}
	if res.SecretStoreFailed() {
		outcomes = append(outcomes, OutcomeSecretStore)
	}

	return outcomes
}

// The checks that contribute code 4 under the effective --fail-on
func checksFailed(res app.CheckResult) int {
	n := 0
	for i := range res.Checks {
		if app.CrossesThresholdAsked(res.Checks[i:i+1], res.FailOn, res.Asked) {
			n++
		}
	}

	return n
}

// One pipeline_finished for the whole set: counters summed, the code folded over every section, SPEC §4.3.
// jobs and stages are per profile and do not add up across sections; sections is reported instead.
// With no section the set never started, and the counters are those of a run without fixtures, SPEC §4.4
func runFixtures(cmd *cobra.Command, sink events.Sink, junit *junitFile, src app.BaselineSource, run func(*events.Emitter) app.CheckSuite) error {
	em := events.NewEmitter(events.Tee(sink, junit.sink()), nil)

	started := time.Now()
	suite := run(em)

	counters := map[string]int{
		"errors":        suite.Diags.Len(),
		"warnings":      suite.Warnings.Len(),
		"jobs":          0,
		"stages":        0,
		"checks_failed": 0,
	}
	if len(suite.Sections) > 0 {
		delete(counters, "jobs")
		delete(counters, "stages")
		counters["sections"] = len(suite.Sections)
	}
	var outcomes []Outcome
	if !suite.Diags.IsEmpty() {
		outcomes = append(outcomes, OutcomeConfigInvalid)
	}
	if suite.Err != nil {
		outcomes = append(outcomes, OutcomeEnvironment)
	}
	var writeErr error
	for _, sec := range suite.Sections {
		writeErr = errors.Join(writeErr, writeExplain(cmd, sec.Explain))
		outcomes = append(outcomes, checkOutcomes(sec.CheckResult, sec.Err)...)
		counters["checks_failed"] += checksFailed(sec.CheckResult)
		sub := listCounters(sec.ListResult)
		counters["errors"] += sub["errors"]
		counters["warnings"] += sub["warnings"]
	}
	verdict, cmpErr := app.CompareBaseline(cmd.Context(), src, suite.Compositions(), em)
	writeErr = errors.Join(writeErr, junit.write(app.CheckResultCrossesAsked(suite.FailOn(), suite.Asked()), app.BaselineDiffDrifts(verdict), suite.Mask()))
	if writeErr != nil {
		outcomes = append(outcomes, OutcomeEnvironment)
	}
	outcomes = append(outcomes, baselineOutcomes(verdict, cmpErr, counters)...)
	outcome := CombinedOutcome(outcomes...)

	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(outcome),
		ExitCode:   ExitCode(outcome),
		DurationMS: time.Since(started).Milliseconds(),
		Counters:   counters,
	})

	switch {
	case writeErr != nil:
		return writeErr
	case outcome == OutcomeSuccess:
		return nil
	default:
		return ReportedError{Outcome: outcome}
	}
}
