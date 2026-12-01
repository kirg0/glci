package yamlutil_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/kiril/glci/internal/yamlutil"
)

func TestEntryKeyNodeIsTheKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		key      string
		wantKey  string
		wantKind yamlutil.KeyKind
		want     any
		explicit bool
	}{
		{name: "float", key: "1.5:", wantKey: "1.5", wantKind: yamlutil.KeyNumber, want: float64(1.5)},
		{name: "integer", key: "123:", wantKey: "123", wantKind: yamlutil.KeyNumber, want: uint64(123)},
		{name: "string", key: "a:", wantKey: "a", wantKind: yamlutil.KeyString, want: "a"},
		{name: "quoted number is text", key: `"1.5":`, wantKey: "1.5", wantKind: yamlutil.KeyString, want: "1.5"},
		{name: "explicit string", key: "? x\n:", wantKey: "x", wantKind: yamlutil.KeyString, want: "x", explicit: true},
		{name: "explicit float", key: "? 1.5\n:", wantKey: "1.5", wantKind: yamlutil.KeyNumber, want: float64(1.5), explicit: true},
		{name: "explicit integer", key: "? 123\n:", wantKey: "123", wantKind: yamlutil.KeyNumber, want: uint64(123), explicit: true},
	}
	shapes := []struct {
		name string
		tail string
	}{
		{name: "alone", tail: ""},
		{name: "with a second key", tail: "other: z\n"},
	}
	for _, tt := range tests {
		for _, sh := range shapes {
			t.Run(tt.name+"/"+sh.name, func(t *testing.T) {
				t.Parallel()

				src := tt.key + " v\n" + sh.tail
				entries, isMapping := yamlutil.Mapping("t.yml", nodeOf(t, "t.yml", src))
				if !isMapping || len(entries) == 0 {
					t.Fatalf("the source %q is not a mapping; the case is written wrong", src)
				}
				e := entries[0]
				if e.KeyNode == nil {
					t.Fatalf("entry of %q: KeyNode is nil, want the key's node", src)
				}
				got, ok := yamlutil.Value(e.KeyNode)
				if !ok {
					t.Fatalf("Value(KeyNode) of %q decodes nothing, want %#v", src, tt.want)
				}
				if diff := cmp.Diff(tt.want, got); diff != "" {
					t.Errorf("Value(KeyNode) of %q (-want +got):\n%s", src, diff)
				}
				if s, ok := yamlutil.Scalar(e.KeyNode); !ok || s != tt.wantKey {
					t.Errorf("Scalar(KeyNode) of %q = %q, %v; want %q - the key, not its wrapper", src, s, ok, tt.wantKey)
				}
				if !tt.explicit && (e.Key != tt.wantKey || e.Kind != tt.wantKind) {
					t.Errorf("entry of %q: Key %q, Kind %v; want %q, %v", src, e.Key, e.Kind, tt.wantKey, tt.wantKind)
				}
				if v, ok := yamlutil.Scalar(e.Value); !ok || v != "v" {
					t.Errorf("entry of %q holds %q, %v; want the value v", src, v, ok)
				}
			})
		}
	}
}

func TestExplicitKeyReadsAsTheKeyItIntroduces(t *testing.T) {
	t.Parallel()

	tests := []struct {
		src      string
		wantKey  string
		wantKind yamlutil.KeyKind
	}{
		{src: "? x\n: v\n", wantKey: "x", wantKind: yamlutil.KeyString},
		{src: "? 1.5\n: v\n", wantKey: "1.5", wantKind: yamlutil.KeyNumber},
		{src: "? 123\n: v\nother: z\n", wantKey: "123", wantKind: yamlutil.KeyNumber},
		{src: "? no\n: v\nother: z\n", wantKey: "false", wantKind: yamlutil.KeyBool},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			t.Parallel()

			entries, isMapping := yamlutil.Mapping("t.yml", nodeOf(t, "t.yml", tt.src))
			if !isMapping || len(entries) == 0 {
				t.Fatalf("the source %q is not a mapping; the case is written wrong", tt.src)
			}
			if e := entries[0]; e.Key != tt.wantKey || e.Kind != tt.wantKind {
				t.Errorf("entry of %q: Key %q, Kind %v; want %q, %v", tt.src, e.Key, e.Kind, tt.wantKey, tt.wantKind)
			}
		})
	}
}

func TestEntryBuiltByHandHasNoKeyNode(t *testing.T) {
	t.Parallel()

	if e := (yamlutil.Entry{Key: "a"}); e.KeyNode != nil || e.Kind != yamlutil.KeyString {
		t.Errorf("Entry{Key: \"a\"} = KeyNode %v, Kind %v; want nil, KeyString", e.KeyNode, e.Kind)
	}
}
