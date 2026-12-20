# dvsplit

## Overview

dvsplit splits DV25 AVI and HDV tape captures into individual scenes without
re-encoding. It works offline, preserves video, audio, and supported camera
metadata, and leaves the original recording untouched.

To find scene boundaries, dvsplit looks for jumps in the recording date and
time or, for DV, the camera's SMPTE timecode. You can preview the detected
scenes before saving any clips.

## Desktop GUI

Download the `dvsplit-gui_` archive for your system from
[Releases](https://github.com/archeopternix/dvsplit/releases) and extract it.

- **Windows (amd64)** — Run `dvsplit-gui.exe` with a Vulkan-capable graphics driver.
- **Linux (amd64 or arm64)** — Run `./dvsplit-gui` from the extracted directory.

### Install the Linux desktop launcher (optional)

Run these commands from the extracted GUI directory. Make sure
`~/.local/bin` is on your desktop session's `PATH`.

```sh
install -Dm755 dvsplit-gui ~/.local/bin/dvsplit-gui
install -Dm644 dvsplit-gui.desktop ~/.local/share/applications/dvsplit-gui.desktop
install -Dm644 dvsplit-gui.png ~/.local/share/icons/hicolor/256x256/apps/dvsplit-gui.png
```

### Open a recording

Drop a recording onto the window or click **Browse files**. dvsplit reads the
recording and marks the detected scenes on the timeline.

![Drop a recording or browse for a file](img/DVS1.png)

### Choose filenames

Combine a sequential number, recording timestamp, and start frame number.
Adjust the starting number and digit count, then check the first three names
in **Preview**. The timeline below shows the scene boundaries and total duration.

![Filename options and a timeline with five detected scenes](img/DVS2.png)

### Preview the split (optional)

Select **Simulation** to see every planned filename and check for conflicts
without saving clips. Select **Back** to adjust the names or start the export.

![Simulation results showing five planned clips and no media saved](img/DVS3.png)

### Split the recording

Select **Split files** to write and verify clips beside the source recording.
The timeline shows how many clips are complete and how many remain. **Cancel**
stops the export and keeps completed clips. Existing files are protected.

![Export in progress with four clips written and seven remaining](img/DVS4.png)

### Review the results

Check the output folder, total size, and status of each clip. Select **Exit**
when you're done.

![Export summary listing eleven successfully written clips](img/DVS5.png)

## CLI Overview

Use `scan` to preview a split and `split` to export the clips. Both commands
accept the same options and support JSON output for scripts.

Download the `dvsplit_` archive from [Releases](https://github.com/archeopternix/dvsplit/releases)
for Windows (amd64) or Linux (amd64 or arm64). Extract it and run
`.\dvsplit.exe --help` on Windows or `./dvsplit --help` on Linux.

### Build from source

Build the CLI from the repository root with [Go](https://go.dev/dl/) 1.27.3
or newer. dvsplit uses the public [gompeg](https://github.com/archeopternix/gompeg)
library and runs without FFmpeg or other external tools.

**Windows** — The build script creates both the CLI and desktop app.

```powershell
.\build.cmd
.\dvsplit.exe --help
```

**Linux and macOS** — Build the CLI and use `./dvsplit` in place of
`.\dvsplit.exe` in the examples below.

```sh
go build -o dvsplit ./cmd/dvsplit
./dvsplit --help
```

## Supported Formats

| Format | Supported recordings | Output |
|---|---|---|
| DV25 AVI | Type-1 and Type-2 DVSD in classic AVI or OpenDML, including files over 4 GiB. Separate Type-2 audio can be PCM or extensible PCM. | `.avi` |
| HDV MPEG-TS | Single-program, 188-byte transport streams with MPEG-2 video and optional MPEG-1 Layer II audio and private PES data. | `.m2t` |

DV25 supports PAL (720×576 at 25 fps) and NTSC (720×480 at 30000/1001 fps).
For Type-2 AVI, dvsplit warns if separate audio differs from video by at least
one sample and accepts differences up to one video frame. The final clip
keeps the original audio endpoint. This assumes both streams start together.

For HDV, dvsplit uses Sony AUX recording timestamps to detect scenes at
group-of-pictures (GOP) precision.

dvsplit identifies the format from the file contents. HDV transport streams
can use `.m2t`, `.ts`, `.mts`, `.m2ts`, `.mpg`, or `.mpeg` extensions.

## CLI Usage

### Scan

Preview scene boundaries, filenames, and destination conflicts without creating
files or directories. Use `--verbose` to see why each boundary was detected.

```powershell
.\dvsplit.exe scan "D:\DV\Tape001.avi"
.\dvsplit.exe scan "D:\HDV\Tape002.m2t" --verbose
```

To preview timestamped filenames in a separate folder and get JSON output, run

```powershell
.\dvsplit.exe scan "D:\DV\Tape001.avi" --output "D:\DV\Scenes" --pattern 'yyyy-MM-dd_hh-mm-ss_000' --json
```

### Split

Use the same destination, naming, and detection options as your scan to export
the scenes you previewed. By default, dvsplit writes clips beside the source,
starting with `Tape001_001.avi` or `Tape002_001.m2t`.

```powershell
.\dvsplit.exe split "D:\DV\Tape001.avi" --output "D:\DV\Scenes" --pattern 'yyyy-MM-dd_hh-mm-ss_000'
.\dvsplit.exe split "D:\HDV\Tape002.m2t" --cut gop
```

dvsplit verifies each clip before replacing any existing file. Replacement
requires `--overwrite`. If you cancel, completed clips remain.

### Options

| Option | Default | Purpose |
|---|---|---|
| `--output` | Source directory | Choose the destination folder. |
| `--pattern` | `<name>_000` | Set the filename without its extension. |
| `--mode` | `auto` | Select `auto`, `datecode`, or `timecode` detection. |
| `--threshold` | `2s` | Set datecode tolerance beyond the one-second allowance. |
| `--min-duration` | `1s` | Merge shorter scenes. Use `0s` to keep every scene. |
| `--overwrite` | Off | Allow replacement of existing output files. |
| `--cut` | `gop` | For HDV, align cuts to safe GOP boundaries or use `strict` for exact cuts. |
| `--json` | Off | Write structured results to stdout. |
| `--verbose` | Off | Show inspection details, frame ranges, and progress. |

In filename patterns, `<name>` expands to the source name without its extension,
`000` numbers clips from `001`, and `yyyy-MM-dd_hh-mm-ss` uses the recording
timestamp. Include a number to keep filenames unique when timestamps repeat.

## License

[MIT](LICENSE). Copyright (c) 2026 Andreas Eisner.
