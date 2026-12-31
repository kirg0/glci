package cli

import (
	"github.com/spf13/cobra"

	"github.com/kirg0/glci/internal/events"
	"github.com/kirg0/glci/internal/report"
)

type junitFile struct {
	report *report.JUnit
	file   *streamFile
	done   bool
}

// Same path rules as --json: relative to the process, no sandbox, "" turns it off, ADR-0223
func junitReport(cmd *cobra.Command, command string) (*junitFile, error) {
	path, err := cmd.Flags().GetString("junit")
	if err != nil {
		return nil, UsageError{Msg: err.Error()}
	}
	if path == "" {
		return nil, nil
	}
	file, err := createOutput("JUnit report", path)
	if err != nil {
		return nil, err
	}

	return &junitFile{report: report.NewJUnit(command), file: file}, nil
}

// Each recheck writes the report anew, so it keeps the last run
func junitReports(cmd *cobra.Command, command string, opened *junitFile) func() (*junitFile, error) {
	taken := false

	return func() (*junitFile, error) {
		if !taken {
			taken = true

			return opened, nil
		}

		return junitReport(cmd, command)
	}
}

// A nil *report.JUnit in the Sink interface is not nil, and events.Tee drops only nil interfaces
func (j *junitFile) sink() events.Sink {
	if j == nil {
		return nil
	}

	return j.report
}

func (j *junitFile) addJobSuites(suites []report.JobSuite) {
	if j == nil {
		return
	}
	j.report.AddJobSuites(suites)
}

func (j *junitFile) write(failing func(events.CheckResult) bool, drifting func(events.BaselineDiff) bool, mask func(string) string) error {
	if j == nil {
		return nil
	}
	if mask == nil {
		mask = unmasked
	}
	j.done = true
	writeErr := j.report.Write(j.file, failing, drifting, mask)
	if err := j.file.finish(nil); err != nil {
		return err
	}
	if writeErr != nil {
		return outputError(j.file.what, j.file.path, writeErr)
	}

	return nil
}

func (j *junitFile) discard() {
	if j == nil || j.done {
		return
	}
	_ = j.file.finish(nil)
}

func unmasked(s string) string { return s }
