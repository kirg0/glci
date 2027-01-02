package tui

import (
	"slices"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
)

type chordID int

const (
	chordNextScreen chordID = iota
	chordPrevScreen
	chordUp
	chordDown
	chordRight
	chordLeft
	chordPrevInstance
	chordNextInstance
	chordEnter
	chordView
	chordProfile
	chordMatrix
	chordDiff
	chordRunAll
	chordRunJob
	chordOutput
	chordEdit
	chordRecheck
	chordInput
	chordExplain
	chordFilter
	chordSearch
	chordHelp
	chordQuit
	chordClose
	chordSave
	chordNextMatch
	chordPrevMatch
	chordFirstError
)

type keyChord struct {
	id    chordID
	names []string
	hint  string
}

type keyRow struct {
	label  string
	chords []keyChord
	global bool
}

func keyTable() []keyRow {
	return []keyRow{
		{label: "Tab / Shift-Tab", global: true, chords: []keyChord{
			{id: chordNextScreen, names: []string{"tab"}, hint: "tab"},
			{id: chordPrevScreen, names: []string{"shift+tab"}, hint: "shift+tab"},
		}},
		{label: "↑ ↓ / j k", chords: []keyChord{
			{id: chordUp, names: []string{"up", "k"}, hint: "↑/k"},
			{id: chordDown, names: []string{"down", "j"}, hint: "↓/j"},
		}},
		{label: "→ ← / h l", chords: []keyChord{
			{id: chordRight, names: []string{"right", "l"}, hint: "→/l"},
			{id: chordLeft, names: []string{"left", "h"}, hint: "←/h"},
		}},
		{label: "[ / ]", chords: []keyChord{
			{id: chordPrevInstance, names: []string{"["}, hint: "["},
			{id: chordNextInstance, names: []string{"]"}, hint: "]"},
		}},
		{label: "Enter", chords: []keyChord{
			{id: chordEnter, names: []string{"enter"}, hint: "enter"},
		}},
		{label: "v", chords: []keyChord{{id: chordView, names: []string{"v"}, hint: "v"}}},
		{label: "p", chords: []keyChord{{id: chordProfile, names: []string{"p"}, hint: "p"}}},
		{label: "m", chords: []keyChord{{id: chordMatrix, names: []string{"m"}, hint: "m"}}},
		{label: "d", chords: []keyChord{{id: chordDiff, names: []string{"d"}, hint: "d"}}},
		{label: "r", chords: []keyChord{{id: chordRunAll, names: []string{"r"}, hint: "r"}}},
		{label: "R", chords: []keyChord{{id: chordRunJob, names: []string{"R"}, hint: "R"}}},
		{label: "o", chords: []keyChord{{id: chordOutput, names: []string{"o"}, hint: "o"}}},
		{label: "e", chords: []keyChord{{id: chordEdit, names: []string{"e"}, hint: "e"}}},
		{label: "s", chords: []keyChord{{id: chordSave, names: []string{"s"}, hint: "s"}}},
		{label: "c", chords: []keyChord{{id: chordRecheck, names: []string{"c"}, hint: "c"}}},
		{label: "i", global: true, chords: []keyChord{{id: chordInput, names: []string{"i"}, hint: "i"}}},
		{label: "x", chords: []keyChord{{id: chordExplain, names: []string{"x"}, hint: "x"}}},
		{label: "f", chords: []keyChord{{id: chordFilter, names: []string{"f"}, hint: "f"}}},
		{label: "/", chords: []keyChord{{id: chordSearch, names: []string{"/"}, hint: "/"}}},
		{label: "n / N", chords: []keyChord{
			{id: chordNextMatch, names: []string{"n"}, hint: "n"},
			{id: chordPrevMatch, names: []string{"N"}, hint: "N"},
		}},
		{label: "E", chords: []keyChord{{id: chordFirstError, names: []string{"E"}, hint: "E"}}},
		{label: "?", global: true, chords: []keyChord{{id: chordHelp, names: []string{"?"}, hint: "?"}}},
		{label: "Esc", chords: []keyChord{{id: chordClose, names: []string{"esc"}, hint: "esc"}}},
		{label: "q / Ctrl-C", global: true, chords: []keyChord{{id: chordQuit, names: []string{"q", "ctrl+c"}, hint: "q"}}},
	}
}

func findChord(id chordID) (keyChord, bool) {
	for _, r := range keyTable() {
		for _, c := range r.chords {
			if c.id == id {
				return c, true
			}
		}
	}

	return keyChord{}, false
}

func bind(help string, ids ...chordID) key.Binding {
	var names, hints []string
	for _, id := range ids {
		if c, ok := findChord(id); ok {
			names = append(names, c.names...)
			hints = append(hints, c.hint)
		}
	}

	return key.NewBinding(key.WithKeys(names...), key.WithHelp(strings.Join(hints, "/"), help))
}

func bindTyping(help string, id chordID) key.Binding {
	c, _ := findChord(id)
	var names, letters []string
	for _, n := range c.names {
		if utf8.RuneCountInString(n) == 1 {
			letters = append(letters, n)
		} else {
			names = append(names, n)
		}
	}
	hints := slices.DeleteFunc(strings.Split(c.hint, "/"), func(h string) bool { return slices.Contains(letters, h) })

	return key.NewBinding(key.WithKeys(names...), key.WithHelp(strings.Join(hints, "/"), help))
}
