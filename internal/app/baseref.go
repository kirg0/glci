package app

import (
	"fmt"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/rules"
	"github.com/kirg0/glci/internal/vars"
)

func (r *runVariables) profileErrors(inputs []ProfileInput) errs.List {
	list := tagErrors(inputs)
	list.Append(r.baseRefErrors(inputs))

	return list
}

func tagErrors(inputs []ProfileInput) errs.List {
	var list errs.List
	shown := map[string]bool{}
	for _, in := range inputs {
		if !in.RefTag || !vars.NeverForTag(in.Source) {
			continue
		}
		if msg := tagRefusal(in); !shown[msg] {
			shown[msg] = true
			list.Add(errs.New("", errs.Position{}, msg))
		}
	}

	return list
}

func tagRefusal(in ProfileInput) string {
	subject := fmt.Sprintf("invalid value %q for --ref", "refs/tags/"+in.Ref)
	if in.TagOrigin != "" {
		subject = "tag of " + in.TagOrigin + " is refused"
	}
	source := in.SourceOrigin
	if source == "" {
		source = "--source"
	}

	return fmt.Sprintf("%s: a pipeline of source %q (%s) never runs for a tag", subject, in.Source, source)
}

func (r *runVariables) baseRefErrors(inputs []ProfileInput) errs.List {
	var list errs.List
	repo := r.repo()
	missing := map[string]bool{}
	shown := map[string]bool{}
	for _, in := range inputs {
		if in.BaseRef == "" || in.Changes != nil || len(in.Changed) > 0 || repo == nil {
			continue
		}
		gone, asked := missing[in.BaseRef]
		if !asked {
			gone = rules.Base{BaseRef: in.BaseRef, Git: r.gitContext(), Repo: repo}.BaseRefMissing()
			missing[in.BaseRef] = gone
		}
		if msg := baseRefMessage(in); gone && !shown[msg] {
			shown[msg] = true
			list.Add(errs.New("", errs.Position{}, msg))
		}
	}

	return list
}

func baseRefMessage(in ProfileInput) string {
	if in.BaseRefOrigin == "" {
		return fmt.Sprintf("invalid value %q for --base-ref: it names no commit in this clone", in.BaseRef)
	}

	return fmt.Sprintf("base_ref %q of %s names no commit in this clone", in.BaseRef, in.BaseRefOrigin)
}
