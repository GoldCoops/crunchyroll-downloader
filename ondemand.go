package main

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/iyear/gowidevine"
	"github.com/unki2aut/go-mpd"
)

// onDemandMPD models the parts of a single-file ("on demand") DASH manifest that
// go-mpd does not: per-representation SegmentBase byte ranges. Crunchyroll serves
// this shape for some episodes, with ContentProtection placed on each
// Representation and the media stored in one contiguous file.
type onDemandMPD struct {
	Period []struct {
		AdaptationSets []struct {
			ContentType     string `xml:"contentType,attr"`
			MimeType        string `xml:"mimeType,attr"`
			Representations []struct {
				ID          string `xml:"id,attr"`
				Bandwidth   uint64 `xml:"bandwidth,attr"`
				Width       uint64 `xml:"width,attr"`
				Height      uint64 `xml:"height,attr"`
				Codecs      string `xml:"codecs,attr"`
				BaseURL     string `xml:"BaseURL"`
				SegmentBase struct {
					IndexRange     string `xml:"indexRange,attr"`
					Initialization struct {
						Range string `xml:"range,attr"`
					} `xml:"Initialization"`
				} `xml:"SegmentBase"`
			} `xml:"Representation"`
		} `xml:"AdaptationSet"`
	} `xml:"Period"`
}

type onDemandRepresentation struct {
	ID         string
	Bandwidth  uint64
	Width      uint64
	Height     uint64
	Codecs     string
	BaseURL    string
	InitRange  string
	IndexRange string
}

type onDemandAdaptationSet struct {
	IsVideo         bool
	Representations []onDemandRepresentation
}

// isOnDemand reports whether the manifest is the single-file SegmentBase shape
// rather than the segmented SegmentTemplate shape the rest of the downloader
// handles.
func isOnDemand(m *mpd.MPD) bool {
	if len(m.Period) == 0 || len(m.Period[0].AdaptationSets) == 0 {
		return false
	}
	return m.Period[0].AdaptationSets[0].SegmentTemplate == nil
}

func parseOnDemand(body []byte) ([]onDemandAdaptationSet, error) {
	var odm onDemandMPD
	if err := xml.Unmarshal(body, &odm); err != nil {
		return nil, fmt.Errorf("parse on-demand manifest: %w", err)
	}
	if len(odm.Period) == 0 {
		return nil, fmt.Errorf("manifest has no Period")
	}

	sets := make([]onDemandAdaptationSet, 0, len(odm.Period[0].AdaptationSets))
	for _, as := range odm.Period[0].AdaptationSets {
		set := onDemandAdaptationSet{
			IsVideo: as.ContentType == "video" || strings.HasPrefix(as.MimeType, "video/"),
		}
		for _, rep := range as.Representations {
			set.Representations = append(set.Representations, onDemandRepresentation{
				ID:         rep.ID,
				Bandwidth:  rep.Bandwidth,
				Width:      rep.Width,
				Height:     rep.Height,
				Codecs:     rep.Codecs,
				BaseURL:    rep.BaseURL,
				InitRange:  rep.SegmentBase.Initialization.Range,
				IndexRange: rep.SegmentBase.IndexRange,
			})
		}
		sets = append(sets, set)
	}
	return sets, nil
}

// parseByteRange parses an inclusive "start-end" byte range such as "0-1837".
func parseByteRange(r string) (start, end int64, err error) {
	parts := strings.SplitN(r, "-", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid byte range %q", r)
	}
	start, err = strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid byte range %q: %w", r, err)
	}
	end, err = strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid byte range %q: %w", r, err)
	}
	return start, end, nil
}

// selectOnDemandRepresentation picks the representation to download for
// quality, ranking video and "best" audio the same way as segmented manifests.
// A specific audio quality is matched by bandwidth, falling back to the first
// representation.
func selectOnDemandRepresentation(set onDemandAdaptationSet, quality string, isVideo bool) (onDemandRepresentation, error) {
	if len(set.Representations) == 0 {
		return onDemandRepresentation{}, fmt.Errorf("no %s representation available", videoOrAudio(isVideo))
	}

	if isVideo || isBestQuality(quality) {
		rends := make([]rendition, len(set.Representations))
		for i, rep := range set.Representations {
			rends[i] = rendition{height: rep.Height, bandwidth: rep.Bandwidth}
		}
		if !isVideo {
			return set.Representations[pickBestAudio(rends)], nil
		}
		i, err := pickVideo(rends, quality)
		if err != nil {
			return onDemandRepresentation{}, err
		}
		return set.Representations[i], nil
	}

	target := strings.ReplaceAll(quality, "k", "")
	for _, rep := range set.Representations {
		switch target {
		case "192":
			if rep.Bandwidth >= 192000 {
				return rep, nil
			}
		case "128":
			if rep.Bandwidth >= 128000 {
				return rep, nil
			}
		case "96":
			if rep.Bandwidth >= 96000 {
				return rep, nil
			}
		}
	}

	first := set.Representations[0]
	fmt.Printf("Audio quality %s not found, deferring to %s\n", quality, first.ID)
	return first, nil
}

// onDemandRequest performs a GET, optionally with a byte range, adding the same
// headers the rest of the downloader uses.
func onDemandRequest(url, byteRange string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	req.Header.Set("Origin", "https://static.crunchyroll.com")
	req.Header.Set("Referer", "https://static.crunchyroll.com/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:147.0) Gecko/20100101 Firefox/147.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return resp, nil
}

func downloadRange(url string, start, end int64) ([]byte, error) {
	resp, err := onDemandRequest(url, fmt.Sprintf("bytes=%d-%d", start, end))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

// responseRange reports the total size of the resource and the byte offset at
// which this response's body begins, so a partial download can be shown against
// the whole file. Range requests normally come back as 206 with a Content-Range
// header; if the server ignored the range (200), the body starts at zero.
func responseRange(resp *http.Response) (total, start int64, ok bool) {
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		rest := strings.TrimPrefix(cr, "bytes ")
		if rest != cr {
			dash := strings.IndexByte(rest, '-')
			slash := strings.LastIndexByte(rest, '/')
			if dash >= 0 && slash > dash {
				if s, errS := strconv.ParseInt(rest[:dash], 10, 64); errS == nil {
					if t, errT := strconv.ParseInt(rest[slash+1:], 10, 64); errT == nil {
						return t, s, true
					}
				}
			}
		}
	}
	if resp.ContentLength > 0 {
		return resp.ContentLength, 0, true
	}
	return 0, 0, false
}

// countingReader reports the number of bytes read from r via onRead.
type countingReader struct {
	r      io.Reader
	onRead func(n int)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 && c.onRead != nil {
		c.onRead(n)
	}
	return n, err
}

// streamRange downloads the resource from start to EOF, reporting absolute
// progress as (current, total) bytes through onProgress when the total is known.
func streamRange(w io.Writer, url string, start int64, onProgress func(current, total int64)) error {
	resp, err := onDemandRequest(url, fmt.Sprintf("bytes=%d-", start))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	total, base, known := responseRange(resp)
	if !known {
		_, err = io.Copy(w, resp.Body)
		return err
	}

	var done int64
	reader := &countingReader{
		r: resp.Body,
		onRead: func(n int) {
			done += int64(n)
			if onProgress != nil {
				onProgress(base+done, total)
			}
		},
	}
	_, err = io.Copy(w, reader)
	return err
}

func tempMediaFile(isVideo bool) string {
	pattern := "crdl-audio-*.mp3"
	if isVideo {
		pattern = "crdl-video-*.mp4"
	}
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return ""
	}
	name := f.Name()
	f.Close()
	return name
}

// selectOnDemandAdaptation finds the video or audio adaptation set and selects
// the representation to download from it.
func selectOnDemandAdaptation(sets []onDemandAdaptationSet, isVideo bool, quality string) (onDemandRepresentation, error) {
	for _, set := range sets {
		if set.IsVideo == isVideo {
			return selectOnDemandRepresentation(set, quality, isVideo)
		}
	}
	return onDemandRepresentation{}, fmt.Errorf("no %s adaptation set in on-demand manifest", videoOrAudio(isVideo))
}

func videoOrAudio(isVideo bool) string {
	if isVideo {
		return "video"
	}
	return "audio"
}

// downloadOnDemandParts downloads a single-file representation: the initialization
// range for key selection, then the remainder of the file (from the start of the
// index range to EOF) streamed to disk, then decrypts the whole thing.
func downloadOnDemandParts(title string, rep onDemandRepresentation, isVideo bool, keys []*widevine.Key) (string, error) {
	initStart, initEnd, err := parseByteRange(rep.InitRange)
	if err != nil {
		return "", fmt.Errorf("parse init range: %w", err)
	}
	initData, err := downloadRange(rep.BaseURL, initStart, initEnd)
	if err != nil {
		return "", fmt.Errorf("download init segment: %w", err)
	}

	indexStart, _, err := parseByteRange(rep.IndexRange)
	if err != nil {
		return "", fmt.Errorf("parse index range: %w", err)
	}

	filename := tempMediaFile(isVideo)
	encPath := filename + ".enc"
	encFile, err := os.Create(encPath)
	if err != nil {
		return "", err
	}
	defer os.Remove(encPath)
	defer encFile.Close()

	if _, err = encFile.Write(initData); err != nil {
		return "", fmt.Errorf("writing init segment: %w", err)
	}

	bar := newProgressBar(title, 0, "")
	if err = streamRange(encFile, rep.BaseURL, indexStart, func(current, total int64) {
		bar.setTotal(total)
		bar.update(current, current)
	}); err != nil {
		bar.finish(err)
		return "", err
	}
	bar.finish(nil)

	if _, err = encFile.Seek(0, io.SeekStart); err != nil {
		return "", fmt.Errorf("rewinding %s: %w", encPath, err)
	}

	file, err := os.Create(filename)
	if err != nil {
		return "", err
	}
	defer file.Close()

	if err = decryptMP4(initData, encFile, keys, file); err != nil {
		return "", fmt.Errorf("decryptMP4: %w", err)
	}

	return filename, nil
}
