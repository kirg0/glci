package cli

import "slices"

type Outcome int

const (
	OutcomeSuccess Outcome = iota
	OutcomeJobFailed
	OutcomeConfigInvalid
	OutcomeEnvironment
	OutcomeThreshold
	OutcomeSecretStore
	OutcomeBaselineDrift
)

type ExitRule struct {
	Outcome Outcome
	Code    int
	Meaning string
}

func ExitTable() []ExitRule {
	return []ExitRule{
		{OutcomeSecretStore, 5, "wrong master password or damaged secret store"},
		{OutcomeEnvironment, 3, "environment error"},
		{OutcomeConfigInvalid, 2, "configuration does not resolve or validate"},
		{OutcomeJobFailed, 1, "a job failed"},
		{OutcomeThreshold, 4, "failure threshold crossed"},
		{OutcomeBaselineDrift, 6, "pipeline composition differs from the baseline"},
		{OutcomeSuccess, 0, "success"},
	}
}

func ExitCode(o Outcome) int {
	for _, rule := range ExitTable() {
		if rule.Outcome == o {
			return rule.Code
		}
	}
	// A literal, not a lookup of OutcomeEnvironment: a table missing that row must not recurse
	return 3
}

func CombinedExitCode(outcomes ...Outcome) int {
	return ExitCode(CombinedOutcome(outcomes...))
}

func CombinedOutcome(outcomes ...Outcome) Outcome {
	table := ExitTable()
	seen := make([]Outcome, 0, len(outcomes))
	for _, o := range outcomes {
		if !slices.ContainsFunc(table, func(rule ExitRule) bool { return rule.Outcome == o }) {
			o = OutcomeEnvironment
		}
		seen = append(seen, o)
	}
	for _, rule := range table {
		if slices.Contains(seen, rule.Outcome) {
			return rule.Outcome
		}
	}
	return OutcomeSuccess
}

type ReportedError struct {
	Outcome Outcome
}

func (e ReportedError) Error() string {
	for _, rule := range ExitTable() {
		if rule.Outcome == e.Outcome {
			return rule.Meaning
		}
	}

	return "unknown outcome"
}

type exitError struct {
	err     error
	outcome Outcome
}

func (e exitError) Error() string { return e.err.Error() }

func (e exitError) Unwrap() error { return e.err }
