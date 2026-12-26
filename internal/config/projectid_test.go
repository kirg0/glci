package config_test

import (
	"testing"

	"github.com/kirg0/glci/internal/config"
)

func TestParseLocalProjectID(t *testing.T) {
	t.Parallel()

	const notInteger = "project_id must be an integer"
	tests := []struct {
		name  string
		value string
		want  int64
		none  bool
		msg   string
		at    string
	}{
		{name: "positive", value: "42", want: 42},
		{name: "one", value: "1", want: 1},
		{name: "null", value: "null", none: true},
		{name: "empty value", value: "", none: true},
		{name: "zero", value: "0", msg: "project_id must be a positive integer, got 0", at: "project_id"},
		{name: "negative", value: "-1", msg: "project_id must be a positive integer, got -1", at: "project_id"},
		{name: "quoted", value: `"42"`, msg: notInteger, at: `"42"`},
		{name: "fraction", value: "1.5", msg: notInteger, at: "1.5"},
		{name: "overflow", value: "9223372036854775808", msg: "project_id is out of range for an integer", at: "9223"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			src := "project_id: " + tt.value + "\n"
			local, _, d := config.ParseLocal(".glci/local.yml", []byte(src))
			if tt.msg != "" {
				e := only(t, "errors", d.Errors)
				if e.Msg != tt.msg {
					t.Errorf("Msg = %q, want %q", e.Msg, tt.msg)
				}
				line, col := locate(t, src, tt.at)
				if e.Pos.File != ".glci/local.yml" || e.Pos.Line != line || e.Pos.Col != col {
					t.Errorf("the error is at %v, want .glci/local.yml:%d:%d", e.Pos, line, col)
				}
				if e.Code != "" {
					t.Errorf("Code = %q, want none", e.Code)
				}
				return
			}
			wantNoDiagnostics(t, "errors", d.Errors)
			switch {
			case tt.none:
				if local.ProjectID != nil {
					t.Errorf("ProjectID = %d, want none", *local.ProjectID)
				}
			case local.ProjectID == nil:
				t.Errorf("ProjectID = nil, want %d", tt.want)
			case *local.ProjectID != tt.want:
				t.Errorf("ProjectID = %d, want %d", *local.ProjectID, tt.want)
			}
		})
	}
}

func TestLoadProjectIDUnderTheTrustGate(t *testing.T) {
	t.Parallel()

	const src = "project_id: 42\n"
	tests := []struct {
		name  string
		state config.TrackState
		noGit bool
		want  int64
	}{
		{name: "untracked", state: config.TrackUntracked, want: 42},
		{name: "tracked is not read", state: config.TrackTracked},
		{name: "read under --no-git", noGit: true, want: 42},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			root := repoWith(t, map[string]string{".glci/local.yml": src})
			res, _ := config.Loader{Root: root, Git: &fakeTracker{state: tt.state}, NoGit: tt.noGit, Env: noEnv()}.Load()
			var got int64
			if res.Local.ProjectID != nil {
				got = *res.Local.ProjectID
			}
			if got != tt.want {
				t.Errorf("ProjectID = %d, want %d (status %s)", got, tt.want, res.LocalStatus)
			}
		})
	}
}
