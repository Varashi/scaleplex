package capture

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Remote mode with `env` as the invoker runs ls/cat locally. Two waits
// for different inputs must each get only their own capture, even
// though the first wait already copied its capture into the sink.
func TestWaitForNewMatching_RemoteFiltersCachedCaptures(t *testing.T) {
	remote, sink := t.TempDir(), t.TempDir()
	w, err := NewRemoteWatcher("env", remote, sink)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Snapshot(); err != nil {
		t.Fatal(err)
	}
	write := func(name, input string) {
		body := `{"argv":["-i","` + input + `","-f","dash","dash"]}`
		if err := os.WriteFile(filepath.Join(remote, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.json", "/clips/a.mkv")
	write("noise.json", "/library/other.mkv")

	got, err := w.WaitForNewMatching(2*time.Second, InputIs("/clips/a.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || filepath.Base(got[0]) != "a.json" {
		t.Fatalf("first wait: got %v, want [a.json]", got)
	}
	if w.Ignored != 1 {
		t.Fatalf("first wait: Ignored=%d, want 1", w.Ignored)
	}
	if _, err := os.Stat(filepath.Join(sink, "noise.json")); !os.IsNotExist(err) {
		t.Fatalf("rejected capture was copied into the sink")
	}

	write("b.json", "/clips/b.mkv")
	got, err = w.WaitForNewMatching(2*time.Second, InputIs("/clips/b.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || filepath.Base(got[0]) != "b.json" {
		t.Fatalf("second wait: got %v, want [b.json]", got)
	}
}

func TestInputIs(t *testing.T) {
	accept := InputIs("/media/clips/cell.mkv")
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"cell transcode", `{"argv":["-codec:0","hevc","-i","/media/clips/cell.mkv","-map","0:0","-f","dash","dash"]}`, true},
		{"background loudness analysis", `{"argv":["-eae_prefix","x_","-i","/media/Series/Show/ep.mkv","-map","0:1","-af","loudnorm","-f","null","-"]}`, false},
		{"same file name, other dir", `{"argv":["-i","/media/other/cell.mkv"]}`, false},
		{"path only as an output", `{"argv":["-i","/media/clips/x.mkv","/media/clips/cell.mkv"]}`, false},
		{"trailing -i without value", `{"argv":["-i"]}`, false},
		{"no argv", `{}`, false},
		{"invalid json", `not json`, false},
	}
	for _, tc := range cases {
		if got := accept([]byte(tc.body)); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
