# Crunchyroll Downloader

[![Tests](https://img.shields.io/github/actions/workflow/status/CuteTenshii/crunchyroll-downloader/tests.yml?branch=master&label=tests)](https://github.com/CuteTenshii/crunchyroll-downloader/actions/workflows/tests.yml)
[![Latest release](https://img.shields.io/github/v/release/CuteTenshii/crunchyroll-downloader)](https://github.com/CuteTenshii/crunchyroll-downloader/releases/latest)
[![Downloads](https://img.shields.io/github/downloads/CuteTenshii/crunchyroll-downloader/total)](https://github.com/CuteTenshii/crunchyroll-downloader/releases)
[![Go version](https://img.shields.io/github/go-mod/go-version/CuteTenshii/crunchyroll-downloader)](go.mod)
[![License](https://img.shields.io/github/license/CuteTenshii/crunchyroll-downloader)](LICENSE.txt)

Downloads anime from Crunchyroll and outputs them in a MKV file.

You won't be banned or anything, I downloaded all Kaguya-Sama seasons to test during 30 mins and everything went fine

## Features

- Supports choosing the audio and subtitles language, including downloading multiple of each into a single file
- Supports downloading subtitles and captions only, skipping video and audio
- Supports downloading audio only, saving each dub as its own .m4a file
- Supports saving subtitles/captions as separate sidecar files instead of muxing them into the MKV
- Supports converting subtitles/captions to .srt for universal compatibility
- Supports choosing the audio and video quality, or `best` for the highest available
- Decrypts Widevine DRM (requires: a `.wvd` file or `client_id.bin` and `private_key.pem` files)
- Adds metadata (like episode name) to the MKV container
- Parallel segment downloads (10 workers) for faster downloads
- Retry with backoff on connection errors
- Batch download from a list of URLs
- Select specific episodes by Crunchyroll episode number with `--episodes` (e.g. `--episodes 1-12,15`)

## Requirements

- [FFmpeg](https://www.ffmpeg.org/download.html#get-packages)
- To download Premium-only content, a Crunchyroll Premium account. No, this can't be bypassed and a free trial should be enough
- Either a `.wvd` file, or a `client_id.bin` and `private_key.pem`

## Download

Check the [latest release](https://github.com/CuteTenshii/crunchyroll-downloader/releases/latest) and download the file that corresponds to your OS.

## Usage

- Open a Terminal/Command prompt, and go to the folder where you downloaded the binary/cloned the repo
- Run the program with the options you want:
```shell
Usage of ./crunchyroll-downloader:
  -audio-lang string
        Audio language(s), comma-separated (e.g. "ja-JP,en-US"). Add ALL for every available dub; explicit languages lead, the first available track is default, and ALL alone prefers ja-JP (default "ja-JP")
  -audio-only
        Download audio only, skipping video, and save each dub as its own .m4a file. Combine with -subs-only to also get subtitles as separate files
  -audio-quality string
        Audio quality: "192k", "128k", "96k", or "best" for the highest available (default "192k")
  -cc-lang string
        Closed caption language(s), comma-separated (e.g. "en-US,ALL"). Add ALL for every available caption; downloaded in addition to --subs-lang
  -debug-manifest
        Log raw episode playback JSON and manifest XML, and which video/audio representation each track downloads
  -download-delay duration
        Minimum delay between episode downloads, to help avoid Crunchyroll's rate limiting (e.g. "30s", "2m")
  -episodes string
        Episode number(s) as shown on Crunchyroll, comma-separated and/or ranges (e.g. "1-12,15"); numbering may continue across seasons. Only applies to series URLs
  -etp-rt string
        The "etp_rt" cookie value of your account
  -file string
        Path to a text file with one URL per line
  -headless
        Print a plain started/finished line per track instead of live progress bars, for piping output to a log file
  -max-streams int
        Maximum playback streams (one per dub) open at once, from 1 to 8. Lower it if downloads fail with TOO_MANY_ACTIVE_STREAMS (default 5)
  -season int
        Season number. Not used if an episode link is entered
  -subs-lang string
        Subtitle language(s), comma-separated (e.g. "fr-FR,ALL"). Add ALL for every available subtitle; explicit languages lead, the first available track is default, and ALL alone prefers en-US (default "en-US")
  -subs-only
        Download subtitles and captions only, skipping video and audio. Combine with -audio-only to also get the audio
  -subs-separate
        Save subtitles and captions as separate files next to the video instead of muxing them into the MKV
  -subs-srt
        Convert downloaded subtitles and captions to .srt instead of keeping their original format (e.g. .ass, .vtt)
  -url string
        URL of the episode/season to download
  -video-quality string
        Video quality: a height such as "720p", or "best" for the highest available. A height the episode doesn't offer falls back to the closest lower one (default "1080p")
```

Ex: to download the first season of *Hell's Paradise*:
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/series/GJ0H7Q5ZJ/hells-paradise --season 1 --etp-rt replace_this
```

To download a specific episode:
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/watch/GE00198973JAJP/dawn-and-confusion --etp-rt replace_this
```

To download only episodes 1-12 and 15 of *Frieren* season 1:
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/series/GG5H5XQX4/frieren-beyond-journeys-end --season 1 --episodes 1-12,15 --etp-rt replace_this
```

`--episodes` matches the episode numbers Crunchyroll displays. These can restart each season (as with *Frieren*) or continue across seasons (as with *One Piece* and *Hell's Paradise* season 2, which starts at 14). Without `--season`, every season is filtered independently, and `0` can be used for specials. If a selection matches nothing, the error lists the numbers that season actually has.

To batch download from a file (one URL per line):
```shell
./crunchyroll-downloader --file list.txt --etp-rt replace_this --subs-lang pt-BR
```

To download multiple audio tracks and subtitles into a single file (the first available requested track of each kind is set as the default):
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/watch/GE00198973JAJP/dawn-and-confusion --etp-rt replace_this --audio-lang ja-JP,en-US --subs-lang en-US,es-419,de-DE
```

Add `ALL` to any language list to include every available language; listed languages come first. For example, `--subs-lang fr-FR,ALL` makes French the default subtitle and adds the rest:
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/watch/GE00198973JAJP/dawn-and-confusion --etp-rt replace_this --audio-lang ja-JP,ALL --subs-lang fr-FR,ALL --cc-lang ALL
```

To download only the subtitles/captions, skipping video and audio entirely (each language is saved as its own file, e.g. `Series S01E02 - Title [1080p] [en-US].ass`, captions get a `[CC]` suffix):
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/watch/GE00198973JAJP/dawn-and-confusion --etp-rt replace_this --subs-only --subs-lang en-US,es-419 --cc-lang en-US
```

To download normally but keep the subtitles/captions as separate files next to the MKV instead of muxing them in:
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/watch/GE00198973JAJP/dawn-and-confusion --etp-rt replace_this --subs-separate --subs-lang en-US,es-419
```

Add `--subs-srt` to any of the above to convert the subtitles/captions to .srt (instead of Crunchyroll's native .ass/.vtt) for wider player compatibility:
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/watch/GE00198973JAJP/dawn-and-confusion --etp-rt replace_this --subs-separate --subs-srt --subs-lang en-US
```

To download only the audio, skipping video (each dub is saved as its own file, e.g. `Series S01E02 - Title [1080p] [en-US].m4a`, with the AAC audio copied as-is). Add `--subs-only` to get the subtitles as separate files too, e.g. to add dubs and subtitles to your own Blu-ray rips:
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/watch/GE00198973JAJP/dawn-and-confusion --etp-rt replace_this --audio-only --subs-only --audio-lang en-US,es-419 --subs-lang en-US
```

To download the highest video and audio quality each episode offers instead of the 1080p/192k defaults. A specific height picks the highest-bitrate encode at that resolution, and falls back to the closest lower one when an episode doesn't offer it. Either way, the file is named after the resolution actually downloaded (e.g. `[720p]`). An episode already downloaded at any quality is skipped, so delete the old file to download it again at a different one. Add `--debug-manifest` to log which resolution, bitrate and codec each track actually downloaded:
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/watch/GE00198973JAJP/dawn-and-confusion --etp-rt replace_this --video-quality best --audio-quality best
```

If you're getting rate-limited while downloading a season/batch, wait at least this long between each episode:
```shell
./crunchyroll-downloader --url https://www.crunchyroll.com/series/GJ0H7Q5ZJ/hells-paradise --season 1 --etp-rt replace_this --download-delay 30s
```

If Crunchyroll rate-limits an episode anyway, it's retried in place (starting at `-download-delay`, or 1 minute if unset, doubling up to 30 minutes on repeated hits) instead of moving on to the next episode and tripping the same limit again.

## Building

### Requirements

- [Go](https://go.dev/dl/)

### Guide

- Clone this repository
- Open a Terminal/Command prompt, and go to the folder where you cloned the repo
- Run `go build .`

## Help

### How do I get my `etp_rt` cookie?

- Go to https://crunchyroll.com
- Open Developer Tools
- Firefox: Go to *Storage* then *Cookies*<br />Chrome: Go to *Application* then *Cookies*
- Select the Crunchyroll domain, then copy the `etp_rt` cookie value

![](.github/screenshots/etp-rt-cookie.png)

### What is a `.wvd` file and do I really need one?

Yes, Crunchyroll uses DRM-only content. This file is used to get a Widevine license, which gives the keys to decrypt the media.

If you don't have a rooted Android device or are just lazy, search "ready to use cdms" and you'll find plenty of websites providing those files.

## License

This project is licensed under the MIT License. See [LICENSE.txt](LICENSE.txt)
