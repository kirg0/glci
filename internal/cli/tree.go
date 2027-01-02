package cli

import (
	"io"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
	"github.com/kirg0/glci/internal/tui"
	"github.com/kirg0/glci/internal/tui/tree"
)

func runTree(cmd *cobra.Command, _ []string) (err error) {
	// Before the output files: a usage error must not truncate the report of the previous run
	flags, err := parseCommandFlags(cmd)
	if err != nil {
		return err
	}
	opts, err := resolveOptions(cmd)
	if err != nil {
		return err
	}

	sink, stages, stream, screen, err := treeSink(cmd, flags.graph)
	if err != nil {
		return err
	}
	if stages != nil {
		opts.OnHidden = stages.setHidden
		opts.OnSkipped = stages.setSkipped
	}
	defer func() { err = stream.finish(err) }()
	screen.takeJobs(&opts)
	junit, err := junitReport(cmd, "tree")
	if err != nil {
		return err
	}
	defer junit.discard()

	ctx := screen.runContext(cmd)
	run := func() error {
		return runChecked(ctx, cmd, sink, junit, app.BaselineSource{}, func(em *events.Emitter) (app.CheckResult, error) {
			return app.Tree(ctx, opts, flags.check, em)
		})
	}
	if screen == nil {
		return run()
	}

	return screen.run(cmd, run)
}

// Composed here rather than injected into report.Plain: tui imports report, so report cannot name the renderer
func treeSink(cmd *cobra.Command, graph bool) (events.Sink, *stagesSink, *streamFile, *screenRun, error) {
	out := cmd.OutOrStdout()
	form, err := screenForm(cmd)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if form == "tui" {
		screen, err := newScreenRun(cmd, out, tui.ScreenTree)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		sink, stream, err := withStreamFile(cmd, screen)

		return sink, nil, stream, screen, err
	}
	sink, err := sinkFor(cmd, form, out)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var stages *stagesSink
	if linear(form) {
		l, lookErr := lookOf(cmd, form, out)
		if lookErr != nil {
			return nil, nil, nil, nil, lookErr
		}
		stages = &stagesSink{next: sink, out: out, width: tree.Width(out), graph: graph, letters: l.style == report.Letters, depth: l.depth}
		sink = stages
	}
	sink, stream, err := withStreamFile(cmd, sink)

	return sink, stages, stream, nil, err
}

type stagesSink struct {
	mu      sync.Mutex
	next    events.Sink
	out     io.Writer
	width   int
	graph   bool
	letters bool
	depth   report.ColorDepth
	hidden  []string
	skipped []string
}

func (s *stagesSink) setHidden(hidden []app.HiddenJob) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.hidden = hiddenNames(hidden)
}

func (s *stagesSink) setSkipped(skipped []string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.skipped = skipped
}

func (s *stagesSink) Emit(ev events.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()

	r, ok := ev.Data.(events.PipelineResolved)
	if !ok {
		s.next.Emit(ev)

		return
	}
	if text := s.render(r); text != "" {
		if note := tree.RenderSkipped(s.skipped); note != "" {
			text += "\n" + note + "\n"
		}
		_, _ = io.WriteString(s.out, text+"\n")
	}
}

func (s *stagesSink) render(r events.PipelineResolved) string {
	if !r.Created {
		return ""
	}
	texts := []string{tree.RenderWithHidden(r, s.hidden, s.graph, s.width, s.letters, s.depth)}
	if text := tree.RenderDownstream(r, s.letters, s.depth); text != "" {
		texts = append(texts, text+"\n")
	}
	parts := make([]string, 0, len(texts))
	for _, text := range texts {
		if text != "" {
			parts = append(parts, text)
		}
	}

	return strings.Join(parts, "\n")
}
