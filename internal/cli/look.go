package cli

import (
	"io"
	"os"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/kirg0/glci/internal/report"
)

type look struct {
	style report.Style
	depth report.ColorDepth
}

const formJSONBrief = "json-brief"

func linear(form string) bool {
	return form == "" || form == "plain" || form == "pretty"
}

func ndjson(form string) bool {
	return form == "json" || form == formJSONBrief
}

func outputLook(cmd *cobra.Command, out io.Writer) (look, error) {
	form, err := outputForm(cmd)
	if err != nil {
		return look{}, err
	}

	return lookOf(cmd, form, out)
}

func lookOf(cmd *cobra.Command, form string, out io.Writer) (look, error) {
	noColor, err := cmd.Flags().GetBool("no-color")
	if err != nil {
		return look{}, UsageError{Msg: err.Error()}
	}
	getenv := os.Getenv
	if cmd.Flags().Changed("no-color") {
		getenv = withoutNoColor(getenv)
	} else {
		noColor = getenv("NO_COLOR") != ""
	}
	if noColor || (isTerminal(out) && !virtualTerminal(out)) {
		return look{style: report.Letters}, nil
	}
	if form != "pretty" {
		return look{style: report.Symbols}, nil
	}

	return look{style: report.Symbols, depth: report.DetectColor(getenv, isTerminal(out))}, nil
}

// The trace goes to stderr under every --output, so stderr decides its style
func explainFlag(cmd *cobra.Command) (bool, report.Style, error) {
	explain, err := cmd.Flags().GetBool("explain")
	if err != nil {
		return false, report.Symbols, UsageError{Msg: err.Error()}
	}
	l, err := lookOf(cmd, "plain", cmd.ErrOrStderr())

	return explain, l.style, err
}

func withoutNoColor(getenv func(string) string) func(string) string {
	return func(key string) string {
		if key == "NO_COLOR" {
			return ""
		}

		return getenv(key)
	}
}

// A stream that answers IsTerminal is believed over its file descriptor: tests stand a terminal up without a TTY
func isTerminal(stream any) bool {
	if t, ok := stream.(interface{ IsTerminal() bool }); ok {
		return t.IsTerminal()
	}
	f, ok := stream.(interface{ Fd() uintptr })

	return ok && term.IsTerminal(int(f.Fd()))
}

func virtualTerminal(w io.Writer) bool {
	if t, ok := w.(interface{ VirtualTerminal() bool }); ok {
		return t.VirtualTerminal()
	}

	return consoleVT(w)
}

func screenable(w io.Writer) bool {
	return isTerminal(w) && virtualTerminal(w)
}

// Plain under --explain too: the alt screen would swallow its trace on stderr
func screenForm(cmd *cobra.Command) (string, error) {
	form, err := outputForm(cmd)
	if err != nil || !hasScreen(cmd) {
		return form, err
	}
	explain, err := cmd.Flags().GetBool("explain")
	if err != nil {
		return "", UsageError{Msg: err.Error()}
	}
	if form == "" {
		form = "tui"
	}
	if form == "tui" && (explain || !screenable(cmd.OutOrStdout())) {
		form = "plain"
	}

	return form, nil
}
