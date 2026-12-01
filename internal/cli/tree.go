package cli

import (
	"io"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/kiril/glci/internal/app"
	"github.com/kiril/glci/internal/events"
	"github.com/kiril/glci/internal/report"
	"github.com/kiril/glci/internal/tui/tree"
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

	sink, stages, stream, err := treeSink(cmd, flags.graph)
	if err != nil {
		return err
	}
	if stages != nil {
		opts.OnHidden = stages.setHidden
		opts.OnSkipped = stages.setSkipped
	}
	defer func() { err = stream.finish(err) }()

	return runChecked(cmd, "tree", sink, app.BaselineSource{}, func(em *events.Emitter) (app.CheckResult, error) {
		return app.Tree(cmd.Context(), opts, flags.check, em)
	})
}

// Composed here rather than injected into report.Plain: tui imports report, so report cannot name the renderer
func treeSink(cmd *cobra.Command, graph bool) (events.Sink, *stagesSink, *streamFile, error) {
	out := cmd.OutOrStdout()
	sink, err := formSink(cmd, out)
	if err != nil {
		return nil, nil, nil, err
	}
	form, err := cmd.Flags().GetString("output")
	if err != nil {
		return nil, nil, nil, UsageError{Msg: err.Error()}
	}
	var stages *stagesSink
	if linear(form) {
		l, lookErr := lookOf(cmd, form, out)
		if lookErr != nil {
			return nil, nil, nil, lookErr
		}
		stages = &stagesSink{next: sink, out: out, width: tree.Width(out), graph: graph, letters: l.style == report.Letters, depth: l.depth}
		sink = stages
	}
	sink, stream, err := withStreamFile(cmd, sink)

	return sink, stages, stream, err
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
	texts := []string{tree.RenderStagesColored(r, s.hidden, s.width, s.letters, s.depth)}
	if s.graph {
		texts = []string{tree.RenderGraphColored(r, s.letters, s.depth), tree.RenderHidden(s.hidden, s.letters, s.depth)}
	}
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
