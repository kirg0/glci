package report

import (
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/model"
)

type CellMark int

const (
	CellCreated CellMark = iota
	CellExcluded
	CellAbsent
	CellNotCreated
)

// Cell is the state of a job in a profile as the matrix shows it, ADR-0253 D3: two cells drawn alike are equal
type Cell struct {
	Mark CellMark
	// Empty for on_success
	When         string
	AllowFailure bool
}

const (
	stagePre  = ".pre"
	stagePost = ".post"
)

// Nil j is an instance the profile does not have
func SideOf(r *events.PipelineResolved, j *events.ResolvedJob) events.ProfileSide {
	side := events.ProfileSide{Created: PipelineCreated(r)}
	if j == nil {
		return side
	}
	decision := j.RuleDecision
	side.Present, side.Included, side.When, side.AllowFailure = true, j.Included, j.When, j.AllowFailure
	side.RuleDecision = &decision

	return side
}

// Visible instances in the order of first appearance across the profiles; a profile that failed to resolve is nil
func InstanceNames(rs ...*events.PipelineResolved) []string {
	var names []string
	known := map[string]bool{}
	for _, r := range rs {
		if r == nil {
			continue
		}
		for _, j := range r.Jobs {
			if strings.HasPrefix(j.Name, ".") || known[j.Name] {
				continue
			}
			known[j.Name] = true
			names = append(names, j.Name)
		}
	}

	return names
}

// As pipe.empty reads it: a pipeline of .pre and .post jobs alone is not created either
func PipelineCreated(r *events.PipelineResolved) bool {
	if !r.Created {
		return false
	}

	return slices.ContainsFunc(r.Jobs, func(j events.ResolvedJob) bool {
		return j.Included && j.Stage != stagePre && j.Stage != stagePost
	})
}

func CellOf(s events.ProfileSide) Cell {
	switch {
	case !s.Created:
		return Cell{Mark: CellNotCreated}
	case !s.Present:
		return Cell{Mark: CellAbsent}
	case !s.Included:
		return Cell{Mark: CellExcluded}
	}
	switch model.When(s.When) {
	case model.WhenOnSuccess:
		return Cell{Mark: CellCreated, AllowFailure: s.AllowFailure}
	case model.WhenManual:
		return Cell{Mark: CellCreated, When: s.When}
	default:
		return Cell{Mark: CellCreated, When: s.When, AllowFailure: s.AllowFailure}
	}
}

// Unlike InstanceNames, a nil pipeline panics: a profile that failed to resolve has no side to compare
func DiffProfiles(a string, ra *events.PipelineResolved, b string, rb *events.PipelineResolved) events.ProfileDiff {
	d := events.ProfileDiff{A: a, B: b, Rows: []events.ProfileDiffRow{}}
	ja, jb := jobsByName(ra), jobsByName(rb)
	for _, name := range InstanceNames(ra, rb) {
		sa, sb := SideOf(ra, ja[name]), SideOf(rb, jb[name])
		if CellOf(sa) != CellOf(sb) {
			d.Rows = append(d.Rows, events.ProfileDiffRow{Name: name, A: sa, B: sb})
		}
	}

	return d
}

func jobsByName(r *events.PipelineResolved) map[string]*events.ResolvedJob {
	jobs := make(map[string]*events.ResolvedJob, len(r.Jobs))
	for i := range r.Jobs {
		jobs[r.Jobs[i].Name] = &r.Jobs[i]
	}

	return jobs
}
