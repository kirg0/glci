package exec

import "strings"

func IsDindImage(ref string) bool {
	name, _, _ := strings.Cut(ref, "@")
	last := name[strings.LastIndex(name, "/")+1:]
	repo, tag, ok := strings.Cut(last, ":")

	return ok && repo == "docker" && strings.Contains(tag, "dind")
}
