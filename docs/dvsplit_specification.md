# dvsplit — Functional & Technical Specification

**Version:** 1.0  
**Implementation target:** Codex / Go 1.27  
**Platform:** Windows, portable to Linux and macOS  
**Dependencies:** Go standard library only  
**License:** MIT

## 1. Objective

Implement a standalone command-line application called `dvsplit` that reads existing DVSD AVI files, detects original camera recording boundaries using embedded DV metadata, and splits the files into separate AVI files without re-encoding or modifying the DV essence.

The application is intended for archiving digitized MiniDV and DV tapes.

### Core requirements

- Read DV25 PAL and NTSC AVI files.
- Support DV AVI Type-1 and Type-2.
- Read DV recording date, recording time, and SMPTE timecode.
- Detect original camera recording boundaries.
- Split recordings at exact DV-frame boundaries.
- Preserve DV video and audio bit-for-bit.
- Generate valid, independently playable AVI files.
- Support large source files, including OpenDML AVI files exceeding 4 GB.
- Provide scan-only, split, and inspection commands.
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

The executable is named `dvsplit`.

### 2.1 Scan

Analyze an AVI file and display its media properties and detected scenes:

```powershell
dvsplit scan "D:\DV\Tape001.avi"
```

Example output (illustrative):

```text
File: Tape001.avi
Container: OpenDML AVI
DV Type: Type-2
Codec: DVSD
System: PAL
Resolution: 720x576
Frame Rate: 25/1
Frames: 92,500
Duration: 01:01:40
Recording Date Available: Yes
Timecode Available: Yes

Scenes: 24

#    Recording Start       Duration    Frames
001  1998-07-12 10:23:15   00:01:42    2550
002  1998-07-12 10:25:42   00:03:18    4950
003  1998-07-12 10:32:07   00:00:54    1350
...
```

Optional flags:

```text
--mode auto|datecode|timecode
--threshold 2s
--json
--verbose
```

`--json` writes structured JSON to stdout.

### 2.2 Split

```powershell
dvsplit split "D:\DV\Tape001.avi" --output "D:\DV\Tape001"
```

Expected output structure:

```text
Tape001/
    1998-07-12_102315_001.avi
    1998-07-12_102542_002.avi
    1998-07-12_103207_003.avi
    ...
```

Optional flags:

```text
--mode auto|datecode|timecode
--threshold 2s
--min-duration 0s
--dry-run
--overwrite
--json
--verbose
```

Default behavior:

- `auto` scene detection.
- Two-second datecode discontinuity threshold.
- No minimum duration filtering.
- Never overwrite an existing file without `--overwrite`.
- Preserve all frames, including very short scenes.
- Preserve the source DV AVI type when possible.
- Do not modify the source file.
- Do not change original DV metadata.

`--min-duration` must not discard video. When enabled, short segments are merged with adjacent segments using a documented deterministic rule.

### 2.3 Inspect

```powershell
dvsplit inspect "D:\DV\Tape001.avi"
```

Display technical information:

```text
Container: OpenDML AVI
Video Stream: 00
FourCC: dvsd
AVI Type: Type-2
Audio Stream: 01
Video Frames: 92500
DV Frame Size: 144000
Timebase: 1/25
Recording Date: Available
Recording Time: Available
SMPTE Timecode: Available
AVI Index: OpenDML
```

Inspect must report unsupported or ambiguous stream layouts rather than silently assuming they are valid.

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

Implement a small native RIFF/AVI parser.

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

Reading all DV frame data is unnecessary for metadata scanning. Read only the DIF regions required for metadata extraction when offsets are known and validated. Implement a fallback for unusual but valid DV pack placement.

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

Implement a native AVI writer in pure Go.

### 7.1 Requirements

- Copy original DV frame bytes without decode/encode.
- Preserve original frame order and relevant stream metadata.
- Write valid AVI headers, stream lengths, RIFF/LIST sizes, padding, and indexes.
- Preserve separate audio streams for Type-2.
- Finalize headers and indexes before reporting success.

Use file seeking to update headers and indexes after writing media data.

### 7.2 Output container limits

- Support standard AVI output for small scenes.
- Support OpenDML output for scenes exceeding classic AVI/RIFF size limits.
- Use safe segment sizes below the 32-bit RIFF size limit.
- OpenDML output must include appropriate RIFF/AVIX structures and valid stream indexes.

Large source AVI support alone is insufficient: output scenes may themselves exceed 4 GB.

### 7.3 Atomic output

Write scenes to temporary files inside the destination directory. Rename only after successful finalization and validation.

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

For optional `--verify`, compare source and destination DV payloads using standard-library SHA-256. For Type-2, independently verify separate audio payload preservation and synchronization. Container headers and indexes are expected to differ.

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
- Use idiomatic Go and standard library only.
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

## 12. Implementation Phases

Implement sequentially. Each phase must leave the application compiling.

### Phase 1 — AVI inspection

Implement CLI initialization, RIFF parser, AVI headers, stream detection, PAL/NTSC identification, Type-1/Type-2 recognition, OpenDML traversal, and `inspect`.

**Acceptance:** Accurate format details for representative supported files.

### Phase 2 — DV metadata

Implement DIF parsing, timecode, date, and time extraction, with robust missing/invalid metadata handling.

**Acceptance:** Extract reliable metadata without video decoding.

### Phase 3 — Scene detection

Implement frame iteration, datecode/timecode discontinuity logic, combination, complete scene list, `scan`, and JSON output.

**Acceptance:** Deterministic scene boundaries with no overlap or omissions.

### Phase 4 — AVI writer

Implement standard AVI and OpenDML writers, Type-1/Type-2 output, headers/indexes, and alignment.

**Acceptance:** Independently readable files that preserve media payloads.

### Phase 5 — Lossless splitting

Implement scene export, `split`, naming, temporary files, verification, and progress reporting.

**Acceptance:** Whole-file split with no lost frames and synchronized audio.

### Phase 6 — Hardening

Handle large files, missing indexes, incomplete metadata, timecode resets, duplicate timestamps, unsupported layouts, truncated chunks, corrupt offsets, interrupted writes, and Windows paths.

Do not silently repair corrupt media. Return precise errors.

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
12. `inspect`, `scan`, and `split` work.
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
- Standard library only.
- No GUI.
- No new automated tests without explicit instruction.
- No unnecessary abstractions.

Implement phases in order and keep the project building. Return explicit unsupported-feature errors rather than creating invalid files. Do not claim OpenDML output or Type-2 audio synchronization is complete before validating with suitable real-world samples. Preserve original DV video and audio without re-encoding.

---

**Technical caveat:** A DV timecode discontinuity is evidence of a possible recording boundary, not a guaranteed camera start/stop. Datecode discontinuities are useful but likewise cannot always identify every original cut.
