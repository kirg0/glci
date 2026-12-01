package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/app"
	"github.com/kirg0/glci/internal/vars"
)

const (
	refsTags  = "refs/tags/"
	refsHeads = "refs/heads/"
)

type profileArgs struct {
	Profile string
	Source  string
	Ref     string
	Tag     bool
	BaseRef string
	Changed []string
}

func (p profileArgs) input() app.ProfileInput {
	return app.ProfileInput{
		Profile: p.Profile,
		Named:   app.NamesRun(p.Profile),
		Source:  p.Source,
		Ref:     p.Ref,
		RefTag:  p.Tag,
		BaseRef: p.BaseRef,
		Changed: p.Changed,
	}
}

func profileFlags(cmd *cobra.Command) (profileArgs, error) {
	var out profileArgs
	var err error

	if out.Profile, err = cmd.Flags().GetString("profile"); err != nil {
		return out, UsageError{Msg: err.Error()}
	}
	if out.Profile == "" {
		return out, UsageError{Msg: `invalid value "" for --profile: a profile name`}
	}

	if out.Source, err = sourceFlag(cmd); err != nil {
		return out, err
	}
	if out.Ref, out.Tag, err = refFlag(cmd); err != nil {
		return out, err
	}

	if out.BaseRef, err = cmd.Flags().GetString("base-ref"); err != nil {
		return out, UsageError{Msg: err.Error()}
	}

	if out.Changed, err = changedFlag(cmd); err != nil {
		return out, err
	}

	return out, nil
}

func sourceFlag(cmd *cobra.Command) (string, error) {
	source, err := cmd.Flags().GetString("source")
	if err != nil {
		return "", UsageError{Msg: err.Error()}
	}
	if !cmd.Flags().Changed("source") {
		return "", nil
	}
	if !vars.IsPipelineSource(source) {
		return "", UsageError{Msg: fmt.Sprintf("invalid value %q for --source: one of %s",
			source, strings.Join(vars.PipelineSources(), ", "))}
	}

	return source, nil
}

func refFlag(cmd *cobra.Command) (string, bool, error) {
	raw, err := cmd.Flags().GetString("ref")
	if err != nil {
		return "", false, UsageError{Msg: err.Error()}
	}
	if !cmd.Flags().Changed("ref") {
		return "", false, nil
	}

	name, tag := raw, false
	switch {
	case strings.HasPrefix(raw, refsTags):
		name, tag = strings.TrimPrefix(raw, refsTags), true
	case strings.HasPrefix(raw, refsHeads):
		name = strings.TrimPrefix(raw, refsHeads)
	}
	if name == "" {
		return "", false, UsageError{Msg: fmt.Sprintf(
			"invalid value %q for --ref: a branch name, refs/heads/<branch> or refs/tags/<tag>", raw)}
	}

	return name, tag, nil
}

func changedFlag(cmd *cobra.Command) ([]string, error) {
	if !cmd.Flags().Changed("changed") {
		return nil, nil
	}

	return nonEmptyArrayFlag(cmd, "changed", "a path relative to the project root")
}
