package secrets

import "os"

func AvailableMemory() (uint64, bool) {
	return linuxAvailable(os.ReadFile)
}
