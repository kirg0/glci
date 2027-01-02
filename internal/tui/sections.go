package tui

import "github.com/kirg0/glci/internal/events"

// JobDetails is the data of an event without a type, which goes to the screen alone and describes the jobs of the last
// pipeline_resolved. Group takes the name of any instance and gives all the instances of its job
type JobDetails struct {
	Group func(name string) []events.JobShown
}

type section struct {
	pipeline events.PipelineResolved
	group    func(name string) []events.JobShown
}

// What Tree and Job draw: the pipeline of the profile chosen on Profiles, and without a choice the last one of the run
type sections struct {
	last      *section
	byProfile map[string]*section
	chosen    *profileSelectedMsg
}

func (s *sections) take(ev events.Event) (arrived, shown bool) {
	var p events.PipelineResolved
	switch data := ev.Data.(type) {
	case events.PipelineResolved:
		p = data
	case *events.PipelineResolved:
		if data == nil {
			return false, false
		}
		p = *data
	default:
		return false, false
	}
	s.last = &section{pipeline: p}
	if p.Profile != "" {
		if s.byProfile == nil {
			s.byProfile = map[string]*section{}
		}
		s.byProfile[p.Profile] = s.last
	}

	return true, s.chosen == nil || s.chosen.name == p.Profile
}

func (s *sections) choose(msg profileSelectedMsg) (changed bool) {
	changed = s.chosen == nil || s.chosen.name != msg.name
	s.chosen = &msg

	return changed
}

func (s sections) current() *section {
	if s.chosen == nil {
		return s.last
	}

	return s.byProfile[s.chosen.name]
}

func (s sections) profile() string {
	switch {
	case s.chosen != nil:
		return s.chosen.name
	case s.last != nil:
		return s.last.pipeline.Profile
	default:
		return ""
	}
}

func (s sections) unresolved() bool {
	return s.current() == nil && s.chosen != nil && s.chosen.failed
}
