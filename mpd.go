package main

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/unki2aut/go-mpd"
)

// parseManifest fetches and parses an MPD, returning both the decoded struct and
// the raw XML. The raw body is needed to parse the single-file "on demand"
// manifests whose SegmentBase byte ranges go-mpd does not model.
func parseManifest(url string) (*mpd.MPD, []byte, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:147.0) Gecko/20100101 Firefox/147.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	mpd := new(mpd.MPD)
	mpd.Decode(body)

	if *debug {
		fmt.Printf("\n%s\n", string(body))
	}

	return mpd, body, nil
}

// bestQuality is the -video-quality/-audio-quality value that selects the
// highest quality an episode offers instead of a fixed one.
const bestQuality = "best"

func isBestQuality(quality string) bool {
	return strings.EqualFold(quality, bestQuality)
}

// videoHeight parses a -video-quality value into the height it asks for, such
// as 1080 for "1080p". "best" parses as 0, meaning the tallest available.
func videoHeight(quality string) (uint64, error) {
	if isBestQuality(quality) {
		return 0, nil
	}
	height, err := strconv.ParseUint(strings.TrimSuffix(strings.ToLower(quality), "p"), 10, 64)
	if err != nil || height == 0 {
		return 0, fmt.Errorf("%q is not a height like \"1080p\" or \"best\"", quality)
	}
	return height, nil
}

// rendition is what quality selection compares between representations, so the
// segmented and on-demand manifest shapes share one ranking.
type rendition struct {
	height    uint64
	bandwidth uint64
}

// pickVideo returns the index of the video rendition to download for quality.
// "best" is the tallest one; a height the episode doesn't offer falls back to
// the closest one below it, or above it if nothing is lower, with a warning.
// Equal heights go to the higher bandwidth, since Crunchyroll can offer several
// encodes of one resolution.
func pickVideo(rends []rendition, quality string) (int, error) {
	if len(rends) == 0 {
		return -1, fmt.Errorf("no video representation available")
	}
	target, err := videoHeight(quality)
	if err != nil {
		return -1, err
	}
	pick := 0
	for i := 1; i < len(rends); i++ {
		if preferVideo(rends[i], rends[pick], target) {
			pick = i
		}
	}
	if target != 0 && rends[pick].height != target {
		fmt.Printf("Video quality %s not available, using %dp\n", quality, rends[pick].height)
	}
	return pick, nil
}

// preferVideo reports whether a is a better match than b for the target height,
// where 0 means the tallest.
func preferVideo(a, b rendition, target uint64) bool {
	switch {
	case a.height == b.height:
		return a.bandwidth > b.bandwidth
	case target == 0:
		return a.height > b.height
	case a.height == target || b.height == target:
		return a.height == target
	case (a.height < target) != (b.height < target):
		return a.height < target
	case a.height < target:
		return a.height > b.height
	default:
		return a.height < b.height
	}
}

// pickBestAudio returns the index of the highest-bandwidth audio rendition,
// keeping the first one on a tie.
func pickBestAudio(rends []rendition) int {
	pick := 0
	for i := 1; i < len(rends); i++ {
		if rends[i].bandwidth > rends[pick].bandwidth {
			pick = i
		}
	}
	return pick
}

// selectRepresentation picks the representation of a segmented adaptation set
// to download for quality. A specific audio quality the episode doesn't offer
// falls back to the first representation.
func selectRepresentation(set *mpd.AdaptationSet, isVideoSet bool, quality string) (*mpd.Representation, error) {
	var reps []*mpd.Representation
	for i := range set.Representations {
		if rep := &set.Representations[i]; rep.ID != nil && len(rep.BaseURL) > 0 && rep.BaseURL[0] != nil {
			reps = append(reps, rep)
		}
	}
	if len(reps) == 0 {
		return nil, fmt.Errorf("no %s representation available", videoOrAudio(isVideoSet))
	}

	if isVideoSet || isBestQuality(quality) {
		rends := make([]rendition, len(reps))
		for i, rep := range reps {
			rends[i] = rendition{height: uintValue(rep.Height), bandwidth: uintValue(rep.Bandwidth)}
		}
		if !isVideoSet {
			return reps[pickBestAudio(rends)], nil
		}
		i, err := pickVideo(rends, quality)
		if err != nil {
			return nil, err
		}
		return reps[i], nil
	}

	for _, representation := range reps {
		if strings.Contains(*representation.ID, "audio/") {
			if strings.Contains(*representation.ID, quality) {
				return representation, nil
			}
		} else if representation.Bandwidth != nil {
			num := strings.ReplaceAll(quality, "k", "")

			// Crunchyroll MPDs are weird on the "bandwidth" value, it can be 192002 (not just 192000) on certain manifests
			if num == "192" && *representation.Bandwidth >= 192000 {
				return representation, nil
			} else if num == "128" && *representation.Bandwidth >= 128000 {
				return representation, nil
			} else if num == "96" && *representation.Bandwidth >= 96000 {
				return representation, nil
			}
		}
	}
	fmt.Printf("Audio quality %s not found, deferring to %s\n", quality, *reps[0].ID)
	return reps[0], nil
}

func uintValue(v *uint64) uint64 {
	if v == nil {
		return 0
	}
	return *v
}

func stringValue(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// logSelection prints which representation a track will download from under
// -debug-manifest, so a "best" or fallback choice can be checked against what
// the manifest offered.
func logSelection(track, id string, width, height, bandwidth uint64, codecs string) {
	if !*debug {
		return
	}
	desc := fmt.Sprintf("%d kbps", bandwidth/1000)
	if height > 0 {
		desc = fmt.Sprintf("%dx%d, %s", width, height, desc)
	}
	if codecs != "" {
		desc += ", " + codecs
	}
	fmt.Printf("Selected %s representation %s: %s\n", track, id, desc)
}

func expandTimeline(timeline []*mpd.SegmentTimelineS, startNumber int64) []int64 {
	var result []int64
	segNum := startNumber

	for _, s := range timeline {
		repeat := int64(0)
		if s.R != nil && *s.R > 0 {
			repeat = *s.R
		}

		total := repeat + 1 // DASH rule: total segments = r + 1

		for i := int64(0); i < total; i++ {
			result = append(result, segNum)
			segNum++
		}
	}

	return result
}
