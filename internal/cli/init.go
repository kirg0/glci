package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui"
)

func runInit(cmd *cobra.Command, _ []string) error {
	honoured := []string{"cwd", "non-interactive", "no-color", "output", "file"}
	if err := refuseFlags(cmd, "it sets up the project from the terminal and GLCI_MASTER_PASSWORD", func(spec FlagSpec) bool {
		return spec.Command == "" && !slices.Contains(honoured, spec.Name)
	}); err != nil {
		return err
	}
	form, err := initForm(cmd)
	if err != nil {
		return err
	}
	if form != "tui" {
		if err := textOnlyForm(cmd, form); err != nil {
			return err
		}
	}
	store, err := secretStore(cmd)
	if err != nil {
		return err
	}
	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}
	l, err := outputLook(cmd, cmd.OutOrStdout())
	if err != nil {
		return err
	}

	wizard := app.Init{Store: store, Lint: opts, Ctx: cmd.Context()}
	if form == "tui" {
		return runInitScreen(cmd, wizard, l)
	}

	return runWizard(wizard, l)
}

// The screen is there to ask, so a stdin that cannot answer leaves plain
func initForm(cmd *cobra.Command) (string, error) {
	form, err := screenForm(cmd)
	if err != nil || form != "tui" {
		return form, err
	}
	nonInteractive, err := cmd.Flags().GetBool("non-interactive")
	if err != nil {
		return "", UsageError{Msg: err.Error()}
	}
	if nonInteractive || !isTerminal(cmd.InOrStdin()) {
		form = "plain"
	}

	return form, nil
}

func runWizard(w app.Init, l look) error {
	w.Em = events.NewEmitter(report.NewPretty(w.Store.Out, w.Store.Prompt, l.style, l.depth), nil)
	err := w.Run()
	switch {
	case err == nil:
		return nil
	case app.IsSecretStoreError(err):
		_, _ = fmt.Fprintf(w.Store.Prompt, "glci: %s\n", err)

		return ReportedError{Outcome: OutcomeSecretStore}
	case errors.As(err, new(errs.List)):
		return ReportedError{Outcome: OutcomeEnvironment}
	default:
		_, _ = fmt.Fprintf(w.Store.Prompt, "glci: %s\n", err)

		return ReportedError{Outcome: OutcomeEnvironment}
	}
}

func runInitScreen(cmd *cobra.Command, w app.Init, l look) error {
	screen, err := newScreenRun(cmd, cmd.OutOrStdout(), 0)
	if err != nil {
		return err
	}
	feed := &initFeed{ctx: screen.ctx, steps: make(chan tui.InitStep)}
	screen.opts.Init = feed.steps
	screen.ended = func() { close(feed.steps) }

	w.Ctx, w.Store.Ctx = screen.ctx, screen.ctx
	w.Store.Term = feed
	w.Store.Out = feedWriter{feed: feed, to: cmd.OutOrStdout()}
	w.Store.Prompt = feedWriter{feed: feed, to: cmd.ErrOrStderr()}
	w.AskURL = func(prompt string) ([]byte, error) { return feed.ask(prompt, false) }

	defer feed.replay()

	return screen.run(cmd, func() error {
		err := runWizard(w, l)
		if screen.ctx.Err() != nil {
			// serve announces the cancellation only of a run that is not over yet
			<-screen.quit
		}

		return err
	})
}

type initFeed struct {
	ctx   context.Context
	steps chan tui.InitStep
	kept  []keptLine
	reply chan []byte
}

type keptLine struct {
	to   io.Writer
	text string
}

type feedWriter struct {
	feed *initFeed
	to   io.Writer
}

func (w feedWriter) Write(p []byte) (int, error) {
	for line := range strings.Lines(string(p)) {
		text := strings.TrimSuffix(line, "\n")
		if w.feed.ctx.Err() != nil && saysCanceled(text) {
			continue
		}
		w.feed.kept = append(w.feed.kept, keptLine{to: w.to, text: line})
		w.feed.show(tui.InitStep{Line: text})
	}

	return len(p), nil
}

// By text, because diagnostics and limit notes keep no error to unwrap
func saysCanceled(line string) bool { return strings.HasSuffix(line, " canceled") }

func (f *initFeed) show(step tui.InitStep) {
	select {
	case f.steps <- step:
	case <-f.ctx.Done():
	}
}

func (f *initFeed) IsTerminal() bool { return true }

func (f *initFeed) ReadPassword(prompt string) ([]byte, error) { return f.ask(prompt, true) }

// A canceled question is an error, never an empty answer: the wizard takes that one for "skip" and goes on to write
func (f *initFeed) ask(prompt string, secret bool) ([]byte, error) {
	reply := make(chan []byte, 1)
	f.reply = reply
	f.show(tui.InitStep{Question: &tui.InitQuestion{
		Prompt: prompt,
		Secret: secret,
		Reply:  func(answer []byte) { reply <- answer },
	}})
	select {
	case <-f.ctx.Done():
		return nil, f.ctx.Err()
	case answer := <-reply:
		if err := f.ctx.Err(); err != nil {
			clear(answer)

			return nil, err
		}

		return answer, nil
	}
}

func (f *initFeed) replay() {
	select {
	case answer := <-f.reply:
		clear(answer)
	default:
	}
	for _, l := range f.kept {
		_, _ = io.WriteString(l.to, l.text)
	}
}
