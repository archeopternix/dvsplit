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
dvsplit uses the pinned pure-Go [gompeg](https://github.com/archeopternix/gompeg)
`avi`/`dv` packages for container and DV structure handling; those packages use
only the Go standard library. No CGO, FFmpeg, or other runtime tools are required.
Windows is the primary platform; the Go implementation is portable
to Linux and macOS. On those systems, build with `go build -o dvsplit ./cmd/dvsplit`.

For development, use `go run ./cmd/dvsplit <command> [options]`.
If gompeg requires repository authentication, configure Git access and set
`GOPRIVATE=github.com/archeopternix/gompeg` before fetching dependencies.
Running a built executable requires no network access.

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
Verbose split progress includes frame intervals and verification status; the
streaming writer does not provide a precomputed output-byte estimate.

## Supported formats and limitations

- DV25 DVSD AVI, Type-1 and Type-2.
- PAL: 720x576 at 25 fps; NTSC: 720x480 at 30000/1001 fps.
- Classic AVI and OpenDML, including files larger than 4 GiB.
- Separate Type-2 audio must be PCM or extensible PCM with consistent timing.
- Unsupported codecs, ambiguous layouts, malformed media, and unsafe audio timing
  produce errors. dvsplit does not capture tapes, transcode, or repair recordings.
- gompeg bounds streams to 32, retained headers/metadata to 4 MiB, and RIFF/movi
  ranges to 1,024. Output segments are at most 1 GiB and 65,536 index entries.
  Capacity limits fail explicitly. Input indexes can be absent, invalid, or
  unverified with warnings; exported files require valid indexes and no AVI
  diagnostics after complete readback.

The gompeg integration's manual verification and remaining gaps are recorded in
the [implementation plan](docs/implement_gompeg_plan.md). Earlier validation used
PAL Type-2 capture media and synthetic cases; those results do not establish
interoperability for every format after changing the container implementation.

Implementation details are documented in the Go packages
[`internal/media`](internal/media/api.go), [`internal/scenes`](internal/scenes/scenes.go),
and [`internal/app`](internal/app/app.go). The
[technical specification](docs/dvsplit_specification.md) covers format requirements.

## License

[MIT](LICENSE). Copyright (c) 2026 Andreas Eisner.
