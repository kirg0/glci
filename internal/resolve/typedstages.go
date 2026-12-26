package resolve

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kirg0/glci/internal/errs"
	"github.com/kirg0/glci/internal/model"
	"github.com/kirg0/glci/internal/yamlutil"
)

const textParallelNumber = `config cannot use "parallel: <number>".`

const textMatrixVariables = "config should be a hash of key value pairs, value can be an array"

const matrixKey = "matrix"

func (t *typer) parallelBounds(fields []yamlutil.Entry, loc string, at errs.Position) {
	field, written := writes(fields, parallelKey)
	if !written {
		return
	}
	if _, isMapping := t.files.Mapping(t.file, field.Value); isMapping {
		return
	}
	v, ok := yamlutil.Value(field.Value)
	if !ok || v == nil {
		return
	}

	text := textParallelForm
	if numericValue(v) {
		text = attributeText("config", numericality(v, 1, t.target.MatrixLimit()))
	}
	if text != "" {
		t.diags.Add(errs.New(checkSchema, at, serverText(locate(loc, parallelKey), text)))
	}
}

func numericValue(v any) bool {
	if _, isFloat := v.(float64); isFloat {
		return true
	}
	_, isInteger := integerValue(v)

	return isInteger
}

func (t *typer) parallelMatrix(fields []yamlutil.Entry, loc string, at errs.Position) {
	field, written := writes(fields, parallelKey)
	if !written {
		return
	}
	entries, isMapping := t.files.Mapping(t.file, field.Value)
	if !isMapping {
		return
	}
	matrix, hasMatrix := writes(entries, matrixKey)
	if !hasMatrix {
		t.diags.Add(errs.New(checkSchema, at, serverText(locate(loc, parallelKey), textMissingKeys+matrixKey)))

		return
	}
	t.matrixVariables(matrix, locate(locate(loc, parallelKey), matrixKey))

	limit := t.target.MatrixLimit()
	if matrixSize(matrixOf(t.fileOf(matrix.Value), matrix.Value)) <= limit {
		return
	}
	t.diags.Add(errs.New(checkSchema, position(matrix.Pos), serverText(locate(locate(loc, parallelKey), matrixKey),
		"config generates too many jobs (maximum is "+strconv.Itoa(limit)+")")))
}

func (t *typer) matrixVariables(matrix yamlutil.Entry, loc string) {
	items, _ := yamlutil.Sequence(matrix.Value)
	for _, item := range items {
		variables, _ := t.files.Mapping(t.fileOf(item), item)
		for _, variable := range variables {
			_, refused := refusedKey(variable, variablesKey)
			if refused || !matrixValue(variable.Value) {
				t.diags.Add(errs.New(checkSchema, position(variable.Pos), serverText(locate(loc, variablesKey), textMatrixVariables)))

				break
			}
		}
	}
}

func matrixValue(n yamlutil.Node) bool {
	v, ok := yamlutil.Value(n)
	if !ok {
		return true
	}
	list, isList := v.([]any)
	if !isList {
		return textOrInteger(v)
	}

	return !slices.ContainsFunc(list, func(item any) bool { return !textOrInteger(item) })
}

func textOrInteger(v any) bool {
	if _, isText := v.(string); isText {
		return true
	}
	_, isInteger := integerValue(v)

	return isInteger
}

func (t *typer) bridgeParallel(fields []yamlutil.Entry, loc string, at errs.Position) {
	field, written := writes(fields, parallelKey)
	if !written {
		return
	}
	if v, ok := yamlutil.Value(field.Value); ok && numericValue(v) {
		t.diags.Add(errs.New(checkSchema, at, serverText(locate(loc, parallelKey), textParallelNumber)))
	}
}

func keyPos(fields []yamlutil.Entry, key string, at yamlutil.Pos) errs.Position {
	for _, field := range fields {
		if field.Key == key {
			return position(field.Pos)
		}
	}

	return position(at)
}

func (t *typer) recordStage(name string, fields []yamlutil.Entry) {
	for _, field := range fields {
		if field.Key != "stage" {
			continue
		}
		if t.stageAt == nil {
			t.stageAt = make(map[string]errs.Position)
		}
		t.stageAt[name] = position(field.Pos)

		return
	}
}

func (t *typer) stages(pipe *model.Pipeline) {
	var items []yamlutil.Node
	if t.stagesList != nil {
		items = stageItems(t.stagesList.Value)
	}

	used := make(map[string]bool)
	for _, name := range pipe.Order {
		job := pipe.Jobs[name]
		if job == nil || strings.HasPrefix(name, ".") {
			continue
		}
		used[job.Stage] = true
	}

	t.stageNotes(items, used)
}

func (t *typer) undeclaredStage(rj *model.ResolvedJob, available []string, diags *errs.List) {
	stage := rj.Stage
	if slices.Contains(available, stage) {
		return
	}
	at, ok := t.stageAt[rj.Job.Name]
	if !ok {
		at = jobPos(rj.Job)
	}
	diags.Add(errs.New(checkStages, at, fmt.Sprintf(
		"%s job: chosen stage %s does not exist; available stages are %s",
		rj.Name, stage, strings.Join(available, ", "))))
}

// Only edges written at the top level move to the ends: the server takes them off before it flattens nested lists
func (t *typer) availableStages(composed []string) []string {
	if t.stagesList == nil || len(composed) == 0 {
		return composed
	}
	items, isSequence := yamlutil.Sequence(t.stagesList.Value)
	if !isSequence {
		return composed
	}

	out := []string{edgePre}
	for _, item := range items {
		name, isScalar := yamlutil.Scalar(item)
		switch {
		case isScalar && (name == edgePre || name == edgePost):
		case isScalar:
			out = append(out, name)
		default:
			out = append(out, stageNames(item)...)
		}
	}

	return append(out, edgePost)
}

func (t *typer) stageNotes(items []yamlutil.Node, used map[string]bool) {
	seen := make(map[string]bool, len(items))
	repeated := make(map[string]bool)
	for _, item := range items {
		name, ok := yamlutil.Scalar(item)
		if !ok || name == edgePre || name == edgePost {
			continue
		}
		at := position(t.files.NodePos(t.file, item))
		switch {
		case !seen[name]:
			seen[name] = true
			if !used[name] {
				t.warns.Add(errs.Newf(checkStages, at, "stages: stage %s is declared but no job uses it", name))
			}
		case !repeated[name]:
			repeated[name] = true
			t.warns.Add(errs.Newf(checkStages, at, "stages: stage %s is declared more than once; GitLab keeps the first", name))
		}
	}
}

func uniqueNames(list []string) []string {
	seen := make(map[string]bool, len(list))
	out := make([]string, 0, len(list))
	for _, s := range list {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}

	return out
}
