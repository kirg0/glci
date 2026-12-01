package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kiril/glci/internal/vars"
)

type variableArgs struct {
	Vars       []vars.Var
	VarFiles   []string
	NoGit      bool
	StrictVars bool
	HostEnv    bool
	Environ    []string
}

func variableFlags(cmd *cobra.Command) (variableArgs, error) {
	var out variableArgs

	rawVars, err := arrayFlag(cmd, "var")
	if err != nil {
		return out, err
	}
	if out.Vars, err = varValues(rawVars); err != nil {
		return out, err
	}
	if out.VarFiles, err = nonEmptyArrayFlag(cmd, "var-file", "a path to a YAML or dotenv file of variables"); err != nil {
		return out, err
	}
	if out.NoGit, err = cmd.Flags().GetBool("no-git"); err != nil {
		return out, UsageError{Msg: err.Error()}
	}
	if out.StrictVars, err = cmd.Flags().GetBool("strict-vars"); err != nil {
		return out, UsageError{Msg: err.Error()}
	}
	if out.HostEnv, err = cmd.Flags().GetBool("host-env"); err != nil {
		return out, UsageError{Msg: err.Error()}
	}
	out.Environ = os.Environ()

	return out, nil
}

func varValues(args []string) ([]vars.Var, error) {
	out := make([]vars.Var, 0, len(args))
	for _, arg := range args {
		name, value, ok := strings.Cut(arg, "=")
		if !ok || !vars.ValidName(name) {
			return nil, UsageError{Msg: fmt.Sprintf(
				"invalid value %q for --var: a variable is passed as KEY=VAL, KEY matching [A-Za-z_][A-Za-z0-9_]*", arg)}
		}
		out = append(out, vars.Var{
			Name:   name,
			Value:  value,
			Level:  vars.LevelCLI,
			Source: vars.SourceFlag,
			Origin: vars.LevelCLI.String(),
		})
	}

	return out, nil
}
