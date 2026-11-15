# dvsplit

dvsplit inspects DV25 AVI recordings and splits them into scenes without
re-encoding. It is intended for archiving digitized MiniDV and DV tapes: video,
audio, and embedded DV metadata are preserved, and the source file stays untouched.

## Background

A tape capture often contains several camera recordings in one AVI file. DV frames
can contain the original recording date/time and a separate SMPTE timecode.
dvsplit uses discontinuities in those fields to find possible recording boundaries.
It operates offline and does not decode or analyze the picture.

Metadata cannot identify every camera start or stop. Continuous metadata can hide
boundaries, and clock adjustments can introduce them. Missing metadata alone does
not create a scene; without usable metadata, the entire source becomes one scene.

## Installation

Install [Go](https://go.dev/dl/) 1.27 or newer, then build from the repository root:

```powershell
go build -o dvsplit.exe ./cmd/dvsplit
.\dvsplit.exe --help
```

Move the executable to a directory on your `PATH`, or invoke it by its path.
dvsplit uses only the Go standard library and requires no CGO, FFmpeg, or other
runtime tools. Windows is the primary platform; the Go implementation is portable
to Linux and macOS. On those systems, build with `go build -o dvsplit ./cmd/dvsplit`.

For development, use `go run ./cmd/dvsplit <command> [options]`.

## Usage

### Scan and preview

```powershell
.\dvsplit.exe scan "D:\DV\Tape001.avi"
.\dvsplit.exe scan "D:\DV\Tape001.avi" --verbose
```

`scan` reports format and metadata availability, detects scenes, merges short
scenes, and lists planned output filenames and exact frame intervals. `--verbose`
adds stream/index details, metadata diagnostics, start timecodes, and boundary
reasons. It also checks export feasibility, destination conflicts, and source
aliases. It creates no files or directories and does not hash outputs or establish
filesystem write permissions.

### Split

```powershell
.\dvsplit.exe split "D:\DV\Tape001.avi"
```

`split` exports the same planned scenes. By default, output files go beside the
source AVI. Choose another directory by passing the same options to both commands:

```powershell
.\dvsplit.exe scan "D:\DV\Tape001.avi" --output "D:\DV\Tape001"
.\dvsplit.exe split "D:\DV\Tape001.avi" --output "D:\DV\Tape001"
```

The output directory is created after preflight succeeds. Filenames use the exact
first frame's recording timestamp, for example `2003-04-20_113837_001.avi`.
If unavailable, they use the source filename stem and scene number instead.
Recording times have no assumed timezone and are not assigned as filesystem times.

Every exported file is checked automatically, including separate SHA-256 checks
for DV and audio payloads. Existing files cause preflight to fail unless
`--overwrite` is supplied. Replacements are published only after verification.
On failure or cancellation, completed scenes remain and incomplete temporary files
are removed. Unrelated files are preserved.

### Options

Both commands accept the same options:

| Option | Default | Purpose |
|---|---|---|
| `--output <directory>` | Source directory | Set the planned/export destination |
| `--mode auto\|datecode\|timecode` | `auto` | Select metadata signals for scene detection |
| `--threshold <duration>` | `2s` | Datecode drift tolerance, plus a one-second precision allowance |
| `--min-duration <duration>` | `1s` | Merge short scenes without dropping frames; `0s` retains every detected scene |
| `--overwrite` | Disabled | Permit replacement of existing regular output files |
| `--json` | Disabled | Emit structured results on stdout |
| `--verbose` | Disabled | Show detailed inspection, frame bounds, and progress |

Durations use Go notation, such as `500ms`, `2s`, or `1m`; they must be nonnegative.
Options may precede or follow the source filename. Use `--` to end options before
a filename beginning with `--`.

Detection modes:

- `auto` uses both recording date/time and SMPTE timecode discontinuities.
- `datecode` uses complete recording date/time. Drift must exceed
  `--threshold` plus one second to create a boundary.
- `timecode` uses unexpected SMPTE jumps, resets, or drop-frame mode changes.
  `--threshold` has no effect in this mode.

Two-digit recording years are interpreted as 1970-2069. Short scenes merge into
their predecessor; a short first scene absorbs following scenes until it reaches
the minimum. A source shorter than the minimum remains one scene.

```powershell
.\dvsplit.exe scan "D:\DV\Tape001.avi" --mode datecode --threshold 2s --min-duration 0s
.\dvsplit.exe split "D:\DV\Tape001.avi" --min-duration 6s --overwrite
.\dvsplit.exe scan --help
.\dvsplit.exe split --help
```

### JSON and scripts

```powershell
.\dvsplit.exe scan "D:\DV\Tape001.avi" --json
.\dvsplit.exe split "D:\DV\Tape001.avi" --json
```

Both commands return source/output paths, format, scenes, warnings, and a nullable
error. Scan also includes inspection details. Each scene includes recording time,
start timecode, boundary reason, output filename, status, and verification state.
Scene numbers start at one; frame numbers start at zero and end frames are exclusive.
Unavailable timestamps are `null`.

Scan scenes are `planned` and unverified. Split statuses are `written`, `failed`,
or `not_started`; written files are verified. Export failures return a nonzero
exit code and a partial result. Argument, source-reading, and preflight failures
report an error on stderr without a JSON result. Split progress goes to stderr;
`--verbose` does not add text to JSON stdout.

## Supported formats and limitations

- DV25 DVSD AVI, Type-1 and Type-2.
- PAL: 720x576 at 25 fps; NTSC: 720x480 at 30000/1001 fps.
- Classic AVI and OpenDML, including files larger than 4 GiB.
- Separate Type-2 audio must be PCM or extensible PCM with consistent timing.
- Unsupported codecs, ambiguous layouts, malformed media, and unsafe audio timing
  produce errors. dvsplit does not capture tapes, transcode, or repair recordings.

The primary real-world validation source is PAL Type-2. NTSC, Type-1, extensible
PCM, multiple separate audio streams, and large files have synthetic coverage;
real-world playback interoperability for those cases remains unvalidated.

Implementation details are documented in the Go packages
[`internal/media`](internal/media/api.go), [`internal/scenes`](internal/scenes/scenes.go),
and [`internal/app`](internal/app/app.go). The
[technical specification](docs/dvsplit_specification.md) covers format requirements.

## License

[MIT](LICENSE). Copyright (c) 2026 Andreas Eisner.
