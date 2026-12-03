package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

var languageNames = map[string]string{
	"ja-JP":  "日本語",
	"en-US":  "English",
	"en-IN":  "English (India)",
	"id-ID":  "Bahasa Indonesia",
	"ms-MY":  "Bahasa Melayu",
	"ca-ES":  "Català",
	"de-DE":  "Deutsch",
	"es-419": "Español (América Latina)",
	"es-ES":  "Español (España)",
	"fr-FR":  "Français",
	"it-IT":  "Italiano",
	"pl-PL":  "Polski",
	"pt-BR":  "Português (Brasil)",
	"pt-PT":  "Português (Portugal)",
	"vi-VN":  "Tiếng Việt",
	"tr-TR":  "Türkçe",
	"ru-RU":  "Русский",
	"ar-SA":  "العربية",
	"hi-IN":  "हिंदी",
	"ta-IN":  "தமிழ்",
	"te-IN":  "తెలుగు",
	"zh-CN":  "中文 (普通话)",
	"zh-HK":  "中文 (粵語)",
	"zh-TW":  "中文 (國語)",
	"ko-KR":  "한국어",
	"th-TH":  "ไทย",
}

// languageCodes maps a Crunchyroll locale to its ISO 639-2 code, used for the
// ffmpeg "language" stream tag so media servers can select tracks correctly.
var languageCodes = map[string]string{
	"ja-JP":  "jpn",
	"en-US":  "eng",
	"en-IN":  "eng",
	"id-ID":  "ind",
	"ms-MY":  "msa",
	"ca-ES":  "cat",
	"de-DE":  "deu",
	"es-419": "spa",
	"es-ES":  "spa",
	"fr-FR":  "fra",
	"it-IT":  "ita",
	"pl-PL":  "pol",
	"pt-BR":  "por",
	"pt-PT":  "por",
	"vi-VN":  "vie",
	"tr-TR":  "tur",
	"ru-RU":  "rus",
	"ar-SA":  "ara",
	"hi-IN":  "hin",
	"ta-IN":  "tam",
	"te-IN":  "tel",
	"zh-CN":  "zho",
	"zh-HK":  "zho",
	"zh-TW":  "zho",
	"ko-KR":  "kor",
	"th-TH":  "tha",
}

var (
	// Characters that are illegal in Windows filenames or break the final path.
	illegalFilenameChars = regexp.MustCompile(`[\\/:*?"<>|'’\x60“”]`)
	underscoreRuns       = regexp.MustCompile(`_+`)
)

// sanitizeFilename replaces characters that cannot appear in a filename with
// underscores, collapses the resulting runs, and trims trailing spaces and dots
// that Windows silently strips. Empty input yields "Unknown".
func sanitizeFilename(name string) string {
	if name == "" {
		return "Unknown"
	}
	res := illegalFilenameChars.ReplaceAllString(name, "_")
	res = underscoreRuns.ReplaceAllString(res, "_")
	return strings.TrimRight(res, " .")
}

// maxFilenameBytes caps a single path component. NTFS allows 255 UTF-16 code
// units and ext4/APFS 255 bytes; UTF-8 never needs fewer bytes than UTF-16
// needs units, so a 255-byte cap satisfies both.
const maxFilenameBytes = 255

// minTitleBytes is the shortest truncated episode title worth keeping. With
// less room than this the title is dropped instead of cut to a stub.
const minTitleBytes = 16

// truncationMark is appended to an episode title that had to be shortened.
const truncationMark = "…"

// episodeFilename builds "<series> SxxEyy - <title> [<quality>].mkv" from
// already-sanitized parts, shortened to fit maxFilenameBytes. The episode
// title is cut first; if not even minTitleBytes of it fits, it is dropped, and
// only then is the series title cut. The result depends only on its inputs, so
// the already-downloaded check still matches on a re-run.
func episodeFilename(series string, season, episode int, title, quality string) string {
	tag := fmt.Sprintf(" S%02dE%02d", season, episode)
	suffix := " [" + quality + "].mkv"

	name := series + tag + " - " + title + suffix
	if len(name) <= maxFilenameBytes {
		return name
	}

	budget := maxFilenameBytes - len(series+tag+" - "+truncationMark+suffix)
	if budget >= minTitleBytes {
		if short := truncateFilename(title, budget); short != "" {
			return series + tag + " - " + short + truncationMark + suffix
		}
	}

	return truncateFilename(series, maxFilenameBytes-len(tag+suffix)) + tag + suffix
}

// findDownloadedEpisode returns the MKV already in dir for this episode at any
// quality, or "" if there is none. A file matches when it is exactly what
// episodeFilename names the episode at the quality in the file's own tag, so a
// title shortened to fit that tag still lines up.
func findDownloadedEpisode(dir, series string, season, episode int, title string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		name := entry.Name()
		open := strings.LastIndex(name, " [")
		if entry.IsDir() || open < 0 || !strings.HasSuffix(name, "].mkv") {
			continue
		}
		quality := name[open+len(" [") : len(name)-len("].mkv")]
		if episodeFilename(series, season, episode, title, quality) == name {
			return filepath.Join(dir, name)
		}
	}
	return ""
}

// truncateFilename shortens s to at most n bytes without splitting a UTF-8
// sequence, backing up to a word boundary when one is reasonably close, and
// trims the trailing punctuation the cut exposes (including the spaces and
// dots Windows would silently strip from a directory name).
func truncateFilename(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if s[cut] != ' ' {
		if i := strings.LastIndexByte(s[:cut], ' '); i > cut/2 {
			cut = i
		}
	}
	return strings.TrimRight(s[:cut], " .,;-")
}
