# dvsplit

A standalone Go CLI for inspecting DV25 AVI files and detecting scenes from their
recording metadata. Lossless splitting is planned for later implementation phases.

Requires Go 1.27 or newer. Uses only the standard library, without CGO or external
runtime tools. Windows is the primary platform; the implementation uses portable Go.

```powershell
go build -o dvsplit.exe .
.\dvsplit.exe inspect "D:\DV\Tape001.avi"
.\dvsplit.exe inspect --year-start 1980 "D:\DV\Tape001.avi"
.\dvsplit.exe scan "D:\DV\Tape001.avi"
.\dvsplit.exe scan "D:\DV\Tape001.avi" --verbose
.\dvsplit.exe scan --mode datecode --threshold 2s --json "D:\DV\Tape001.avi"
.\dvsplit.exe --help
```

Inspection supports PAL (720x576, 25/1) and NTSC (720x480,
30000/1001) DVSD, AVI Type-1 and Type-2, and multiple OpenDML RIFF/AVIX segments.
The inspector reports container and stream details, frame count, DV frame size,
and index information. Files are opened read-only.

Inspection traverses media chunk headers using 64-bit offsets and bounded reads;
it does not load whole files or frames into memory. It checks each video packet's
size and reads metadata regions in every DIF sequence, validating their header,
subcode, VAUX, and AAUX block identifiers and system flags. It identifies the first
frame's DV25 VAUX source profile and compares it with AVI dimensions and rational
timing; subsequent source packs, where present, must agree. This is format and
metadata inspection, not validation of every DIF block or compressed payload.

Legacy `idx1`, OpenDML superindexes, and standard indexes are checked for supported
entry layouts and matching chunk references. Invalid or unsupported optional indexes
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
`vids` DVSD stream and separate `auds` streams. Audio synchronization and payload
preservation checks belong to later export phases.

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
boundaries unrelated to camera starts. `split` and AVI output are not implemented.

Development checks:

```powershell
gofmt -w main.go cli.go avi.go dv.go scenes.go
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
NTSC, Type-1, and OpenDML files larger than 4 GB remain unvalidated. This sample
does not validate NTSC drop-frame handling, every malformed-metadata case,
metadata-gap resumption, midnight/timecode wraps, audio synchronization, or payload
preservation for future exports.

Format references: [Microsoft AVI RIFF reference](https://learn.microsoft.com/en-us/windows/win32/directshow/avi-riff-file-reference)
and [DV data in AVI](https://learn.microsoft.com/en-us/windows/win32/directshow/dv-data-in-the-avi-file-format).
