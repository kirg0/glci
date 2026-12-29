package cli_test

import (
	"fmt"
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
	"github.com/kirg0/glci/internal/events"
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

var referenceEventShapes = map[events.Type]any{
	events.TypeRunStarted:       events.RunStarted{},
	events.TypeFixtureStarted:   events.FixtureStarted{},
	events.TypeProfileStarted:   events.ProfileStarted{},
	events.TypeChecksPlanned:    events.ChecksPlanned{},
	events.TypeCheckStarted:     events.CheckStarted{},
	events.TypeCheckResult:      events.CheckResult{},
	events.TypeChecksFinished:   events.ChecksFinished{},
	events.TypePipelineResolved: events.PipelineResolved{},
	events.TypeHiddenJobListed:  events.HiddenJobListed{},
	events.TypeJobShown:         events.JobShown{},
	events.TypeVariableListed:   events.VariableListed{},
	events.TypeProfileListed:    events.ProfileListed{},
	events.TypeProfileSuggested: events.ProfileSuggested{},
	events.TypeBranchUncovered:  events.BranchUncovered{},
	events.TypeProfileDiff:      events.ProfileDiff{},
	events.TypeBaselineDiff:     events.BaselineDiff{},
	events.TypePathRemoved:      events.PathRemoved{},
	events.TypeSecretListed:     events.SecretListed{},
	events.TypeIncludeListed:    events.IncludeListed{},
	events.TypeJobsSelected:     events.JobsSelected{},
	events.TypeJobStarted:       events.JobStarted{},
	events.TypeJobLog:           events.JobLog{},
	events.TypeJobFinished:      events.JobFinished{},
	events.TypeError:            events.Error{},
	events.TypePipelineFinished: events.PipelineFinished{},
}

const (
	eventsTableHeader = "| Event | When | In `json-brief` |"
	fieldsTableHeader = "| Field | Type | Meaning |"
)

type referenceStream struct {
	events   map[string][]string
	headings []string
	fields   map[string][][]string
}

func tableCells(row string) []string {
	parts := strings.Split(strings.Trim(row, "| "), "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}

	return parts
}

func eventStreamSection(t *testing.T, doc string) referenceStream {
	t.Helper()

	_, rest, found := strings.Cut(doc, "\n## Event stream\n")
	if !found {
		t.Fatalf("%s has no \"## Event stream\" section", referenceFile)
	}
	if before, _, more := strings.Cut(rest, "\n## "); more {
		rest = before
	}

	out := referenceStream{events: map[string][]string{}, fields: map[string][][]string{}}
	heading := regexp.MustCompile("^#### `([a-z_]+)`$")
	event, header := "", ""
	for line := range strings.SplitSeq(rest, "\n") {
		switch {
		case strings.HasPrefix(line, "#"):
			event = ""
			if m := heading.FindStringSubmatch(line); m != nil {
				event = m[1]
				out.headings = append(out.headings, event)
			}
		case !strings.HasPrefix(line, "|"):
			header = ""
		case header == "":
			header = line
		case strings.HasPrefix(line, "|---"):
		case header == eventsTableHeader:
			c := tableCells(line)
			out.events[strings.Trim(c[0], "`")] = c[1:]
		case header == fieldsTableHeader && event != "":
			out.fields[event] = append(out.fields[event], tableCells(line))
		}
	}

	return out
}

func jsonFields(t reflect.Type) map[string]reflect.StructField {
	out := map[string]reflect.StructField{}
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = f
	}

	return out
}

func derefType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	return t
}

func resolveJSONPath(t reflect.Type, path string) (reflect.Type, error) {
	for seg := range strings.SplitSeq(path, ".") {
		if t = derefType(t); t.Kind() != reflect.Struct {
			return nil, fmt.Errorf("%q is not an object before %q", t, seg)
		}
		name, list := strings.CutSuffix(seg, "[]")
		f, ok := jsonFields(t)[name]
		if !ok {
			return nil, fmt.Errorf("%s has no field %q", t, name)
		}
		t = derefType(f.Type)
		if list {
			if t.Kind() != reflect.Slice {
				return nil, fmt.Errorf("%q is not an array", name)
			}
			t = t.Elem()
		}
	}

	return t, nil
}

func jsonTypeName(t reflect.Type) string {
	t = derefType(t)
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int64:
		return "integer"
	case reflect.Struct, reflect.Map:
		return "object"
	case reflect.Slice:
		return "array of " + jsonTypeName(t.Elem()) + "s"
	default:
		return t.Kind().String()
	}
}

type briefRecorder []events.Event

func (r *briefRecorder) Emit(ev events.Event) { *r = append(*r, ev) }

func briefPasses(t *testing.T, typ events.Type, status string) bool {
	t.Helper()

	data := reflect.New(reflect.TypeOf(referenceEventShapes[typ])).Elem()
	if status != "" {
		f, ok := jsonFields(data.Type())["status"]
		if !ok {
			t.Fatalf("`%s` has no status field", typ)
		}
		data.FieldByIndex(f.Index).SetString(status)
	}
	var got briefRecorder
	events.Brief(&got).Emit(events.Event{Schema: events.Schema, Type: typ, Data: data.Interface()})

	return len(got) == 1
}

func codeSpans(s string) []string {
	var out []string
	for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}

	return out
}

func TestReferenceDescribesEveryEvent(t *testing.T) {
	t.Parallel()

	stream := eventStreamSection(t, readReference(t))
	catalog := events.Types()

	t.Run("the shapes of this test cover the catalog", func(t *testing.T) {
		t.Parallel()

		for _, typ := range catalog {
			if _, ok := referenceEventShapes[typ]; !ok {
				t.Errorf("`%s` has no entry in referenceEventShapes", typ)
			}
		}
		if len(referenceEventShapes) != len(catalog) {
			t.Errorf("referenceEventShapes holds %d events, the catalog %d", len(referenceEventShapes), len(catalog))
		}
	})

	t.Run("every event has a row and a field table", func(t *testing.T) {
		t.Parallel()

		var problems []string
		for _, typ := range catalog {
			if _, ok := stream.events[string(typ)]; !ok {
				problems = append(problems, "`"+string(typ)+"`: no row in the events table")
			}
			if len(stream.fields[string(typ)]) == 0 {
				problems = append(problems, "`"+string(typ)+"`: no field table")
			}
		}
		known := func(name string) bool { return slices.Contains(catalog, events.Type(name)) }
		for name := range stream.events {
			if !known(name) {
				problems = append(problems, "`"+name+"`: a row for an event the catalog does not hold")
			}
		}
		for _, name := range stream.headings {
			if !known(name) {
				problems = append(problems, "`"+name+"`: a field table for an event the catalog does not hold")
			}
		}
		if len(problems) > 0 {
			t.Errorf("%s: %d problems in \"Event stream\":\n%s", referenceFile, len(problems), strings.Join(problems, "\n"))
		}
	})

	t.Run("every field is named with its type", func(t *testing.T) {
		t.Parallel()

		var problems []string
		for _, typ := range catalog {
			shape, ok := referenceEventShapes[typ]
			if !ok {
				continue
			}
			root := reflect.TypeOf(shape)
			named := map[string]bool{}
			for _, row := range stream.fields[string(typ)] {
				path := strings.Trim(row[0], "`")
				top, _, _ := strings.Cut(path, ".")
				named[strings.TrimSuffix(top, "[]")] = true
				got, err := resolveJSONPath(root, path)
				if err != nil {
					problems = append(problems, fmt.Sprintf("`%s` `%s`: %v", typ, path, err))

					continue
				}
				if want := jsonTypeName(got); len(row) < 2 || row[1] != want {
					problems = append(problems, fmt.Sprintf("`%s` `%s`: type is %s", typ, path, want))
				}
			}
			for name := range jsonFields(root) {
				if !named[name] {
					problems = append(problems, fmt.Sprintf("`%s` `%s`: no row", typ, name))
				}
			}
		}
		if len(problems) > 0 {
			t.Errorf("%s: %d problems in the field tables:\n%s", referenceFile, len(problems), strings.Join(problems, "\n"))
		}
	})

	t.Run("the json-brief column matches the filter", func(t *testing.T) {
		t.Parallel()

		var problems []string
		for _, typ := range catalog {
			row, ok := stream.events[string(typ)]
			if !ok || len(row) < 2 {
				continue
			}
			switch cell := row[1]; {
			case cell == "yes" || cell == "no":
				if briefPasses(t, typ, "") != (cell == "yes") {
					problems = append(problems, fmt.Sprintf("`%s`: the table says %q", typ, cell))
				}
			case strings.HasPrefix(cell, "only with `status` "):
				kept := codeSpans(strings.TrimPrefix(cell, "only with `status` "))
				var statuses []string
				for _, f := range stream.fields[string(typ)] {
					if f[0] == "`status`" && len(f) > 2 {
						statuses = codeSpans(f[2])
					}
				}
				if len(statuses) == 0 {
					problems = append(problems, fmt.Sprintf("`%s`: no values listed for `status`", typ))
				}
				for _, s := range kept {
					if !slices.Contains(statuses, s) {
						problems = append(problems, fmt.Sprintf("`%s`: keeps status %q that the field table does not list", typ, s))
					}
				}
				for _, s := range statuses {
					if briefPasses(t, typ, s) != slices.Contains(kept, s) {
						problems = append(problems, fmt.Sprintf("`%s` with status %q: the table disagrees with the filter", typ, s))
					}
				}
			default:
				problems = append(problems, fmt.Sprintf("`%s`: %q is neither yes, no nor \"only with `status` ...\"", typ, cell))
			}
		}
		if len(problems) > 0 {
			t.Errorf("%s: %d problems in the json-brief column:\n%s", referenceFile, len(problems), strings.Join(problems, "\n"))
		}
	})
}
