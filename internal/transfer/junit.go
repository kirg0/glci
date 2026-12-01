package transfer

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/kiril/glci/internal/fsguard"
)

const (
	JUnitSuccess = "success"
	JUnitFailed  = "failed"
	JUnitError   = "error"
	JUnitSkipped = "skipped"
)

const junitParseFailed = "JUnit XML parsing failed: "

const JUnitMaxFileSize int64 = 100 << 20

const junitTooLarge = "JUnit data parsing failed: the file is larger than 100 MiB"

type JUnitCase struct {
	Classname string `json:"classname"`
	Name      string `json:"name"`
	File      string `json:"file,omitempty"`
	Time      string `json:"time,omitempty"`
	Status    string `json:"status"`
	Message   string `json:"message,omitempty"`
	Text      string `json:"text,omitempty"`
	SystemOut string `json:"system_out,omitempty"`
	SystemErr string `json:"system_err,omitempty"`
}

type JUnitReport struct {
	Cases      []JUnitCase `json:"cases"`
	SuiteError string      `json:"suite_error,omitempty"`
}

func (r JUnitReport) Empty() bool {
	return len(r.Cases) == 0 && r.SuiteError == ""
}

func CollectJUnit(root string, patterns []string) (Collected, error) {
	return collectReport("junit", root, patterns)
}

// A file that does not parse sets the suite error, the last one winning as GitLab's set_suite_error does
func ReadJUnit(root string, names []string) (JUnitReport, []string, error) {
	return readJUnit(root, names, JUnitMaxFileSize)
}

func readJUnit(root string, names []string, limit int64) (JUnitReport, []string, error) {
	var rep JUnitReport
	if len(names) == 0 {
		return rep, nil, nil
	}
	absRoot, err := fsguard.ResolveInRepo(root, ".")
	if err != nil {
		return rep, nil, fmt.Errorf("junit: %w", err)
	}
	r, err := os.OpenRoot(absRoot)
	if err != nil {
		return rep, nil, fmt.Errorf("junit: %w", err)
	}
	defer func() { _ = r.Close() }()

	var warnings []string
	for _, name := range names {
		data, err := readLimited(r, filepath.FromSlash(name), limit)
		if err != nil {
			return JUnitReport{}, warnings, fmt.Errorf("junit %q: %w", name, err)
		}
		if int64(len(data)) > limit {
			rep.SuiteError = junitTooLarge
			warnings = append(warnings, name+": "+rep.SuiteError)

			continue
		}
		cases, err := ParseJUnit(data)
		if err != nil {
			rep.SuiteError = junitParseFailed + err.Error()
			warnings = append(warnings, name+": "+rep.SuiteError)

			continue
		}
		rep.Cases = append(rep.Cases, cases...)
	}

	return rep, warnings, nil
}

func readLimited(r *os.Root, name string, limit int64) ([]byte, error) {
	f, err := r.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	return io.ReadAll(io.LimitReader(f, limit+1))
}

type junitNode struct {
	XMLName  xml.Name
	Attrs    []xml.Attr  `xml:",any,attr"`
	Text     string      `xml:",chardata"`
	Children []junitNode `xml:",any"`
}

func (n *junitNode) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}

	return ""
}

func (n *junitNode) child(name string) *junitNode {
	for i := range n.Children {
		if n.Children[i].XMLName.Local == name {
			return &n.Children[i]
		}
	}

	return nil
}

// A declared encoding other than UTF-8 fails: the decoder has no CharsetReader
func ParseJUnit(data []byte) ([]JUnitCase, error) {
	var root junitNode
	if err := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte(dotenvBOM)))).Decode(&root); err != nil {
		return nil, err
	}
	switch root.XMLName.Local {
	case "testsuites", "testsuite":
		return junitCases(&root, nil), nil
	default:
		return nil, nil
	}
}

// Gitlab::Ci::Parsers::Test::Junit#all_cases reads Hash.from_xml, which groups children by name: a node's own testcases come before its nested testsuites
func junitCases(node *junitNode, out []JUnitCase) []JUnitCase {
	for i := range node.Children {
		if node.Children[i].XMLName.Local == "testcase" {
			out = append(out, junitCase(&node.Children[i]))
		}
	}
	for i := range node.Children {
		if node.Children[i].XMLName.Local == "testsuite" {
			out = junitCases(&node.Children[i], out)
		}
	}

	return out
}

func junitCase(n *junitNode) JUnitCase {
	c := JUnitCase{
		Classname: n.attr("classname"),
		Name:      n.attr("name"),
		File:      n.attr("file"),
		Time:      n.attr("time"),
		Status:    JUnitSuccess,
	}
	for _, status := range []string{JUnitFailed, JUnitError, JUnitSkipped} {
		element := status
		if status == JUnitFailed {
			element = "failure"
		}
		if e := n.child(element); e != nil {
			c.Status, c.Message, c.Text = status, e.attr("message"), e.Text

			break
		}
	}
	if e := n.child("system-out"); e != nil {
		c.SystemOut = e.Text
	}
	if e := n.child("system-err"); e != nil {
		c.SystemErr = e.Text
	}

	return c
}
