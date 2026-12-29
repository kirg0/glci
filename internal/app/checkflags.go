package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/config"
)

type CheckFlags struct {
	SkipChecks     []string
	Recheck        bool
	IgnoreVars     []string
	NonInteractive bool
	FailOn         config.FailOn
	Prompt         bool
	Session        *SessionSecrets
	Strategies     *StrategyAnswers
	RestrictStore  bool
	DockerHost     string
	Pull           config.Pull
	NoCache        bool
	NoArtifacts    bool
}

const RuntimeInBuild = check.RuntimeInBuild

// Validate returns a plain error rather than errs.List: a bad flag is a usage error, exit code 3, SPEC §4.3
func (f CheckFlags) Validate() error {
	return errors.Join(f.skipChecksError(), f.ignoreVarsError(), f.failOnError(), f.pullError())
}

func (f CheckFlags) pullError() error {
	if f.Pull == "" {
		return nil
	}
	_, err := ParsePull(string(f.Pull))

	return err
}

func ParsePull(value string) (config.Pull, error) {
	if p := config.Pull(value); p.Valid() {
		return p, nil
	}
	names := make([]string, 0, len(config.Pulls()))
	for _, v := range config.Pulls() {
		names = append(names, string(v))
	}

	return "", fmt.Errorf("unknown value %q for --pull, expected one of %s", value, strings.Join(names, ", "))
}

func PullPolicyFor(r config.Runtime, f CheckFlags) config.Pull {
	switch {
	case f.Pull != "":
		return f.Pull
	case r.Pull != "":
		return r.Pull
	default:
		return config.PullMissing
	}
}

func (f CheckFlags) skipChecksError() error {
	var problems []error
	for _, id := range f.SkipChecks {
		switch {
		case id == "":
			problems = append(problems, errors.New("--skip-checks must not hold an empty check id"))
		case !knownCheckID(id):
			problems = append(problems, fmt.Errorf("unknown check id %q in --skip-checks", id))
		}
	}

	return errors.Join(problems...)
}

func (f CheckFlags) ignoreVarsError() error {
	var problems []error
	for _, pattern := range f.IgnoreVars {
		if pattern == "" {
			problems = append(problems, errors.New("--ignore-var must not hold an empty pattern"))
		}
	}

	return errors.Join(problems...)
}

func (f CheckFlags) failOnError() error {
	if f.FailOn == "" {
		return nil
	}
	_, err := ParseFailOn(string(f.FailOn))

	return err
}

func ParseFailOn(value string) (config.FailOn, error) {
	if on := config.FailOn(value); on.Valid() {
		return on, nil
	}
	names := make([]string, 0, len(config.FailOns()))
	for _, v := range config.FailOns() {
		names = append(names, string(v))
	}

	return "", fmt.Errorf("unknown value %q for --fail-on, expected one of %s", value, strings.Join(names, ", "))
}

func FailOnFor(c config.Checks, f CheckFlags) config.FailOn {
	switch {
	case f.FailOn != "":
		return f.FailOn
	case c.FailOn != "":
		return c.FailOn
	default:
		return config.FailOnBlock
	}
}

func SelectionFor(c config.Checks, f CheckFlags) (check.Selection, error) {
	if err := f.skipChecksError(); err != nil {
		return check.Selection{}, err
	}
	skip := make([]check.ID, 0, len(c.Skip)+len(f.SkipChecks))
	for _, id := range slices.Concat(c.Skip, f.SkipChecks) {
		skip = append(skip, check.ID(id))
	}
	slices.Sort(skip)

	return check.Selection{Skip: slices.Compact(skip)}, nil
}

func RunOptionsFor(f CheckFlags) check.RunOptions {
	return check.RunOptions{NonInteractive: f.NonInteractive}
}

func knownCheckID(id string) bool {
	_, ok := check.Find(check.ID(id))

	return ok
}
