# dvsplit

A standalone Go CLI for inspecting DV25 AVI files, detecting scenes from their
recording metadata, and splitting them without re-encoding.

Requires Go 1.27 or newer. Uses only the standard library, without CGO or external
runtime tools. Windows is the primary platform; the implementation uses portable Go.

```powershell
go build -o dvsplit.exe ./cmd/dvsplit
.\dvsplit.exe inspect "D:\DV\Tape001.avi"
.\dvsplit.exe inspect --year-start 1980 "D:\DV\Tape001.avi"
.\dvsplit.exe scan "D:\DV\Tape001.avi"
.\dvsplit.exe scan "D:\DV\Tape001.avi" --verbose
.\dvsplit.exe scan --mode datecode --threshold 2s --json "D:\DV\Tape001.avi"
.\dvsplit.exe split "D:\DV\Tape001.avi" --output "D:\DV\Tape001" --dry-run
.\dvsplit.exe split "D:\DV\Tape001.avi" --output "D:\DV\Tape001" --verify
.\dvsplit.exe --help
```

For development, use `go run ./cmd/dvsplit <command> [options]`.
The entrypoint and CLI live in `cmd/dvsplit/`. Three internal packages contain
the implementation: `media` reads, validates, writes, and verifies AVI/DV;
`scenes` detects and merges frame intervals; `app` coordinates workflows and
owns source handles. CLI rendering stays in `cmd/dvsplit/`.

Inspection supports PAL (720x576, 25/1) and NTSC (720x480,
30000/1001) DVSD, AVI Type-1 and Type-2, and multiple OpenDML RIFF/AVIX segments.
The inspector reports container and stream details, frame count, DV frame size,
and index information. Files are opened read-only.

Inspection traverses media chunk headers using 64-bit offsets and bounded reads;
it does not load whole files or frames into memory. It checks each video packet's
size and reads metadata regions in every DIF sequence, validating their header,
subcode, VAUX, and AAUX block identifiers and system flags. It establishes the DV25
profile from the first available validated VAUX source pack and compares it with
AVI dimensions and rational timing. The first frame may lack that pack, but at
least one frame must supply it; all present source packs and frame profiles must
agree. This is format and
metadata inspection, not validation of every DIF block or compressed payload.

Legacy `idx1`, OpenDML superindexes, and standard indexes are checked for supported
entry layouts and matching chunk references. Superindex durations are also checked
for video and fixed-size audio streams. Invalid or unsupported optional indexes
produce warnings. Frame counts always come from sequential media traversal, including
when indexes are absent. Declared frame-count disagreements also produce warnings.
Inspection time grows with the number of media chunks and index entries.

For compatibility with `Blumau.avi`, a non-media `7Fxx` legacy index entry is
accepted only with zero flags and size and a reference to a traversed, validated
OpenDML standard index. Other entries retain strict reference checks. Index warnings
identify the failing entry (numbered from zero), ID, flags, offset, base, size, and reason.

Unsupported codecs, incomplete DV packets, ambiguous stream layouts, malformed
container boundaries, and inconsistent profile information produce errors.
Type-1 requires an `iavs` DVSD stream without separate audio; Type-2 requires one
`vids` DVSD stream and separate `auds` streams. Inspection alone does not establish
audio synchronization or payload preservation; the internal writer performs the
output checks described below.

Phase 2 extracts recording date/time and SMPTE timecode without decoding video.
Each field reports valid frames out of the total and its first valid value, with
zero-based frame numbers. Separate counts show missing, invalid, and internally
conflicting metadata, subcode disagreements, and subcode/audio fallbacks, each with
its first affected frame. Missing means no usable value and no invalid/conflicting
copies. Invalid/conflict counts include all sources and can overlap valid counts
when another source supplies a value. Subcode disagreement means consistent VAUX
and subcode values differ; it does not invalidate VAUX. Output stays bounded
regardless of how many frames are affected.

`--year-start` selects a 100-year window for two-digit recording years. The default
1970 maps 70-99 to 1970-1999 and 00-69 to 2000-2069. Values 1-9900 are accepted;
the option may precede or follow the filename. Use `--` before a filename that
starts with `--`.

Dates and recording times retain wall-clock fields without an assumed timezone.
Partial dates/times are reported independently; unavailable frame numbers retain
second precision. Recording times with frame precision append `:FF`. SMPTE
timecode is separate from recording time and uses `;FF` for NTSC drop-frame.
BCD digits, calendar/clock ranges, frame numbers, and NTSC drop-frame labels are
validated. PAL's arbitrary flag in the corresponding bit is ignored.

All subcode and VAUX pack slots and AAUX metadata regions are examined, including
uncommon placements. Recording metadata is collected separately from VAUX,
subcode, and audio. Matching repeated values are collapsed; conflicting valid
copies within one source make that source's field unavailable. Second-precision
and frame-precision copies of the same second agree unless their known frame
numbers conflict.

Consistent VAUX recording metadata takes precedence over differing subcode.
Unavailable fields fall back to consistent subcode, then embedded audio metadata.
When filling a date/time component from another source, that source's counterpart
must agree with the already selected component. If no counterpart is selected,
the standalone field can be used. SMPTE timecode still comes from subcode.
Missing/invalid metadata permits inspection to continue, while malformed DIF
structures and read failures stop it with frame and offset context.

Phase 3 adds read-only `scan` with these options:

- `--mode auto|datecode|timecode` (default `auto`). Auto combines both signals;
  datecode uses complete recording date/time; timecode uses SMPTE continuity.
- `--threshold <duration>` (default `2s`, nonnegative, including `0s`). Applies to
  datecode only, after a separate one-second timestamp precision allowance.
- `--year-start <year>` uses the same rule as `inspect`.
- `--json` emits only structured JSON with source, format, scenes, and warnings.
- `--verbose` adds inspection diagnostics, exact frame bounds, start timecodes,
  and boundary reasons to human-readable output. It has no effect with `--json`.

Options may precede or follow the filename. Human output shows format, metadata
availability, source duration, and a scene table; durations are rounded to the
nearest millisecond. JSON scene indexes start at one; start frames are zero-based
and end frames are exclusive. Unavailable start timestamps/timecodes are `null`.
Recording timestamps have no timezone suffix; timecode remains a separate field,
using a semicolon for drop-frame. Scene metadata comes from its exact first frame,
without extrapolation from later frames. JSON recording timestamps use whole-second
precision; parsed recording frame numbers do not affect datecode detection.

Datecode detection compares whole recording seconds against rational elapsed frame
time from a fixed anchor, established at the first complete timestamp after the
start or a boundary. A boundary occurs when absolute drift is strictly greater
than `threshold + 1s`, accommodating normal repeated seconds and transitions.
Calendar arithmetic handles midnight and date changes without assigning a timezone.
Timecode detection compares consecutive available labels with the number of source
frames between them, using PAL/NTSC and drop-frame rules. Unexpected jumps, resets,
or drop/non-drop mode changes create boundaries; normal 24-hour wraps do not.

Missing metadata alone never creates a boundary. Comparisons span gaps; a detected
discontinuity is placed at the first resumed frame because its true position inside
the gap is unknown. Every boundary resets both comparison anchors. Auto merges
simultaneous candidates into one boundary. Reasons are `start`,
`recording_date_discontinuity`, `timecode_discontinuity`, or the two discontinuity
reasons joined by `+` in that order. All frames and short scenes are retained.
When a selected signal has no usable metadata, scan warns and uses any other
enabled signal; if neither is usable, it reports one scene covering the source.

Detection runs during sequential traversal and retains scene summaries rather than
frame payloads or a per-frame metadata index. It does not decode or repair video.
Metadata discontinuities indicate possible recording boundaries; continuous
metadata can conceal real camera starts/stops, and clock adjustments can create
boundaries unrelated to camera starts.

Phase 4 provides the AVI writer used by `split`. It plans a
frame interval, retains ordered packet references, and copies complete DV frames
and separate audio sample spans through a bounded buffer. It preserves the source
AVI type, stream order, full stream configuration, and recognized `INFO`, `strn`,
`strd`, and `vprp` metadata. It rebuilds container headers and indexes; source
padding, old indexes, and other optional container chunks are not copied. DV
payloads and their embedded metadata/audio are never decoded, repaired, or edited.
During export, every buffered DV frame's 150 DIF block identifiers per sequence
are checked. Structural failures identify the original frame, byte offset,
sequence, and block. Status/concealment flags are preserved, including those in
the sample's three trailing frames without recording metadata.

Small outputs use classic AVI with `idx1`; larger outputs use OpenDML with
per-stream standard/superindexes and RIFF/AVIX segments capped at 1 GiB, including
headers and indexes. Sizes, index capacity, and stream lengths are preflighted.
Values that cannot be represented safely in AVI headers produce errors.

Type-2 output supports PCM and extensible PCM with the PCM subtype. It requires
consistent channels, bit depths, sample rate, channel mask, block alignment, byte
rate, sample counts, and AVI timing, with zero stream starts and preroll. Other
audio formats or ambiguous timing fail explicitly. Source sample totals must match
both the payload and declared length and differ from exact rational video duration
by strictly less than one sample. Boundaries use nearest rounding, with ties upward,
when it matches the source endpoint; otherwise they consistently use floor or
ceiling rounding to preserve that endpoint. Adjacent intervals share the same
boundary, preventing omitted or duplicated samples. Every interval's audio duration
differs from its video duration by less than one sample, and exported NTSC intervals
can be reopened and split again under the same validation rules.

Output is written to a temporary file in the destination directory, finalized,
flushed, reopened, and checked for stream configuration, lengths, packet order,
chunk/index validity, and separate DV/audio SHA-256 matches. Index warnings fail
output verification. Publication uses a hard link followed by temporary-file
removal by default, so an existing destination cannot be overwritten in a race.
Explicit overwrite uses native rename after verification. Filesystems without
the required publication support fail explicitly. Failure or cancellation removes the
temporary output; source files and existing destinations are preserved. Packet
references and output index state consume memory proportional to packet count.

Phase 5 adds `split <source.avi> --output <directory>`. The destination is required
and is created only after all intervals, target paths, source aliases, and existing
file conflicts have passed preflight. Every exported scene preserves the source
AVI type and separate audio streams. Filenames use `YYYY-MM-DD_HHMMSS_NNN.avi`
from the exact starting frame's recording timestamp; otherwise they use a
Windows-safe source stem and sequence number. Numbers have at least three digits.
The source and its timestamps are preserved; recording times are not assigned as
output filesystem timestamps.

Split accepts the same `--mode`, `--threshold`, and `--year-start` settings as scan,
plus:

- `--min-duration <duration>` (default `0s`, nonnegative) merges short scenes
  without discarding frames. Working left to right, a short first scene absorbs
  following scenes until it reaches the minimum or is the only scene. Other short
  scenes merge into their predecessor. Comparisons use exact rational duration;
  a scene equal to the minimum is retained. Merged scenes keep their earliest
  frame's metadata/reason and are reindexed. One final scene may remain below the
  requested minimum when the whole source is shorter.
- `--dry-run` detects, merges, preflights, and lists output files without creating
  directories or media. Collision checks still apply. It does not prove filesystem
  write permissions or perform output hashing, and reports verification as false.
- `--overwrite` permits replacement of existing regular output files after the
  temporary replacement passes every verification check. It never deletes an old
  output first. Source aliases, symlinks, and directories are rejected; a failed
  verification leaves an existing destination intact. Without this flag, any
  existing target aborts preflight before another scene is written.
- `--verify` explicitly requests the SHA-256 checks that are always enabled.
  Omitting it does not weaken verification.
- `--json` emits one final result on stdout with source/output paths, source format,
  scenes, warnings, and a nullable error. Scene records include `output_file`,
  `status`, and `verified`; statuses are `planned`, `written`, `failed`, and
  `not_started`. Dry-run scenes are planned/unverified. Export-time failures return
  a nonzero exit with completed and remaining scenes represented in JSON. Argument,
  source-reading, and preflight failures use stderr and do not produce a result.
- `--verbose` adds detailed frame bounds, reasons, and progress. Progress/warnings
  go to stderr, keeping JSON stdout clean.

Exports run sequentially. On failure or cancellation, completed scenes remain and
incomplete temporary files are removed. Unrelated files in the destination are
never deleted. Repeating a split requires a new destination or explicit overwrite.
The VS Code **Split Blumau.avi** launch exports into ignored directory
`test/Blumau/`, with verbose reporting and verification, without overwrite. The
first normal launch creates 11 AVI files; later launches refuse matching targets.

Development checks:

```powershell
gofmt -w cmd internal
go build ./...
go vet ./...
```

Manual inspection of `test/Blumau.avi` identifies PAL Type-2 OpenDML AVI with 2,466
video frames, 247 audio packets, and matching legacy/OpenDML index references.
Metadata inspection finds valid recording date/time and timecode in 2,463 frames;
the final three frames have none. The first values are 2003-04-20, 11:38:37, and
00:18:31:07. In 97 frames, subcode recording time lags VAUX by one second and
catches up on the next frame; audio agrees with VAUX in every case. These are
reported as subcode disagreements, with zero internal conflicts and zero subcode
or audio fallbacks. Frame 3 selects VAUX's 11:38:38. The default year window and
an alternate window were checked.
Default auto and datecode scans identify 11 scenes, starting at frames 0, 134, 249,
415, 1195, 1423, 1559, 1898, 2035, 2147, and 2383. Timecode-only scan identifies
one scene. Every scan covers all 2,466 frames, including the final three without
metadata; their absence does not create a scene. These results establish metadata
discontinuities, not ground truth for camera recording starts.
An uncommitted manual writer harness verified classic whole-file output and all
11 scene intervals. Combined scene payload hashes and totals match all 2,466 DV
frames and 4,734,720 PCM sample frames, including the metadata-free tail. Forced
4 MiB segmentation exercised 91 OpenDML segments. A synthetic output repeating the
sample 12 times produced 4,489,161,256 bytes across five segments, with 29,592 DV
frames and 56,816,640 PCM sample frames; readback, indexes, lengths, and hashes passed.
Synthetic Type-1, extensible PCM, extended stream headers, `INFO`, and odd-length
stream-name metadata were also checked. Overwrite/alias attempts, unsafe audio
timing, unsupported PCM subtypes, undersized segments, mid-copy cancellation,
payload corruption, and incorrect index durations were rejected or detected.

The split CLI was manually checked with the sample in temporary directories.
Default splitting produced 11 verified files; `--min-duration 6s` produced six
intervals starting at 0, 249, 415, 1195, 1559, and 2147. Independent concatenated
DV/audio hashes for both runs match the source, with all 2,466 frames and
4,734,720 PCM sample frames retained. Dry-run created nothing. A conflict at the
last filename prevented every export; source hard-link aliases were rejected even
with overwrite enabled. Explicit overwrite replaced temporary sentinel outputs.
Temporary manual probes checked partial-failure JSON for cancellation, a target
created after preflight, and a source-change rejection: completed outputs survived,
incomplete temporaries were removed, and existing targets stayed intact.

Independent headless mpv seek/decode checks succeeded for classic, segmented,
synthetic Type-1, and extensible-PCM outputs, including a seek to 19:10 in the
synthetic large file, beyond 4 GiB. mpv displayed a nominal 60,000 fps for synthetic
Type-1 despite its verified 25/1 AVI timing and correct duration; real-world Type-1
interoperability remains unvalidated. mpv was used only for manual verification;
the application has no external runtime dependency. Temporary harness/media are
removed after verification; no automated tests are added.

Phase 6 manual probes also checked PAL/NTSC sample-boundary arithmetic at 32,
44.1, and 48 kHz, synthetic NTSC export/reopen/re-export, missing first-frame VAUX
source packs, missing/inconsistent profiles, corrupt video DIF IDs, and rejection
of audio discrepancies of one sample or more. Metadata probes covered duplicate
and conflicting packs, invalid calendar/BCD/drop-frame labels, gaps and resumed
boundaries, resets, midnight wraps, and NTSC drop-frame minute transitions.
Index-free traversal, corrupt optional indexes, truncated chunks, invalid container
bounds, cancellation, and destination races were checked. After the package move,
sample inspection/scan/dry-run output matched the baseline, all 11 scene exports
passed concatenated payload hashes, and the synthetic output over 4 GiB passed
readback and verification again. Temporary manual probes were removed.

Real-world NTSC, Type-1, extensible PCM, multiple separate audio streams, and large
camera-source files remain unvalidated. Synthetic structure and metadata probes
do not establish decoder interoperability or long-running playback synchronization
for those sources; the real PAL Type-2 sample remains the primary media validation.

Format references: [Microsoft AVI RIFF reference](https://learn.microsoft.com/en-us/windows/win32/directshow/avi-riff-file-reference)
and [DV data in AVI](https://learn.microsoft.com/en-us/windows/win32/directshow/dv-data-in-the-avi-file-format).
