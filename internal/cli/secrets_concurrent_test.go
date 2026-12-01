package cli_test

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

var secretsListName = regexp.MustCompile(`(?m)^(\w+) `)

// Not parallel: GLCI_MASTER_PASSWORD is read from the process environment
func TestSecretsSetFromParallelCommandLinesKeepsEveryAnswerTruthful(t *testing.T) {
	skipOnTerminal(t)
	t.Setenv("GLCI_MASTER_PASSWORD", secretsMaster)

	const writers = 6
	dir := secretsScratch(t)
	writeSecretStore(t, dir, secretsMaster, map[string]string{"SEED": "zzz-seed"})
	valueFile := filepath.Join(dir, "value.txt")
	writeFile(t, valueFile, secretsMarker)

	codes := make([]int, writers)
	stderrs := make([]string, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got := runCLI(t, []string{"secrets", "set", fmt.Sprintf("W%d", i), "--from-file", valueFile, "-C", dir})
			codes[i], stderrs[i] = got.code, got.stderr
		}()
	}
	wg.Wait()

	want := []string{"SEED"}
	for i, code := range codes {
		switch code {
		case 0:
			want = append(want, fmt.Sprintf("W%d", i))
		case 3:
			if !strings.Contains(stderrs[i], "was changed by another process") {
				t.Errorf("writer %d: code 3 with stderr %q, want the changed-by-another-process refusal", i, stderrs[i])
			}
		default:
			t.Errorf("writer %d: code %d, stderr %q; want 0 or 3", i, code, stderrs[i])
		}
	}
	slices.Sort(want)

	listed := runCLI(t, []string{"secrets", "list", "-C", dir})
	if listed.code != 0 {
		t.Fatalf("list: code %d, stderr %q", listed.code, listed.stderr)
	}
	var got []string
	for _, m := range secretsListName.FindAllStringSubmatch(listed.stdout, -1) {
		got = append(got, m[1])
	}
	slices.Sort(got)
	t.Logf("%d of %d writers succeeded, codes %v", len(want)-1, writers, codes)
	if !slices.Equal(got, want) {
		t.Errorf("names listed = %q, want the seed and the writers that answered 0: %q (codes %v)", got, want, codes)
	}
}
