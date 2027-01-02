package report

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/kirg0/glci/internal/events"
)

type Style uint8

const (
	Symbols Style = iota
	Letters
)

type Plain struct {
	mu        sync.Mutex
	out       io.Writer
	errOut    io.Writer
	style     Style
	depth     ColorDepth
	group     string
	groups    int
	sections  int
	profiled  bool
	shown     int
	drawn     map[string]int
	variables []events.VariableListed
	profiles  []events.ProfileListed
}

func NewPlain(out, errOut io.Writer, style Style) *Plain {
	return NewPretty(out, errOut, style, NoColor)
}

func NewPretty(out, errOut io.Writer, style Style, depth ColorDepth) *Plain {
	return &Plain{out: out, errOut: errOut, style: style, depth: depth}
}

const prefix = "glci: "

const notCreated = "workflow:rules created no pipeline for this profile"

func (p *Plain) Emit(ev events.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()

	switch data := ev.Data.(type) {
	case events.Error:
		p.write(p.errOut, prefix+diagnostic(data))
		if data.Hint != "" {
			p.write(p.errOut, "hint: "+EscapeControl(data.Hint))
		}
	case events.PipelineResolved:
		p.listing(data)
	case events.JobShown:
		p.jobShown(data)
	case events.VariableListed:
		p.variables = append(p.variables, data)
	case events.ProfileListed:
		p.profiles = append(p.profiles, data)
	case events.BranchUncovered:
		p.write(p.errOut, prefix+"uncovered: "+uncovered(data))
	case events.PathRemoved:
		p.write(p.out, "removed "+data.Kind+" "+EscapeControl(data.Path))
	case events.PipelineFinished:
		p.flushVariables()
		p.flushProfiles()
		p.write(p.out, prefix+finished(data))
	case events.FixtureStarted:
		p.section(data)
	case events.ProfileStarted:
		p.profileSection(data)
	case events.ChecksPlanned:
		if p.profiled && data.Profile == "" && data.Fixture == "" {
			p.setSection()
		}
	case events.CheckResult:
		p.checkLine(data)
	case events.ChecksFinished:
		p.write(p.out, "")
		p.write(p.out, "  "+p.summary())
		clear(p.drawn)
	case events.BaselineDiff:
		p.baselineDiff(data)
	}
}

func (p *Plain) section(f events.FixtureStarted) {
	if p.sections > 0 || p.groups > 0 {
		p.write(p.out, "")
	}
	p.write(p.out, "Fixture "+EscapeControl(f.Path)+" (profile "+EscapeControl(f.Profile)+")")
	p.sections++
	p.group, p.groups = "", 0
	clear(p.drawn)
}

func (p *Plain) profileSection(s events.ProfileStarted) {
	if p.sections > 0 || p.groups > 0 {
		p.write(p.out, "")
	}
	p.write(p.out, "Profile "+EscapeControl(s.Profile))
	p.sections++
	p.profiled = true
	p.group, p.groups = "", 0
	clear(p.drawn)
}

// The checks of matrix that read every profile at once follow the profiles under a heading of their own
func (p *Plain) setSection() {
	p.write(p.out, "")
	p.write(p.out, "All profiles")
	p.sections++
	p.profiled = false
	p.group, p.groups = "", 0
	clear(p.drawn)
}

func (p *Plain) checkLine(r events.CheckResult) {
	if p.groups == 0 || r.Group != p.group {
		if p.groups > 0 {
			p.write(p.out, "")
		}
		p.write(p.out, GroupTitle(r.Group))
		p.group = r.Group
		p.groups++
	}
	shown := drawnAs(r.Status, r.Severity)
	if p.drawn == nil {
		p.drawn = map[string]int{}
	}
	p.drawn[shown]++
	line := "  " + Paint(p.mark(r.Status, r.Severity), p.depth) + " " + fmt.Sprintf("%-24s", r.ID) + "  " + CheckDetail(r)
	p.write(p.out, strings.TrimRight(line, " "))
}

func CheckDetail(r events.CheckResult) string {
	detail := r.Detail
	if r.Status == "skip" && r.Reason != "" {
		if detail == "" {
			detail = r.Reason
		} else {
			detail += " (" + r.Reason + ")"
		}
	}

	return EscapeControl(detail)
}

func GroupTitle(g string) string {
	switch g {
	case "A":
		return "Environment"
	case "B":
		return "Configuration"
	case "C":
		return "Connections"
	case "D":
		return "Data"
	case "E":
		return "Runnable"
	default:
		return g
	}
}

// A failed check that does not block is drawn as a warning, SPEC §5.1
func drawnAs(status, severity string) string {
	if status == "fail" && (severity == "warn" || severity == "info") {
		return "warn"
	}

	return status
}

func (p *Plain) mark(status, severity string) string {
	status = drawnAs(status, severity)
	if p.style == Letters {
		return fmt.Sprintf("%-5s", letter(status))
	}
	switch status {
	case "pass":
		return "✓"
	case "fail":
		return "✗"
	case "warn":
		return "⚠"
	case "skip":
		return "○"
	default:
		return "?"
	}
}

func letter(status string) string {
	switch status {
	case "pass":
		return "OK"
	case "fail":
		return "FAIL"
	case "warn":
		return "WARN"
	case "skip":
		return "SKIP"
	case "needs_input":
		return "INPUT"
	default:
		return strings.ToUpper(status)
	}
}

// Counted from the marks drawn in this section: checks_finished counts statuses, and a non-blocking fail is drawn as a warning
func (p *Plain) summary() string {
	statuses := [...]string{"pass", "fail", "warn", "skip", "needs_input"}
	sep := " · "
	if p.style == Letters {
		sep = ", "
	}
	parts := make([]string, 0, len(statuses))
	for _, status := range statuses {
		n := p.drawn[status]
		if n == 0 {
			continue
		}
		parts = append(parts, Paint(strings.TrimRight(p.mark(status, ""), " "), p.depth)+" "+strconv.Itoa(n))
	}
	if len(parts) == 0 {
		return "no checks"
	}

	return strings.Join(parts, sep)
}

func (p *Plain) listing(r events.PipelineResolved) {
	if !r.Created {
		p.write(p.out, prefix+notCreated)

		return
	}
	rows := make([][]string, 0, len(r.Jobs))
	for _, j := range r.Jobs {
		if !j.Included {
			continue
		}
		needs := "-"
		if len(j.Needs) > 0 {
			needs = strings.Join(j.Needs, ",")
		}
		rows = append(rows, []string{EscapeControl(j.Stage), EscapeControl(j.Name), EscapeControl(j.When), EscapeControl(needs)})
	}
	for _, line := range Columns(rows) {
		p.write(p.out, line)
	}
}

// No error: the stream that would carry it is the one that failed
func (p *Plain) write(w io.Writer, line string) {
	_, _ = fmt.Fprintln(w, line)
}

func diagnostic(e events.Error) string {
	var b strings.Builder
	if e.Profile != "" {
		b.WriteString("profile " + strconv.Quote(e.Profile) + ": ")
	}
	if e.Pos != nil && e.Pos.File != "" {
		b.WriteString(EscapeControl(e.Pos.File))
		if e.Pos.Line > 0 {
			fmt.Fprintf(&b, ":%d", e.Pos.Line)
			if e.Pos.Col > 0 {
				fmt.Fprintf(&b, ":%d", e.Pos.Col)
			}
		}
		b.WriteString(": ")
	}
	if e.Code != "" {
		b.WriteString(e.Code)
		b.WriteString(": ")
	}
	b.WriteString(EscapeControl(e.Message))

	return b.String()
}

func finished(f events.PipelineFinished) string {
	var b strings.Builder
	b.WriteString(f.Status)
	for _, name := range slices.Sorted(maps.Keys(f.Counters)) {
		if f.Counters[name] == 0 || name == counterBranchesCovered || name == counterBranchesTotal {
			continue
		}
		fmt.Fprintf(&b, ", %s %d", name, f.Counters[name])
	}
	if total := f.Counters[counterBranchesTotal]; total > 0 {
		fmt.Fprintf(&b, ", branches %d/%d", f.Counters[counterBranchesCovered], total)
	}

	return b.String()
}

// Hidden jobs of a template are listed apart from the pipeline, SPEC §4.4: they have no stage, when or needs
func HiddenListing(w io.Writer, names []string) {
	if len(names) == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "hidden:")
	for _, name := range names {
		_, _ = fmt.Fprintln(w, "  "+EscapeControl(name))
	}
}
