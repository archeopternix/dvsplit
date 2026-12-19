# dvsplit

dvsplit inspects DV25 AVI and supported HDV MPEG transport recordings and splits
them into scenes without re-encoding. Video, audio, and supported camera metadata
are preserved, and the source file stays untouched.

## Background

A tape capture often contains several camera recordings in one AVI file. DV frames
can contain the original recording date/time and a separate SMPTE timecode.
dvsplit uses discontinuities in those fields to find possible recording boundaries.
It operates offline and does not decode or analyze the picture.

Metadata cannot identify every camera start or stop. Continuous metadata can hide
boundaries, and clock adjustments can introduce them. Missing metadata alone does
not create a scene; without usable metadata, the entire source becomes one scene.

## Installation

Download the GUI from [GitHub Releases](https://github.com/archeopternix/dvsplit/releases).
Version tags such as `v1.0.0` publish GUI archives and SHA-256 hashes in `checksums.txt`.

- **Windows amd64** — Extract the ZIP and run `dvsplit-gui.exe`.
- **Linux amd64 or arm64** — Extract the matching tarball and run `./dvsplit-gui`.
  To add the launcher and icon to your applications menu, run these commands
  from the extracted directory with `~/.local/bin` on your desktop session's `PATH`.

  ```sh
  install -Dm755 dvsplit-gui ~/.local/bin/dvsplit-gui
  install -Dm644 dvsplit-gui.png ~/.local/share/icons/hicolor/256x256/apps/dvsplit-gui.png
  install -Dm644 dvsplit-gui.desktop ~/.local/share/applications/dvsplit-gui.desktop
  ```

### Build from source

Install [Go](https://go.dev/dl/) 1.27 or newer, then run the Windows build script
from the repository root. It builds the CLI and desktop GUI with CGO disabled.

```powershell
.\build.cmd
.\dvsplit.exe --help
.\dvsplit-gui.exe
```

The script accepts an optional CLI output path followed by an optional GUI output
path. Move either executable to a directory on your `PATH`, or invoke it by its
path.
dvsplit uses the pinned pure-Go [gompeg](https://github.com/archeopternix/gompeg)
`avi`/`dv`, `mpegts`, `mpeg2`, and `mp2` packages for media inspection. The pinned
pure-Go `go-astits/v3` dependency supplies transport packet handling and passthrough.
No CGO, FFmpeg, or other runtime tools are required.
The Windows wizard uses GoYUI, which uses GoGPU with Vulkan by default. It needs a Vulkan-capable
graphics driver and runs without a separate GoGPU runtime. The desktop app was
verified on Windows amd64. The desktop package documentation is available with
`go doc ./internal/gui`.

On Linux and macOS, build the CLI with `go build -o dvsplit ./cmd/dvsplit`.

For development, use `go run ./cmd/dvsplit <command> [options]`.
If gompeg requires repository authentication, configure Git access and set
`GOPRIVATE=github.com/archeopternix/gompeg` before fetching dependencies.
Running a built executable requires no network access.

## Desktop GUI

1. Drop a DV25 AVI or HDV transport recording onto the window or click to browse.
   The wizard requires a filename extension and checks the recording contents.
2. Combine a sequential number, recording timestamp and start frame. The wizard
   previews up to three filenames and checks every clip for duplicate names.
   Timestamp-only names can include a three-digit clip index. Missing timestamps
   appear as `unknown`. The broadcast format uses `00` for the frame field.
3. **Simulation** lists planned files and conflicts without saving media. Use
   **Back** to adjust names. **Split files** writes verified clips beside the
   source and reports the results. **Cancel** or Esc keeps completed clips.

Existing files are protected. Both modes write a UTF-8 log beside the source
or fall back to `%APPDATA%\dvsplit\logs` on Windows.

## Usage

### Scan and preview

```powershell
.\dvsplit.exe scan "D:\DV\Tape001.avi"
.\dvsplit.exe scan "D:\DV\Tape001.avi" --verbose
```

`scan` reports format and metadata availability, detects scenes, merges short
scenes, and lists planned output filenames and export frame intervals. `--verbose`
adds stream/index details, metadata diagnostics, start timecodes, and boundary
reasons. It also checks export feasibility, destination conflicts, and source
aliases. It creates no files or directories and does not hash outputs or establish
filesystem write permissions.

### HDV MPEG files

```powershell
.\dvsplit.exe scan "D:\HDV\Tape001.m2t" --verbose
.\dvsplit.exe split "D:\HDV\Tape001.mpeg" --output "D:\HDV\Scenes" --cut gop
```

File content determines the reader. Extensions such as `.avi`, `.m2t`, `.ts`,
`.mts`, `.m2ts`, `.mpg`, and `.mpeg` are hints, compared case-insensitively.
Renamed files and files without extensions work when their content is supported;
a conflicting recognized extension produces a warning. MPEG Program Streams and
raw elementary video are detected and rejected explicitly. `.mpg`/`.mpeg` inputs
are supported when they contain a transport stream.

HDV outputs use `.m2t`. Supported Sony AUX recording dates/times can identify
scene candidates at GOP precision. Tape timecode labels are reported but their
exact frame association is not established, so they do not drive HDV timecode
detection. Without recognized recording metadata, the preview contains one scene
when export is feasible. GOP header timecode is never substituted for camera data.

`--cut gop` selects independent GOPs that also begin complete video PES units.
Boundaries can move forward or merge when no separate safe cut exists. JSON
`cut` details and verbose scene rows report detected bounds, actual frame bounds,
start adjustments, metadata precision, and audio offsets in 90 kHz ticks.
`--cut strict` requires exact safe cuts and rejects inferred camera cuts whose
AUX association is only known at GOP precision. Passing `--cut` for AVI is an error.

Each audio cut must also begin a complete MP2 frame at a PES boundary within one
MP2 frame of the video cut. All selected PES payloads and their timestamp labels
are verified independently after writing; original program/stream descriptors
and private PES are retained. Continuity counters are regenerated, tables and a
source PCR anchor are provided at the output start, and timestamps are preserved.
No sequence-end codes or media payloads are synthesized to make a cut succeed.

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

The output directory is created after preflight succeeds. Output filenames use
the source filename stem and a scene number padded to at least three digits,
starting at `001`. For example, `Tape001.avi` produces `Tape001_001.avi`, and
`Tape001.m2t` produces `Tape001_001.m2t`.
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
| `--pattern <pattern>` | `<name>_000` | Set the output filename stem |
| `--mode auto\|datecode\|timecode` | `auto` | Select metadata signals for scene detection |
| `--threshold <duration>` | `2s` | Datecode drift tolerance, plus a one-second precision allowance |
| `--min-duration <duration>` | `1s` | Merge short scenes without dropping frames; `0s` retains every detected scene |
| `--overwrite` | Disabled | Permit replacement of existing regular output files |
| `--cut gop\|strict` | `gop` for HDV | Choose independent GOP cuts or require exact safe cuts; HDV only |
| `--json` | Disabled | Emit structured results on stdout |
| `--verbose` | Disabled | Show detailed inspection, frame bounds, and progress |

Durations use Go notation, such as `500ms`, `2s`, or `1m`; they must be nonnegative.
Options may precede or follow the source filename. Use `--` to end options before
a filename beginning with `--`.

### Filename patterns

The desktop default is `<name>_0000` and the CLI default is `<name>_000`. The
exporter appends `.avi` or `.m2t` according to the detected format.

| Token | Expansion |
|---|---|
| `<name>` | Source basename without its final extension |
| `0`, `00`, `0000`, etc. | One-based scene number, padded to the number of zeros |
| `yyyy`, `yy`, `MM`, `dd` | Recording year, two-digit year, month, and day |
| `hh`, `mm`, `ss` | Recording hour (24-hour), minute, and second |
| `sss` | `000` padding for timestamps recorded to the second |

Tokens are case-sensitive. Quote literal text with single quotes and use two
single quotes for a literal apostrophe. Unavailable recording time expands to
`unknown` for date and time tokens, including `sss`. The millisecond padding
carries no measured subsecond precision.

Patterns describe a basename. Windows-invalid characters such as colons are
replaced with hyphens. Preflight rejects path separators, reserved device names,
and filename collisions. Add a scene number token when date-based names can
repeat.

```powershell
.\dvsplit.exe scan "D:\DV\Tape001.avi" --pattern '<name>_0000' --json
.\dvsplit.exe split "D:\DV\Tape001.avi" --pattern 'yyyy-MM-dd_hh-mm-ss_0000'
```

### Detection modes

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
- HDV: a stable single-program 188-byte MPEG-TS with one supported MPEG-2 video
  stream, optional MPEG-1 Layer II audio, and private PES. Source endpoints must
  establish independent video start and a complete final GOP boundary.
- 192/204-byte transport variants are identified but not exported. Cuts inside
  PES units, ambiguous frame ordering, repeated-field timing, unverified video
  tails, undeclared PIDs, and changing transport programs fail explicitly.
- HDV retains bounded metadata indexes (at most 1,048,576 PES/clock records and
  1,048,576 GOP records); compressed media is streamed. Capacity limits fail.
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
HDV manual checks and remaining native-capture/playback gaps are documented in
the [HDV specification](docs/dvsplit_hdv_codex_spec.md).

Implementation details are documented in the Go packages
[`internal/media`](internal/media/api.go), [`internal/scenes`](internal/scenes/scenes.go),
and [`internal/app`](internal/app/app.go). The
[technical specification](docs/dvsplit_specification.md) covers format requirements.

## License

[MIT](LICENSE). Copyright (c) 2026 Andreas Eisner.
