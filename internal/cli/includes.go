package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

type includesCommand func(ctx context.Context, command string, opts app.LintOptions, em *events.Emitter) (app.IncludesResult, error)

type includesView struct {
	listed bool
	ndjson bool
}

func runIncludesList(cmd *cobra.Command, _ []string) error {
	return runIncludes(cmd, includesView{listed: true, ndjson: true}, app.Includes, func(w io.Writer, res app.IncludesResult) errs.List {
		writeIncludeTable(w, res.Entries)

		return errs.List{}
	})
}

func runIncludesWhy(cmd *cobra.Command, args []string) error {
	addr := args[0]

	return runIncludes(cmd, includesView{}, app.Includes, func(w io.Writer, res app.IncludesResult) errs.List {
		chains, refused := res.Why(addr)
		for i, chain := range chains {
			if i > 0 {
				_, _ = fmt.Fprintln(w)
			}
			writeIncludeChain(w, res.File, chain)
		}

		return refused
	})
}

func runIncludesTest(cmd *cobra.Command, _ []string) error {
	return runIncludes(cmd, includesView{listed: true, ndjson: true}, app.IncludesTest, writeIncludesOutcome)
}

func runIncludesRefresh(cmd *cobra.Command, args []string) error {
	offline, err := cmd.Flags().GetBool("offline")
	if err != nil {
		return UsageError{Msg: err.Error()}
	}
	if offline {
		return UsageError{Msg: "includes refresh fetches the network, and --offline forbids it"}
	}
	addr := ""
	if len(args) == 1 {
		addr = args[0]
	}

	return runIncludes(cmd, includesView{listed: true}, func(ctx context.Context, command string, opts app.LintOptions, em *events.Emitter) (app.IncludesResult, error) {
		return app.IncludesRefresh(ctx, command, opts, addr, em)
	}, writeIncludesOutcome)
}

func runIncludesPin(cmd *cobra.Command, args []string) error {
	return runIncludes(cmd, includesView{}, func(ctx context.Context, command string, opts app.LintOptions, em *events.Emitter) (app.IncludesResult, error) {
		return app.Pin(ctx, command, opts, args[0], args[1], em)
	}, writeIncludesOutcome)
}

func writeIncludesOutcome(w io.Writer, res app.IncludesResult) errs.List {
	if len(res.Entries) > 0 {
		writeIncludeTable(w, res.Entries)
	}
	for _, line := range res.Pinned {
		_, _ = fmt.Fprintln(w, report.EscapeControl(line))
	}

	return res.Refused
}

func runIncludes(cmd *cobra.Command, view includesView, run includesCommand, write func(io.Writer, app.IncludesResult) errs.List) (err error) {
	form, err := outputForm(cmd)
	if err != nil {
		return err
	}
	streams := view.ndjson && ndjson(form)
	if !streams {
		if err := textOnlyOutput(cmd); err != nil {
			return err
		}
	}
	if _, err := checkFlags(cmd); err != nil {
		return err
	}
	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}

	openSink := diagnosticSink
	if streams {
		openSink = outputSink
	}
	sink, stream, err := openSink(cmd)
	if err != nil {
		return err
	}
	defer func() { err = stream.finish(err) }()
	em := events.NewEmitter(sink, nil)

	started := time.Now()
	res, runErr := run(cmd.Context(), commandPathOf(cmd), opts, em)

	var out strings.Builder
	var refused errs.List
	var outcomes []Outcome
	switch {
	case runErr != nil:
		outcomes = append(outcomes, runOutcome(runErr))
	case res.Failed():
		outcomes = append(outcomes, OutcomeConfigInvalid)
	default:
		refused = write(&out, res)
		if view.listed {
			app.EmitIncludes(em, res.Entries)
		}
	}
	if !refused.IsEmpty() {
		outcomes = append(outcomes, OutcomeEnvironment)
		app.EmitDiags(em, refused)
	}
	failures := res.Diags.Len() + refused.Len()
	if res.StoreErr != nil {
		failures++
		outcomes = append(outcomes, OutcomeSecretStore)
		app.EmitStoreError(em, res.StoreErr)
	}
	outcome := CombinedOutcome(outcomes...)

	em.Emit(events.TypePipelineFinished, events.PipelineFinished{
		Status:     statusOf(outcome),
		ExitCode:   ExitCode(outcome),
		DurationMS: time.Since(started).Milliseconds(),
		Counters:   map[string]int{"errors": failures, "warnings": res.Warnings.Len()},
	})

	if !streams {
		if _, err := io.WriteString(cmd.OutOrStdout(), out.String()); err != nil {
			return fmt.Errorf("cannot write the includes: %w", err)
		}
	}
	if outcome != OutcomeSuccess {
		return ReportedError{Outcome: outcome}
	}

	return nil
}

func writeIncludeTable(w io.Writer, entries []app.IncludeEntry) {
	rows := [][]string{{"INCLUDE", "STRATEGY", "STATUS", "CACHED"}}
	for _, e := range entries {
		status := e.Status
		if e.Failed() {
			status += ": " + e.Detail
		}
		include := strings.Repeat("  ", e.Depth-1) + e.Form + " " + report.EscapeControl(e.Addr)
		rows = append(rows, []string{include, orDash(e.Strategy), report.EscapeControl(status), orDash(e.Cached)})
	}
	for _, line := range report.Columns(rows) {
		_, _ = fmt.Fprintln(w, line)
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}

	return report.EscapeControl(s)
}

func writeIncludeChain(w io.Writer, root string, chain []app.IncludeEntry) {
	_, _ = fmt.Fprintln(w, report.EscapeControl(root))
	for _, e := range chain {
		_, _ = fmt.Fprintf(w, "%s%s  include:%s %s\n", strings.Repeat("  ", e.Depth), report.EscapeControl(e.Pos.File+":"+strconv.Itoa(e.Pos.Line)), e.Form, strconv.Quote(e.Addr))
	}
	last := chain[len(chain)-1]
	_, _ = fmt.Fprintf(w, "%s%s\n", strings.Repeat("  ", last.Depth+1), report.EscapeControl(last.Why))
}
