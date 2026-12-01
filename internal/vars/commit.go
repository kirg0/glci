package vars

import "strings"

const titleLongAt = 100

func fullTitle(message string) string {
	if i := strings.IndexAny(message, "\r\n"); i >= 0 {
		return message[:i]
	}
	return message
}

func CommitTitle(message string) string {
	return fullTitle(message)
}

func CommitDescription(message string) string {
	if len([]rune(fullTitle(message))) >= titleLongAt {
		return message
	}
	_, rest, ok := strings.Cut(message, "\n")
	if !ok {
		return ""
	}
	return chomp(rest)
}

func chomp(s string) string {
	switch {
	case strings.HasSuffix(s, "\r\n"):
		return s[:len(s)-2]
	case strings.HasSuffix(s, "\n"), strings.HasSuffix(s, "\r"):
		return s[:len(s)-1]
	default:
		return s
	}
}
