package cli_test

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/kirg0/glci/internal/check"
	"github.com/kirg0/glci/internal/cli"
	"github.com/kirg0/glci/internal/config"
)

const referenceFile = "../../REFERENCE.md"

func readReference(t *testing.T) string {
	t.Helper()

	src, err := os.ReadFile(referenceFile)
	if err != nil {
		t.Fatalf("reading the command reference: %v", err)
	}

	return string(src)
}

func commandsOf(root *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if sub.Name() == "help" || sub.Name() == "completion" {
				continue
			}
			out = append(out, sub)
			walk(sub)
		}
	}
	walk(root)

	return out
}

func TestReferenceNamesEveryFlag(t *testing.T) {
	t.Parallel()

	doc := readReference(t)
	root := cli.NewRootCommand()

	registered := map[string]bool{"help": true}
	collect := func(set *pflag.FlagSet) {
		set.VisitAll(func(f *pflag.Flag) { registered[f.Name] = true })
	}
	collect(root.PersistentFlags())
	collect(root.LocalFlags())
	for _, c := range commandsOf(root) {
		collect(c.LocalFlags())
	}

	t.Run("every registered flag is written down", func(t *testing.T) {
		t.Parallel()

		var missing []string
		for _, spec := range cli.Flags() {
			if !strings.Contains(doc, "`--"+spec.Name+"`") {
				missing = append(missing, "`--"+spec.Name+"`")
			}
			if spec.Shorthand != "" && !strings.Contains(doc, "`-"+spec.Shorthand+"`") {
				missing = append(missing, "`-"+spec.Shorthand+"` (shorthand of --"+spec.Name+")")
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s lacks %d flag mentions:\n%s", referenceFile, len(missing), strings.Join(missing, "\n"))
		}
	})

	t.Run("every written flag is registered", func(t *testing.T) {
		t.Parallel()

		var unknown []string
		for _, m := range regexp.MustCompile("`--([a-z][a-z-]*)`").FindAllStringSubmatch(doc, -1) {
			if !registered[m[1]] && !slices.Contains(unknown, "`--"+m[1]+"`") {
				unknown = append(unknown, "`--"+m[1]+"`")
			}
		}
		if len(unknown) > 0 {
			t.Errorf("%s names flags that no command registers:\n%s", referenceFile, strings.Join(unknown, "\n"))
		}
	})
}

func TestReferenceNamesEveryCommand(t *testing.T) {
	t.Parallel()

	doc := readReference(t)

	var missing []string
	for _, c := range commandsOf(cli.NewRootCommand()) {
		path := strings.TrimPrefix(c.CommandPath(), "glci ")
		if !regexp.MustCompile("`glci " + regexp.QuoteMeta(path) + "[` ]").MatchString(doc) {
			missing = append(missing, "`glci "+path+"`")
		}
	}
	if len(missing) > 0 {
		t.Errorf("%s lacks %d commands:\n%s", referenceFile, len(missing), strings.Join(missing, "\n"))
	}
}

func yamlLeaves(t reflect.Type, prefix string, out *[]string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	leaf := func() { *out = append(*out, prefix) }
	if hasUnmarshalYAML(t) {
		leaf()

		return
	}

	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			tag := f.Tag.Get("yaml")
			if !f.IsExported() || tag == "" || tag == "-" {
				continue
			}
			path := tag
			if prefix != "" {
				path = prefix + "." + tag
			}
			yamlLeaves(f.Type, path, out)
		}
	case reflect.Map:
		elem := t.Elem()
		for elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		if elem.Kind() == reflect.Struct {
			yamlLeaves(elem, prefix+".<name>", out)

			return
		}
		leaf()
	case reflect.Slice:
		elem := t.Elem()
		for elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		if elem.Kind() == reflect.Struct {
			yamlLeaves(elem, prefix+"[]", out)

			return
		}
		leaf()
	default:
		leaf()
	}
}

func hasUnmarshalYAML(t reflect.Type) bool {
	want := reflect.TypeFor[func([]byte) error]()
	for _, candidate := range []reflect.Type{t, reflect.PointerTo(t)} {
		if m, ok := candidate.MethodByName("UnmarshalYAML"); ok {
			if m.Type.NumIn() == 2 && m.Type.In(1) == want.In(0) && m.Type.NumOut() == 1 && m.Type.Out(0) == want.Out(0) {
				return true
			}
		}
	}

	return false
}

func TestYAMLLeavesOfTheWalker(t *testing.T) {
	t.Parallel()

	var got []string
	yamlLeaves(reflect.TypeFor[config.Config](), "", &got)
	for _, want := range []string{
		"version", "gitlab.url", "includes[].tls.ca_file", "variables.<name>.default",
		"template.fixtures[].base_ref", "template.fixtures[].variables", "profiles.<name>.variables", "template.inputs",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("leaves of config.Config lack %q: the walker misses a shape of the structure", want)
		}
	}

	var local []string
	yamlLeaves(reflect.TypeFor[config.Local](), "", &local)
	if !slices.Contains(local, "allow_secret_hosts") {
		t.Errorf("leaves of config.Local = %v, want allow_secret_hosts as one leaf: a map of non-structs", local)
	}
}

func TestReferenceNamesEveryConfigKey(t *testing.T) {
	t.Parallel()

	doc := readReference(t)

	var paths []string
	yamlLeaves(reflect.TypeFor[config.Config](), "", &paths)
	yamlLeaves(reflect.TypeFor[config.Local](), "", &paths)

	var missing []string
	for _, p := range paths {
		if !strings.Contains(doc, "`"+p+"`") {
			missing = append(missing, "`"+p+"`")
		}
	}
	if len(missing) > 0 {
		t.Errorf("%s lacks %d of %d configuration keys:\n%s", referenceFile, len(missing), len(paths), strings.Join(missing, "\n"))
	}
}

func checksSection(t *testing.T, doc string) []string {
	t.Helper()

	_, rest, found := strings.Cut(doc, "\n## Checks\n")
	if !found {
		t.Fatalf("%s has no \"## Checks\" section", referenceFile)
	}
	if before, _, more := strings.Cut(rest, "\n## "); more {
		rest = before
	}
	var rows []string
	for line := range strings.SplitSeq(rest, "\n") {
		if strings.HasPrefix(line, "|") {
			rows = append(rows, line)
		}
	}

	return rows
}

func TestReferenceNamesEveryCheck(t *testing.T) {
	t.Parallel()

	rows := checksSection(t, readReference(t))

	cells := func(row string) []string {
		parts := strings.Split(strings.Trim(row, "| "), "|")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}

		return parts
	}

	t.Run("every check has a row with its severity", func(t *testing.T) {
		t.Parallel()

		var problems []string
		for _, spec := range check.Catalog() {
			found := false
			for _, row := range rows {
				c := cells(row)
				if strings.Contains(c[0], "`"+string(spec.ID)+"`") {
					found = true
					if !slices.Contains(c[1:], spec.Severity.String()) {
						problems = append(problems, "`"+string(spec.ID)+"`: row has no severity cell "+spec.Severity.String())
					}
				}
			}
			if !found {
				problems = append(problems, "`"+string(spec.ID)+"`: no table row")
			}
		}
		if len(problems) > 0 {
			t.Errorf("%s: %d problems in the checks table:\n%s", referenceFile, len(problems), strings.Join(problems, "\n"))
		}
	})

	t.Run("every row names a registered check", func(t *testing.T) {
		t.Parallel()

		known := map[string]bool{}
		for _, id := range check.IDs() {
			known[string(id)] = true
		}
		var unknown []string
		for _, row := range rows {
			for _, m := range regexp.MustCompile("`([a-z][a-z0-9_]*(?:\\.[a-z0-9_]+)+)`").FindAllStringSubmatch(cells(row)[0], -1) {
				if !known[m[1]] {
					unknown = append(unknown, "`"+m[1]+"`")
				}
			}
		}
		if len(unknown) > 0 {
			t.Errorf("%s names checks the catalog does not hold:\n%s", referenceFile, strings.Join(unknown, "\n"))
		}
	})
}
