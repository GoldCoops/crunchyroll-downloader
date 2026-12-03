package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	runtimedebug "runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iyear/gowidevine"
	"github.com/unki2aut/go-mpd"
)

const maxWorkers = 10

func buildUrl(base, representationId, file string, partNum *int64) string {
	if partNum != nil {
		file = strings.ReplaceAll(file, "$Number$", fmt.Sprintf("%05d", *partNum))
		file = strings.ReplaceAll(file, "$Number%05d$", fmt.Sprintf("%05d", *partNum))
	}
	return base + strings.ReplaceAll(file, "$RepresentationID$", representationId)
}

func downloadPart(url string) ([]byte, error) {
	maxRetries := 5
	for attempt := 0; attempt < maxRetries; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}

		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Origin", "https://static.crunchyroll.com")
		req.Header.Set("Referer", "https://static.crunchyroll.com/")
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:147.0) Gecko/20100101 Firefox/147.0")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			if attempt < maxRetries-1 {
				continue
			}
			return nil, fmt.Errorf("failed after %d retries: %w", maxRetries, err)
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			if attempt < maxRetries-1 {
				continue
			}
			return nil, fmt.Errorf("failed after %d retries, status: %d", maxRetries, resp.StatusCode)
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			if attempt < maxRetries-1 {
				continue
			}
			return nil, fmt.Errorf("failed reading body after %d retries: %w", maxRetries, err)
		}
		return body, nil
	}
	return nil, fmt.Errorf("failed after %d retries", maxRetries)
}

func getFilename(set *mpd.AdaptationSet, subExt string) string {
	if set == nil {
		if subExt == "" {
			subExt = "ass"
		}
		f, _ := os.CreateTemp("", "crdl-subs-*."+subExt)
		return f.Name()
	}
	for _, representation := range set.Representations {
		if representation.Height != nil {
			f, _ := os.CreateTemp("", "crdl-video-*.mp4")
			return f.Name()
		} else if representation.Bandwidth != nil {
			f, _ := os.CreateTemp("", "crdl-audio-*.mp3")
			return f.Name()
		}
	}
	return ""
}

// maxBufferedSegments bounds how many segments may be resident in memory at
// once, counting both in-flight downloads and payloads still waiting to be
// written. Without it the workers race arbitrarily far ahead of the sequential
// writer whenever an early segment is slow, which is what exhausted memory on
// movie-length titles.
const maxBufferedSegments = maxWorkers * 2

// streamSegments fetches every url concurrently but writes the payloads to w
// strictly in index order, releasing each one as soon as it has been written.
// Peak memory is therefore bounded by maxBufferedSegments rather than growing
// with the length of the media.
//
// onProgress, if non-nil, is called with the running count of fetched segments.
func streamSegments(w io.Writer, urls []string, fetch func(string) ([]byte, error), onProgress func(fetched int64)) error {
	total := len(urls)
	if total == 0 {
		return nil
	}

	var (
		mu      sync.Mutex
		cond    = sync.NewCond(&mu)
		payload = make([][]byte, total)
		ready   = make([]bool, total)
		failure error
	)

	abort := make(chan struct{})
	var abortOnce sync.Once
	fail := func(err error) {
		mu.Lock()
		if failure == nil {
			failure = err
		}
		mu.Unlock()
		cond.Broadcast()
		abortOnce.Do(func() { close(abort) })
	}

	// A worker claims a slot before claiming an index, so the indices held at
	// any moment are always the lowest outstanding ones. That ordering is what
	// guarantees the writer's next index is always held by a live worker and
	// can never be starved by later segments hogging every slot.
	slots := make(chan struct{}, maxBufferedSegments)
	var next atomic.Int64
	var fetched atomic.Int64

	var wg sync.WaitGroup
	for n := 0; n < maxWorkers; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case slots <- struct{}{}:
				case <-abort:
					return
				}

				i := int(next.Add(1) - 1)
				if i >= total {
					<-slots
					return
				}

				data, err := fetch(urls[i])
				if err != nil {
					fail(err)
					return
				}

				mu.Lock()
				payload[i] = data
				ready[i] = true
				mu.Unlock()
				cond.Broadcast()

				if onProgress != nil {
					onProgress(fetched.Add(1))
				}
			}
		}()
	}

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for i := 0; i < total; i++ {
			mu.Lock()
			for !ready[i] && failure == nil {
				cond.Wait()
			}
			if failure != nil {
				mu.Unlock()
				return
			}
			data := payload[i]
			payload[i] = nil
			mu.Unlock()

			_, err := w.Write(data)
			<-slots
			if err != nil {
				fail(fmt.Errorf("writing segment %d: %w", i, err))
				return
			}
		}
	}()

	wg.Wait()
	<-writerDone

	mu.Lock()
	defer mu.Unlock()
	return failure
}

func downloadParts(title string, baseUrl, representationId *string, set *mpd.AdaptationSet, keys []*widevine.Key) (string, error) {
	initUrl := buildUrl(*baseUrl, *representationId, *set.SegmentTemplate.Initialization, nil)
	initData, err := downloadPart(initUrl)
	if err != nil {
		return "", err
	}

	timeline := expandTimeline(set.SegmentTemplate.SegmentTimeline.S, 1)
	total := len(timeline)
	urls := make([]string, total)
	for i, item := range timeline {
		urls[i] = buildUrl(*baseUrl, *representationId, *set.SegmentTemplate.Media, &item)
	}

	filename := getFilename(set, "")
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

	bar := newProgressBar(title, int64(total), "segments")
	var totalBytes atomic.Int64
	fetch := func(url string) ([]byte, error) {
		data, err := downloadPart(url)
		if err == nil {
			totalBytes.Add(int64(len(data)))
		}
		return data, err
	}
	err = streamSegments(encFile, urls, fetch, func(fetched int64) {
		bar.update(fetched, totalBytes.Load())
	})
	bar.finish(err)
	if err != nil {
		return "", err
	}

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

// downloadAudioTrack downloads a version's audio representation into a temporary
// file. sets is non-nil only for on-demand manifests.
func downloadAudioTrack(manifest *mpd.MPD, sets []onDemandAdaptationSet, locale, quality string, keys []*widevine.Key) (string, error) {
	track := trackTitle(locale) + " audio"
	title := "Downloading " + track
	if isOnDemand(manifest) {
		rep, err := selectOnDemandAdaptation(sets, false, quality)
		if err != nil {
			return "", fmt.Errorf("%s: %w", track, err)
		}
		logSelection(track, rep.ID, 0, 0, rep.Bandwidth, rep.Codecs)
		return downloadOnDemandParts(title, rep, false, keys)
	}
	audioSet := manifest.Period[0].AdaptationSets[1]
	rep, err := selectRepresentation(audioSet, false, quality)
	if err != nil {
		return "", fmt.Errorf("%s: %w", track, err)
	}
	logSelection(track, *rep.ID, 0, 0, uintValue(rep.Bandwidth), stringValue(rep.Codecs))
	return downloadParts(title, &rep.BaseURL[0].Value, rep.ID, audioSet, keys)
}

// downloadVideoTrack downloads the video representation into a temporary file
// and returns the height it was downloaded at, or 0 if the manifest omits it.
// The video track is identical across dubs, so it is downloaded only once.
func downloadVideoTrack(manifest *mpd.MPD, sets []onDemandAdaptationSet, quality string, keys []*widevine.Key) (string, uint64, error) {
	if isOnDemand(manifest) {
		rep, err := selectOnDemandAdaptation(sets, true, quality)
		if err != nil {
			return "", 0, err
		}
		logSelection("video", rep.ID, rep.Width, rep.Height, rep.Bandwidth, rep.Codecs)
		file, err := downloadOnDemandParts("Downloading video", rep, true, keys)
		return file, rep.Height, err
	}
	videoSet := manifest.Period[0].AdaptationSets[0]
	rep, err := selectRepresentation(videoSet, true, quality)
	if err != nil {
		return "", 0, err
	}
	logSelection("video", *rep.ID, uintValue(rep.Width), uintValue(rep.Height), uintValue(rep.Bandwidth), stringValue(rep.Codecs))
	file, err := downloadParts("Downloading video", &rep.BaseURL[0].Value, rep.ID, videoSet, keys)
	return file, uintValue(rep.Height), err
}

func downloadSubs(url, format string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Origin", "https://static.crunchyroll.com")
	req.Header.Set("Referer", "https://static.crunchyroll.com/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:147.0) Gecko/20100101 Firefox/147.0")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	filename := getFilename(nil, format)
	file, err := os.Create(filename)
	if err != nil {
		return "", err
	}
	if _, err = file.Write(body); err != nil {
		file.Close()
		return "", err
	}
	file.Close()

	return filename, nil
}

// buildGuidByLocale maps each available audio locale to its playback GUID. The
// episode's "versions" list is authoritative; the episode's own content ID is
// only a fallback for single-audio content where the API lists no versions.
// Crunchyroll sets "audio_locale" to the preferred language (which may be a dub)
// while the episode ID still points at the original, so mapping audio_locale to
// the content ID directly would resolve the dub to the wrong (original) stream.
func buildGuidByLocale(info EpisodeInfo, baseContentId string) map[string]string {
	guidByLocale := map[string]string{}
	for _, v := range info.EpisodeMetadata.Versions {
		guidByLocale[v.AudioLocale] = v.GUID
	}
	if len(guidByLocale) == 0 && info.EpisodeMetadata.AudioLocale != "" {
		guidByLocale[info.EpisodeMetadata.AudioLocale] = baseContentId
	}
	return guidByLocale
}

// mergeSubtitleAndCaptions combines the subtitles and captions offered by every
// audio version of an episode. Subtitles (translation scripts) are usually
// identical across versions, but captions (closed captions) transcribe a
// specific dub and only appear on that version's playback. Taking the first
// downloadable entry per locale preserves the union without duplication.
func mergeSubtitleAndCaptions(episodes []Episode) (subtitles, captions map[string]*Subtitle) {
	subtitles = map[string]*Subtitle{}
	captions = map[string]*Subtitle{}
	for _, ep := range episodes {
		for locale, sub := range ep.Subtitles {
			// A dub's subtitles in its own language only translate on-screen
			// signs, so prefer another version's full track for that locale.
			if locale != ep.AudioLocale && sub != nil && (subtitles[locale] == nil || subtitles[locale].URL == "") {
				subtitles[locale] = sub
			}
		}
		for locale, cc := range ep.Captions {
			if cc != nil && (captions[locale] == nil || captions[locale].URL == "") {
				captions[locale] = cc
			}
		}
	}
	// Fall back to the signs-only track when no other version offers the locale.
	for _, ep := range episodes {
		locale := ep.AudioLocale
		if sub := ep.Subtitles[locale]; sub != nil && (subtitles[locale] == nil || subtitles[locale].URL == "") {
			subtitles[locale] = sub
		}
	}
	return subtitles, captions
}

// filterAvailableLangs drops subtitle/caption locales that the episode does not
// offer, warning about each one instead of aborting the whole download. Subtitles
// are optional, so a missing locale (e.g. the default "en-US" on a movie) should
// not prevent the video and audio from being saved.
func filterAvailableLangs(langs []string, available map[string]*Subtitle, kind string, episode int) []string {
	var filtered []string
	for _, locale := range langs {
		if available[locale] == nil {
			fmt.Printf("! %s locale %s is not available for episode %v, skipping it.\n", kind, locale, episode)
			continue
		}
		filtered = append(filtered, locale)
	}
	return filtered
}

func requestsAll(langs []string) bool {
	for _, locale := range langs {
		if strings.EqualFold(locale, "all") {
			return true
		}
	}
	return false
}

// expandLangs keeps explicitly requested locales first, then adds available
// locales in stable order. With ALL alone, the usual default locale leads when
// offered. Lists without ALL are returned unchanged, including duplicates and
// missing locales, so their existing handling remains intact.
func expandLangs(requested, available []string, preferred string) []string {
	if !requestsAll(requested) {
		return requested
	}

	selected := make([]string, 0, len(requested)+len(available))
	seen := make(map[string]bool, len(requested)+len(available))
	for _, locale := range requested {
		if strings.EqualFold(locale, "all") || seen[locale] {
			continue
		}
		selected = append(selected, locale)
		seen[locale] = true
	}
	if len(selected) == 0 {
		for _, locale := range available {
			if locale == preferred {
				selected = append(selected, locale)
				seen[locale] = true
				break
			}
		}
	}
	sort.Strings(available)
	for _, locale := range available {
		if !seen[locale] {
			selected = append(selected, locale)
			seen[locale] = true
		}
	}
	return selected
}

// additionalVersionGUIDs finds unselected dubs whose playback may offer other
// subtitles or captions. Sorting by locale keeps the first merged track for a
// repeated language stable across runs.
func additionalVersionGUIDs(guidByLocale map[string]string, selected []string) []string {
	seen := make(map[string]bool, len(selected))
	for _, guid := range selected {
		seen[guid] = true
	}
	locales := make([]string, 0, len(guidByLocale))
	for locale := range guidByLocale {
		if locale != "" {
			locales = append(locales, locale)
		}
	}
	sort.Strings(locales)
	var guids []string
	for _, locale := range locales {
		guid := guidByLocale[locale]
		if guid != "" && !seen[guid] {
			guids = append(guids, guid)
			seen[guid] = true
		}
	}
	return guids
}

// availableSubtitleLangs excludes entries with no downloadable file from ALL.
// Explicit requests still use filterAvailableLangs and retain their old rules.
func availableSubtitleLangs(tracks map[string]*Subtitle) []string {
	available := make([]string, 0, len(tracks))
	for locale, track := range tracks {
		if locale != "" && track != nil && track.URL != "" {
			available = append(available, locale)
		}
	}
	return available
}

func downloadEpisode(baseContentId string, info EpisodeInfo, audioLangs, subsLangs, ccLangs []string, videoQuality, audioQuality *string, baseDirectory string) (err error) {
	cleanSeriesTitle := truncateFilename(sanitizeFilename(info.EpisodeMetadata.SeriesTitle), maxFilenameBytes)
	cleanEpisodeTitle := sanitizeFilename(info.Title)

	if _, err := os.Stat(filepath.Join(baseDirectory, cleanSeriesTitle)); err != nil {
		_ = os.MkdirAll(filepath.Join(baseDirectory, cleanSeriesTitle), 0777)
	}

	outputFile := filepath.Join(baseDirectory, cleanSeriesTitle, episodeFilename(
		cleanSeriesTitle,
		info.EpisodeMetadata.SeasonNumber,
		info.EpisodeMetadata.EpisodeNumber,
		cleanEpisodeTitle,
		*videoQuality,
	))

	// -subs-only and -audio-only each pick one part to download, saved as
	// separate files next to where the MKV would go; together they pick both.
	// Either way the video is skipped.
	downloadVideo := !*subsOnly && !*audioOnly
	downloadAudio := !*subsOnly || *audioOnly
	if *audioOnly && !*subsOnly {
		subsLangs, ccLangs = nil, nil
	}
	separateSubs := *subsSeparate || !downloadVideo

	// The MKV is named after the resolution it actually downloaded at, which
	// "best" or an unavailable height can't predict, so a copy at any quality
	// counts as downloaded.
	if downloadVideo {
		if existing := findDownloadedEpisode(filepath.Join(baseDirectory, cleanSeriesTitle), cleanSeriesTitle, info.EpisodeMetadata.SeasonNumber, info.EpisodeMetadata.EpisodeNumber, cleanEpisodeTitle); existing != "" {
			fmt.Printf("Episode %v is already downloaded as %s, skipping...\n", info.EpisodeMetadata.EpisodeNumber, filepath.Base(existing))
			return
		}
	}

	// Resolve each requested audio locale to its version GUID. Each dub is a
	// separate playback stream with its own manifest, token and Widevine keys.
	guidByLocale := buildGuidByLocale(info, baseContentId)

	availableAudio := make([]string, 0, len(guidByLocale))
	for locale, guid := range guidByLocale {
		if locale != "" && guid != "" {
			availableAudio = append(availableAudio, locale)
		}
	}
	audioLangs = expandLangs(audioLangs, availableAudio, "ja-JP")

	type audioVersion struct {
		locale    string
		contentId string
	}
	var versions []audioVersion
	for _, locale := range audioLangs {
		guid, ok := guidByLocale[locale]
		if !ok {
			fmt.Printf("! Audio locale %s is not available for episode %v, skipping it.\n", locale, info.EpisodeMetadata.EpisodeNumber)
			continue
		}
		versions = append(versions, audioVersion{locale: locale, contentId: guid})
	}
	if len(versions) == 0 {
		fmt.Printf("! None of the requested audio locales are available for episode %v, aborting this episode.\n", info.EpisodeMetadata.EpisodeNumber)
		return
	}

	// With -audio-only, dubs already on disk are skipped like a finished MKV.
	// Adding -subs-only keeps every version, since each is a subtitle source.
	if *audioOnly && !*subsOnly {
		var missing []audioVersion
		for _, version := range versions {
			if _, statErr := os.Stat(audioOutputFile(outputFile, version.locale)); statErr != nil {
				missing = append(missing, version)
			}
		}
		if len(missing) == 0 {
			fmt.Printf("Episode %v is already downloaded, skipping...\n", info.EpisodeMetadata.EpisodeNumber)
			return
		}
		versions = missing
	}

	fmt.Printf("Downloading: %s (S%02vE%02v) from %s\n", info.Title, info.EpisodeMetadata.SeasonNumber, info.EpisodeMetadata.EpisodeNumber, info.EpisodeMetadata.SeriesTitle)

	// Space this download out from the previous one, if a delay is configured.
	// Applied here rather than around the whole function so that episodes
	// already on disk (returned above) don't burn the wait for nothing.
	backoff.wait()

	// tempFiles tracks every decrypted video/audio/subtitle file written to
	// disk for this episode, so a failure partway through (rate limit,
	// network error, a sibling track failing) doesn't leak them forever.
	// The success path (mergeEverything) already removes its inputs once it
	// has consumed them, so this only has to clean up what a failure left
	// behind.
	var (
		tempMu    sync.Mutex
		tempFiles []string
	)
	addTempFile := func(path string) {
		if path == "" {
			return
		}
		tempMu.Lock()
		tempFiles = append(tempFiles, path)
		tempMu.Unlock()
	}
	defer func() {
		// Start the backoff clock as soon as this download is over, success or
		// not, so a failed/rate-limited attempt doesn't get retried immediately.
		backoff.done()

		print("Cleaning up...\n")

		if r := recover(); r != nil {
			if e, ok := r.(error); ok {
				err = e
			} else {
				err = fmt.Errorf("%v", r)
			}
			if *debug {
				fmt.Printf("Recovered from error: %v\n%s\n", r, runtimedebug.Stack())
			} else {
				fmt.Printf("Recovered from error: %v\n", r)
			}
		}

		// On failure, remove every decrypted track this episode wrote to
		// disk before hitting the error. A successful run already consumed
		// and removed these via mergeEverything, so this is a no-op
		// (os.Remove on an already-gone path) in that case.
		if err != nil {
			tempMu.Lock()
			leaked := tempFiles
			tempMu.Unlock()
			for _, path := range leaked {
				_ = os.Remove(path)
			}
		}
	}()

	// ALL covers the episode, including captions attached to dubs whose audio
	// was not selected. Only their subtitle lists are needed, so each of these
	// streams is closed again straight away.
	var extraEpisodes []Episode
	if requestsAll(subsLangs) || requestsAll(ccLangs) {
		selectedGUIDs := make([]string, len(versions))
		for i, version := range versions {
			selectedGUIDs[i] = version.contentId
		}
		localeByGUID := make(map[string]string, len(guidByLocale))
		for locale, guid := range guidByLocale {
			localeByGUID[guid] = locale
		}
		for _, guid := range additionalVersionGUIDs(guidByLocale, selectedGUIDs) {
			ep, release, fetchErr := openStream(guid)
			if fetchErr != nil {
				if errors.Is(fetchErr, ErrRateLimited) {
					panic(fetchErr)
				}
				fmt.Printf("! Playback %s is unavailable; skipping its subtitles and captions: %v\n", guid, fetchErr)
				continue
			}
			release()
			ep.AudioLocale = localeByGUID[guid]
			extraEpisodes = append(extraEpisodes, ep)
		}
	}

	// Download every audio dub and the video track concurrently. Each dub has
	// its own playback stream, token and license keys; openStream caps how many
	// streams are open at once.
	episodes := make([]Episode, len(versions))
	audioTracks := make([]mediaTrack, len(versions))
	var videoFile string
	var downloadedHeight uint64

	var (
		wg       sync.WaitGroup
		errMu    sync.Mutex
		firstErr error
	)
	fail := func(err error) {
		errMu.Lock()
		if firstErr == nil && err != nil {
			firstErr = err
		}
		errMu.Unlock()
	}

	for i, version := range versions {
		wg.Add(1)
		go func(i int, version audioVersion) {
			defer wg.Done()

			// Don't open any more streams once a sibling has failed.
			errMu.Lock()
			failed := firstErr != nil
			errMu.Unlock()
			if failed {
				return
			}

			episode, release, err := openStream(version.contentId)
			if err != nil {
				fail(fmt.Errorf("opening playback for %s: %w", version.locale, err))
				return
			}
			defer release()
			episode.AudioLocale = version.locale
			episodes[i] = episode

			// Past this point only the subtitle list was needed from the stream.
			if !downloadAudio {
				return
			}
			if *audioOnly {
				if _, statErr := os.Stat(audioOutputFile(outputFile, version.locale)); statErr == nil {
					return
				}
			}

			manifest, body, err := parseManifest(episode.ManifestURL)
			if err != nil {
				fail(fmt.Errorf("parsing manifest for %s: %w", version.locale, err))
				return
			}
			pssh := getPssh(manifest)
			if pssh == nil {
				fail(fmt.Errorf("PSSH not found for %s", version.locale))
				return
			}
			keys, err := getLicense(*pssh, version.contentId, episode.Token)
			if err != nil {
				fail(fmt.Errorf("getLicense for %s: %w", version.locale, err))
				return
			}

			var sets []onDemandAdaptationSet
			if isOnDemand(manifest) {
				var err error
				sets, err = parseOnDemand(body)
				if err != nil {
					fail(err)
					return
				}
			}

			if i == 0 && downloadVideo {
				// The video and the first audio track share this version's keys,
				// so they download concurrently with each other and everything
				// else.
				type trackResult struct {
					file   string
					height uint64
					err    error
				}
				videoCh := make(chan trackResult, 1)
				go func() {
					file, height, err := downloadVideoTrack(manifest, sets, *videoQuality, keys)
					videoCh <- trackResult{file, height, err}
				}()

				audioFile, err := downloadAudioTrack(manifest, sets, version.locale, *audioQuality, keys)
				if err != nil {
					// Join the video download before unwinding so its progress
					// bar can't race the deferred cleanup.
					<-videoCh
					fail(err)
					return
				}
				audioTracks[i] = mediaTrack{file: audioFile, locale: version.locale}
				addTempFile(audioFile)

				video := <-videoCh
				if video.err != nil {
					fail(video.err)
					return
				}
				videoFile, downloadedHeight = video.file, video.height
				addTempFile(videoFile)
			} else {
				audioFile, err := downloadAudioTrack(manifest, sets, version.locale, *audioQuality, keys)
				if err != nil {
					fail(err)
					return
				}
				audioTracks[i] = mediaTrack{file: audioFile, locale: version.locale}
				addTempFile(audioFile)
			}
		}(i, version)
	}

	wg.Wait()
	if firstErr != nil {
		panic(firstErr)
	}

	// Name the MKV, and any subtitles saved beside it, after the resolution
	// actually downloaded rather than the one requested.
	if downloadVideo && downloadedHeight > 0 {
		outputFile = filepath.Join(baseDirectory, cleanSeriesTitle, episodeFilename(
			cleanSeriesTitle,
			info.EpisodeMetadata.SeasonNumber,
			info.EpisodeMetadata.EpisodeNumber,
			cleanEpisodeTitle,
			fmt.Sprintf("%dp", downloadedHeight),
		))
	}

	// Versions whose audio wasn't downloaded leave an empty slot.
	var downloadedAudio []mediaTrack
	for _, track := range audioTracks {
		if track.file != "" {
			downloadedAudio = append(downloadedAudio, track)
		}
	}
	audioTracks = downloadedAudio

	// Merge subtitles and captions across versions. Subtitles (translation
	// scripts) are usually identical across versions, while captions are the
	// per-dub transcriptions that only exist on their own version.
	subtitles, captions := mergeSubtitleAndCaptions(append(episodes, extraEpisodes...))

	subsLangs = expandLangs(subsLangs, availableSubtitleLangs(subtitles), "en-US")
	ccLangs = expandLangs(ccLangs, availableSubtitleLangs(captions), "")

	fmt.Printf("Audio locales: %s | Subtitle locales: %s | CC locales: %s\n",
		strings.Join(audioLangs, ", "), strings.Join(subsLangs, ", "), strings.Join(ccLangs, ", "))

	subsLangs = filterAvailableLangs(subsLangs, subtitles, "Subtitle", info.EpisodeMetadata.EpisodeNumber)
	ccLangs = filterAvailableLangs(ccLangs, captions, "Closed caption", info.EpisodeMetadata.EpisodeNumber)

	// Build the list of subtitle and caption downloads.
	type subJob struct {
		url    string
		format string
		locale string
		isCC   bool
	}
	var subJobs []subJob
	for _, locale := range subsLangs {
		sub := subtitles[locale]
		subJobs = append(subJobs, subJob{url: sub.URL, format: sub.Format, locale: locale})
	}
	for _, locale := range ccLangs {
		cc := captions[locale]
		subJobs = append(subJobs, subJob{url: cc.URL, format: cc.Format, locale: locale, isCC: true})
	}

	// Standalone subtitle files already on disk are skipped. The stat uses the
	// post-conversion format (-subs-srt forces .srt) so it matches whatever
	// exportSubtitles will actually write.
	if separateSubs {
		finalFormat := func(format string) string {
			if *subsSRT {
				return "srt"
			}
			return format
		}
		var missing []subJob
		for _, job := range subJobs {
			if _, statErr := os.Stat(subsOutputFile(outputFile, job.locale, finalFormat(job.format), job.isCC)); statErr != nil {
				missing = append(missing, job)
			}
		}
		subJobs = missing
	}

	if !downloadVideo && len(audioTracks) == 0 && len(subJobs) == 0 {
		fmt.Printf("Episode %v is already downloaded, skipping...\n", info.EpisodeMetadata.EpisodeNumber)
		return nil
	}

	subTracks := make([]mediaTrack, len(subJobs))
	for j, job := range subJobs {
		wg.Add(1)
		go func(j int, job subJob) {
			defer wg.Done()
			file, err := downloadSubs(job.url, job.format)
			if err != nil {
				fail(fmt.Errorf("downloading subtitles for %s: %w", trackTitle(job.locale), err))
				return
			}
			addTempFile(file)
			format := job.format
			if *subsSRT {
				var convErr error
				file, format, convErr = convertSubtitleToSRT(file, format)
				if convErr != nil {
					fail(fmt.Errorf("converting subtitles to srt for %s: %w", trackTitle(job.locale), convErr))
					return
				}
				addTempFile(file)
			}
			subTracks[j] = mediaTrack{file: file, locale: job.locale, format: format, isCC: job.isCC}
		}(j, job)
	}

	wg.Wait()
	if firstErr != nil {
		panic(firstErr)
	}
	if len(subTracks) > 0 {
		fmt.Println("Downloaded subtitles!")
	}

	if downloadVideo {
		muxedSubs := subTracks
		if separateSubs {
			muxedSubs = nil
		}
		mergeEverything(videoFile, audioTracks, muxedSubs, outputFile, info)
	} else {
		exportAudio(audioTracks, outputFile)
	}
	if separateSubs {
		exportSubtitles(subTracks, outputFile)
	}
	return nil
}

// downloadEpisodeWithRetry runs downloadEpisode, retrying the same episode
// with a growing delay whenever Crunchyroll rate-limits the account, instead
// of moving on to the next episode and immediately tripping the same rate
// limit again.
func downloadEpisodeWithRetry(baseContentId string, info EpisodeInfo, audioLangs, subsLangs, ccLangs []string, videoQuality, audioQuality *string, baseDirectory string) {
	for {
		err := downloadEpisode(baseContentId, info, audioLangs, subsLangs, ccLangs, videoQuality, audioQuality, baseDirectory)
		if err == nil {
			backoff.resetRateLimit()
			return
		}
		if !errors.Is(err, ErrRateLimited) {
			return
		}

		wait := backoff.rateLimitWait()
		retryAt := time.Now().Add(wait)
		fmt.Printf("Retrying this episode in %s [%s]...\n", wait.Round(time.Second), retryAt.Local().Format(time.Kitchen))
		time.Sleep(wait)
	}
}

func downloadSeason(videoQuality, audioQuality *string, audioLangs, subsLangs, ccLangs []string, episodes []SeasonEpisode, baseDirectory string) {
	fmt.Printf("Downloading season %v of %s (%v episodes)\n\n", episodes[0].SeasonNumber, episodes[0].SeriesTitle, len(episodes))

	for _, episode := range episodes {
		info := EpisodeInfo{
			EpisodeMetadata: EpisodeMetadata{
				SeriesTitle:        episode.SeriesTitle,
				SeasonNumber:       episode.SeasonNumber,
				EpisodeNumber:      episode.EpisodeNumber,
				AudioLocale:        episode.AudioLocale,
				Versions:           episode.Versions,
				AvailabilityStarts: episode.AvailabilityStarts,
			},
			Title: episode.Title,
		}

		downloadEpisodeWithRetry(episode.ID, info, audioLangs, subsLangs, ccLangs, videoQuality, audioQuality, baseDirectory)
	}
}
