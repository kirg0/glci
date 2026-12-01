package secrets

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	kdfHeadroom      = 4
	cgroupRoot       = "/sys/fs/cgroup"
	cgroupV1NoLimit  = 1 << 62
	procMeminfo      = "/proc/meminfo"
	procSelfCgroup   = "/proc/self/cgroup"
	meminfoAvailable = "MemAvailable:"
)

func kdfMemoryStepsKiB() []uint32 {
	return []uint32{64 * 1024, 32 * 1024, 16 * 1024}
}

func KDFForMemory(available uint64, known bool) KDFParams {
	p := DefaultKDF()
	if !known {
		return p
	}
	for _, kib := range kdfMemoryStepsKiB() {
		p.MemoryKiB = kib
		if available >= uint64(kib)*1024*kdfHeadroom {
			break
		}
	}

	return p
}

func InitKDF() KDFParams {
	return KDFForMemory(AvailableMemory())
}

func linuxAvailable(read func(string) ([]byte, error)) (uint64, bool) {
	var least uint64
	known := false
	for _, probe := range []func(func(string) ([]byte, error)) (uint64, bool){meminfoFree, cgroupFree} {
		if v, ok := probe(read); ok && (!known || v < least) {
			least, known = v, true
		}
	}

	return least, known
}

func meminfoFree(read func(string) ([]byte, error)) (uint64, bool) {
	data, err := read(procMeminfo)
	if err != nil {
		return 0, false
	}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[0] != meminfoAvailable || fields[2] != "kB" {
			continue
		}
		kib, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil || kib > math.MaxUint64/1024 {
			return 0, false
		}

		return kib * 1024, true
	}

	return 0, false
}

func cgroupFree(read func(string) ([]byte, error)) (uint64, bool) {
	data, err := read(procSelfCgroup)
	if err != nil {
		return 0, false
	}
	var v2, v1 string
	for line := range strings.Lines(string(data)) {
		parts := strings.SplitN(strings.TrimSuffix(line, "\n"), ":", 3)
		if len(parts) != 3 || !strings.HasPrefix(parts[2], "/") {
			continue
		}
		switch {
		case parts[0] == "0" && parts[1] == "":
			if v2 == "" {
				v2 = parts[2]
			}
		case slices.Contains(strings.Split(parts[1], ","), "memory"):
			if v1 == "" {
				v1 = parts[2]
			}
		}
	}
	if v2 != "" {
		dir := cgroupRoot + strings.TrimSuffix(v2, "/")
		if v, ok := cgroupHeadroom(read, dir+"/memory.max", dir+"/memory.current", math.MaxUint64); ok {
			return v, true
		}
	}
	if v1 != "" {
		dir := cgroupRoot + "/memory" + strings.TrimSuffix(v1, "/")

		return cgroupHeadroom(read, dir+"/memory.limit_in_bytes", dir+"/memory.usage_in_bytes", cgroupV1NoLimit)
	}

	return 0, false
}

func cgroupHeadroom(read func(string) ([]byte, error), limitPath, usagePath string, noLimit uint64) (uint64, bool) {
	limit, ok := readUint(read, limitPath)
	if !ok || limit >= noLimit {
		return 0, false
	}
	usage, ok := readUint(read, usagePath)
	if !ok {
		return 0, false
	}
	if usage >= limit {
		return 0, true
	}

	return limit - usage, true
}

func readUint(read func(string) ([]byte, error), path string) (uint64, bool) {
	data, err := read(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)

	return v, err == nil
}
