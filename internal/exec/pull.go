package exec

import "fmt"

func PullPolicies(flag string) ([]string, error) {
	switch flag {
	case "", "missing":
		return []string{"if-not-present"}, nil
	case "always":
		return []string{"always"}, nil
	case "never":
		return []string{"never"}, nil
	}

	return nil, fmt.Errorf("--pull: unknown value %q, expected %q, %q or %q", flag, "always", "missing", "never")
}
