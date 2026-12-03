# Changelog

## 1.7.1

- Added `--max-streams` (1-8, default 5) to cap how many playback streams are open at once. Downloading many dubs of an episode (e.g. `--audio-lang ALL`) used to open a stream for every dub at the same time, which failed with `TOO_MANY_ACTIVE_STREAMS`
- Subtitles in a dub's own language, such as English subtitles when the English dub is also downloaded, now come from another version's full track. They used to come from the dub itself, whose track only translates on-screen signs. The signs-only track is now used only when no other downloaded version has that language

## 1.7.0

- Added `--episodes` to download only some episodes of a series by the numbers Crunchyroll displays (e.g. `--episodes 1-12,15`). Without `--season`, each season is filtered separately, and `0` selects specials. Since numbering can restart each season or continue from the last one, a selection that matches nothing lists the numbers that season actually has
- Added `--output-dir` to download into a folder other than the current directory. Each series still gets its own subfolder inside it
- Added `--temp-dir` to store video, audio and subtitle files before merging somewhere other than the system temp directory, for when that is too small for multi-GB downloads
- Added `--headless`, which prints one started/finished/failed line per track instead of live progress bars, so output can be piped to a log file without escape codes
- Decryption now works one fragment at a time instead of loading each whole track into memory, which held every track of an episode in RAM at once and could run smaller machines out of memory ([#37](https://github.com/CuteTenshii/crunchyroll-downloader/issues/37))
- Streams that can't be decrypted correctly, such as ones that rotate keys partway through or are missing encryption info for some samples, now fail the episode with an error instead of silently leaving seconds of noise in the file. Malformed MP4 data now fails the episode instead of crashing the whole program
- Episode filenames over 255 bytes are now shortened instead of failing at the merge step with FFmpeg's "Invalid argument" error ([#81](https://github.com/CuteTenshii/crunchyroll-downloader/issues/81)). The episode title is cut first and marked with `…`, and the series name only as a last resort. The full title is still written to the file's metadata
- An episode that fails partway through, for example on a rate limit, now deletes the tracks it had already downloaded instead of leaving them in the temp directory until it fills up with "disk quota exceeded" errors ([#72](https://github.com/CuteTenshii/crunchyroll-downloader/issues/72))
- Fixed the `season_number` metadata being set to the episode number
- Seasons with no downloadable episodes are now skipped instead of crashing

## 1.6.0

- Added `--download-delay` to wait a minimum time between episode downloads, which helps avoid Crunchyroll's rate limiting on season and batch downloads ([#42](https://github.com/CuteTenshii/crunchyroll-downloader/issues/42), [#57](https://github.com/CuteTenshii/crunchyroll-downloader/issues/57))
- A rate-limited episode is now retried in place, waiting `--download-delay` (or 1 minute if unset) and doubling up to 30 minutes on repeated hits, instead of moving on and hitting the same limit on the next episode
- `ALL` can now be combined with specific languages in `--audio-lang`, `--subs-lang` and `--cc-lang` (e.g. `--subs-lang fr-FR,ALL`). The listed languages come first and the first one is the default track. `ALL` on its own prefers `ja-JP` audio and `en-US` subtitles
- Subtitles and closed captions are now collected from every downloaded audio version, so captions that only exist on a dub (like the English dub's English captions) are no longer reported as unavailable
- FFmpeg is now found when it's in the same folder as the downloader, which previously failed on Windows with "cannot run executable found relative to current directory". A missing FFmpeg is reported at startup instead of after every track has downloaded ([#61](https://github.com/CuteTenshii/crunchyroll-downloader/issues/61))
- An invalid or expired `--etp-rt` cookie now exits with a clear message instead of printing "Access token expired. Refetching one..." forever
- Fixed a crash when removing a player stream failed during cleanup

## 1.5.1

- Audio dubs, subtitles, closed captions and the video track now download concurrently instead of one after another, making multi-language downloads much faster
- Added progress bars showing percentage, segment count and download speed (Mbps) for every active download
- Playback errors now surface the API's error reason, and rate-limited (429) responses print a hint to wait or use a different account ([#47](https://github.com/CuteTenshii/crunchyroll-downloader/issues/47))
- Fixed a bug where retrying a request after refreshing an expired access token sent an empty or truncated body, breaking license requests

## 1.4.0

- Added support for on-demand (single-file) manifests and normalized non-Widevine PSSH system IDs, fixing "PSSH not found" and PlayReady errors on some episodes ([#8](https://github.com/CuteTenshii/crunchyroll-downloader/issues/8), [#38](https://github.com/CuteTenshii/crunchyroll-downloader/issues/38), [#39](https://github.com/CuteTenshii/crunchyroll-downloader/issues/39))
- Fixed a crash when the playback response "error" field is a boolean or number instead of a string ([#29](https://github.com/CuteTenshii/crunchyroll-downloader/issues/29))
- Fixed audio language selection so dubs resolve from the versions list instead of silently downloading the original language ([#35](https://github.com/CuteTenshii/crunchyroll-downloader/issues/35))
- Unavailable subtitle and caption locales are now skipped instead of aborting the whole episode ([#27](https://github.com/CuteTenshii/crunchyroll-downloader/issues/27))
- Unavailable audio locales are now skipped, downloading whichever of the requested languages are available ([#28](https://github.com/CuteTenshii/crunchyroll-downloader/issues/28))
- Fixed URL parsing for locale-prefixed links such as /fr/series/...

## 1.3.0

- Large downloads no longer buffer the entire file in memory. Segments are written to disk as they arrive, so memory use no longer scales with the length of the title — movie-length media previously crashed with an out-of-memory error
- The decryption key is now selected by matching each track's key ID, instead of always using the first key in the Widevine license, which could decrypt to garbage
- Added `--cc-lang` to download closed captions (dubtitles) in addition to `--subs-lang`
- `--audio-lang all` and `--subs-lang all` download every available track
- Subtitles no longer depend on which audio track came first
- Added CI: tests, cross-platform builds, vet and gofmt on every push and pull request

## 1.2.0

- Added support for downloading multiple audio tracks and multiple subtitles into a single file (`--audio-lang ja-JP,en-US`, `--subs-lang en-US,es-419`). The first of each is marked as the default track, and each track is tagged with its language so media servers can select them.
- An episode is skipped if any requested audio or subtitle language is unavailable for it.
- Parallel segment downloads (10 workers) for much faster downloads
- Retry with backoff on connection errors instead of crashing
- Added `--urls` flag to batch download from a text file with one URL per line
- Invalid URLs in batch mode are skipped instead of stopping the whole process

## 1.1.1

- Optimized code, tried to handle errors
- Some random fixes
- Added a way to automatically refetch an access token if the current one expires

## 1.1.0

- Added support for downloading entire seasons
- Fixed MPD parsing
- Temporary downloaded files (video, audio segments and subtitles) are now stored in the OS temporary files then deleted
- Fixed FFmpeg merge command
- Docs improvements
- Support for `device_id.bin` and `private_key.pem` files

## 1.0.0

Initial release
