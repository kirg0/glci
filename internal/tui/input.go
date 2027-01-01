package tui

import (
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

const ActionApply = "apply"

type rowKey struct{ store, field, check string }

type inputRow struct {
	key      rowKey
	check    string
	severity string
	group    string
	seq      int
	label    string
	hint     string
	text     string
	editable bool
	savable  bool
	save     bool
	refused  string
	field    field
	choice   bool
	choices  []choiceItem
	picked   int
	sub      int
	moved    sentMove
	shown    int
}

// The set of answers a move left in, counted from one, and its digest there
type sentMove struct {
	set int
	sum digest
}

type choiceItem struct {
	value, label, hint string
	inputs             []choiceInput
}

type choiceInput struct {
	name, label, hint string
	required          bool
	field             field
}

// A secret field carries Secret instead of Value, so that its owner can clear it.
// A choice carries the picked value in Value and the inputs of that choice in Fields
type Answer struct {
	Store  string
	Field  string
	Value  string
	Secret []byte
	Fields []AnswerField
}

type AnswerField struct {
	Field string
	Value string
}

func WipeAnswers(answers []Answer) {
	for _, a := range answers {
		clear(a.Secret)
	}
}

type digest = [sha256.Size]byte

func (a Answer) digest() digest {
	h := sha256.New()
	_, _ = io.WriteString(h, a.Store)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, a.Field)
	_, _ = h.Write([]byte{0})
	_, _ = io.WriteString(h, a.Value)
	_, _ = h.Write(a.Secret)
	for _, f := range a.Fields {
		_, _ = h.Write([]byte{0})
		_, _ = io.WriteString(h, f.Field)
		_, _ = h.Write([]byte{0})
		_, _ = io.WriteString(h, f.Value)
	}

	var d digest
	h.Sum(d[:0])

	return d
}

type answersMsg struct{ answers []Answer }

type recheckMsg struct{}

type inputScreen struct {
	rows    []inputRow
	seen    map[rowKey]bool
	seq     int
	focus   rowKey
	editing bool
	// Every menu as the input found it: what Esc on a menu goes back to
	menusBefore map[rowKey]inputRow
	sent        []digest
	// Per set of answers sent, whether it held a strategy for config.yml: one that is written renumbers the includes
	rules  []bool
	reruns int
	ruled  int
	store  bool

	up, down, edit, save key.Binding
	next, prev, done     key.Binding
	enter                key.Binding
	theme                theme

	optionUp, optionDown, menuNext, discard key.Binding
}

func newInputScreen() inputScreen {
	return inputScreen{
		seen:  map[rowKey]bool{},
		up:    bind("previous field", chordUp),
		down:  bind("next field", chordDown),
		edit:  bind("edit", chordEnter, chordEdit),
		save:  bind("save to secrets.enc", chordSave),
		next:  bind("next field", chordNextScreen, chordEnter),
		prev:  bind("previous field", chordPrevScreen),
		done:  bind("done", chordClose),
		enter: bind("done", chordEnter),
		theme: newTheme(),

		optionUp:   bindTyping("previous option", chordUp),
		optionDown: bindTyping("next option", chordDown),
		menuNext:   bind("next field", chordNextScreen),
		discard:    bind("discard", chordClose),
	}
}

func (inputScreen) Title() string { return "Input" }

func (s inputScreen) Capturing() bool {
	return s.editing && s.focused() >= 0
}

func (s inputScreen) Keys() []key.Binding {
	i := s.focused()
	if s.Capturing() {
		if s.rows[i].choice {
			return []key.Binding{s.optionUp, s.optionDown, s.menuNext, s.prev, s.enter, s.discard}
		}

		return []key.Binding{s.next, s.prev, s.done}
	}
	up, down, edit, save := s.up, s.down, s.edit, s.save
	up.SetEnabled(i >= 0)
	down.SetEnabled(i >= 0)
	edit.SetEnabled(i >= 0)
	save.SetEnabled(i >= 0 && s.canSave(s.rows[i]))

	return []key.Binding{up, down, edit, save}
}

func (s inputScreen) canSave(r inputRow) bool {
	return s.store && r.savable
}

func (s inputScreen) Update(msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case rerunMsg:
		s.reruns++
		if s.reruns <= len(s.rules) && s.rules[s.reruns-1] {
			s.ruled = s.reruns
		}
	case recheckMsg:
		answers := s.answers()

		return s.send(answers, digests(answers))
	case eventMsg:
		if r, ok := msg.Data.(events.CheckResult); ok {
			if r, asks := asking(r); asks {
				return s.add(r), nil
			}
		}
	case tea.KeyPressMsg:
		if s.Capturing() {
			return s.capture(msg)
		}

		if key.Matches(msg, s.save) {
			return s.toggleSave()
		}

		return s.navigate(msg), nil
	case tea.PasteMsg:
		if s.Capturing() {
			return s.updateField(msg), nil
		}
	}

	return s, nil
}

func (s inputScreen) add(r events.CheckResult) inputScreen {
	seen := make(map[rowKey]bool, len(s.seen)+len(r.Fixes)+1)
	for k := range s.seen {
		seen[k] = true
	}
	rows, before := slices.Clone(s.rows), maps.Clone(s.menusBefore)
	prompts := false
	for _, f := range r.Fixes {
		if !promptKind(f.Kind) {
			continue
		}
		prompts = true
		k := rowKey{store: f.Store, field: f.Field}
		if seen[k] {
			if f.Kind == events.FixPromptSecret {
				hide(rows, k)
			}
			s.sent = s.refuse(rows, k, report.EscapeControl(r.Detail))
			if menuKind(f.Kind) {
				s.sent = s.dropMove(rows, before, k, report.EscapeControl(f.Hint))
				rehint(rows, k, report.EscapeControl(f.Hint), s.reruns)
			}

			continue
		}
		seen[k] = true
		label := report.EscapeControl(f.Label)
		if label == "" {
			label = report.EscapeControl(f.Field)
		}
		row := inputRow{
			key: k, check: r.ID, severity: r.Severity, group: r.Group, seq: s.seq,
			label: label, hint: report.EscapeControl(f.Hint), editable: true, savable: savable(f),
			field:  field{secret: f.Kind == events.FixPromptSecret},
			choice: menuKind(f.Kind), choices: menuItems(f), picked: -1, shown: s.reruns,
		}
		rows = append(rows, row)
		if row.choice && s.editing {
			before[k] = row
		}
		s.seq++
	}
	if k := (rowKey{check: r.ID}); !prompts && !seen[k] {
		seen[k] = true
		text := report.EscapeControl(r.Detail)
		if text == "" {
			text = r.Reason
		}
		rows = append(rows, inputRow{key: k, check: r.ID, severity: r.Severity, group: r.Group, seq: s.seq, text: text})
		s.seq++
	}
	slices.SortStableFunc(rows, compareRows)
	s.rows, s.seen, s.menusBefore = rows, seen, before
	if s.focused() < 0 {
		if i := s.step(-1, 1); i >= 0 {
			s.focus = s.rows[i].key
		}
	}

	return s
}

func asking(r events.CheckResult) (events.CheckResult, bool) {
	switch r.Status {
	case "needs_input":
		return r, true
	case "fail":
		return onlyKind(r, events.FixPromptChoice)
	case "warn":
		return onlyKind(r, events.FixRunAction)
	default:
		return r, false
	}
}

func onlyKind(r events.CheckResult, kind string) (events.CheckResult, bool) {
	r.Fixes = slices.DeleteFunc(slices.Clone(r.Fixes), func(f events.Fix) bool { return f.Kind != kind })

	return r, len(r.Fixes) > 0
}

func savable(f events.Fix) bool {
	return (f.Kind == events.FixPromptValue || f.Kind == events.FixPromptSecret) &&
		f.Store == events.StoreSession && f.Field != check.MasterPasswordField && !strings.HasPrefix(f.Field, check.InputFieldPrefix)
}

// sec.store asks again for the very password it was sent: the password was wrong, ADR-0294 D3
func (s inputScreen) refuse(rows []inputRow, k rowKey, detail string) []digest {
	sent := s.sent
	if k.field != check.MasterPasswordField {
		return sent
	}
	for i := range rows {
		r := &rows[i]
		if !r.editable || r.key != k || len(r.field.value) == 0 {
			continue
		}
		a := r.answer()
		sum := a.digest()
		WipeAnswers([]Answer{a})
		at := slices.Index(sent, sum)
		if at < 0 {
			continue
		}
		sent = slices.Delete(slices.Clone(sent), at, at+1)
		clear(r.field.value)
		r.field.value, r.field.cursor = nil, 0
		r.refused = detail
	}

	return sent
}

// The field names an include by its number, and a rule written by a run shifts the numbers: a pick left standing
// would move the value of another header. The hint alone does not tell, the neighbor may sit on the same line now.
// The nth set of answers is over once the nth rerun reports; until then the run refuses a pick that went stale
func (s inputScreen) dropMove(rows []inputRow, before map[rowKey]inputRow, k rowKey, hint string) []digest {
	sent := s.sent
	for i := range rows {
		r := &rows[i]
		if !r.editable || r.key != k {
			continue
		}
		done, was := r.moved.set > 0 && r.moved.set <= s.reruns, r.moved
		if done {
			r.moved = sentMove{}
		}
		stale := hint != r.hint || s.ruled > r.shown
		dropped := r.unpickMove(was, done, stale)
		if b, ok := before[k]; ok {
			dropped = b.unpickMove(was, done, stale) || dropped
			before[k] = b
		}
		if dropped {
			sent = slices.DeleteFunc(slices.Clone(sent), func(d digest) bool { return d == was.sum })
		}
	}

	return sent
}

func (r *inputRow) unpickMove(was sentMove, done, stale bool) bool {
	if !r.moves() || (!done && (!stale || r.underway(was))) {
		return false
	}
	r.picked, r.sub = -1, 0
	r.refused = "the include rules may have changed: check the address and pick it again"
	if done {
		r.refused = "not done: the reason is on the Checks screen"
	}

	return true
}

func (r inputRow) underway(sent sentMove) bool {
	return sent.set > 0 && r.filled() && r.answer().digest() == sent.sum
}

func (r inputRow) moves() bool {
	return r.choice && r.key.store == events.StoreSecrets && r.picked >= 0 && r.picked < len(r.choices) && r.choices[r.picked].value == check.LeakMove
}

func menuKind(kind string) bool {
	return kind == events.FixPromptChoice || kind == events.FixRunAction
}

func menuItems(f events.Fix) []choiceItem {
	if f.Kind == events.FixRunAction {
		return []choiceItem{{value: ActionApply, label: "Apply"}}
	}

	return choiceItems(f.Choices)
}

func choiceItems(choices []events.FixChoice) []choiceItem {
	out := make([]choiceItem, 0, len(choices))
	for _, c := range choices {
		inputs := make([]choiceInput, 0, len(c.Fields))
		for _, f := range c.Fields {
			inputs = append(inputs, choiceInput{name: f.Field, label: report.EscapeControl(f.Label), hint: report.EscapeControl(f.Hint), required: f.Required})
		}
		out = append(out, choiceItem{value: c.Value, label: report.EscapeControl(c.Label), hint: report.EscapeControl(c.Hint), inputs: inputs})
	}

	return out
}

// The include failed again under the strategy picked: the row shows the new failure, not the one it was made for
func rehint(rows []inputRow, k rowKey, hint string, run int) {
	for i := range rows {
		if rows[i].editable && rows[i].key == k {
			rows[i].hint, rows[i].shown = hint, run
		}
	}
}

func hide(rows []inputRow, k rowKey) {
	for i := range rows {
		if rows[i].editable && rows[i].key == k {
			rows[i].field.secret = true
		}
	}
}

func promptKind(kind string) bool {
	switch kind {
	case events.FixPromptValue, events.FixPromptSecret, events.FixPromptChoice, events.FixRunAction:
		return true
	default:
		return false
	}
}

func compareRows(a, b inputRow) int {
	if ab, bb := a.severity == "block", b.severity == "block"; ab != bb {
		if ab {
			return -1
		}

		return 1
	}
	if c := strings.Compare(a.group, b.group); c != 0 {
		return c
	}

	return a.seq - b.seq
}

func (s inputScreen) focused() int {
	for i, r := range s.rows {
		if r.editable && r.key == s.focus {
			return i
		}
	}

	return -1
}

func (s inputScreen) step(from, delta int) int {
	for i := from + delta; i >= 0 && i < len(s.rows); i += delta {
		if s.rows[i].editable {
			return i
		}
	}

	return -1
}

func (s inputScreen) moveFocus(delta int) (inputScreen, bool) {
	i := s.step(s.focused(), delta)
	if i < 0 {
		return s, false
	}
	s.focus = s.rows[i].key

	return s, true
}

func (s inputScreen) navigate(msg tea.KeyPressMsg) inputScreen {
	switch {
	case key.Matches(msg, s.up):
		s, _ = s.moveFocus(-1)
	case key.Matches(msg, s.down):
		s, _ = s.moveFocus(1)
	case key.Matches(msg, s.edit):
		if s.focused() >= 0 {
			s.editing, s.menusBefore = true, s.menus()
		}
	}

	return s
}

func (s inputScreen) toggleSave() (screen, tea.Cmd) {
	i := s.focused()
	if i < 0 || !s.canSave(s.rows[i]) {
		return s, nil
	}
	rows := slices.Clone(s.rows)
	rows[i].save = !rows[i].save
	s.rows = rows

	return s.leave()
}

func (s inputScreen) capture(msg tea.KeyPressMsg) (screen, tea.Cmd) {
	if i := s.focused(); i >= 0 && s.rows[i].choice {
		return s.captureChoice(i, msg)
	}
	switch {
	case key.Matches(msg, s.done):
		return s.leave()
	case key.Matches(msg, s.prev):
		s, _ = s.moveFocus(-1)
	case key.Matches(msg, s.next):
		var moved bool
		if s, moved = s.moveFocus(1); !moved && key.Matches(msg, s.enter) {
			return s.leave()
		}
	default:
		return s.updateField(msg), nil
	}

	return s, nil
}

func (s inputScreen) captureChoice(i int, msg tea.KeyPressMsg) (screen, tea.Cmd) {
	r := s.rows[i]
	switch {
	case key.Matches(msg, s.discard):
		return s.restoreMenus().leave()
	case key.Matches(msg, s.enter):
		return s.leave()
	case key.Matches(msg, s.optionUp):
		r = r.pick(false)
	case key.Matches(msg, s.optionDown):
		r = r.pick(true)
	case key.Matches(msg, s.prev) && r.sub > 0:
		r.sub--
	case key.Matches(msg, s.prev):
		s, _ = s.moveFocus(-1)

		return s, nil
	case key.Matches(msg, s.menuNext) && r.sub+1 < len(r.inputs()):
		r.sub++
	case key.Matches(msg, s.menuNext):
		s, _ = s.moveFocus(1)

		return s, nil
	default:
		return s.updateField(msg), nil
	}
	rows := slices.Clone(s.rows)
	rows[i] = r
	s.rows = rows

	return s, nil
}

func (s inputScreen) menus() map[rowKey]inputRow {
	out := map[rowKey]inputRow{}
	for _, r := range s.rows {
		if r.choice {
			out[r.key] = r
		}
	}

	return out
}

func (s inputScreen) restoreMenus() inputScreen {
	rows := slices.Clone(s.rows)
	for i := range rows {
		r := &rows[i]
		if was, ok := s.menusBefore[r.key]; ok && r.choice {
			r.picked, r.sub, r.choices, r.refused = was.picked, was.sub, was.choices, was.refused
		}
	}
	s.rows = rows

	return s
}

func (r inputRow) pick(down bool) inputRow {
	if len(r.choices) == 0 {
		return r
	}
	switch {
	case r.picked < 0 && down:
		r.picked = 0
	case r.picked < 0:
		r.picked = len(r.choices) - 1
	case down:
		r.picked = min(r.picked+1, len(r.choices)-1)
	default:
		r.picked = max(r.picked-1, 0)
	}
	r.sub = 0
	r.refused = ""

	return r
}

func (r inputRow) inputs() []choiceInput {
	if !r.choice || r.picked < 0 || r.picked >= len(r.choices) {
		return nil
	}

	return r.choices[r.picked].inputs
}

func (r inputRow) filled() bool {
	if !r.choice {
		return len(r.field.value) > 0
	}
	if r.picked < 0 || r.picked >= len(r.choices) {
		return false
	}
	for _, in := range r.inputs() {
		if in.required && len(in.field.value) == 0 {
			return false
		}
	}

	return true
}

func (s inputScreen) leave() (screen, tea.Cmd) {
	s.editing, s.menusBefore = false, nil
	answers := s.answers()
	sums := digests(answers)
	if slices.Equal(sums, s.sent) {
		WipeAnswers(answers)
		return s, nil
	}

	return s.send(answers, sums)
}

func digests(answers []Answer) []digest {
	sums := make([]digest, 0, len(answers))
	for _, a := range answers {
		sums = append(sums, a.digest())
	}

	return sums
}

func (s inputScreen) send(answers []Answer, sums []digest) (screen, tea.Cmd) {
	s.sent = sums
	s.rules = append(slices.Clone(s.rules), slices.ContainsFunc(answers, func(a Answer) bool { return a.Store == events.StoreConfig }))
	rows := slices.Clone(s.rows)
	for i := range rows {
		if rows[i].moves() && rows[i].filled() {
			rows[i].moved = sentMove{set: len(s.rules), sum: rows[i].answer().digest()}
		}
	}
	s.rows = rows

	return s, func() tea.Msg { return answersMsg{answers: answers} }
}

func (r inputRow) answer() Answer {
	a := Answer{Store: r.key.store, Field: r.key.field}
	if r.choice {
		a.Value = r.choices[r.picked].value
		for _, in := range r.inputs() {
			if len(in.field.value) > 0 {
				a.Fields = append(a.Fields, AnswerField{Field: in.name, Value: string(in.field.value)})
			}
		}

		return a
	}
	if r.save {
		a.Store = events.StoreSecrets
	}
	if !r.field.secret {
		a.Value = string(r.field.value)
		return a
	}
	a.Secret = r.field.bytes()

	return a
}

func (s inputScreen) wipe() {
	for _, r := range s.rows {
		r.wipe()
	}
	for _, r := range s.menusBefore {
		r.wipe()
	}
}

func (r inputRow) wipe() {
	clear(r.field.value)
	for _, c := range r.choices {
		for _, in := range c.inputs {
			clear(in.field.value)
		}
	}
}

func (s inputScreen) answers() []Answer {
	var out []Answer
	for _, r := range s.rows {
		if r.editable && r.filled() {
			out = append(out, r.answer())
		}
	}
	slices.SortFunc(out, func(a, b Answer) int {
		if c := strings.Compare(a.Store, b.Store); c != 0 {
			return c
		}

		return strings.Compare(a.Field, b.Field)
	})

	return out
}

func (s inputScreen) updateField(msg tea.Msg) inputScreen {
	i := s.focused()
	if i < 0 {
		return s
	}
	rows := slices.Clone(s.rows)
	if rows[i].choice {
		rows[i] = rows[i].updateInput(msg)
		s.rows = rows

		return s
	}
	rows[i].field = rows[i].field.update(msg)
	rows[i].refused = ""
	s.rows = rows

	return s
}

func (r inputRow) updateInput(msg tea.Msg) inputRow {
	if len(r.inputs()) == 0 {
		return r
	}
	choices := slices.Clone(r.choices)
	inputs := slices.Clone(choices[r.picked].inputs)
	inputs[r.sub].field = inputs[r.sub].field.update(msg)
	choices[r.picked].inputs = inputs
	r.choices = choices

	return r
}

func (s inputScreen) View(width, height int) string {
	lines, at := s.lines()
	room := max(height-1, 0)
	top := 0
	if at >= room {
		top = at - room + 1
	}
	shown := visible(lines, min(top, len(lines)), room)
	shown = append(shown, s.theme.faint.Render(s.footer()))
	if width > 0 {
		fit := lipgloss.NewStyle().MaxWidth(width)
		for i, l := range shown {
			shown[i] = fit.Render(l)
		}
	}

	return strings.Join(shown, "\n")
}

func (s inputScreen) lines() ([]string, int) {
	if len(s.rows) == 0 {
		return []string{"Nothing to fill in"}, 0
	}
	focus := s.focused()
	lines := make([]string, 0, len(s.rows)*2)
	at := 0
	group := ""
	for i, r := range s.rows {
		if i == 0 || r.group != group {
			group = r.group
			lines = append(lines, s.theme.title.Render(report.GroupTitle(group)))
		}
		if i == focus {
			at = len(lines)
		}
		lines = append(lines, s.row(r, i == focus))
		if r.choice {
			lines = append(lines, s.choiceLines(r, i == focus)...)
			if i == focus {
				at = len(lines) - 1
			}
		}
		if r.refused != "" {
			lines = append(lines, "    "+s.theme.faint.Render(r.refused))
		}
	}

	return lines, at
}

func (s inputScreen) row(r inputRow, focused bool) string {
	pointer, block := "  ", "  "
	if focused {
		pointer = "> "
	}
	if r.severity == "block" {
		block = "! "
	}
	if !r.editable {
		return pointer + block + s.theme.faint.Render(r.check+"  "+r.text)
	}
	if r.choice {
		line := pointer + block + r.label
		if r.hint != "" {
			line += "  " + s.theme.faint.Render(r.hint)
		}

		return line
	}
	line := pointer + block + r.label + ": " + r.field.view(focused && s.editing, s.theme.cursor)
	if r.hint != "" {
		line += "  " + s.theme.faint.Render(r.hint)
	}
	switch {
	case s.canSave(r) && r.save:
		line += "  " + s.theme.faint.Render("[x] save to secrets.enc (s)")
	case s.canSave(r):
		line += "  " + s.theme.faint.Render("[ ] save to secrets.enc (s)")
	case r.savable:
		line += "  " + s.theme.faint.Render("to keep it: glci secrets set "+r.key.field)
	}

	return line
}

func (s inputScreen) choiceLines(r inputRow, focused bool) []string {
	width := 0
	for _, c := range r.choices {
		width = max(width, utf8.RuneCountInString(c.label))
	}
	lines := make([]string, 0, len(r.choices)+2)
	for j, c := range r.choices {
		mark := "( ) "
		if j == r.picked {
			mark = "(x) "
		}
		lines = append(lines, "      "+mark+c.label+strings.Repeat(" ", width-utf8.RuneCountInString(c.label))+"  "+s.theme.faint.Render(c.hint))
		if j != r.picked {
			continue
		}
		for k, in := range c.inputs {
			line := "          " + in.label + ": " + in.field.view(focused && s.editing && k == r.sub, s.theme.cursor)
			hint := in.hint
			if in.required {
				hint = strings.TrimSuffix("required; "+hint, "; ")
			}
			if hint != "" {
				line += "  " + s.theme.faint.Render(hint)
			}
			lines = append(lines, line)
		}
	}

	return lines
}

func (s inputScreen) footer() string {
	total, filled := 0, 0
	for _, r := range s.rows {
		if !r.editable {
			continue
		}
		total++
		if r.filled() {
			filled++
		}
	}

	return fmt.Sprintf("%d to fill · %d filled", total, filled)
}
