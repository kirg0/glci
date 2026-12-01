package report

import (
	"strconv"

	"github.com/kirg0/glci/internal/events"
)

func (p *Plain) baselineDiff(d events.BaselineDiff) {
	head := "Baseline " + d.Baseline + ": " + fixtureLabel(d.Fixture) + " (profile " + d.Profile + ")"
	switch d.Pair {
	case "run_only":
		head += " is not in the baseline"
	case "baseline_only":
		head += " is in the baseline and not in this run"
	default:
		head += " differs"
	}
	if p.sections > 0 || p.groups > 0 {
		p.write(p.out, "")
	}
	p.write(p.out, EscapeControl(head))
	for _, it := range d.Added {
		p.write(p.out, "  + "+itemText(it))
	}
	for _, it := range d.Removed {
		p.write(p.out, "  - "+itemText(it))
	}
	for _, c := range d.Changed {
		p.write(p.out, "  ~ "+EscapeControl(changeText(c)))
	}
}

func fixtureLabel(fixture string) string {
	if fixture == "" {
		return "(no fixture)"
	}

	return fixture
}

func itemText(it events.BaselineItem) string {
	switch it.Field {
	case "job":
		return "job " + strconv.Quote(it.Job)
	case "stages":
		return "stage " + strconv.Quote(it.Value)
	default:
		return it.Field + " " + strconv.Quote(it.Value) + " of " + strconv.Quote(it.Job)
	}
}

func changeText(c events.BaselineChange) string {
	switch c.Field {
	case "stages":
		return "stages: " + c.From + " -> " + c.To
	case "needs.optional":
		return "needs " + strconv.Quote(c.Need) + " of " + strconv.Quote(c.Job) + ": optional " + c.From + " -> " + c.To
	case "needs.artifacts":
		return "needs " + strconv.Quote(c.Need) + " of " + strconv.Quote(c.Job) + ": artifacts " + c.From + " -> " + c.To
	default:
		return "job " + strconv.Quote(c.Job) + ": " + c.Field + " " + c.From + " -> " + c.To
	}
}
