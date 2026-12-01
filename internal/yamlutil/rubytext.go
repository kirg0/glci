package yamlutil

import (
	"fmt"
	"math"
	"strconv"
	"strings"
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
