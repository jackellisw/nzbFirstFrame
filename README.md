# nzbFirstFrame

`nzbff` profiles **startup time (time to first frame)** and **seek time** across a
usenet streaming stack:

```
jellyfin  ->  rclone mount  ->  infinidysk  ->  usenet provider
```

Each hop can be measured on its own (a *layer*), so latency can be attributed to the
hop that adds it rather than only seen end to end.

| layer        | what is measured                                    |
|--------------|-----------------------------------------------------|
| `jellyfin`   | HTTP stream through the Jellyfin API (full stack)   |
| `rclone`     | file reads on the rclone mount (skips Jellyfin)     |
| `infinidysk` | HTTP reads straight from infinidysk (skips rclone)  |
| `usenet`     | raw NNTP connect / article latency (provider floor) |

Results come out as terminal charts, a self-contained HTML report, JSON or CSV.

## Build

```sh
make build        # -> bin/nzbff
make test
```

## Usage

```sh
nzbff config init                 # write an annotated ./nzbff.yaml
export NZBFF_JELLYFIN_API_KEY=...
nzbff config validate
nzbff run -dry-run                # show the plan without measuring
nzbff run                         # startup + seeks, charts in the terminal
nzbff startup -layers rclone -path "movies/Foo (2024)/Foo.mkv"
nzbff seek -target foo -seek 10%,00:42:00 -iterations 10 -cold-cache
nzbff config show                 # effective config, secrets redacted
```

Run `nzbff <command> -h` for every flag.

## Output

`-format` (or `output.format`) picks how results are shown:

| format     | what you get                                                       |
|------------|--------------------------------------------------------------------|
| `terminal` | bar charts per target, plus where the startup time goes (default)  |
| `html`     | one self-contained page with charts, light and dark, works offline |
| `json`     | every sample plus a summary; re-render it later with `nzbff report` |
| `csv`      | one row per sample                                                 |

Measure once, then render the saved run any way you like:

```sh
nzbff run -format json -o run.json
nzbff report run.json                         # terminal charts
nzbff report run.json -format html -o report.html
```

Colour follows your terminal theme and turns off when output isn't a terminal
or `NO_COLOR` is set.

## How it measures

- **jellyfin, rclone, infinidysk:** wall time for `ffmpeg` to open the input
  and decode one video frame. jellyfin reads
  `/Videos/<item_id>/stream?static=true`, rclone reads the file on the mount,
  infinidysk reads the file over HTTP. A seek opens the input at the seek
  point (`-ss` before `-i`), so it measures a cold open at that position.
- **usenet:** wall time to connect, authenticate and fetch one whole article
  (`BODY`) from the NZB's largest non-par2 file: the first segment for
  startup, or the segment at the seek point's share of the runtime. For a
  release split into RAR volumes that segment sits inside one volume, so the
  position is approximate; article latency barely depends on which article
  is fetched.
- The runtime is probed once per target with `ffprobe`, and percentage seek
  points resolve against it.
- Every run after the warmups is recorded. A run that fails or times out is
  kept as a failed sample, not dropped, and shows up in every output.
- **Where the time goes** subtracts each layer's p50 from the p50 of the
  layer above it. That split is only fair when no layer is served from a
  cache another layer warmed. `-cold-cache` calls rclone's `vfs/forget`
  before every run, which drops the file's directory entry but not cached
  file data: rclone has no rc command for that. If the mount uses
  `--vfs-cache-mode full`, nzbff warns, and repeat reads may come from
  rclone's disk cache. infinidysk's own cache can't be flushed from here.
- ffmpeg's process start adds a constant few tens of milliseconds to every
  ffmpeg layer. It cancels out of the layer-to-layer differences.

## Configuration

Precedence, lowest to highest: **built-in defaults → config file → CLI flags**.

The config file is the first of: `-config`/`-c`, `$NZBFF_CONFIG`, `./nzbff.yaml`,
`<user config dir>/nzbff/config.yaml`, `~/.config/nzbff/config.yaml`
(`nzbff config path` shows which one is used). With none found, defaults + flags are used.

- Values can reference the environment as `${VAR}` or `${VAR:-fallback}` — keep secrets
  out of the file. Unset variables without a fallback are an error.
- Unknown keys are rejected, so typos don't silently fall back to defaults.
- `profile.layers` left empty means "every layer whose section is configured".
- Seek points accept percentages (`50%`), Go durations (`90s`, `1m30s`) or timestamps
  (`01:02:03`, `02:03`).

See [`internal/config/nzbff.example.yaml`](internal/config/nzbff.example.yaml) for every option.

## Layout

```
cmd/nzbff/            entrypoint (signal handling, exit code)
internal/cli/         subcommands, flag -> config overrides
internal/config/      schema, defaults, file discovery, env expansion, validation
internal/profiler/    measurement (stub)
internal/version/     build info
```
