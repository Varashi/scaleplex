package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// writeBusy creates a fake "engine/<name>/busy" file with the given
// counter value (nanoseconds). Returns the absolute path.
func writeBusy(t *testing.T, dir, name string, ns uint64) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(strconv.FormatUint(ns, 10)+"\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

// engineSampler.sample with a single video engine: zero busy time
// gives load 0; busy time equal to elapsed gives load 1; half gives 0.5.
func TestEngineSampler_SingleEngine(t *testing.T) {
	dir := t.TempDir()
	p := writeBusy(t, dir, "vcs0.busy", 0)
	t.Setenv("WORKER_GPU_ENGINES", p)

	s := newEngineSampler()
	if got := s.sample(); got != 0 {
		t.Fatalf("baseline sample %v want 0", got)
	}
	t0 := time.Now()

	// Engine busy for the whole real elapsed interval (not a fixed
	// 100ms: on a loaded CI runner the sleep overshoots and a fixed
	// busy delta under-reports).
	time.Sleep(100 * time.Millisecond)
	writeBusy(t, dir, "vcs0.busy", uint64(time.Since(t0).Nanoseconds()))
	got := s.sample()
	if got < 0.5 || got > 1.05 {
		t.Fatalf("100%% busy: got %v want ~1.0", got)
	}
}

// Two engines, one busy and one idle → mean ≈ 0.5. This is the
// multi-engine awareness Phase 3 was added for.
func TestEngineSampler_TwoEnginesMeanBusy(t *testing.T) {
	dir := t.TempDir()
	p0 := writeBusy(t, dir, "vcs0.busy", 0)
	p1 := writeBusy(t, dir, "vcs1.busy", 0)
	t.Setenv("WORKER_GPU_ENGINES", p0+","+p1)

	s := newEngineSampler()
	s.sample()
	t0 := time.Now()

	time.Sleep(100 * time.Millisecond)
	writeBusy(t, dir, "vcs0.busy", uint64(time.Since(t0).Nanoseconds())) // engine 0 busy whole interval
	writeBusy(t, dir, "vcs1.busy", 0)                                    // engine 1 idle
	got := s.sample()
	if got < 0.3 || got > 0.7 {
		t.Fatalf("1 of 2 engines busy: got %v want ~0.5", got)
	}
	if s.numEngines() != 2 {
		t.Fatalf("numEngines=%d want 2", s.numEngines())
	}
}

// Counter rollback (engine reset / kernel oddity) must not produce a
// negative or huge load — the sampler ignores the affected engine for
// that interval.
func TestEngineSampler_CounterRollback(t *testing.T) {
	dir := t.TempDir()
	p := writeBusy(t, dir, "vcs0.busy", 1_000_000_000) // start high
	t.Setenv("WORKER_GPU_ENGINES", p)

	s := newEngineSampler()
	s.sample()
	time.Sleep(50 * time.Millisecond)
	writeBusy(t, dir, "vcs0.busy", 0) // counter reset
	got := s.sample()
	if got != 0 {
		t.Fatalf("rollback should give 0, got %v", got)
	}
}

// No engines discovered → 0 forever, never panics. Belt-and-braces:
// disable both sysfs (bad path) and PMU (env kill switch).
func TestEngineSampler_NoEngines(t *testing.T) {
	t.Setenv("WORKER_GPU_ENGINES", "/nonexistent/no/such/file")
	t.Setenv("WORKER_GPU_DISABLE", "1")

	s := newEngineSampler()
	if got := s.sample(); got != 0 {
		t.Fatalf("baseline %v want 0", got)
	}
	time.Sleep(20 * time.Millisecond)
	if got := s.sample(); got != 0 {
		t.Fatalf("with bad path %v want 0", got)
	}
	if s.numEngines() != 0 {
		t.Fatalf("numEngines %d want 0", s.numEngines())
	}
}

func TestMarkPerfmonEffective(t *testing.T) {
	// CAP_PERFMON is Linux capability 38 (bit 6 of the second word).
	tests := []struct {
		name      string
		permitted uint32
		effective uint32
		want      uint32
		changed   bool
	}{
		{"enable permitted bit", 0x41, 0x01, 0x41, true},
		{"unavailable", 0x01, 0x01, 0x01, false},
		{"already enabled", 0x41, 0x41, 0x41, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lower := unix.CapUserData{Effective: 0x01, Permitted: 0x03, Inheritable: 0x02}
			data := [2]unix.CapUserData{
				lower,
				{Effective: tt.effective, Permitted: tt.permitted, Inheritable: 0x01},
			}
			want := [2]unix.CapUserData{
				lower,
				{Effective: tt.want, Permitted: tt.permitted, Inheritable: 0x01},
			}
			if changed := markPerfmonEffective(&data); changed != tt.changed || data != want {
				t.Fatalf("markPerfmonEffective() = %v, data = %+v; want %v, %+v", changed, data, tt.changed, want)
			}
		})
	}
}

func TestParseEventConfig(t *testing.T) {
	cases := []struct {
		in   string
		want uint64
		ok   bool
	}{
		{"config=0x4", 4, true},
		{"config=0x600100000", 0x600100000, true},
		{"config=42", 42, true},               // no 0x prefix → decimal
		{"event=0xa,config=0x10", 0x10, true}, // skip non-config keys
		{"  config=0x1  ", 1, true},           // whitespace tolerance
		{"config=0xZZ", 0, false},             // bogus hex
		{"event=0xa", 0, false},               // no config key
		{"", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseEventConfig(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseEventConfig(%q) = (%#x,%v) want (%#x,%v)",
				tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
