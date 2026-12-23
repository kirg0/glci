package resolve

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	secondsPerMinute = 60
	secondsPerHour   = 60 * secondsPerMinute
	secondsPerDay    = 24 * secondsPerHour
	secondsPerWeek   = 7 * secondsPerDay
	secondsPerMonth  = 30 * secondsPerDay
	secondsPerYear   = 31557600
)

func chronicColonUnits() []string {
	return []string{"seconds", "minutes", "hours", "days"}
}

func chronicUnit(word string) (float64, bool) {
	switch word {
	case "seconds", "second", "secs", "sec", "s":
		return 1, true
	case "minutes", "minute", "mins", "min", "m":
		return secondsPerMinute, true
	case "hours", "hour", "hrs", "hr", "h":
		return secondsPerHour, true
	case "days", "day", "dy", "d":
		return secondsPerDay, true
	case "weeks", "week", "wks", "wk", "w":
		return secondsPerWeek, true
	case "months", "month", "mos", "mo":
		return secondsPerMonth, true
	case "years", "year", "yrs", "yr", "y":
		return secondsPerYear, true
	}

	return 0, false
}

func chronicFiller(word string) bool {
	switch word {
	case "and", "with", "plus":
		return true
	}

	return false
}

// Number words are not read
func parseChronicDuration(s string) (time.Duration, bool) {
	number := regexp.MustCompile(`[0-9]*\.?[0-9]+`)

	text := strings.ToLower(s)
	text, ok := chronicColons(text, number)
	if !ok {
		return 0, false
	}
	words := strings.Fields(number.ReplaceAllString(text, " $0 "))
	for i, word := range words {
		words[i] = strings.TrimSuffix(strings.TrimPrefix(word, ","), ",")
	}

	var seconds float64
	leading := true
	for i, word := range words {
		if number.MatchString(word) {
			n, err := strconv.ParseFloat(word, 64)
			if err != nil {
				return 0, false
			}
			unit := 1.0
			if i+1 < len(words) {
				if u, isUnit := chronicUnit(words[i+1]); isUnit {
					unit = u
				}
			}
			seconds += n * unit
			leading = false

			continue
		}
		if u, isUnit := chronicUnit(word); isUnit {
			if leading {
				seconds += u
			}
			leading = false

			continue
		}
		if chronicFiller(word) || word == "" {
			continue
		}

		return 0, false
	}

	if seconds <= 0 {
		return 0, false
	}
	nanos := seconds * float64(time.Second)
	if nanos >= math.MaxInt64 {
		return time.Duration(math.MaxInt64).Truncate(time.Second), true
	}

	return time.Duration(nanos), true
}

func chronicColons(text string, number *regexp.Regexp) (string, bool) {
	compact := strings.ReplaceAll(text, " ", "")
	colon := regexp.MustCompile(number.String() + `(:` + number.String() + `)+`)
	if !colon.MatchString(compact) {
		return text, true
	}

	parts := strings.Split(compact, ":")
	units := chronicColonUnits()
	if len(parts) > len(units) {
		return "", false
	}

	words := make([]string, 0, 2*len(parts))
	for i, part := range parts {
		words = append(words, part, units[len(parts)-1-i])
	}

	return strings.Join(words, " "), true
}

func ArtifactExpiry(s string) (d time.Duration, never, ok bool) {
	if strings.EqualFold(s, "never") {
		return 0, true, true
	}
	d, ok = parseChronicDuration(s)

	return d, false, ok
}
