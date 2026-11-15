# dvsplit

A standalone Go CLI for inspecting DV25 AVI files and their recording metadata.
Scene detection and lossless splitting are planned for later implementation phases.

Requires Go 1.27 or newer. Uses only the standard library, without CGO or external
runtime tools. Windows is the primary platform; the implementation uses portable Go.

```powershell
go build -o dvsplit.exe .
.\dvsplit.exe inspect "D:\DV\Tape001.avi"
.\dvsplit.exe inspect --year-start 1980 "D:\DV\Tape001.avi"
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

`scan`, scene-boundary detection, timecode continuity analysis, `split`, and JSON
output are not yet implemented.

Development checks:

```powershell
gofmt -w main.go cli.go avi.go dv.go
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
NTSC, Type-1, and OpenDML files larger than 4 GB remain unvalidated. This sample
does not validate NTSC drop-frame handling, every malformed-metadata case, audio
synchronization, or payload preservation for future exports.

Format references: [Microsoft AVI RIFF reference](https://learn.microsoft.com/en-us/windows/win32/directshow/avi-riff-file-reference)
and [DV data in AVI](https://learn.microsoft.com/en-us/windows/win32/directshow/dv-data-in-the-avi-file-format).
