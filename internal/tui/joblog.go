package tui

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const (
	maxLogBytes = 16 << 20
	logRowCost  = 64

	noRow = -1
)

var (
	zeroCount = regexp.MustCompile(`(?i)(^|[^\w.])(?:(?:0|no|without)\s+(?:errors?|fail(?:ed|ures?)|exceptions?)|(?:errors|failed|failures|exceptions)\s*[:=]\s*0)\b`)
	errorWord = regexp.MustCompile(`(?i)(?:^|[^\w./\\-])(?:[\w.]*(?:error|exception)|errors|err!|fatal|fail(?:ed|ures?)?|panic(?:ked)?|traceback)(?:$|[^\w./\\-]|\.(?:$|\s))`)
)

func errorLine(visible string) bool {
	if strings.HasPrefix(visible, "$ ") {
		return false
	}

	// The first operand is for speed alone: most lines have no such word, and the replacement takes as long as the match
	return errorWord.MatchString(visible) && errorWord.MatchString(zeroCount.ReplaceAllString(visible, "$1"))
}

type rowKind int

const (
	rowOutput rowKind = iota
	rowAttempt
	rowResult
)

type logRow struct {
	text string
	kind rowKind
}

// A row keeps its number when the limit drops older ones: the number less dropped is its index in rows
type jobLog struct {
	rows       []logRow
	dropped    int
	cost       int
	attempt    int
	firstError int
	path       string
}

func (l jobLog) end() int { return l.dropped + len(l.rows) }

func (l jobLog) notices() int { return min(l.dropped, 1) }

func (l jobLog) lines() int { return l.notices() + len(l.rows) }

func (l jobLog) lineOf(row int) int { return row - l.dropped + l.notices() }

func (l jobLog) rowAt(line int) int { return max(line-l.notices(), 0) + l.dropped }

func (l jobLog) notice() string {
	text := "earlier lines dropped: " + strconv.Itoa(l.dropped)
	if l.path != "" {
		text += ", full log: " + report.EscapeControl(l.path)
	}

	return text
}

type logSearch struct {
	query   string
	pattern *regexp.Regexp
	job     string
	rows    []int
}

func newLogSearch(query string) logSearch {
	return logSearch{query: query, pattern: regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))}
}

func (q logSearch) finds(r logRow) bool {
	return q.pattern != nil && q.pattern.MatchString(ansi.Strip(r.text))
}

func (q logSearch) in(job string, l jobLog) logSearch {
	q.job, q.rows = job, nil
	for i, r := range l.rows {
		if q.finds(r) {
			q.rows = append(q.rows, l.dropped+i)
		}
	}

	return q
}

func (q logSearch) state(mark, width int) string {
	result := ": no match"
	if len(q.rows) > 0 {
		at := "-"
		if i, found := slices.BinarySearch(q.rows, mark); found {
			at = strconv.Itoa(i + 1)
		}
		result = ": match " + at + "/" + strconv.Itoa(len(q.rows))
	}
	query := strconv.Quote(q.query)
	if free := width - len("search "+result); free > 0 {
		query = ansi.Truncate(query, free, `…"`)
	}

	return "search " + query + result
}

func (s jobScreen) logOf(name string) jobLog {
	if l, ok := s.logs[name]; ok {
		return l
	}

	return jobLog{firstError: noRow}
}

func (s jobScreen) shownLog() jobLog {
	j, _ := s.job()

	return s.logOf(j.Name)
}

func (s *jobScreen) forget(jobs []events.SelectedJob) {
	s.finished, s.ran, s.logs = maps.Clone(s.finished), maps.Clone(s.ran), maps.Clone(s.logs)
	for _, j := range jobs {
		s.stored -= s.logs[j.Name].cost
		delete(s.finished, j.Name)
		delete(s.ran, j.Name)
		delete(s.logs, j.Name)
		if j.Name == s.search.job {
			s.search.rows = nil
		}
		if j.Name == s.logName {
			s.followLog()
		}
	}
	s.load()
}

func (s *jobScreen) start(j events.JobStarted) {
	s.finished, s.ran, s.logs = maps.Clone(s.finished), maps.Clone(s.ran), maps.Clone(s.logs)
	delete(s.finished, j.Name)
	s.ran[j.Name] = true
	l := s.logOf(j.Name)
	l.attempt++
	l.firstError = noRow
	s.logs[j.Name] = l
	if l.attempt > 1 {
		s.store(j.Name, logRow{text: "--- attempt " + strconv.Itoa(l.attempt) + " ---", kind: rowAttempt})
	}
	if s.name == "" || s.name == j.Name {
		s.name = j.Name
		s.load()
	}
}

func (s *jobScreen) finish(j events.JobFinished) {
	s.finished, s.logs = maps.Clone(s.finished), maps.Clone(s.logs)
	s.finished[j.Name] = j
	if j.Log != "" {
		l := s.logOf(j.Name)
		l.path = j.Log
		s.logs[j.Name] = l
	}
	s.store(j.Name, logRow{text: "finished: " + j.Status + ", exit code " + strconv.Itoa(j.ExitCode), kind: rowResult})
}

func (s *jobScreen) appendLog(e events.JobLog) {
	s.logs = maps.Clone(s.logs)
	for line := range strings.SplitSeq(strings.TrimSuffix(e.Text, "\n"), "\n") {
		s.store(e.Name, logRow{text: shownText(line)})
	}
}

func shownText(line string) string {
	line = strings.TrimRight(line, "\r")
	if i := strings.LastIndexByte(line, '\r'); i >= 0 {
		line = strings.Clone(line[i+1:])
	}

	return printable(strings.ReplaceAll(line, "\t", "    "))
}

func printable(line string) string {
	stop := strings.IndexFunc(line, unprintable)
	if stop < 0 {
		return line
	}
	out := make([]byte, 0, len(line))
	for ; stop >= 0; stop = strings.IndexFunc(line, unprintable) {
		out = append(out, line[:stop]...)
		seq, width, n, _ := ansi.DecodeSequence(line[stop:], ansi.NormalState, nil)
		line = line[stop+n:]
		switch {
		case isSGR(seq):
			out = append(out, seq...)
		case width > 0:
			out = append(out, strings.ToValidUTF8(seq, string(utf8.RuneError))...)
		}
	}

	return string(append(out, line...))
}

func unprintable(r rune) bool { return unicode.IsControl(r) || r == utf8.RuneError }

func isSGR(seq string) bool {
	params, csi := strings.CutPrefix(seq, "\x1b[")
	params, final := strings.CutSuffix(params, "m")
	if !csi || !final || strings.Trim(params, "0123456789:;") != "" {
		return false
	}

	// The renderer of bubbletea panics on a longer list
	return strings.Count(params, ";")+strings.Count(params, ":") < parser.MaxParamsSize
}

// The array of rows is shared with the earlier copies of the screen: their own length hides what is appended, and only
// the rows the limit drops are lost to them
func (s *jobScreen) store(name string, r logRow) {
	l := s.logOf(name)
	if r.kind == rowOutput && l.firstError == noRow && errorLine(ansi.Strip(r.text)) {
		l.firstError = l.end()
	}
	if s.search.job == name && s.search.finds(r) {
		s.search.rows = append(s.search.rows, l.end())
	}
	cost := len(r.text) + logRowCost
	l.rows = append(l.rows, r)
	l.cost += cost
	s.stored += cost
	s.logs[name] = l
	for s.stored > s.limit {
		s.dropRow(s.largestLog())
	}
}

func (s jobScreen) largestLog() string {
	largest, cost := "", 0
	for name, l := range s.logs {
		if l.cost > cost || l.cost == cost && name < largest {
			largest, cost = name, l.cost
		}
	}

	return largest
}

func (s *jobScreen) dropRow(name string) {
	l := s.logs[name]
	shown := name == s.logName && s.tab == tabLog
	onNotice := l.dropped > 0 && s.offset == 0
	if shown && !onNotice {
		s.offset = max(s.offset-l.notices(), 1)
	}
	cost := len(l.rows[0].text) + logRowCost
	l.rows[0] = logRow{}
	l.rows = l.rows[1:]
	l.dropped++
	l.cost -= cost
	s.stored -= cost
	s.logs[name] = l
	if shown && s.mark < l.dropped {
		s.mark = noRow
	}
	if s.search.job == name && len(s.search.rows) > 0 && s.search.rows[0] < l.dropped {
		s.search.rows = s.search.rows[1:]
	}
}

func (s jobScreen) searchable() bool {
	return s.tab == tabLog && len(s.shownLog().rows) > 0
}

func (s jobScreen) hasMatches() bool {
	return s.searchable() && len(s.search.rows) > 0
}

func (s jobScreen) logLastTop(room int) int {
	return max(s.shownLog().lines()-room, 0)
}

func (s jobScreen) logTop(room int) int {
	if s.follow {
		return s.logLastTop(room)
	}

	return min(s.offset, s.logLastTop(room))
}

func (s *jobScreen) followLog() {
	s.follow, s.mark, s.note = true, noRow, ""
}

func (s *jobScreen) scrollLog(delta int) {
	room := s.room(s.height)
	last := s.logLastTop(room)
	s.offset = min(max(s.logTop(room)+delta, 0), last)
	s.follow = s.offset == last
}

func (s *jobScreen) jumpTo(row int) {
	room := s.room(s.height)
	top := s.logTop(room)
	if line := s.shownLog().lineOf(row); line < top || line >= top+room {
		top = min(max(line-room/2, 0), s.logLastTop(room))
	}
	s.offset, s.follow, s.mark = top, false, row
}

func (s *jobScreen) find(query string) {
	s.search, s.mark = logSearch{}, noRow
	if query == "" {
		return
	}
	s.search = newLogSearch(query).in(s.logName, s.shownLog())
	s.stepMatch(1)
}

func (s *jobScreen) stepMatch(delta int) {
	n := len(s.search.rows)
	if n == 0 {
		return
	}
	from := s.mark
	if from == noRow {
		from = s.shownLog().rowAt(s.logTop(s.room(s.height)))
	}
	i, found := slices.BinarySearch(s.search.rows, from)
	switch {
	case delta < 0:
		i--
	case found && s.mark != noRow:
		i++
	}
	s.jumpTo(s.search.rows[(i+n)%n])
}

func (s *jobScreen) findError() {
	l, where := s.shownLog(), ""
	if l.attempt > 1 {
		where = " in attempt " + strconv.Itoa(l.attempt)
	}
	switch {
	case l.firstError == noRow && s.finished[s.logName].Status == jobFailed:
		s.followLog()
		s.note = "no error line found" + where + ": this is the end of the log"
	case l.firstError == noRow:
		s.note = "no error line found" + where
	case l.firstError < l.dropped:
		s.offset, s.follow, s.mark = 0, false, noRow
		s.note = "the first error is among the dropped lines"
	default:
		s.jumpTo(l.firstError)
	}
}

func (s *jobScreen) settleLog() {
	j, _ := s.job()
	if j.Name != s.logName {
		s.logName = j.Name
		s.followLog()
	}
	if s.tab != tabLog {
		return
	}
	if s.search.pattern != nil && s.search.job != s.logName {
		s.search = s.search.in(s.logName, s.shownLog())
	}
	room := s.room(s.height)
	if s.mark == noRow && s.logTop(room) == s.logLastTop(room) {
		s.follow = true
	}
	s.offset = s.logTop(room)
}

func (s jobScreen) logView(width, room int) []string {
	j, _ := s.job()
	l := s.shownLog()
	if l.lines() == 0 {
		text := "job has not run"
		if s.ran[j.Name] {
			text = "no output yet"
		}

		return visible([]string{text}, 0, room)
	}
	top := s.logTop(room)
	bottom := min(top+room, l.lines())
	out := make([]string, 0, max(bottom-top, 0))
	for line := top; line < bottom; line++ {
		mark, free := "", width
		if s.mark != noRow {
			mark, free = noCursorMark, max(width-lipgloss.Width(noCursorMark), min(width, 1))
		}
		if line < l.notices() {
			out = append(out, mark+s.theme.faint.Render(l.notice()))

			continue
		}
		row := l.rowAt(line)
		if row == s.mark {
			mark = cursorMark
		}
		r := l.rows[row-l.dropped]
		drawn := mark + s.logLine(r, row == s.mark, free)
		if strings.ContainsRune(r.text, ansi.ESC) {
			drawn += ansi.ResetStyle
		}
		out = append(out, drawn)
	}

	return out
}

func (s jobScreen) logLine(r logRow, marked bool, width int) string {
	text := r.text
	if r.kind == rowAttempt {
		text = s.theme.heading.Render(text)
	}
	if s.search.pattern == nil {
		return text
	}
	plain, most := ansi.Strip(text), -1
	if width > 0 {
		most = width
	}
	found := s.search.pattern.FindAllStringIndex(plain, most)
	if len(found) == 0 {
		return text
	}
	spans := make([]lipgloss.Range, 0, len(found))
	at, cell := 0, 0
	for _, m := range found {
		from := cell + ansi.StringWidth(plain[at:m[0]])
		at, cell = m[1], from+ansi.StringWidth(plain[m[0]:m[1]])
		spans = append(spans, lipgloss.NewRange(from, cell, s.theme.cursor))
	}
	shift := 0
	if from, to := spans[0].Start, spans[0].End; marked && width > 0 && to > width {
		lead := ""
		shift = from
		if spare := width - 1 - (to - from); spare >= 0 {
			lead = "…"
			shift = ansi.StringWidth(ansi.Truncate(plain, from-spare/2, ""))
		}
		text = lead + ansi.TruncateLeft(text, shift, "")
		shift -= ansi.StringWidth(lead)
	}
	if width > 0 {
		// StyleRanges cuts the whole string anew for every range
		text = ansi.Truncate(text, width, "")
	}
	ranges := spans[:0]
	for _, r := range spans {
		r.Start, r.End = r.Start-shift, r.End-shift
		if width > 0 {
			r.End = min(r.End, width)
		}
		if r.Start < r.End {
			ranges = append(ranges, r)
		}
	}

	return lipgloss.StyleRanges(text, ranges...)
}

func (s jobScreen) logFooter() string {
	switch {
	case s.typing:
		return "/" + s.field.scrolled(s.width-1).view(true, s.theme.cursor)
	case s.note != "":
		return s.note
	case s.search.pattern != nil:
		return s.search.state(s.mark, s.width)
	default:
		return ""
	}
}
