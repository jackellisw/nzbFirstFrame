# nzbFirstFrame

`nzbff` measures how long a video takes to start playing, and how long a seek
takes, on a usenet streaming setup:

```
jellyfin  ->  rclone mount  ->  infinidysk  ->  usenet provider
```

It measures each of these four layers on its own. When playback is slow, you
can see which layer adds the delay instead of only seeing the total.

![Terminal output of nzbff](docs/terminal.png)

<sub>Screenshots use the sample data in
[`internal/render/testdata/sample.json`](internal/render/testdata/sample.json).</sub>

## Requirements

- Go 1.27 or later, to build.
- `ffmpeg` and `ffprobe` on your `PATH`, for the jellyfin, rclone, and
  infinidysk layers.
- Network access to the parts of the stack you want to measure.

## Install

```sh
git clone https://github.com/jackellisw/nzbFirstFrame
cd nzbFirstFrame
make build        # writes bin/nzbff
```

## Quick start

1. Write a config file with every option commented:

   ```sh
   nzbff config init
   ```

   This creates `./nzbff.yaml`.

2. Fill in the URLs for your stack and add at least one target under
   `targets:`. A target is one video file. Set `jellyfin_item_id` for the
   jellyfin layer, `path` for the rclone and infinidysk layers, and `nzb` for
   the usenet layer.

3. Put secrets in environment variables, not in the file. The example config
   reads the Jellyfin API key from `NZBFF_JELLYFIN_API_KEY`:

   ```sh
   export NZBFF_JELLYFIN_API_KEY=...
   ```

4. Check the config, then preview what a run will measure:

   ```sh
   nzbff config validate
   nzbff run -dry-run
   ```

5. Run it:

   ```sh
   nzbff run
   ```

   A status line shows each measurement as it runs. The charts print when the
   run finishes. Press Ctrl-C to stop early and still get the charts for
   everything measured so far.

## Read the results

Each target gets one group of bars per probe. A probe is either `startup`,
which opens the file at the start, or a seek to a point such as `seek 50%`.
Each group has one bar per layer.

- The solid bar is the p50, the median of the measured runs.
- The faint bar continues to the p95, so a long faint tail means some runs
  were much slower than usual.
- `1/5 failed` means one of five runs failed or timed out. A layer where every
  run failed shows a red `✕` and the first error.

**Where the time goes** splits the startup time at the top layer into what
each layer adds. In the screenshot, usenet takes 306ms on its own, infinidysk
adds 887ms on top of that, rclone adds 265ms, and jellyfin adds 808ms. A
layer that measured faster than the one below it shows a negative number.

## Save a run and make an HTML report

Save the raw results as JSON. You can then draw them again in any format
without measuring again:

```sh
nzbff run -format json -o run.json
nzbff report run.json                              # terminal charts
nzbff report run.json -format html -o report.html
```

The HTML report is one file with no external requests, so it opens offline and
can be sent to someone as is. It has light and dark modes and works on a
phone. Hover a bar to see the exact value of every run.

![HTML report made by nzbff](docs/report.png)

## Commands

| command          | what it does                                          |
|------------------|-------------------------------------------------------|
| `nzbff run`      | measure startup and every seek point                  |
| `nzbff startup`  | measure startup only                                  |
| `nzbff seek`     | measure seek points only                              |
| `nzbff report`   | draw a saved JSON run again, in any output format     |
| `nzbff config`   | `init`, `validate`, `show`, or `path` for the config  |
| `nzbff version`  | print the version                                     |

Run `nzbff <command> -h` to see every flag. Some examples:

```sh
# Measure one file on the rclone mount only, with no config targets.
nzbff startup -layers rclone -path "movies/Foo (2024)/Foo.mkv"

# Ten runs of two seeks on one target, with rclone told to forget the file
# before each run.
nzbff seek -target foo -seek 10%,00:42:00 -iterations 10 -cold-cache
```

## Output formats

Choose a format with `-format` or `output.format`. Write to a file with `-o`.

| format     | output                                                  |
|------------|---------------------------------------------------------|
| `terminal` | the charts shown above (default)                        |
| `html`     | a self-contained report page                            |
| `json`     | every run plus summary stats, readable by `nzbff report` |
| `csv`      | one row per run                                         |

The terminal charts use your terminal theme's colours. Colour turns off when
the output is not a terminal, or when `NO_COLOR` is set.

## Configuration

Settings come from three places. Each one overrides the one before it:

1. Built-in defaults.
2. The config file.
3. Command-line flags.

`nzbff` uses the first config file it finds from this list:

1. The path given with `-config` or `-c`.
2. The path in `$NZBFF_CONFIG`.
3. `./nzbff.yaml`.
4. `nzbff/config.yaml` in your user config directory, then
   `~/.config/nzbff/config.yaml`.

Run `nzbff config path` to see which file it picked. Run `nzbff config show`
to see the final settings with secrets masked.

- A value can read an environment variable as `${VAR}`, or as
  `${VAR:-fallback}` to give a default. An unset variable with no default is
  an error.
- An unknown key is an error, so a typo can't fall back to a default without
  you noticing.
- When `profile.layers` is empty, `nzbff` measures every layer that has its
  section filled in.
- A seek point can be a percentage (`50%`), a duration (`90s`, `1m30s`), or a
  timestamp (`01:02:03`, `02:03`).

[`internal/config/nzbff.example.yaml`](internal/config/nzbff.example.yaml)
lists every option.

## How each layer is measured

**jellyfin, rclone, and infinidysk.** `nzbff` times `ffmpeg` from launch until
it has decoded one video frame. Each layer gives `ffmpeg` a different input:

- jellyfin: `/Videos/<item_id>/stream?static=true`, the original file through
  the Jellyfin API.
- rclone: the file on the rclone mount.
- infinidysk: the same file over HTTP, straight from infinidysk.

A seek passes `-ss` before `-i`, so `ffmpeg` opens the file at the seek point.
A seek measurement is a fresh open at that position, not a jump inside a file
that is already playing.

**usenet.** `nzbff` times one connection to the provider. It connects,
logs in, and downloads one full article from the largest file in the NZB that
is not a `.par2`. Startup uses the first article. A seek uses the article at
the same share of the file as the seek point is of the video.

Before measuring, `nzbff` reads each target's runtime once with `ffprobe`.
Percentage seek points are worked out from that runtime.

Warmup runs are not recorded. After the warmups, every run is recorded. A run
that fails or times out stays in the results as a failed run.

## Limits

- **Caches affect the split.** The "where the time goes" split is fair only
  when no layer reads from a cache that another layer filled. `-cold-cache`
  calls rclone's `vfs/forget` before every run. That drops rclone's directory
  entry for the file but not its cached file data, and rclone has no command
  to drop that data. If the mount uses `--vfs-cache-mode full`, `nzbff` warns
  you, because repeat reads may come from rclone's disk cache. `nzbff` can't
  clear infinidysk's own cache.
- **ffmpeg start-up time is included.** Starting `ffmpeg` adds a few tens of
  milliseconds to every jellyfin, rclone, and infinidysk measurement. It is
  the same for each of those layers, so the difference between them doesn't
  change.
- **Usenet seeks in RAR releases are approximate.** When a release is split
  into RAR volumes, the article that `nzbff` picks for a seek is inside one
  volume, not at the true position in the video. Article download time barely
  depends on which article it is.

## Development

```sh
make test          # unit tests, plus an end-to-end test against a fake stack
make vet
make screenshots   # redraw docs/*.png from the sample data (needs freeze and chromium)
```

The end-to-end test needs `ffmpeg`. It builds a small video, serves it
through fake Jellyfin, infinidysk, rclone, and NNTP servers, and runs a full
profile against them.

```
cmd/nzbff/            entry point: signals and exit code
internal/cli/         commands and flags
internal/config/      config schema, defaults, file lookup, validation
internal/profiler/    the measuring: ffmpeg and NNTP, cold cache, progress
internal/result/      the report: runs, summary stats, the per-layer split
internal/render/      terminal, HTML, JSON, and CSV output
internal/version/     build information
```
