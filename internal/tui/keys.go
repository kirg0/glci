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
	label   string
	help    string
	chords  []keyChord
	global  bool
	pending bool
}

func keyTable() []keyRow {
	return []keyRow{
		{label: "Tab / Shift-Tab", help: "next / previous screen", global: true, chords: []keyChord{
			{id: chordNextScreen, names: []string{"tab"}, hint: "tab"},
			{id: chordPrevScreen, names: []string{"shift+tab"}, hint: "shift+tab"},
		}},
		{label: "↑ ↓ / j k", help: "navigate", chords: []keyChord{
			{id: chordUp, names: []string{"up", "k"}, hint: "↑/k"},
			{id: chordDown, names: []string{"down", "j"}, hint: "↓/j"},
		}},
		{label: "→ ← / h l", help: "next / previous item: tree column, Job tab, profile", chords: []keyChord{
			{id: chordRight, names: []string{"right", "l"}, hint: "→/l"},
			{id: chordLeft, names: []string{"left", "h"}, hint: "←/h"},
		}},
		{label: "[ / ]", help: "previous / next instance of the same job", chords: []keyChord{
			{id: chordPrevInstance, names: []string{"["}, hint: "["},
			{id: chordNextInstance, names: []string{"]"}, hint: "]"},
		}},
		{label: "Enter", help: "open details; on Tree the Job screen", chords: []keyChord{
			{id: chordEnter, names: []string{"enter"}, hint: "enter"},
		}},
		{label: "v", help: "toggle tree view", chords: []keyChord{{id: chordView, names: []string{"v"}, hint: "v"}}},
		{label: "p", help: "select profile", chords: []keyChord{{id: chordProfile, names: []string{"p"}, hint: "p"}}},
		{label: "m", help: "profile matrix", chords: []keyChord{{id: chordMatrix, names: []string{"m"}, hint: "m"}}},
		{label: "d", help: "diff of two profiles", chords: []keyChord{{id: chordDiff, names: []string{"d"}, hint: "d"}}},
		{label: "r", help: "run all", pending: true, chords: []keyChord{{id: chordRunAll, names: []string{"r"}, hint: "r"}}},
		{label: "R", help: "run selected job", pending: true, chords: []keyChord{{id: chordRunJob, names: []string{"R"}, hint: "R"}}},
		{label: "o", help: "output of selected job", chords: []keyChord{{id: chordOutput, names: []string{"o"}, hint: "o"}}},
		{label: "e", help: "edit variable or secret value", chords: []keyChord{{id: chordEdit, names: []string{"e"}, hint: "e"}}},
		{label: "s", help: "save the form value to secrets.enc", chords: []keyChord{{id: chordSave, names: []string{"s"}, hint: "s"}}},
		{label: "c", help: "rerun checks", chords: []keyChord{{id: chordRecheck, names: []string{"c"}, hint: "c"}}},
		{label: "i", help: "fill gaps (input form)", global: true, chords: []keyChord{{id: chordInput, names: []string{"i"}, hint: "i"}}},
		{label: "x", help: "explain: resolve trace of selected key", chords: []keyChord{{id: chordExplain, names: []string{"x"}, hint: "x"}}},
		{label: "f", help: "filter", chords: []keyChord{{id: chordFilter, names: []string{"f"}, hint: "f"}}},
		{label: "/", help: "search the log", chords: []keyChord{{id: chordSearch, names: []string{"/"}, hint: "/"}}},
		{label: "n / N", help: "next / previous match", chords: []keyChord{
			{id: chordNextMatch, names: []string{"n"}, hint: "n"},
			{id: chordPrevMatch, names: []string{"N"}, hint: "N"},
		}},
		{label: "E", help: "first error of the log", chords: []keyChord{{id: chordFirstError, names: []string{"E"}, hint: "E"}}},
		{label: "?", help: "help", global: true, chords: []keyChord{{id: chordHelp, names: []string{"?"}, hint: "?"}}},
		{label: "Esc", help: "close: help, form field input", chords: []keyChord{{id: chordClose, names: []string{"esc"}, hint: "esc"}}},
		{label: "q / Ctrl-C", help: "quit", global: true, chords: []keyChord{{id: chordQuit, names: []string{"q", "ctrl+c"}, hint: "q"}}},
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

func pendingRow(keyName string) (keyRow, bool) {
	for _, r := range keyTable() {
		if !r.pending {
			continue
		}
		for _, c := range r.chords {
			if slices.Contains(c.names, keyName) {
				return r, true
			}
		}
	}

	return keyRow{}, false
}
