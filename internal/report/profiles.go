package report

import (
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/yamlutil"
)

const (
	counterBranchesCovered = "branches_covered"
	counterBranchesTotal   = "branches_total"
)

func (p *Plain) flushProfiles() {
	if len(p.profiles) == 0 {
		return
	}
	heading, rows := ProfileTable(p.profiles)
	p.write(p.out, heading)
	for _, row := range rows {
		p.write(p.out, row)
	}
	p.profiles = nil
}

func ProfileTable(list []events.ProfileListed) (heading string, rows []string) {
	cells := [][]string{{"NAME", "SOURCE", "REF", "UNSET"}}
	for _, pr := range list {
		cells = append(cells, []string{EscapeControl(pr.Name), EscapeControl(orDash(pr.Source)), EscapeControl(orDash(pr.Ref)), strconv.Itoa(pr.Unset)})
	}
	widths := make([]int, len(cells[0]))
	for _, row := range cells {
		for i, cell := range row {
			widths[i] = max(widths[i], width(cell))
		}
	}
	last := len(widths) - 1
	lines := make([]string, 0, len(cells))
	for _, row := range cells {
		var b strings.Builder
		for i, cell := range row[:last] {
			b.WriteString(pad(cell, widths[i]) + "  ")
		}
		b.WriteString(row[last])
		lines = append(lines, b.String())
	}

	return lines[0], lines[1:]
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}

	return s
}

func SuggestedProfiles(list []events.ProfileSuggested) ([]byte, error) {
	var at yamlutil.Pos

	return yamlutil.Render(yamlutil.MappingNode([]yamlutil.Entry{
		{Key: "profiles", Value: suggestedProfilesNode(list)},
	}, at))
}

func suggestedProfilesNode(list []events.ProfileSuggested) yamlutil.Node {
	var at yamlutil.Pos
	profiles := make([]yamlutil.Entry, 0, len(list))
	for _, s := range list {
		fields := []yamlutil.Entry{{Key: "description", Value: yamlutil.StringNode(s.Description, at)}}
		if s.Source != "" {
			fields = append(fields, yamlutil.Entry{Key: "source", Value: yamlutil.StringNode(s.Source, at)})
		}
		if s.Ref != "" {
			fields = append(fields, yamlutil.Entry{Key: "ref", Value: yamlutil.StringNode(s.Ref, at)})
		}
		if s.Tag {
			fields = append(fields, yamlutil.Entry{Key: "tag", Value: yamlutil.BoolNode(true, at)})
		}
		if s.Protected {
			fields = append(fields, yamlutil.Entry{Key: "protected", Value: yamlutil.BoolNode(true, at)})
		}
		if s.BaseRef != "" {
			fields = append(fields, yamlutil.Entry{Key: "base_ref", Value: yamlutil.StringNode(s.BaseRef, at)})
		}
		if s.Changes != nil {
			fields = append(fields, yamlutil.Entry{Key: "changes", Value: yamlutil.SequenceNode(stringNodes(s.Changes, at), at)})
		}
		if len(s.Variables) > 0 {
			variables := make([]yamlutil.Entry, 0, len(s.Variables))
			for _, v := range s.Variables {
				variables = append(variables, yamlutil.Entry{Key: v.Name, Value: yamlutil.StringNode(v.Value, at)})
			}
			fields = append(fields, yamlutil.Entry{Key: "variables", Value: yamlutil.MappingNode(variables, at)})
		}
		if len(s.Unset) > 0 {
			fields = append(fields, yamlutil.Entry{Key: "unset", Value: stringsNode(s.Unset, at)})
		}
		if len(s.Manual) > 0 {
			fields = append(fields, yamlutil.Entry{Key: "manual", Value: stringsNode(s.Manual, at)})
		}
		profiles = append(profiles, yamlutil.Entry{Key: s.Name, Value: yamlutil.MappingNode(fields, at)})
	}

	return yamlutil.MappingNode(profiles, at)
}

func uncovered(b events.BranchUncovered) string {
	subject := "workflow"
	if !b.Workflow {
		subject = "job " + strconv.Quote(b.Job)
	}
	if b.Rule == 0 {
		return subject + " no rule"
	}

	return subject + " rule " + strconv.Itoa(b.Rule)
}

func stringNodes(items []string, at yamlutil.Pos) []yamlutil.Node {
	nodes := make([]yamlutil.Node, 0, len(items))
	for _, item := range items {
		nodes = append(nodes, yamlutil.StringNode(item, at))
	}

	return nodes
}
