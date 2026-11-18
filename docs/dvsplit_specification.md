# dvsplit — Functional & Technical Specification

**Version:** 1.0  
**Implementation target:** Codex / Go 1.27  
**Platform:** Windows, portable to Linux and macOS  
**Dependencies:** Go standard library, pinned gompeg, and go-astits/v3 packages<br>
**License:** MIT

## 1. Objective

Implement a standalone command-line application called `dvsplit` that reads existing DVSD AVI files, detects original camera recording boundaries using embedded DV metadata, and splits the files into separate AVI files without re-encoding or modifying the DV essence.

The application is intended for archiving digitized MiniDV and DV tapes.

This document describes the DV/AVI path. Content-based detection and the HDV
MPEG-TS path are described in `docs/dvsplit_hdv_codex_spec.md`. The same `scan`
and `split` commands select their reader by content, with extension hints.

### Core requirements

- Read DV25 PAL and NTSC AVI files.
- Support DV AVI Type-1 and Type-2.
- Read DV recording date, recording time, and SMPTE timecode.
- Detect original camera recording boundaries.
- Split recordings at exact DV-frame boundaries.
- Preserve DV video and audio bit-for-bit.
- Generate valid, independently playable AVI files.
- Support large source files, including OpenDML AVI files exceeding 4 GB.
- Provide scan with inspection/export preview, and split commands.
- Use pure Go, without CGO or external executables.
- Operate entirely offline.

### Explicit exclusions

- No video or audio transcoding.
- No image-based scene detection.
- No video preview or GUI.
- No native DV tape capture.
- No repair of corrupt DV frames.
- No support for codecs other than DV25.
- No framework, plugin architecture, ORM, or dependency injection framework.

## 2. CLI Interface

The executable is named `dvsplit`, with two commands: `scan` and `split`.

### 2.1 Scan

```powershell
dvsplit scan "D:\DV\Tape001.avi"
dvsplit scan "D:\DV\Tape001.avi" --output "D:\DV\Tape001" --verbose
```

Inspect format, streams, indexes, and recording metadata; detect and merge scenes;
then preview output filenames and exact frame intervals. Default text output
summarizes format and metadata availability; verbose output adds full inspection
diagnostics, timecodes, and boundary reasons. JSON includes inspection details.
Scan uses the same merging, naming, and preflight checks as split, without creating
files or directories. It does not verify write permissions or hash outputs.
Existing destination conflicts fail unless `--overwrite` permits replacement.

### 2.2 Split

```powershell
dvsplit split "D:\DV\Tape001.avi"
dvsplit split "D:\DV\Tape001.avi" --output "D:\DV\Tape001"
```

Export the planned intervals without re-encoding. Output defaults to the source
file's directory. Create a specified destination only after preflight succeeds.
Verification is mandatory, including separate DV/audio SHA-256 payload checks.

### 2.3 Shared options and output

```text
--output <directory>         Default: source directory
--mode auto|datecode|timecode Default: auto
--threshold <duration>       Default: 2s, plus 1s datecode precision allowance
--min-duration <duration>    Default: 1s; 0s retains all detected scenes
--overwrite                  Permit replacement of regular destination files
--json                       Structured result on stdout
--verbose                    Detailed diagnostics and frame boundaries
```

Durations must be nonnegative. Options may precede or follow the source filename;
`--` ends option parsing. Two-digit recording years use the 1970-2069 window.

Short-scene merging preserves every frame. Working left to right, a short first
scene absorbs following scenes until it reaches the minimum or is the only scene.
Later short scenes merge into their predecessor. A scene equal to the minimum is
retained. Merged scenes keep their earliest frame's metadata/reason and are reindexed.

Both commands support all detection modes. `auto` combines recording date/time and
SMPTE continuity; `datecode` uses complete recording timestamps; `timecode` uses
SMPTE continuity and ignores the datecode threshold.

JSON includes source/output paths, format, scene records, warnings, and a nullable
error. Scan also includes inspection details; scenes have status `planned` and
verification false. Split statuses are `written`, `failed`, or `not_started`.
Export failures return partial results and a nonzero exit; argument, source-reading,
and preflight failures report stderr errors without a result. Progress uses stderr.
Scene indexes start at one, frame indexes at zero, and end frames are exclusive.

The source and embedded metadata remain untouched. Existing outputs require
explicit overwrite; source aliases, symlinks, and directories are rejected.
Completed scenes survive later failures and incomplete temporary files are removed.

## 3. Supported DV Formats

| Property | PAL | NTSC |
|---|---|---|
| Resolution | 720 × 576 | 720 × 480 |
| Frame rate | 25/1 | 30000/1001 |
| DV25 frame size | 144,000 bytes | 120,000 bytes |
| DIF block size | 80 bytes | 80 bytes |
| DIF sequences/frame | 12 | 10 |

The application must determine the actual DV profile from the stream/header data and validate it against the AVI stream metadata.

Do not detect PAL/NTSC only from frame size. Use rational frame rates internally, not floating-point timing.

### 3.1 AVI Type-1

- DV video and audio are stored together in the DV stream.
- AVI stream data must contain complete DV frames.
- Splitting copies complete DV frames unchanged.
- No separate audio processing is necessary.

### 3.2 AVI Type-2

- DV video contains the original embedded audio.
- The AVI container also carries a separate audio stream.
- Both streams must remain synchronized.
- Preserve the source stream structure and relevant format metadata.
- Copy and remux audio without transcoding.
- Do not create a Type-1 file from Type-2 unless explicitly supported by a future feature.

**Important:** Type-2 audio boundaries may not be derived by assuming a fixed number of PCM samples per video frame. Use stream timing, sample block alignment, and cumulative sample positions. If audio alignment cannot be established reliably, fail safely instead of generating incorrect synchronization.

## 4. AVI Container Reader

Use `github.com/archeopternix/gompeg/avi` for RIFF/AVI traversal and validation,
with its `dv` package validating complete DV25 packets. Keep application metadata
interpretation in dvsplit; do not duplicate the library's container or DIF parser.

### Required RIFF structures

```text
RIFF AVI
    LIST hdrl
        avih
        LIST strl
            strh
            strf
            indx (optional)
    LIST movi
        00dc / 00db
        01wb
    idx1 (optional)

RIFF AVIX
    LIST movi
        ...
```

Support:

- RIFF and LIST chunk navigation.
- Little-endian integer decoding.
- Word-aligned chunk padding.
- Nested LIST structures.
- AVI main header (`avih`).
- Stream header (`strh`).
- Stream format (`strf`).
- Legacy AVI `idx1`.
- OpenDML `indx` superindexes.
- OpenDML standard indexes.
- Multiple RIFF/AVIX segments.
- Stream chunk identification such as `00dc`, `00db`, `01wb`.
- Audio/video packet positions and sizes.

Use `int64` file offsets throughout. Validate all chunk offsets and lengths against file boundaries, including padding and arithmetic overflow.

### 4.1 Reader behavior

- Open files using `os.Open`.
- Use `io.ReaderAt` or `io.SectionReader` for random access.
- Avoid reading entire media files into memory.
- Support source files larger than 4 GB.
- Allow sequential frame traversal.
- Keep the media payload unchanged.
- Recover useful information from valid AVI structures even if an optional index is missing.
- For files without a usable index, provide a bounded sequential scan of the `movi` chunks.
- Do not rely on fixed offsets within the AVI file.
- Consume through clean EOF and require complete inspection before returning a
  validated source. Capture the preservation header after EOF to include trailing
  INFO metadata. Report invalid/unverified indexes and ancillary omissions as
  warnings without claiming complete random-access coverage.
- Honor gompeg's fixed resource limits: 32 streams, 4 MiB header/metadata budget,
  1,024 RIFF/movi ranges, and bounded index verification and diagnostics. Report
  suppressed diagnostics; never describe budget-limited indexes as validated.

### 4.2 Frame indexing

Represent each DV frame using metadata similar to:

```go
type Frame struct {
    Number int64
    Offset int64
    Size   uint32
}
```

Additional stream/chunk references may be stored where required by AVI Type-2. Do not keep complete DV frame payloads in the scene index. For Type-2, retain enough packet timing/index data to locate the corresponding audio span.

## 5. DV Metadata Parser

Implement direct extraction of metadata from the DV DIF structure. A DV DIF block is 80 bytes.

### Relevant metadata packs

| Pack ID | Description |
|---|---|
| `0x13` | SMPTE timecode |
| `0x62` | Video recording date |
| `0x63` | Video recording time |
| `0x52` | Audio recording date |
| `0x53` | Audio recording time |

The parser must locate packs using the actual DIF layout and section structure. Do not search arbitrary payload bytes for pack identifiers, because the same byte values may occur in unrelated image/audio data.

### 5.1 Metadata extraction

For each DV frame:

1. Validate the DIF structure.
2. Locate relevant subcode and VAUX packs.
3. Extract SMPTE timecode.
4. Extract recording date.
5. Extract recording time.
6. Validate BCD-encoded values.
7. Check for invalid or unavailable fields.
8. Return a structured result.

Suggested representation:

```go
type Timecode struct {
    Hours   int
    Minutes int
    Seconds int
    Frames  int
    Drop    bool
}

type Metadata struct {
    Timecode *Timecode
    Recorded *time.Time
}
```

Additional validity information may be introduced when needed.

### 5.2 Validation

- Reject invalid BCD digits.
- Validate date and time ranges.
- Handle missing or invalid metadata.
- Handle two-digit recording years with an explicit, configurable interpretation rule.
- Handle duplicate metadata packs and discrepancies.
- Use video metadata as the preferred source.
- Use audio metadata as a fallback when valid.
- Keep original SMPTE timecode separate from recording date/time.
- For NTSC, support drop-frame and non-drop-frame timecode.
- Do not invent a timezone. Preserve recorded wall-clock time and its precision.

Timecode is not a calendar timestamp.

### 5.3 Performance

gompeg reads and validates complete DV packets during traversal. Extract recording
metadata directly from those buffered packets, visiting the actual subcode, VAUX,
and AAUX regions. Discard payload buffers after each packet; retain only packet
references for export. Do not reread metadata regions or duplicate DIF validation.

## 6. Scene Detection Engine

The detection engine receives an ordered sequence of DV frames and metadata. It returns scenes represented by exact frame boundaries.

### 6.1 Detection modes

- **Auto (default):** Combine recording date/time and SMPTE timecode discontinuities.
- **Datecode:** Use recording date/time only.
- **Timecode:** Use SMPTE timecode continuity only.

### 6.2 Datecode detection

Recording time normally has one-second precision. Equal timestamps across multiple consecutive frames are expected. Do not split when the timestamp stays unchanged for several frames.

Detect discontinuities by comparing recorded time to the expected elapsed frame time, with a default threshold of two seconds.

Account for normal second transitions, minute/hour/day rollover, missing timestamps, camera clock adjustments, dates changing between recordings, and clock resets.

A valid recording-date jump is a strong scene-boundary signal, but it does not prove that a camera recording start occurred.

### 6.3 Timecode detection

Convert SMPTE timecodes to continuous frame positions using the correct PAL/NTSC and drop-frame rules.

Detect unexpected forward jumps, backward jumps, resets, and discontinuities. A 24-hour wrap is not automatically a scene boundary. Normal consecutive timecodes must not cause a split.

### 6.4 Combined detection

Default decision sequence:

1. Detect valid recording-date/time discontinuities.
2. Detect valid timecode discontinuities.
3. Combine boundary candidates.
4. Remove duplicate candidates at the same frame.
5. Avoid splitting due only to isolated missing metadata.
6. Report why each boundary was created.

Do not interpret missing metadata automatically as a new recording.

Two distinct camera recordings may have continuous timecode and seemingly continuous datecode. In such cases the true recording boundary may not be recoverable; do not claim otherwise.

### 6.5 Scene representation

```go
type Scene struct {
    Index      int
    StartFrame int64
    EndFrame   int64
    Recorded   *time.Time
    StartTC    *Timecode
    Reason     string
}
```

`EndFrame` is exclusive.

Requirements:

- First scene begins at frame 0.
- Final scene ends at the source frame count.
- All scenes are ordered.
- No overlapping scenes or omitted frames.
- Each valid source frame belongs to exactly one scene.
- Preserve short scenes by default.

## 7. Lossless AVI Writer

Use `gompeg/avi.Writer` for AVI serialization and `avi.PCMRange` for consistent
frame-to-sample interval selection. dvsplit owns source/destination safety,
temporary files, independent readback verification, and publication.

### 7.1 Requirements

- Copy original DV frame bytes without decode/encode.
- Preserve original frame order and relevant stream metadata.
- Write valid AVI headers, stream lengths, RIFF/LIST sizes, padding, and indexes.
- Preserve separate audio streams for Type-2.
- Finalize headers and indexes before reporting success.

Use file seeking to update headers and indexes after writing media data.
Preflight each selected interval and validate the complete writer configuration
without creating files or directories. Reader acceptance does not establish writer
support for nonzero stream starts or AVI/stream preroll. Do not retain a custom AVI
layout planner or perform dry-run serialization to estimate output bytes; verbose
progress reports frame intervals and verification status.

### 7.2 Output container limits

- Support standard AVI output for small scenes.
- Support OpenDML output for scenes exceeding classic AVI/RIFF size limits.
- Use safe segment sizes below the 32-bit RIFF size limit.
- Use the writer's Auto mode, with segments capped at 1 GiB or 65,536 index
  entries and at most 1,024 segments; report capacity failures explicitly.
- OpenDML output must include appropriate RIFF/AVIX structures and valid stream indexes.

Large source AVI support alone is insufficient: output scenes may themselves exceed 4 GB.

### 7.3 Atomic output

Write scenes to temporary files inside the destination directory. Require
successful writer finalization, sync/close the file, then reopen for verification.
Publish with a hard link when overwrite is disabled so a raced destination cannot
be overwritten; use rename for explicit overwrite only after validation. Recheck
destination aliases and source size/modification time before publication.

On failure:

- Do not overwrite the source.
- Do not leave a completed-looking but invalid output.
- Remove incomplete temporary output files.
- Preserve already completed scenes when safe.

### 7.4 Validation

For every exported scene verify:

- Frame count and expected duration.
- Correct AVI stream metadata and lengths.
- Readable chunks and indexes.
- DV payload continuity.
- Audio sample count/timing for Type-2.

The compressed DV frame payload must be bit-for-bit identical to the corresponding source frames.

For every export, compare source and destination DV payloads using standard-library SHA-256. For Type-2, independently verify separate audio payload preservation and synchronization. Container headers and indexes are expected to differ.
Readback must reach clean EOF with complete inspection, valid indexes, no AVI
diagnostics, and no suppressed diagnostics. Verify observed and declared lengths,
stream configuration/order, recognized file/stream metadata, packet order/sizes,
and separate per-stream payload hashes. Compare preserved header fields while
allowing documented writer-generated fields to change. Clean EOF and matching
hashes alone do not establish structural validity.

## 8. File Naming

Default format: `YYYY-MM-DD_HHMMSS_NNN.avi`.

Example:

```text
1998-07-12_102315_001.avi
```

Rules:

- Use recorded date/time if available.
- Include a sequence number for uniqueness.
- Never overwrite automatically.
- Sanitize filenames for Windows.
- Preserve source order.

If the recording timestamp is unavailable:

```text
Tape001_001.avi
Tape001_002.avi
```

Optionally allow recording timestamp to be written as filesystem modification time, but only on explicit request and when unambiguous.

## 9. JSON Output

Provide machine-readable scan results:

```json
{
  "source": "Tape001.avi",
  "format": {
    "container": "OpenDML AVI",
    "codec": "dvsd",
    "dv_type": 2,
    "system": "PAL",
    "width": 720,
    "height": 576,
    "fps_num": 25,
    "fps_den": 1,
    "frames": 92500
  },
  "scenes": [
    {
      "index": 1,
      "start_frame": 0,
      "end_frame": 2550,
      "recorded": "1998-07-12T10:23:15",
      "start_timecode": "00:00:00:00",
      "reason": "start"
    },
    {
      "index": 2,
      "start_frame": 2550,
      "end_frame": 7500,
      "recorded": "1998-07-12T10:25:42",
      "start_timecode": "00:01:42:00",
      "reason": "recording_date_discontinuity"
    }
  ]
}
```

JSON timestamps without timezone information must not imply UTC. Missing fields must be represented consistently, using omitted fields or null values.

## 10. Project Structure

```text
dvsplit/
|-- cmd/dvsplit/
|   |-- main.go
|   `-- cli.go
|-- internal/
|   |-- media/
|   |   |-- api.go
|   |   |-- avi.go
|   |   |-- aviwrite.go
|   |   `-- dv.go
|   |-- scenes/
|   |   `-- scenes.go
|   `-- app/
|       |-- app.go
|       `-- split.go
|-- go.mod
|-- README.md
`-- docs/dvsplit_specification.md
```

| Package | Responsibility |
|---|---|
| `cmd/dvsplit` | Entrypoint, CLI parsing, text/JSON output, and progress rendering |
| `internal/media` | AVI/DV traversal, metadata, lossless writer, payload verification, and publication |
| `internal/scenes` | Metadata discontinuities, exact frame intervals, and minimum-duration merging |
| `internal/app` | Inspect/scan/split workflows, source ownership, naming, and export preflight |

Dependencies flow from CLI to app/media, app to media/scenes, and scenes to media.
AVI traversal emits typed frame metadata to app-owned detectors; media does not
depend on scene detection or CLI formatting. Parser and writer state remains private.
Use concrete types and minimal package APIs; avoid additional packages without need.

Build the executable with `go build -o dvsplit.exe ./cmd/dvsplit`, or run it with
`go run ./cmd/dvsplit <command> [options]`.

## 11. Development Standards

### Go

- Target Go 1.27.
- Use idiomatic Go, the standard library, and the pinned gompeg/go-astits packages.
- No CGO, external executable, shell command, FFmpeg binding, or Python.
- No global mutable singletons, dependency injection frameworks, generic frameworks, or speculative extensibility.
- No reflection unless necessary.
- Use `context.Context` when cancellation is relevant.
- Wrap errors with `%w`.
- Use `int64` for offsets and frame indexes.
- Use rational media timing.

### Code quality

- Minimize lines of code without sacrificing clarity or correctness.
- Avoid functions that merely forward arguments.
- Avoid duplicated AVI/DV parsing logic.
- Do not refactor unrelated code.
- Document exported functions and non-obvious binary formats.

### Testing

Do not create automated tests unless explicitly requested. Do not add test frameworks.

Build/static validation:

```powershell
gofmt -w .
go build ./...
go vet ./...
```

Perform manual verification with representative source media when available. Never claim untested functionality is validated.

## 12. Validation scope

Implemented hardening includes consistent PCM boundary rounding that preserves
source totals with strictly less than one sample of duration error, profile
discovery when the first frame lacks a VAUX source pack, and full DIF block ID
checks while copying buffered export frames. No metadata or payload is repaired.

Manual probes covered metadata gaps/resumption, duplicate and invalid packs,
timecode resets/wraps and NTSC drop-frame transitions, optional corrupt/missing
indexes, truncated/container-boundary failures, interrupted exports, destination
races, and source aliases. Baseline sample CLI output and concatenated scene
payloads remained unchanged after restructuring. A repeated-sample output over
4 GiB passed readback, indexes, lengths, and hashes again. See README for the
validation scope; real-world NTSC, Type-1, extensible PCM, multiple audio streams,
and large camera-source interoperability remain unvalidated.

Those probes describe the earlier implementation. The gompeg integration's
current manual verification and remaining gaps are recorded in
`docs/implement_gompeg_plan.md`; earlier outcomes are not automatically evidence
for the replacement reader/writer.

## 13. Manual Acceptance Scenarios

These are acceptance requirements, **not** an instruction to implement automated tests.

| Scenario | Expected behavior |
|---|---|
| PAL DV Type-1 | Correct scan and split |
| PAL DV Type-2 | Correct scan and split with synchronized audio |
| NTSC DV | Correct 30000/1001 timing |
| OpenDML source over 4 GB | Successful processing |
| Output scene over 4 GB | Valid OpenDML output |
| Multiple camera starts/stops | Boundaries detected where metadata indicates them |
| Continuous timecode | No false timecode-discontinuity split |
| Missing recording date | Timecode fallback in auto mode |
| Missing all metadata | Single scene absent other reliable evidence |
| Midnight crossing | No false split |
| Timestamp reset | Report discontinuity |
| Missing AVI index | Sequential traversal when possible |
| Corrupted AVI | Clear error, no silent corruption |
| Existing output file | Refuse overwrite by default |
| Type-2 audio | No transcoding, correct duration and alignment |
| Complete export | No missing or duplicated DV frames |

## 14. Definition of Done

1. `dvsplit.exe` builds using Go without CGO.
2. No external executable is required.
3. AVI Type-1 and Type-2 can be read.
4. Large OpenDML source files are supported.
5. DV recording metadata is extracted correctly.
6. Scene boundaries follow documented rules.
7. DV frames are exported without transcoding.
8. Output scenes over the classic AVI size limit are supported.
9. Original DV payloads remain unchanged.
10. Separate Type-2 audio is synchronized correctly.
11. Every source frame occurs in exactly one output scene.
12. `scan` (including inspection and export preview) and `split` work.
13. JSON scan output is available.
14. README documents setup, usage, limitations, and supported formats.
15. Code is formatted, builds, and passes static analysis.

## 15. Instructions to Codex

Implement `dvsplit` according to this specification.

### Priorities

1. Correctness and source-media preservation.
2. Reliable AVI/OpenDML and DV metadata parsing.
3. Minimal, idiomatic Go implementation.
4. Low memory usage.
5. Clear errors.
6. Performance.

### Mandatory constraints

- Pure Go only.
- No CGO.
- No FFmpeg or other external executables.
- No external command execution.
- No external runtime dependencies.
- Only the standard library and pinned pure-Go gompeg/go-astits dependencies.
- No GUI.
- No new automated tests without explicit instruction.
- No unnecessary abstractions.

Keep the project building as changes are made. Return explicit unsupported-feature errors rather than creating invalid files. Do not claim OpenDML output or Type-2 audio synchronization is complete before validating with suitable real-world samples. Preserve original DV video and audio without re-encoding.

---

**Technical caveat:** A DV timecode discontinuity is evidence of a possible recording boundary, not a guaranteed camera start/stop. Datecode discontinuities are useful but likewise cannot always identify every original cut.
