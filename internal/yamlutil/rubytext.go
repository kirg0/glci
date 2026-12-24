package yamlutil

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	floatFixedDigits   = 15
	floatFixedFraction = -4
)

func RubyFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	sign := ""
	if math.Signbit(f) {
		sign = "-"
		f = -f
	}
	if f == 0 {
		return sign + "0.0"
	}

	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	x, _ := strconv.Atoi(exponent)
	decpt := x + 1
	digs := len(digits)

	switch {
	case decpt > 0 && decpt < digs:
		return sign + digits[:decpt] + "." + digits[decpt:]
	case decpt > 0 && decpt <= floatFixedDigits:
		return sign + digits + strings.Repeat("0", decpt-digs) + ".0"
	case decpt <= 0 && decpt > floatFixedFraction:
		return sign + "0." + strings.Repeat("0", -decpt) + digits
	}

	fraction := digits[1:]
	if fraction == "" {
		fraction = "0"
	}

	return sign + digits[:1] + "." + fraction + "e" + fmt.Sprintf("%+03d", decpt-1)
}

// String#blank? of the fast_blank gem: ASCII whitespace and NUL only, so a NBSP or invalid UTF-8 is not blank
func RubyBlank(s string) bool {
	return strings.Trim(s, " \t\n\v\f\r\x00") == ""
}

func RubyInspect(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch short, hasShort := rubyShortEscape(r); {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02X`, s[i])
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '#' && i+size < len(s) && strings.IndexByte("{$@", s[i+size]) >= 0:
			b.WriteString(`\#`)
		case hasShort:
			b.WriteString(short)
		case !rubyPrintable(r):
			if r > 0xFFFF {
				fmt.Fprintf(&b, `\u{%X}`, r)
			} else {
				fmt.Fprintf(&b, `\u%04X`, r)
			}
		default:
			b.WriteRune(r)
		}
		i += size
	}
	b.WriteByte('"')

	return b.String()
}

func rubyShortEscape(r rune) (string, bool) {
	switch r {
	case '\n':
		return `\n`, true
	case '\r':
		return `\r`, true
	case '\t':
		return `\t`, true
	case '\f':
		return `\f`, true
	case '\v':
		return `\v`, true
	case '\b':
		return `\b`, true
	case '\a':
		return `\a`, true
	case 0x1b:
		return `\e`, true
	}

	return "", false
}

func rubyPrintable(r rune) bool {
	switch {
	case unicode.Is(unicode.Cc, r), r == '\u2028', r == '\u2029':
		return false
	}

	return unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Z, unicode.Cf, unicode.Co, unicode.Cs)
}
