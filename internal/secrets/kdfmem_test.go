package secrets

import (
	"io/fs"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const mib = 1 << 20

func TestKDFForMemory(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		available uint64
		known     bool
		wantMiB   uint32
	}{
		{"exactly 256 MiB", 256 * mib, true, 64},
		{"256 MiB minus one byte", 256*mib - 1, true, 32},
		{"exactly 128 MiB", 128 * mib, true, 32},
		{"128 MiB minus one byte", 128*mib - 1, true, 16},
		{"zero", 0, true, 16},
		{"huge", 1 << 62, true, 64},
		{"max uint64", ^uint64(0), true, 64},
		{"unknown with small available", 1 * mib, false, 64},
		{"unknown with zero", 0, false, 64},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := KDFForMemory(tt.available, tt.known)
			want := DefaultKDF()
			want.MemoryKiB = tt.wantMiB * 1024
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("KDFForMemory(%d, %v) mismatch (-want +got):\n%s", tt.available, tt.known, diff)
			}
		})
	}
}

func TestKDFForMemoryKeepsTimeAndThreads(t *testing.T) {
	t.Parallel()

	def := DefaultKDF()
	if def.Time != 3 || def.Threads != 4 {
		t.Fatalf("DefaultKDF time/threads = %d/%d, want 3/4", def.Time, def.Threads)
	}
	for _, avail := range []uint64{0, 100 * mib, 200 * mib, 300 * mib} {
		got := KDFForMemory(avail, true)
		if got.Time != 3 || got.Threads != 4 {
			t.Errorf("KDFForMemory(%d) time/threads = %d/%d, want 3/4", avail, got.Time, got.Threads)
		}
	}
}

type fakeFS map[string]string

func (f fakeFS) read(name string) ([]byte, error) {
	s, ok := f[name]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}

	return []byte(s), nil
}

func TestLinuxAvailable(t *testing.T) {
	t.Parallel()

	const (
		meminfo16G = "MemTotal:       16777216 kB\nMemFree:         1000 kB\nMemAvailable:   16777216 kB\nBuffers: 1 kB\n"
		cgroupV2   = "0::/\n"
	)
	tests := []struct {
		name      string
		files     fakeFS
		want      uint64
		wantKnown bool
	}{
		{
			name:      "meminfo only",
			files:     fakeFS{"/proc/meminfo": "MemTotal: 8000000 kB\nMemAvailable:    123456 kB\n"},
			want:      123456 * 1024,
			wantKnown: true,
		},
		{
			name: "cgroup v2 container below host",
			files: fakeFS{
				"/proc/meminfo":                 meminfo16G,
				"/proc/self/cgroup":             cgroupV2,
				"/sys/fs/cgroup/memory.max":     "268435456\n",
				"/sys/fs/cgroup/memory.current": "41943040\n",
			},
			want:      216 * mib,
			wantKnown: true,
		},
		{
			name: "cgroup v2 max means no limit",
			files: fakeFS{
				"/proc/meminfo":                 "MemAvailable: 2048 kB\n",
				"/proc/self/cgroup":             cgroupV2,
				"/sys/fs/cgroup/memory.max":     "max\n",
				"/sys/fs/cgroup/memory.current": "1000\n",
			},
			want:      2048 * 1024,
			wantKnown: true,
		},
		{
			name: "cgroup v2 current above max saturates to zero",
			files: fakeFS{
				"/proc/meminfo":                 meminfo16G,
				"/proc/self/cgroup":             cgroupV2,
				"/sys/fs/cgroup/memory.max":     "1000\n",
				"/sys/fs/cgroup/memory.current": "5000\n",
			},
			want:      0,
			wantKnown: true,
		},
		{
			name: "cgroup v2 nested path",
			files: fakeFS{
				"/proc/meminfo":                        meminfo16G,
				"/proc/self/cgroup":                    "0::/ci/job\n",
				"/sys/fs/cgroup/ci/job/memory.max":     "134217728\n",
				"/sys/fs/cgroup/ci/job/memory.current": "67108864\n",
				"/sys/fs/cgroup/memory.max":            "1\n",
				"/sys/fs/cgroup/memory.current":        "0\n",
			},
			want:      64 * mib,
			wantKnown: true,
		},
		{
			name: "cgroup v1 cpu and memory with huge limit means no limit",
			files: fakeFS{
				"/proc/meminfo":     "MemAvailable: 4096 kB\n",
				"/proc/self/cgroup": "4:cpu,cpuacct:/x\n3:cpu,memory:/\n",
				"/sys/fs/cgroup/memory/memory.limit_in_bytes": "9223372036854771712\n",
				"/sys/fs/cgroup/memory/memory.usage_in_bytes": "1000\n",
			},
			want:      4096 * 1024,
			wantKnown: true,
		},
		{
			name: "cgroup v1 with limit",
			files: fakeFS{
				"/proc/meminfo":     meminfo16G,
				"/proc/self/cgroup": "3:memory:/docker/abc\n",
				"/sys/fs/cgroup/memory/docker/abc/memory.limit_in_bytes": "104857600\n",
				"/sys/fs/cgroup/memory/docker/abc/memory.usage_in_bytes": "4194304\n",
			},
			want:      96 * mib,
			wantKnown: true,
		},
		{
			name: "v2 takes priority over v1",
			files: fakeFS{
				"/proc/meminfo":                               meminfo16G,
				"/proc/self/cgroup":                           "3:memory:/\n0::/\n",
				"/sys/fs/cgroup/memory.max":                   "134217728\n",
				"/sys/fs/cgroup/memory.current":               "0\n",
				"/sys/fs/cgroup/memory/memory.limit_in_bytes": "10485760\n",
				"/sys/fs/cgroup/memory/memory.usage_in_bytes": "0\n",
			},
			want:      128 * mib,
			wantKnown: true,
		},
		{
			name:      "nothing readable",
			files:     fakeFS{},
			want:      0,
			wantKnown: false,
		},
		{
			name:      "garbage meminfo",
			files:     fakeFS{"/proc/meminfo": "MemAvailable: lots kB\n"},
			want:      0,
			wantKnown: false,
		},
		{
			name:      "meminfo without MemAvailable",
			files:     fakeFS{"/proc/meminfo": "MemTotal: 1000 kB\n"},
			want:      0,
			wantKnown: false,
		},
		{
			name: "garbage cgroup limit falls back to meminfo",
			files: fakeFS{
				"/proc/meminfo":                 "MemAvailable: 512 kB\n",
				"/proc/self/cgroup":             cgroupV2,
				"/sys/fs/cgroup/memory.max":     "plenty\n",
				"/sys/fs/cgroup/memory.current": "1\n",
			},
			want:      512 * 1024,
			wantKnown: true,
		},
		{
			name: "cgroup only, meminfo missing",
			files: fakeFS{
				"/proc/self/cgroup":             cgroupV2,
				"/sys/fs/cgroup/memory.max":     "1048576\n",
				"/sys/fs/cgroup/memory.current": "0\n",
			},
			want:      1 * mib,
			wantKnown: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, known := linuxAvailable(tt.files.read)
			if got != tt.want || known != tt.wantKnown {
				t.Errorf("linuxAvailable = (%d, %v), want (%d, %v)", got, known, tt.want, tt.wantKnown)
			}
		})
	}
}

func TestLinuxAvailableContainerSelectsLowerTier(t *testing.T) {
	t.Parallel()

	files := fakeFS{
		"/proc/meminfo":                 "MemTotal: 16777216 kB\nMemAvailable: 16777216 kB\n",
		"/proc/self/cgroup":             "0::/\n",
		"/sys/fs/cgroup/memory.max":     "268435456\n",
		"/sys/fs/cgroup/memory.current": "41943040\n",
	}
	avail, known := linuxAvailable(files.read)
	if !known || avail != 216*mib {
		t.Fatalf("linuxAvailable = (%d, %v), want (%d, true)", avail, known, 216*mib)
	}
	if got := KDFForMemory(avail, known).MemoryKiB; got != 32768 {
		t.Errorf("MemoryKiB = %d, want 32768", got)
	}
}

func TestInitKDFSmoke(t *testing.T) {
	t.Parallel()

	p := InitKDF()
	switch p.MemoryKiB {
	case 16384, 32768, 65536:
	default:
		t.Errorf("InitKDF MemoryKiB = %d, want one of 16384, 32768, 65536", p.MemoryKiB)
	}
	if _, err := Create([]byte("pw"), p); err != nil {
		t.Errorf("Create(InitKDF()) = %v, want nil", err)
	}
}

func TestKDFMemoryIsNeverChangedByEncode(t *testing.T) {
	t.Parallel()

	for _, memKiB := range []uint32{16384, 65536} {
		kdf := KDFParams{Time: 1, MemoryKiB: memKiB, Threads: 1}
		v, err := Create(storePW, kdf)
		if err != nil {
			t.Fatalf("Create(%d KiB): %v", memKiB, err)
		}
		first, err := v.Encode()
		if err != nil {
			t.Fatalf("Encode: %v", err)
		}
		f, err := Parse(first)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if diff := cmp.Diff(kdf, f.KDF()); diff != "" {
			t.Errorf("KDF after first Parse (%d KiB) mismatch (-want +got):\n%s", memKiB, diff)
		}
		v2, err := f.Unlock(storePW)
		if err != nil {
			t.Fatalf("Unlock: %v", err)
		}
		if err := v2.Set("ALPHA", Secret{Value: []byte("a"), Updated: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}); err != nil {
			t.Fatalf("Set: %v", err)
		}
		second, err := v2.Encode()
		if err != nil {
			t.Fatalf("Encode after Set: %v", err)
		}
		f2, err := Parse(second)
		if err != nil {
			t.Fatalf("Parse after Set: %v", err)
		}
		if diff := cmp.Diff(kdf, f2.KDF()); diff != "" {
			t.Errorf("KDF after Set+Encode (%d KiB) mismatch (-want +got):\n%s", memKiB, diff)
		}
	}
}
