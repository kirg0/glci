package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kirg0/glci/internal/resolve"
)

var unmappedProjectAnswers = map[string]struct {
	tail int
	why  string
}{}

// Ratchet: changes with unmappedProjectAnswers in one diff; growth moves the border
const unmappedProjectAnswersRatchet = 0

func TestProjectClientKnowsTheInstanceAnswers(t *testing.T) {
	t.Parallel()

	if len(unmappedProjectAnswers) != unmappedProjectAnswersRatchet {
		t.Fatalf("%d unmapped answers listed, the ratchet says %d: change both in one diff",
			len(unmappedProjectAnswers), unmappedProjectAnswersRatchet)
	}
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "resolve", "*", "api-answers.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no api-answers.json under testdata/resolve (%v): the check compared nothing", err)
	}

	type answer struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	}
	seen := map[string]bool{}
	checked := 0
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var answers map[string]answer
		if err := json.Unmarshal(raw, &answers); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		for request, a := range answers {
			if a.Status < 400 || a.Status > 499 {
				continue
			}
			var body struct {
				Message string `json:"message"`
				Error   string `json:"error"`
			}
			if err := json.Unmarshal(a.Body, &body); err != nil {
				t.Fatalf("%s %s: body is not a JSON object: %v", file, request, err)
			}
			text := body.Message + body.Error
			if text == "" {
				t.Errorf("%s %s: the %d answer carries neither message nor error", file, request, a.Status)

				continue
			}
			checked++
			key := strconv.Itoa(a.Status) + " " + text
			failure := &resolve.RemoteError{Failure: resolve.RemoteHTTPStatus, Status: a.Status}
			if pe, ok := errors.AsType[*resolve.ProjectError]((&includeProject{}).failed(failure, a.Body, resolve.ProjectTransport)); ok && pe.Failure != resolve.ProjectTransport {
				continue
			}
			seen[key] = true
			if _, listed := unmappedProjectAnswers[key]; !listed {
				t.Errorf("%s %s: the client has no branch for %q: map it in includeproject.go or list it in unmappedProjectAnswers", file, request, key)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no 4xx answer among the api-answers.json files: the check compared nothing")
	}
	var listed, found []string
	for key := range unmappedProjectAnswers {
		listed = append(listed, key)
	}
	for key := range seen {
		found = append(found, key)
	}
	slices.Sort(listed)
	slices.Sort(found)
	if diff := cmp.Diff(found, listed); diff != "" {
		t.Errorf("unmappedProjectAnswers lists answers the files do not hold, or the client now maps them (-files +listed):\n%s", diff)
	}
	t.Logf("%d 4xx answers in %d files, %d unmapped", checked, len(files), len(seen))
}

func TestProjectClientMapsAnEmptyRefAnswerToAMissingRef(t *testing.T) {
	t.Parallel()

	failure := &resolve.RemoteError{Failure: resolve.RemoteHTTPStatus, Status: 400}
	err := (&includeProject{}).failed(failure, []byte(`{"error":"ref is empty"}`), resolve.ProjectTransport)
	pe, ok := errors.AsType[*resolve.ProjectError](err)
	if !ok || pe.Failure != resolve.ProjectRefMissing {
		t.Errorf("400 ref is empty = %#v, want a ProjectError of ProjectRefMissing", err)
	}

	other := (&includeProject{}).failed(failure, []byte(`{"error":"zzz"}`), resolve.ProjectTransport)
	if pe, ok := errors.AsType[*resolve.ProjectError](other); !ok || pe.Failure != resolve.ProjectTransport {
		t.Errorf("a 400 with another text = %#v, want a ProjectError of ProjectTransport: only the empty ref is mapped", other)
	}
}
