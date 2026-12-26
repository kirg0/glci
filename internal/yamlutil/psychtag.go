package yamlutil

import (
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

const (
	referenceTag = "!reference"
	strTag       = "!!str"
	coreTag      = "!!"
	coreTagURI   = "tag:yaml.org,2002:"
	hashClass    = "Hash"
)

const (
	textDisallowedClass = "Tried to load unspecified class: "
	textInvalidSyntax   = "Invalid YAML syntax"
	textCollectionKey   = "YAML syntax error: found an invalid key for this map"
)

type refusal struct {
	at     *token.Token
	text   string
	server bool
}

func classRefusal(at *token.Token, class string) refusal {
	return refusal{at: at, text: textDisallowedClass + class, server: true}
}

func syntaxRefusal(at *token.Token) refusal {
	return refusal{at: at, text: textInvalidSyntax, server: true}
}

type tagAction int

const (
	tagIgnored tagAction = iota
	tagText
	tagBase64
	tagFloat
	tagSymbol
	tagRefused
	tagRefusedByText
	tagInvalid
	tagScalarOnly
)

type tagRule struct {
	action tagAction
	class  string
}

type tagRules struct {
	scalar, sequence, mapping map[string]tagRule
}

// Psych 5.3.1, visitors/to_ruby.rb. A key with a trailing colon takes the class after it, and an own class is the default for an empty one
func psychTags() tagRules {
	return tagRules{
		scalar: map[string]tagRule{
			strTag:                    {action: tagText},
			"!str":                    {action: tagText},
			"!ruby/string":            {action: tagText},
			"!str:":                   {action: tagRefused},
			"!ruby/string:":           {action: tagRefused},
			"!!binary":                {action: tagBase64},
			"!binary":                 {action: tagBase64},
			"!!float":                 {action: tagFloat},
			"!float":                  {action: tagFloat},
			"!ruby/symbol":            {action: tagSymbol},
			"!ruby/sym":               {action: tagSymbol},
			"!ruby/regexp":            {action: tagRefused, class: "Regexp"},
			"!ruby/range":             {action: tagRefused, class: "Range"},
			"!ruby/class":             {action: tagRefusedByText},
			"!ruby/module":            {action: tagRefusedByText},
			"!ruby/object:BigDecimal": {action: tagRefused, class: "BigDecimal"},
			"!ruby/object:DateTime":   {action: tagRefused, class: "DateTime"},
			"!ruby/object:Complex":    {action: tagRefused, class: "Complex"},
			"!ruby/object:Rational":   {action: tagRefused, class: "Rational"},
		},
		sequence: map[string]tagRule{
			"!!omap":       {action: tagInvalid},
			"!omap":        {action: tagInvalid},
			"!seq:":        {action: tagRefused},
			"!ruby/array:": {action: tagRefused},
		},
		mapping: map[string]tagRule{
			strTag:               {action: tagScalarOnly},
			"!str":               {action: tagScalarOnly},
			"!ruby/string":       {action: tagScalarOnly},
			"!str:":              {action: tagRefused},
			"!ruby/string:":      {action: tagRefused},
			"!!set":              {action: tagRefused, class: "Psych::Set"},
			"!set":               {action: tagRefused, class: "Psych::Set"},
			"!!omap":             {action: tagRefused, class: "Psych::Omap"},
			"!omap":              {action: tagRefused, class: "Psych::Omap"},
			"!ruby/range":        {action: tagRefused, class: "Range"},
			"!ruby/struct":       {action: tagRefused, class: "Struct"},
			"!ruby/struct:":      {action: tagRefused, class: "Struct"},
			"!ruby/data":         {action: tagRefused, class: "Data"},
			"!ruby/data:":        {action: tagRefused, class: "Data"},
			"!ruby/object":       {action: tagRefused, class: "Object"},
			"!ruby/object:":      {action: tagRefused, class: "Object"},
			"!ruby/object:Hash":  {action: tagIgnored},
			"!ruby/exception":    {action: tagRefused, class: "Exception"},
			"!ruby/exception:":   {action: tagRefused, class: "Exception"},
			"!ruby/array:":       {action: tagRefused},
			"!ruby/hash:":        {action: tagRefused},
			"!map:":              {action: tagRefused},
			"!ruby/marshalable:": {action: tagRefused},
		},
	}
}

func ruleFor(rules map[string]tagRule, name string) tagRule {
	if rule, known := rules[name]; known {
		return rule
	}
	base, class, named := strings.Cut(name, ":")
	if !named {
		return tagRule{}
	}
	rule := rules[base+":"]
	if class != "" {
		rule.class = class
	}

	return rule
}

func tagOf(n *ast.TagNode) string {
	name := tagName(n)
	if uri, verbatim := strings.CutPrefix(name, "!<"); verbatim {
		name = strings.TrimSuffix(uri, ">")
	}
	if core, isCore := strings.CutPrefix(name, coreTagURI); isCore {
		name = coreTag + core
	}

	return name
}

func (r *psychReader) tagged(n *ast.TagNode) ast.Node {
	name := tagOf(n)
	if r.asWritten || name == referenceTag {
		if name == referenceTag && n.Start != nil && n.Start.Value != referenceTag {
			n.Start = retoken(n.Start, n.Start.Type, referenceTag, n.Start)
		}
		if _, isScalar := unwrap(n.Value).(ast.ScalarNode); !isScalar {
			n.Value = r.node(n.Value)
		} else if anchor, isAnchor := n.Value.(*ast.AnchorNode); isAnchor {
			r.anchors[anchorName(anchor)] = anchored{node: anchor.Value}
		}

		return n
	}
	if anchor, isAnchor := n.Value.(*ast.AnchorNode); isAnchor {
		anchor.Value = r.apply(name, n.Start, anchor.Value)
		r.anchors[anchorName(anchor)] = anchored{node: anchor.Value}

		return anchor
	}

	return r.apply(name, n.Start, n.Value)
}

func (r *psychReader) apply(name string, at *token.Token, n ast.Node) ast.Node {
	switch n.(type) {
	case *ast.MappingNode, *ast.MappingValueNode:
		r.check(ruleFor(r.tags.mapping, name), at)

		return r.node(n)
	case *ast.SequenceNode:
		r.check(ruleFor(r.tags.sequence, name), at)

		return r.node(n)
	case *ast.AliasNode, *ast.TagNode, *ast.AnchorNode:
		return r.node(n)
	case nil:
		n = plainNode("", at)
	}

	return r.applyScalar(ruleFor(r.tags.scalar, name), at, n)
}

func (r *psychReader) check(rule tagRule, at *token.Token) {
	switch rule.action {
	case tagRefused:
		if rule.class != "" {
			r.refuse(classRefusal(at, rule.class))
		}
	case tagInvalid:
		r.refuse(syntaxRefusal(at))
	case tagScalarOnly:
		r.refuse(refusal{at: at, text: "the tag " + at.Value + " takes a scalar, not a mapping"})
	}
}

func (r *psychReader) applyScalar(rule tagRule, at *token.Token, n ast.Node) ast.Node {
	text, tk := sourceText(n), n.GetToken()
	switch rule.action {
	case tagText:
		return quotedNode(text, tk)
	case tagBase64:
		return quotedNode(unpackBase64(text), tk)
	case tagSymbol:
		return plainNode(":"+text, tk)
	case tagFloat:
		return r.float(text, at, tk)
	case tagRefusedByText:
		if text != "" {
			r.refuse(classRefusal(at, text))
		}
	default:
		r.check(rule, at)
	}

	return r.plain(text, at, tk)
}

func (r *psychReader) plain(text string, at, tk *token.Token) ast.Node {
	if text == "" {
		return ast.Null(restate(tk, token.NullType, ""))
	}

	return r.scalar(plainNode(text, tk), at)
}

var rubyFloatText = regexp.MustCompile(`^[-+]?(?:\d+(?:_\d+)*(?:\.\d+(?:_\d+)*)?|\.\d+(?:_\d+)*)(?:[eE][-+]?\d+(?:_\d+)*)?$`)

func (r *psychReader) float(text string, at, tk *token.Token) ast.Node {
	read := r.plain(text, at, tk)
	switch v := read.(type) {
	case *ast.FloatNode, *ast.InfinityNode, *ast.NanNode:
		return read
	case *ast.IntegerNode:
		digits, _ := IntegerText(v.Value)
		f, _ := strconv.ParseFloat(digits, 64)

		return doubleNode(tk, f)
	case *ast.StringNode:
		if symbolLike(v) {
			break
		}
		written := strings.Trim(text, " \t\n\v\f\r")
		if !rubyFloatText.MatchString(written) {
			r.refuse(syntaxRefusal(at))

			return read
		}
		f, _ := strconv.ParseFloat(strings.ReplaceAll(written, "_", ""), 64)

		return doubleNode(tk, f)
	}
	r.refuse(refusal{at: at, text: "the tag " + at.Value + " takes a number, not an empty value, a boolean or a symbol"})

	return read
}

func doubleNode(tk *token.Token, f float64) ast.Node {
	if math.IsInf(f, 0) {
		return infinityNode(tk, f)
	}

	return floatNode(tk, f)
}

// Ruby's String#unpack("m"): a foreign character is skipped, and = ends the text from the third sextet of a group on
func unpackBase64(text string) string {
	out := make([]byte, 0, len(text)/4*3+3)
	var group [4]byte
	n := 0
	for i := range len(text) {
		sextet, known := base64Sextet(text[i])
		if !known {
			if text[i] == '=' && n >= 2 {
				break
			}

			continue
		}
		group[n] = sextet
		n++
		if n == len(group) {
			out = append(out, group[0]<<2|group[1]>>4, group[1]<<4|group[2]>>2, group[2]<<6|group[3])
			n = 0
		}
	}
	if n >= 2 {
		out = append(out, group[0]<<2|group[1]>>4)
	}
	if n == 3 {
		out = append(out, group[1]<<4|group[2]>>2)
	}

	return string(out)
}

func base64Sextet(c byte) (byte, bool) {
	switch {
	case c >= 'A' && c <= 'Z':
		return c - 'A', true
	case c >= 'a' && c <= 'z':
		return c - 'a' + 26, true
	case c >= '0' && c <= '9':
		return c - '0' + 52, true
	case c == '+':
		return 62, true
	case c == '/':
		return 63, true
	default:
		return 0, false
	}
}

func IntegerText(value any) (string, bool) {
	switch v := value.(type) {
	case int:
		return strconv.Itoa(v), true
	case int64:
		return strconv.FormatInt(v, 10), true
	case uint64:
		return strconv.FormatUint(v, 10), true
	case *big.Int:
		return v.String(), true
	default:
		return "", false
	}
}
