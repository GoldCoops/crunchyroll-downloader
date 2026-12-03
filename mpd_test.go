package main

import (
	"testing"

	"github.com/unki2aut/go-mpd"
)

func TestVideoHeight(t *testing.T) {
	tests := []struct {
		in      string
		want    uint64
		wantErr bool
	}{
		{"1080p", 1080, false},
		{"720P", 720, false},
		{"1080", 1080, false},
		{"2160p", 2160, false},
		{"best", 0, false},
		{"BEST", 0, false},
		{"0p", 0, true},
		{"-1p", 0, true},
		{"hd", 0, true},
		{"", 0, true},
	}

	for _, tc := range tests {
		got, err := videoHeight(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("videoHeight(%q) = %d, nil; want error", tc.in, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("videoHeight(%q) = %d, %v; want %d", tc.in, got, err, tc.want)
		}
	}
}

func TestPickVideo(t *testing.T) {
	rends := []rendition{
		{height: 480, bandwidth: 1000000},
		{height: 1080, bandwidth: 5000000},
		{height: 720, bandwidth: 3000000},
		{height: 1080, bandwidth: 8000000},
		{height: 720, bandwidth: 2000000},
	}

	tests := []struct {
		name    string
		rends   []rendition
		quality string
		want    int
	}{
		{"best takes tallest, then highest bandwidth", rends, "best", 3},
		{"exact height takes highest bandwidth", rends, "720p", 2},
		{"missing height takes closest lower", rends, "900p", 2},
		{"taller than offered takes tallest", rends, "2160p", 3},
		{"shorter than offered takes closest higher", rends, "360p", 0},
		{"single rendition", rends[:1], "1080p", 0},
		{"unknown heights fall back to bandwidth", []rendition{{bandwidth: 1}, {bandwidth: 2}}, "best", 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := pickVideo(tc.rends, tc.quality)
			if err != nil || got != tc.want {
				t.Fatalf("pickVideo(%q) = %d, %v; want %d", tc.quality, got, err, tc.want)
			}
		})
	}

	if _, err := pickVideo(rends, "hd"); err == nil {
		t.Error("pickVideo(hd) succeeded; want error")
	}
	if _, err := pickVideo(nil, "best"); err == nil {
		t.Error("pickVideo(nil) succeeded; want error")
	}
}

func TestPickBestAudio(t *testing.T) {
	rends := []rendition{{bandwidth: 128000}, {bandwidth: 192002}, {bandwidth: 96000}, {bandwidth: 192002}}
	if got := pickBestAudio(rends); got != 1 {
		t.Fatalf("pickBestAudio() = %d, want 1", got)
	}
}

func TestSelectRepresentation(t *testing.T) {
	u := func(v uint64) *uint64 { return &v }
	s := func(v string) *string { return &v }
	rep := func(id string, height, bandwidth uint64) mpd.Representation {
		r := mpd.Representation{ID: s(id), Bandwidth: u(bandwidth), BaseURL: []*mpd.BaseURL{{Value: "https://example.com/" + id + "/"}}}
		if height > 0 {
			r.Height = u(height)
		}
		return r
	}

	video := &mpd.AdaptationSet{Representations: []mpd.Representation{
		rep("v720", 720, 3000000),
		rep("v1080-low", 1080, 5000000),
		rep("v1080-high", 1080, 8000000),
		{ID: s("no-base-url"), Height: u(2160), Bandwidth: u(20000000)},
	}}
	audio := &mpd.AdaptationSet{Representations: []mpd.Representation{
		rep("a128", 0, 128000),
		rep("a192", 0, 192002),
		rep("a96", 0, 96000),
	}}

	tests := []struct {
		name    string
		set     *mpd.AdaptationSet
		isVideo bool
		quality string
		want    string
	}{
		{"video best skips unusable representations", video, true, "best", "v1080-high"},
		{"video height takes highest bandwidth", video, true, "1080p", "v1080-high"},
		{"video missing height falls back lower", video, true, "900p", "v720"},
		{"audio specific", audio, false, "128k", "a128"},
		{"audio best", audio, false, "best", "a192"},
		{"audio unknown falls back to first", audio, false, "320k", "a128"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectRepresentation(tc.set, tc.isVideo, tc.quality)
			if err != nil || *got.ID != tc.want {
				t.Fatalf("selectRepresentation(%q) = %v, %v; want %q", tc.quality, got, err, tc.want)
			}
		})
	}

	if _, err := selectRepresentation(&mpd.AdaptationSet{}, true, "best"); err == nil {
		t.Error("selectRepresentation(empty set) succeeded; want error")
	}
}
