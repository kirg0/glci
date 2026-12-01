//go:build !linux && !windows

package secrets

func AvailableMemory() (uint64, bool) {
	return 0, false
}
