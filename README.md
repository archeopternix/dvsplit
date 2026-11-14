# dvsplit

A standalone Go CLI for inspecting DV25 AVI files. Lossless scene detection and
splitting are planned for later implementation phases.

Requires Go 1.27 or newer. Uses only the standard library, without CGO or external
runtime tools. Windows is the primary platform; the implementation uses portable Go.

```powershell
go build -o dvsplit.exe .
.\dvsplit.exe inspect "D:\DV\Tape001.avi"
.\dvsplit.exe --help
```

Phase 1 supports inspection of PAL (720x576, 25/1) and NTSC (720x480,
30000/1001) DVSD, AVI Type-1 and Type-2, and multiple OpenDML RIFF/AVIX segments.
The inspector reports container and stream details, frame count, DV frame size,
and index information. Files are opened read-only.

Inspection traverses media chunk headers using 64-bit offsets and bounded reads;
it does not load whole files or frames into memory. It checks each video packet's
size and DIF header, then identifies the first frame's DV25 VAUX source profile
and compares it with AVI dimensions and rational timing. This is format inspection,
not full validation of every DIF block or compressed video/audio payload.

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

Recording date/time and SMPTE timecode availability are reported as **not inspected**
until Phase 2. `scan`, `split`, and JSON output are not yet implemented.

Development checks:

```powershell
gofmt -w main.go cli.go avi.go dv.go
go build ./...
go vet ./...
```

Manual inspection of `test/Blumau.avi` identifies PAL Type-2 OpenDML AVI with 2,466
video frames, 247 audio packets, and matching legacy/OpenDML index references.
NTSC, Type-1, and OpenDML files larger than 4 GB remain unvalidated. This sample
does not establish audio synchronization or payload preservation for future exports.

Format references: [Microsoft AVI RIFF reference](https://learn.microsoft.com/en-us/windows/win32/directshow/avi-riff-file-reference)
and [DV data in AVI](https://learn.microsoft.com/en-us/windows/win32/directshow/dv-data-in-the-avi-file-format).
