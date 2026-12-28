package secrets_test

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/kirg0/glci/internal/secrets"
)

type sink struct {
	buf    bytes.Buffer
	closes int
	err    error
}

func (s *sink) Write(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	return s.buf.Write(p)
}

func (s *sink) Close() error {
	s.closes++
	return nil
}

type constructor func(io.WriteCloser) io.WriteCloser

func streamParts(t *testing.T, ctor constructor, parts []string) string {
	t.Helper()

	s := &sink{}
	w := ctor(s)
	for _, part := range parts {
		n, err := w.Write([]byte(part))
		if err != nil {
			t.Fatalf("Write(%q): %v", part, err)
		}
		if n != len(part) {
			t.Fatalf("Write(%q) = %d, want %d", part, n, len(part))
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if s.closes != 1 {
		t.Fatalf("underlying Close called %d times, want 1", s.closes)
	}
	return s.buf.String()
}

func checkStream(t *testing.T, ctor constructor, input, want, why string) {
	t.Helper()

	parts := strings.Split(input, "|")
	whole := strings.ReplaceAll(input, "|", "")

	got := streamParts(t, ctor, parts)
	if got != want {
		t.Errorf("parts %q:\n got  %q\n want %q\n why: %s", parts, got, want, why)
	}
	if again := streamParts(t, ctor, parts); again != got {
		t.Errorf("second run differs:\n first  %q\n second %q", got, again)
	}
	if single := streamParts(t, ctor, []string{whole}); single != want {
		t.Errorf("single write %q:\n got  %q\n want %q\n why: %s", whole, single, want, why)
	}
	for i := 1; i < len(whole); i++ {
		if !utf8.RuneStart(whole[i]) {
			continue
		}
		if split := streamParts(t, ctor, []string{whole[:i], whole[i:]}); split != want {
			t.Errorf("split at %d (%q|%q):\n got  %q\n want %q\n why: %s", i, whole[:i], whole[i:], split, want, why)
		}
	}
}

func urlCtor(w io.WriteCloser) io.WriteCloser {
	return secrets.NewURLSanitizer(w)
}

func tokenCtor(prefixes []string) constructor {
	return func(w io.WriteCloser) io.WriteCloser {
		return secrets.NewTokenSanitizer(w, slices.Clone(prefixes))
	}
}

func logCtor(values []string, maskAll bool) constructor {
	return func(w io.WriteCloser) io.WriteCloser {
		return secrets.NewLogWriter(w, slices.Clone(values), maskAll)
	}
}

func withDefaults(extra ...string) []string {
	return append(slices.Clone(extra), secrets.DefaultTokenPrefixes(true)...)
}

var allDefaultPrefixes = []string{
	"glpat-", "gloas-", "gldt-", "glrt-", "glcbt-", "glrtr-", "glptt-", "glft-",
	"glimt-", "glagent-", "glsoat-", "glffct-", "_gitlab_session=", "gltok-",
}

func TestDefaultTokenPrefixes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		maskAll bool
		want    []string
		why     string
	}{
		{"flag off", false, []string{"glpat-"}, "only the personal access token prefix is always masked"},
		{"flag on", true, allDefaultPrefixes, "personal access token prefix plus the thirteen listed in the runner"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := secrets.DefaultTokenPrefixes(tc.maskAll)
			if diff := cmp.Diff(tc.want, got, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
				t.Errorf("DefaultTokenPrefixes(%v) mismatch (-want +got):\n%s\nwhy: %s", tc.maskAll, diff, tc.why)
			}
		})
	}
}

func TestURLSanitizer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  string
		why   string
	}{
		{
			"unrelated key",
			"no escaping at all http://example.org/?test=foobar",
			"no escaping at all http://example.org/?test=foobar",
			"only the six known keys are masked",
		},
		{
			"separators glued together",
			"multiple: &private_token=hello &?x-amz-security-token=hello &?x-amz-security-token=hello ?x-amz-security?x-amz-security-token=hello",
			"multiple: &private_token=[MASKED] &?x-amz-security-token=[MASKED] &?x-amz-security-token=[MASKED] ?x-amz-security?x-amz-security-token=[MASKED]",
			"a second separator restarts key matching",
		},
		{
			"key longer than any known key",
			"above known key size: http://example.org/?this-is-a-really-really-long-key-name=foobar",
			"above known key size: http://example.org/?this-is-a-really-really-long-key-name=foobar",
			"over-long keys are abandoned without being masked",
		},
		{
			"url at the start",
			"http://example.com/?private_token=deadbeef sensitive URL at the start",
			"http://example.com/?private_token=[MASKED] sensitive URL at the start",
			"space ends the value",
		},
		{
			"url at the end",
			"a sensitive URL at the end http://example.com/?authenticity_token=deadbeef",
			"a sensitive URL at the end http://example.com/?authenticity_token=[MASKED]",
			"value running to the end of the stream is masked on Close",
		},
		{
			"url in the middle",
			"a sensitive URL http://example.com/?rss_token=deadbeef in the middle",
			"a sensitive URL http://example.com/?rss_token=[MASKED] in the middle",
			"rss_token is one of the six keys",
		},
		{
			"mixed case key",
			"a sensitive URL http://example.com/?X-AMZ-sigNATure=deadbeef with mixed case",
			"a sensitive URL http://example.com/?X-AMZ-sigNATure=[MASKED] with mixed case",
			"keys are matched case-insensitively",
		},
		{
			"second param",
			"a sensitive URL http://example.com/?param=second&x-amz-credential=deadbeef second param",
			"a sensitive URL http://example.com/?param=second&x-amz-credential=[MASKED] second param",
			"ampersand opens a key like question mark does",
		},
		{
			"two sensitive params",
			"a sensitive URL http://example.com/?rss_token=hide&x-amz-credential=deadbeef both params",
			"a sensitive URL http://example.com/?rss_token=[MASKED]&x-amz-credential=[MASKED] both params",
			"ampersand ends the first value and opens the next key",
		},
		{
			"long value",
			"a long sensitive URL http://example.com/?x-amz-credential=abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz0123456789",
			"a long sensitive URL http://example.com/?x-amz-credential=[MASKED]",
			"no length limit on the value",
		},
		{
			"value of 8 KiB",
			"a really long sensitive URL http://example.com/?x-amz-credential=" + strings.Repeat("0", 8*1024) + " that is still scrubbed",
			"a really long sensitive URL http://example.com/?x-amz-credential=[MASKED] that is still scrubbed",
			"masking mode survives any number of bytes",
		},
		{
			"split across packets",
			"spl|it sensit|ive UR|L http://example.com/?x-amz-cred|ential=abcdefghij|klmnopqrstuvwxyz01234567",
			"split sensitive URL http://example.com/?x-amz-credential=[MASKED]",
			"key and value spread over packets",
		},
		{
			"newline ends the value",
			"newline: http://example.com/?x-amz-credential=abc\nhttp://example.com/?x-amz-credential=abc",
			"newline: http://example.com/?x-amz-credential=[MASKED]\nhttp://example.com/?x-amz-credential=[MASKED]",
			"newline is whitespace",
		},
		{
			"control character ends the value",
			"control character: http://example.com/?x-amz-credential=abc\bhttp://example.com/?x-amz-credential=abc",
			"control character: http://example.com/?x-amz-credential=[MASKED]\bhttp://example.com/?x-amz-credential=[MASKED]",
			"backspace is a control character",
		},
		{
			"key without separator is not masked",
			"rss_token=notmasked http://example.com/?rss_token=!@#$A&x-amz-credential=abc&test=test",
			"rss_token=notmasked http://example.com/?rss_token=[MASKED]&x-amz-credential=[MASKED]&test=test",
			"the leading rss_token has no question mark or ampersand before it",
		},
		{
			"empty values",
			"query string with no value: http://example.com/?x-amz-credential=&private_token=gitlab",
			"query string with no value: http://example.com/?x-amz-credential=[MASKED]&private_token=[MASKED]",
			"an empty value is still replaced",
		},
		{
			"double ampersand",
			"invalid URL with double &: http://example.com/?x-amz-credential=abc&&private_token=gitlab",
			"invalid URL with double &: http://example.com/?x-amz-credential=[MASKED]&&private_token=[MASKED]",
			"both ampersands survive, both values masked",
		},
		{
			"double question mark",
			"invalid URL with double ?: http://example.com/?x-amz-credential=abc??private_token=gitlab",
			"invalid URL with double ?: http://example.com/?x-amz-credential=[MASKED]??private_token=[MASKED]",
			"question mark terminates the value like ampersand",
		},
		{
			"packet boundary on ampersand",
			"split on &: http://example.com/|&|x-amz-cre|dential=abc",
			"split on &: http://example.com/&x-amz-credential=[MASKED]",
			"separator alone in a packet",
		},
		{
			"packet boundary on question mark",
			"split on ?: http://example.com/|?|x-amz-cre|dential=abc",
			"split on ?: http://example.com/?x-amz-credential=[MASKED]",
			"separator alone in a packet",
		},
		{
			"empty packet after separator",
			"split after ?: http://example.com/|?||x-amz-cre|dential=abc",
			"split after ?: http://example.com/?x-amz-credential=[MASKED]",
			"an empty Write does not reset matching",
		},
		{
			"interweaved candidates",
			"interweaved tokens: ?|one ?x-amz-credential=abc two=three ?|one=two &token &x-amz-credential=abc =token ?=",
			"interweaved tokens: ?one ?x-amz-credential=[MASKED] two=three ?one=two &token &x-amz-credential=[MASKED] =token ?=",
			"abandoned candidates leave the text intact",
		},
		{
			"truncated key at the end",
			"terminated before mask: ?x",
			"terminated before mask: ?x",
			"a partial key is flushed on Close",
		},
		{
			"truncated key across packets",
			"terminated before mask: ?x|-",
			"terminated before mask: ?x-",
			"a partial key is flushed on Close",
		},
		{
			"truncated key with trailing empty packet",
			"terminated before mask: ?x-|",
			"terminated before mask: ?x-",
			"a partial key is flushed on Close",
		},
		{
			"empty value at the end of stream",
			"terminated before mask: ?x-amz-credential=",
			"terminated before mask: ?x-amz-credential=[MASKED]",
			"Close writes the mask when the stream ends inside masking mode",
		},
		{
			"empty value then empty packet",
			"terminated before mask: ?x-amz-credential=|",
			"terminated before mask: ?x-amz-credential=[MASKED]",
			"an empty trailing packet changes nothing",
		},
		{
			"private_token",
			"http://h/?private_token=abc rest",
			"http://h/?private_token=[MASKED] rest",
			"key 1 of 6",
		},
		{
			"authenticity_token",
			"http://h/?authenticity_token=abc rest",
			"http://h/?authenticity_token=[MASKED] rest",
			"key 2 of 6",
		},
		{
			"rss_token",
			"http://h/?rss_token=abc rest",
			"http://h/?rss_token=[MASKED] rest",
			"key 3 of 6",
		},
		{
			"x-amz-signature",
			"http://h/?x-amz-signature=abc rest",
			"http://h/?x-amz-signature=[MASKED] rest",
			"key 4 of 6",
		},
		{
			"x-amz-credential",
			"http://h/?x-amz-credential=abc rest",
			"http://h/?x-amz-credential=[MASKED] rest",
			"key 5 of 6",
		},
		{
			"x-amz-security-token",
			"http://h/?x-amz-security-token=abc rest",
			"http://h/?x-amz-security-token=[MASKED] rest",
			"key 6 of 6",
		},
		{
			"private_token after ampersand",
			"http://h/?a=1&private_token=abc rest",
			"http://h/?a=1&private_token=[MASKED] rest",
			"ampersand is a valid opener for each key",
		},
		{
			"upper case authenticity_token",
			"http://h/?AUTHENTICITY_TOKEN=abc rest",
			"http://h/?AUTHENTICITY_TOKEN=[MASKED] rest",
			"case-insensitive on the key",
		},
		{
			"upper case rss_token",
			"http://h/?RSS_Token=abc rest",
			"http://h/?RSS_Token=[MASKED] rest",
			"case-insensitive on the key",
		},
		{
			"bare key is not masked",
			"private_token=x",
			"private_token=x",
			"a key not preceded by question mark or ampersand is ordinary text",
		},
		{
			"bare key after space is not masked",
			"export private_token=x rss_token=y",
			"export private_token=x rss_token=y",
			"a space is not an opener",
		},
		{
			"tab ends the value",
			"?private_token=abc\tnext",
			"?private_token=[MASKED]\tnext",
			"tab is whitespace",
		},
		{
			"carriage return ends the value",
			"?private_token=abc\r\nnext",
			"?private_token=[MASKED]\r\nnext",
			"carriage return is whitespace",
		},
		{
			"nul ends the value",
			"?private_token=abc\x00next",
			"?private_token=[MASKED]\x00next",
			"NUL is a control character",
		},
		{
			"equals sign and hash do not end the value",
			"?private_token=a=b#c=d next",
			"?private_token=[MASKED] next",
			"only question mark, ampersand, whitespace and control characters terminate",
		},
		{
			"question mark ends the value",
			"?private_token=abc?next",
			"?private_token=[MASKED]?next",
			"question mark terminates",
		},
		{
			"ampersand ends the value",
			"?private_token=abc&next=1",
			"?private_token=[MASKED]&next=1",
			"ampersand terminates",
		},
		{
			"value ends the stream",
			"?private_token=abc",
			"?private_token=[MASKED]",
			"Close emits the mask",
		},
		{
			"empty value ends the stream",
			"?private_token=",
			"?private_token=[MASKED]",
			"Close emits the mask for an empty value",
		},
		{
			"empty value before terminator",
			"?private_token= next",
			"?private_token=[MASKED] next",
			"an empty value is replaced",
		},
		{
			"value split across packets",
			"?private_token=ab|cd|ef gh",
			"?private_token=[MASKED] gh",
			"one mask for a value spread over packets",
		},
		{
			"key followed by non-equals",
			"?private_token:abc rest",
			"?private_token:abc rest",
			"the key needs an equals sign",
		},
		{
			"utf-8 in value",
			"?private_token=κωδικός next",
			"?private_token=[MASKED] next",
			"multibyte runes are not terminators",
		},
		{
			"no-break space ends the value",
			"?private_token=abc\u00a0next",
			"?private_token=[MASKED]\u00a0next",
			"unicode space terminates, same as in the runner",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkStream(t, urlCtor, tc.input, tc.want, tc.why)
		})
	}
}

func TestTokenSanitizer(t *testing.T) {
	t.Parallel()

	sixteen := []string{"mask1-", "mask2-", "mask3-", "mask4-", "mask5-", "mask6-", "mask7-", "mask8-", "mask9-", "mask10-", "mask11-"}
	reversed := slices.Clone(withDefaults(sixteen...))
	slices.Reverse(reversed)

	tests := []struct {
		name     string
		prefixes []string
		input    string
		want     string
		why      string
	}{
		{
			"simple prefix masking",
			withDefaults(),
			"Lorem ipsum dolor sit amet, ex ea commodo glpat-imperdiet in voluptate velit esse",
			"Lorem ipsum dolor sit amet, ex ea commodo glpat-[MASKED] in voluptate velit esse",
			"prefix survives, tail is replaced",
		},
		{
			"prefix at the end of the line",
			withDefaults(),
			"Lorem ipsum dolor sit amet, ex ea commodo in voluptate velit esseglpat-imperdiet",
			"Lorem ipsum dolor sit amet, ex ea commodo in voluptate velit esseglpat-[MASKED]",
			"the mask is written on Close",
		},
		{
			"prefix at the beginning of the line",
			withDefaults(),
			"glpat-imperdiet Lorem ipsum dolor sit amet, ex ea commodo in voluptate velit esse",
			"glpat-[MASKED] Lorem ipsum dolor sit amet, ex ea commodo in voluptate velit esse",
			"no left boundary needed",
		},
		{
			"prefix inside of the line",
			withDefaults(),
			"esseglpat-imperdiet=_-. end Lorem ipsum dolor sit amet, ex ea commodo  in voluptate velit",
			"esseglpat-[MASKED] end Lorem ipsum dolor sit amet, ex ea commodo  in voluptate velit",
			"equals, underscore, hyphen and dot belong to the alphabet",
		},
		{
			"two prefixes concatenated",
			withDefaults(),
			"glpat-impglpat-erdiet Lorem ipsum dolor sit amet, ex ea commodo  in voluptate velit esse",
			"glpat-[MASKED] Lorem ipsum dolor sit amet, ex ea commodo  in voluptate velit esse",
			"a second prefix inside the tail is part of the tail",
		},
		{
			"multiple packets",
			withDefaults(),
			"glpat|-imperdiet Lorem ipsum dolor sit amet, ex ea commodo gl|pat-imperdiet in voluptate velit esse",
			"glpat-[MASKED] Lorem ipsum dolor sit amet, ex ea commodo glpat-[MASKED] in voluptate velit esse",
			"prefix split over packets",
		},
		{
			"prefix broken by space across packets",
			withDefaults(),
			"glpat| -imperdiet Lorem ipsum dolor sit amet",
			"glpat -imperdiet Lorem ipsum dolor sit amet",
			"a partial prefix is released unchanged",
		},
		{
			"long input",
			withDefaults(),
			"Lorglpat-ipsu dolor sit amglpat-t, consglpat-ctglpat-tur adipiscing glpat-lit, sglpat-d do glpat-iusmod tglpat-mpor incididunt ut laborglpat-=_ glpat-t dolorglpat-=_ magna aliqua.",
			"Lorglpat-[MASKED] dolor sit amglpat-[MASKED], consglpat-[MASKED] adipiscing glpat-[MASKED], sglpat-[MASKED] do glpat-[MASKED] tglpat-[MASKED] incididunt ut laborglpat-[MASKED] glpat-[MASKED] dolorglpat-[MASKED] magna aliqua.",
			"many tokens in one stream",
		},
		{
			"multiple packets long input",
			withDefaults(),
			"Lorglpat-ipsu dolor sit amglp|at-t, consglpat-ctg|lpat-tur adipiscing glpat-lit, sglpat-|d do glpat-iusmod t|glpat-mpor incididunt ut |laborglpat-=_ glpat-t dolorglpat-=_ magna aliqua.",
			"Lorglpat-[MASKED] dolor sit amglpat-[MASKED], consglpat-[MASKED] adipiscing glpat-[MASKED], sglpat-[MASKED] do glpat-[MASKED] tglpat-[MASKED] incididunt ut laborglpat-[MASKED] glpat-[MASKED] dolorglpat-[MASKED] magna aliqua.",
			"packet boundaries inside and next to tokens",
		},
		{
			"second long input",
			withDefaults(),
			"Lorglpat- ipsu dolor sit amglpat-t, consglpat-ctglpat-tur adipiscing glpat-lit, sglpat-d do glpat-iusmod tglpat-mpor incididunt ut laborglpat-=_ glpat-t dolorglpat-=_ magna aliqua.",
			"Lorglpat- ipsu dolor sit amglpat-[MASKED], consglpat-[MASKED] adipiscing glpat-[MASKED], sglpat-[MASKED] do glpat-[MASKED] tglpat-[MASKED] incididunt ut laborglpat-[MASKED] glpat-[MASKED] dolorglpat-[MASKED] magna aliqua.",
			"a bare prefix mid-stream is untouched",
		},
		{
			"custom prefix at the beginning",
			withDefaults("token-"),
			"token-imperdiet Lorem ipsum dolor sit amet, ex ea commodo in voluptate velit esse",
			"token-[MASKED] Lorem ipsum dolor sit amet, ex ea commodo in voluptate velit esse",
			"custom prefixes work next to the defaults",
		},
		{
			"custom prefix with defaults across packets",
			withDefaults("tok-"),
			"Lortok-ipsu dolor sit amt|ok-t, cons-ctg|lpat-tur adipiscing tok-lit, stok-|d gltok-test do tok-iusmod t|tok-mpor incididunt ut |labortok-=_ tok-t dolortok-=_ magna aliqua. Tglpat-llus orci ac auctor auguglpat-eee mauris auguglpat-wEr_ lorem",
			"Lortok-[MASKED] dolor sit amtok-[MASKED], cons-ctglpat-[MASKED] adipiscing tok-[MASKED], stok-[MASKED] gltok-[MASKED] do tok-[MASKED] ttok-[MASKED] incididunt ut labortok-[MASKED] tok-[MASKED] dolortok-[MASKED] magna aliqua. Tglpat-[MASKED] orci ac auctor auguglpat-[MASKED] mauris auguglpat-[MASKED] lorem",
			"overlapping tok- and gltok- prefixes",
		},
		{
			"ignored sixteenth prefix and more",
			withDefaults(sixteen...),
			"Lormask1-ipsu dolor sit amm|ask2-t, cons-ctg|lpat-tur adipiscing mask5-lit, smask11-|d do mask7-iusmod t|glpat-mpor incididunt ut |labormask10-=_ mask9-t",
			"Lormask1-[MASKED] dolor sit ammask2-[MASKED], cons-ctglpat-[MASKED] adipiscing mask5-[MASKED], smask11-d do mask7-iusmod tglpat-[MASKED] incididunt ut labormask10-=_ mask9-t",
			"only the first fifteen prefixes by length, then lexicographic order, are active",
		},
		{
			"fifteen limit does not depend on input order",
			reversed,
			"Lormask1-ipsu dolor sit amm|ask2-t, cons-ctg|lpat-tur adipiscing mask5-lit, smask11-|d do mask7-iusmod t|glpat-mpor incididunt ut |labormask10-=_ mask9-t",
			"Lormask1-[MASKED] dolor sit ammask2-[MASKED], cons-ctglpat-[MASKED] adipiscing mask5-[MASKED], smask11-d do mask7-iusmod tglpat-[MASKED] incididunt ut labormask10-=_ mask9-t",
			"sorting happens before the cut",
		},
		{
			"prefixes are trimmed, deduplicated and empties dropped",
			[]string{" tok- ", "tok-", "", "  ", "\tglpat-\n"},
			"a tok-abc b glpat-def c",
			"a tok-[MASKED] b glpat-[MASKED] c",
			"an empty prefix would match everywhere; padding must not defeat matching",
		},
		{
			"no prefixes",
			nil,
			"glpat-abc tok-def",
			"glpat-abc tok-def",
			"nothing configured, nothing masked",
		},
		{
			"bare full prefix at end of stream",
			withDefaults(),
			"x glpat-",
			"x glpat-",
			"deliberate divergence from the runner, whose Close writes the matched prefix a second time and yields \"x glpat-glpat-\"",
		},
		{
			"bare full prefix mid-stream",
			withDefaults(),
			"x glpat- y",
			"x glpat- y",
			"a prefix with no tail is not a token",
		},
		{
			"partial prefix at end of stream",
			withDefaults(),
			"x glpa",
			"x glpa",
			"a partial prefix is released on Close",
		},
		{
			"bare full prefix then newline",
			withDefaults(),
			"glpat-\nglpat-abc",
			"glpat-\nglpat-[MASKED]",
			"newline is outside the alphabet",
		},
		{
			"tail stops at non-alphabet byte",
			withDefaults(),
			"glpat-abc!def glpat-x,y glpat-z\"",
			"glpat-[MASKED]!def glpat-[MASKED],y glpat-[MASKED]\"",
			"the tail ends at the first byte outside [0-9A-Za-z-._=]",
		},
		{
			"tail stops at multibyte rune",
			withDefaults(),
			"glpat-abcé rest",
			"glpat-[MASKED]é rest",
			"bytes of a multibyte rune are outside the alphabet",
		},
		{
			"full alphabet in the tail",
			withDefaults(),
			"glpat-azAZ09-._= end",
			"glpat-[MASKED] end",
			"every alphabet class",
		},
		{
			"prefix is case-sensitive",
			withDefaults(),
			"GLPAT-abc Glpat-abc _GITLAB_SESSION=abc",
			"GLPAT-abc Glpat-abc _GITLAB_SESSION=abc",
			"matching is exact",
		},
		{
			"tail is case-insensitive in effect",
			withDefaults(),
			"glpat-ABCdef",
			"glpat-[MASKED]",
			"upper case belongs to the alphabet",
		},
		{
			"no left boundary",
			withDefaults(),
			"xglpat-a",
			"xglpat-[MASKED]",
			"a prefix inside a word still matches",
		},
		{
			"two tokens separated by space",
			withDefaults(),
			"glpat-a glpat-b",
			"glpat-[MASKED] glpat-[MASKED]",
			"each token is masked on its own",
		},
		{
			"prefix restart after a failed partial match",
			withDefaults(),
			"glpglpat-abc",
			"glpglpat-[MASKED]",
			"a failed partial match whose tail begins a prefix still masks",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkStream(t, tokenCtor(tc.prefixes), tc.input, tc.want, tc.why)
		})
	}
}

func TestTokenSanitizerDefaultPrefixes(t *testing.T) {
	t.Parallel()

	for _, p := range allDefaultPrefixes {
		t.Run("enabled "+p, func(t *testing.T) {
			t.Parallel()

			prefixes := secrets.DefaultTokenPrefixes(true)
			checkStream(t, tokenCtor(prefixes), "a "+p+"Xy.1_=Z-q b", "a "+p+"[MASKED] b", "every default prefix masks its tail when the flag is on")
			checkStream(t, tokenCtor(prefixes), "a "+p+" b", "a "+p+" b", "a bare prefix is not a token")
			checkStream(t, tokenCtor(prefixes), "a "+p+"x", "a "+p+"[MASKED]", "tail running to the end of the stream")
		})
		t.Run("disabled "+p, func(t *testing.T) {
			t.Parallel()

			prefixes := secrets.DefaultTokenPrefixes(false)
			in := "a " + p + "Xy.1_=Z-q b"
			want := in
			why := "with the flag off only glpat- is masked"
			if p == "glpat-" {
				want = "a " + p + "[MASKED] b"
				why = "glpat- is masked regardless of the flag"
			}
			checkStream(t, tokenCtor(prefixes), in, want, why)
		})
	}
}

func TestLogWriter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		values  []string
		maskAll bool
		input   string
		want    string
		why     string
	}{
		{
			"all three layers",
			[]string{"hunter2"},
			true,
			"pw=hunter2 url=http://h/?private_token=abc&x=1 tok=glpat-abc123 end",
			"pw=[MASKED] url=http://h/?private_token=[MASKED]&x=1 tok=glpat-[MASKED] end",
			"phrase, URL parameter and token are each replaced",
		},
		{
			"url layer runs before token layer",
			nil,
			true,
			"http://h/?private_token=glpat-abc",
			"http://h/?private_token=[MASKED]",
			"if the token layer ran first the result would keep a glpat- prefix",
		},
		{
			"url layer before token layer, value followed by more",
			nil,
			true,
			"?private_token=glpat-abc&next=gloas-xyz tail",
			"?private_token=[MASKED]&next=gloas-[MASKED] tail",
			"URL value swallowed whole, later token still masked",
		},
		{
			"phrase inside a url value yields a single mask",
			[]string{"hunter2"},
			true,
			"?private_token=hunter2&a=1",
			"?private_token=[MASKED]&a=1",
			"the masker output is consumed by the URL layer without doubling",
		},
		{
			"phrase equal to a token",
			[]string{"glpat-secret123"},
			true,
			"x glpat-secret123 y",
			"x [MASKED] y",
			"the phrase layer runs first, the token layer sees no prefix",
		},
		{
			"flag off keeps glpat only",
			nil,
			false,
			"gloas-abc glpat-def",
			"gloas-abc glpat-[MASKED]",
			"maskAllDefaultTokens=false passes through to the prefix list",
		},
		{
			"flag on masks the rest",
			nil,
			true,
			"gloas-abc glpat-def",
			"gloas-[MASKED] glpat-[MASKED]",
			"control run of the previous row",
		},
		{
			"phrase split by packets",
			[]string{"hunter2"},
			true,
			"a hun|ter2 b",
			"a [MASKED] b",
			"the phrase layer handles packet boundaries",
		},
		{
			"url value at end of stream",
			[]string{"hunter2"},
			true,
			"end ?x-amz-signature=abc",
			"end ?x-amz-signature=[MASKED]",
			"Close flushes the URL layer through the token layer",
		},
		{
			"token at end of stream",
			[]string{"hunter2"},
			true,
			"end glpat-abc",
			"end glpat-[MASKED]",
			"Close flushes the token layer",
		},
		{
			"bare prefix at end of stream",
			nil,
			true,
			"end gloas-",
			"end gloas-",
			"no doubled prefix through the composed chain",
		},
		{
			"nothing sensitive",
			[]string{"hunter2"},
			true,
			"plain line\nanother line",
			"plain line\nanother line",
			"clean input is untouched",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			checkStream(t, logCtor(tc.values, tc.maskAll), tc.input, tc.want, tc.why)
			if got := secrets.NewTextMasker(tc.values, tc.maskAll)(strings.ReplaceAll(tc.input, "|", "")); got != tc.want {
				t.Errorf("NewTextMasker = %q, want %q as in the log (%s)", got, tc.want, tc.why)
			}
		})
	}
}

func TestLogWriterLeaksNothing(t *testing.T) {
	t.Parallel()

	const (
		phrase = "hunter2"
		urlVal = "deadbeefcafe"
		tokVal = "abc123XYZ"
	)
	input := "p=" + phrase + " u=http://h/?rss_token=" + urlVal + "&k=1 t=glpat-" + tokVal + "\n"
	for _, secret := range []string{phrase, urlVal, tokVal} {
		if !strings.Contains(input, secret) {
			t.Fatalf("fixture lacks marker %q", secret)
		}
	}

	got := streamParts(t, logCtor([]string{phrase}, true), []string{input})
	for _, secret := range []string{phrase, urlVal, tokVal} {
		if strings.Contains(got, secret) {
			t.Errorf("output %q leaks %q", got, secret)
		}
	}
	if n := strings.Count(got, "[MASKED]"); n != 3 {
		t.Errorf("output %q has %d masks, want 3", got, n)
	}
}

func TestSanitizerCloseAndErrors(t *testing.T) {
	t.Parallel()

	ctors := []struct {
		name string
		ctor constructor
	}{
		{"url", urlCtor},
		{"token", tokenCtor(withDefaults())},
		{"log", logCtor([]string{"hunter2"}, true)},
	}
	for _, c := range ctors {
		t.Run(c.name+" closes underlying writer once", func(t *testing.T) {
			t.Parallel()

			s := &sink{}
			w := c.ctor(s)
			if _, err := w.Write([]byte("some ?private_token=abc glpat-def")); err != nil {
				t.Fatalf("Write: %v", err)
			}
			if err := w.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if s.closes != 1 {
				t.Errorf("underlying Close called %d times, want 1", s.closes)
			}
		})
		t.Run(c.name+" repeated Close does not panic", func(t *testing.T) {
			t.Parallel()

			s := &sink{}
			w := c.ctor(s)
			if _, err := w.Write([]byte("abc")); err != nil {
				t.Fatalf("Write: %v", err)
			}
			if err := w.Close(); err != nil {
				t.Fatalf("first Close: %v", err)
			}
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("second Close panicked: %v", r)
				}
			}()
			_ = w.Close()
		})
		t.Run(c.name+" write error surfaces", func(t *testing.T) {
			t.Parallel()

			boom := errors.New("zzz boom")
			s := &sink{err: boom}
			w := c.ctor(s)
			_, werr := w.Write([]byte("hello world"))
			cerr := w.Close()
			if !errors.Is(werr, boom) && !errors.Is(cerr, boom) {
				t.Errorf("Write error %v and Close error %v, want one wrapping %v", werr, cerr, boom)
			}
		})
	}
}
