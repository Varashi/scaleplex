package capture

import "testing"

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
