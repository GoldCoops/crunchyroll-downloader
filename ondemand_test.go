package main

import (
	"net/http"
	"testing"
)

func TestParseByteRange(t *testing.T) {
	tests := []struct {
		in        string
		wantStart int64
		wantEnd   int64
		wantErr   bool
	}{
		{"0-1837", 0, 1837, false},
		{"1838-6129", 1838, 6129, false},
		{"1708-6011", 1708, 6011, false},
		{"12345-", 0, 0, true},
		{"", 0, 0, true},
		{"abc-def", 0, 0, true},
	}

	for _, tc := range tests {
		start, end, err := parseByteRange(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseByteRange(%q) = %d,%d, nil; want error", tc.in, start, end)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseByteRange(%q) returned error: %v", tc.in, err)
			continue
		}
		if start != tc.wantStart || end != tc.wantEnd {
			t.Errorf("parseByteRange(%q) = %d,%d; want %d,%d", tc.in, start, end, tc.wantStart, tc.wantEnd)
		}
	}
}

func TestParseOnDemand(t *testing.T) {
	body := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" profiles="urn:mpeg:dash:profile:isoff-on-demand:2011" type="static">
  <Period>
    <AdaptationSet contentType="video" mimeType="video/mp4" segmentAlignment="true">
      <Representation id="84df326d" bandwidth="4386044" width="1280" height="720" codecs="avc1.64001F">
        <BaseURL>https://example.com/video.mp4</BaseURL>
        <SegmentBase indexRange="1838-6129">
          <Initialization range="0-1837"/>
        </SegmentBase>
      </Representation>
      <Representation id="b32ce5ea" bandwidth="16481538" width="1920" height="1080" codecs="avc1.640028">
        <BaseURL>https://example.com/video-1080.mp4</BaseURL>
        <SegmentBase indexRange="1839-6130">
          <Initialization range="0-1838"/>
        </SegmentBase>
      </Representation>
    </AdaptationSet>
    <AdaptationSet contentType="audio" mimeType="audio/mp4" segmentAlignment="true">
      <Representation id="433db54e" bandwidth="199094" codecs="mp4a.40.2" audioSamplingRate="48000">
        <BaseURL>https://example.com/audio.mp4</BaseURL>
        <SegmentBase indexRange="1708-6011">
          <Initialization range="0-1707"/>
        </SegmentBase>
      </Representation>
    </AdaptationSet>
  </Period>
</MPD>`)

	sets, err := parseOnDemand(body)
	if err != nil {
		t.Fatalf("parseOnDemand returned error: %v", err)
	}
	if len(sets) != 2 {
		t.Fatalf("got %d adaptation sets, want 2", len(sets))
	}

	if !sets[0].IsVideo || sets[1].IsVideo {
		t.Fatalf("adaptation set video flags = %v,%v; want true,false", sets[0].IsVideo, sets[1].IsVideo)
	}

	if len(sets[0].Representations) != 2 {
		t.Fatalf("video has %d representations, want 2", len(sets[0].Representations))
	}
	rep := sets[0].Representations[1]
	if rep.Width != 1920 || rep.Height != 1080 || rep.Codecs != "avc1.640028" || rep.InitRange != "0-1838" || rep.IndexRange != "1839-6130" {
		t.Fatalf("video 1080p representation = %+v", rep)
	}

	audio := sets[1].Representations[0]
	if audio.Bandwidth != 199094 || audio.InitRange != "0-1707" || audio.IndexRange != "1708-6011" {
		t.Fatalf("audio representation = %+v", audio)
	}
}

func TestResponseRange(t *testing.T) {
	tests := []struct {
		name      string
		header    string
		length    int64
		wantTotal int64
		wantStart int64
		wantOK    bool
	}{
		{"206 with content-range", "bytes 123456-999999/1000000", 0, 1000000, 123456, true},
		{"206 zero start", "bytes 0-999/1000", 0, 1000, 0, true},
		{"no content-range, known length", "", 5000, 5000, 0, true},
		{"no length info", "", -1, 0, 0, false},
		{"malformed content-range", "bytes foo-bar/baz", 0, 0, 0, false},
		{"missing bytes prefix", "0-999/1000", 0, 0, 0, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{Header: http.Header{}, ContentLength: tc.length}
			if tc.header != "" {
				resp.Header.Set("Content-Range", tc.header)
			}
			total, start, ok := responseRange(resp)
			if ok != tc.wantOK {
				t.Fatalf("responseRange() ok = %v, want %v", ok, tc.wantOK)
			}
			if total != tc.wantTotal || start != tc.wantStart {
				t.Fatalf("responseRange() = %d,%d; want %d,%d", total, start, tc.wantTotal, tc.wantStart)
			}
		})
	}
}

func TestSelectOnDemandRepresentation(t *testing.T) {
	video := onDemandAdaptationSet{
		IsVideo: true,
		Representations: []onDemandRepresentation{
			{ID: "720p", Height: 720},
			{ID: "1080p-low", Height: 1080, Bandwidth: 4000000},
			{ID: "1080p-high", Height: 1080, Bandwidth: 8000000},
		},
	}
	audio := onDemandAdaptationSet{
		Representations: []onDemandRepresentation{
			{ID: "128k", Bandwidth: 135875},
			{ID: "192k", Bandwidth: 200315},
			{ID: "96k", Bandwidth: 99000},
		},
	}

	tests := []struct {
		name    string
		set     onDemandAdaptationSet
		quality string
		isVideo bool
		want    string
	}{
		{"video height takes highest bandwidth", video, "1080p", true, "1080p-high"},
		{"video best", video, "best", true, "1080p-high"},
		{"video missing height falls back lower", video, "900p", true, "720p"},
		{"audio specific", audio, "192k", false, "192k"},
		{"audio best", audio, "best", false, "192k"},
		{"audio unknown falls back to first", audio, "320k", false, "128k"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := selectOnDemandRepresentation(tc.set, tc.quality, tc.isVideo)
			if err != nil || rep.ID != tc.want {
				t.Fatalf("selectOnDemandRepresentation(%q) = %q, %v; want %q", tc.quality, rep.ID, err, tc.want)
			}
		})
	}

	if _, err := selectOnDemandRepresentation(video, "hd", true); err == nil {
		t.Fatal("selectOnDemandRepresentation(video, hd) succeeded; want error")
	}
	if _, err := selectOnDemandRepresentation(onDemandAdaptationSet{}, "best", false); err == nil {
		t.Fatal("selectOnDemandRepresentation(empty set) succeeded; want error")
	}
}
