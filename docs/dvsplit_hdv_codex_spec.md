# dvsplit HDV / MPEG-TS support

Version 1.2, implemented 2026-11-18. This document supersedes the earlier proposal
for direct transport demuxing and local MPEG parsers. The application now reuses
the existing pinned gompeg packages. It has `scan` and `split` commands; there is
no separate inspect command, dry-run flag, or MCP server.

## Detection and CLI

```powershell
dvsplit scan recording.m2t --verbose
dvsplit split recording.mpeg --output scenes --cut gop --min-duration 0s
dvsplit scan recording.ts --cut strict --json
```

Use a bounded content probe before choosing a reader. RIFF/AVI follows the
existing DV path. MPEG-TS packet framing is detected by the transport dependency,
then the complete program and elementary streams are validated. Recognized
extensions are hints only; missing/unknown extensions do not prevent detection.
A recognized extension conflicting with the content produces a warning. In
particular `.mpg`/`.mpeg` can contain transport or program streams; only transport
streams are supported. Program streams and raw elementary video receive explicit
unsupported-format errors. Bad content is never accepted because of its name.

HDV outputs use `.m2t`; AVI filenames and existing AVI JSON fields retain their
behavior. HDV inspection adds a `transport` object with packet size, program and
stream PIDs/types, and AUX availability/mapping. AVI-only format `dv_type` is
omitted for transport input. Common options and file-free scan preflight remain.

## Implementation boundaries

| Component | Responsibility |
|---|---|
| `internal/media/detect.go` | Content probe and extension mismatch diagnostics |
| `internal/media/transport.go` | Transport/PES discovery, video and audio inspection, Sony AUX interpretation |
| `internal/media/transportwrite.go` | Safe cut selection, packet passthrough, independent readback |
| `internal/app` | Shared scene detection, short-scene merging, naming, preflight and progress |
| `cmd/dvsplit` | Shared commands, HDV cut option, transport text/JSON presentation |

Use pinned `gompeg/mpegts` for program/PES/clock inspection, `gompeg/mpeg2` for GOP
and field-pair inspection, and `gompeg/mp2` for audio framing. Use pinned
`go-astits/v3` for packet detection/parsing, table spans and raw packet passthrough.
Do not duplicate TS, PSI, PES, MPEG-2 or MP2 parsers. All dependencies are pure Go,
compiled into the binary. No external process is launched.

Compressed payloads are streamed. Retain only capped PES/GOP/clock descriptors,
payload digests and small recognized AUX labels. A source is inspected through
EOF before a validated result is returned. Use int64 source offsets and rational
frame/sample timing. Per-source limits are 1,048,576 PES/clock entries and
1,048,576 GOP entries, in addition to gompeg's per-PID buffering/stream limits.
Capacity exhaustion is an error, not a reason to discard data or diagnostics.

## Recording metadata

Recognize the documented Sony `0x63` / `0xc0` / `0xff` AUX shape only inside a
PMT-declared `0xa1` private_stream_2 PES. Reuse existing BCD/calendar validation,
year interpretation and metadata validity representation. Ambiguous differing
labels in one PES are ignored. Opaque private PES bytes are always preserved.

The camera-specific layout reference is
[hdvmerge's byte-level notes](https://github.com/xingrz/hdvmerge/blob/master/docs/hdv-internals.md).
This is not a universal HDV metadata format. No timezone is assigned.

The current mapping associates AUX labels by source packet order at GOP precision.
It does not prove an exact association with one display frame. Recording date/time
can supply GOP-level scene candidates, with an explicit warning. Tape SMPTE labels
are reported in the metadata summary but are excluded from frame-accurate scene
detection. AUX drop-frame flag semantics have not been established; those flagged
labels are not interpreted. MPEG GOP timecode is never treated as camera timecode.
Without usable recording metadata, detection returns one scene and reports the
limitation. No timestamps or camera boundaries are invented.

## Cut policy and complete unit assignment

`--cut gop` is the default for HDV; `--cut strict` requires exact safe boundaries.
Passing either explicitly for AVI fails. Proposed scenes are merged for minimum
duration before selecting export boundaries.

- Require gompeg's structural `CutSafe` classification at every output start,
  complete field pairs, an in-range sequence configuration, and a video PES start
  with a PTS at that GOP. An I-picture/closed_gop bit alone is insufficient.
- GOP mode moves interior boundaries forward to eligible GOPs. Coincident cuts
  merge; a boundary with no later eligible start merges into the final scene.
  Source endpoints are never silently trimmed. An unverified final GOP or unsafe
  initial GOP fails preflight.
- Strict mode rejects camera boundaries inferred from the current GOP-precision
  AUX mapping. A single unchanged interval can still pass strict preflight when
  its video endpoints are proven.
- Count complete display frames, pairing coded fields. Support nominal 24/25/30/
  50/60 rates and their 1000/1001 variants. Reject repeat-first-field timing,
  changing resolution/rate, and independent-GOP PTS inconsistent with frame timing.
- Audio boundaries must coincide with MP2 frame and PES starts with known PTS.
  Select the nearest such boundary within one audio frame, using the same boundary
  for adjacent scenes. Reject missing, reversed or empty audio intervals.
- Assign every private PES according to its original transport position relative
  to video cuts. Preserve unrecognized private types instead of interpreting or
  silently dropping them. Undeclared PIDs and changing programs fail preflight.

JSON `cut` details report policy, detected start/end, actual scene frame bounds,
start adjustment, independent-start status, metadata mapping, and audio start
offsets in 90 kHz ticks. Verbose text includes these adjustments. Metadata labels
describe the observed recording candidate; GOP precision is not frame accuracy.

## Export and verification

The writer copies selected complete PES packets in original transport order using
the dependency's packet passthrough. This avoids the generic mux writer's inability
to retain program-level descriptors. Original PAT/PMT are supplied at each start;
program identifiers and all program/stream descriptors are retained. An original
PCR anchor is supplied without deriving clocks from PTS. Relevant subsequent
clocks, original PTS/DTS, private PES and source media bytes are retained.
Continuity counters are rephased per PID. These are lossless elementary/private
payload exports, not whole-file identity. No sequence headers/ends or media
payload bytes are manufactured to make unsupported boundaries pass.

Reuse the AVI path's destination alias checks, source-change checks, temporary
files, sync/close/reopen, cancellation cleanup and atomic publication. Before
publication, read transport through clean EOF and require:

- Same program, stream PIDs/types and complete program/stream descriptors.
- Exactly the selected PES count/order and payload SHA-256 for every PID,
  including private data; identical stream IDs and PTS/DTS modulo wire rollover.
- Readable tables, coherent transport counters/clocks, and an output PCR.
- Matching finalized size and independent whole-output SHA-256 readback.

Source GOP/MP2 validation and exact payload checks retain the original source
boundary proof; a selected interior tail may itself look uncertain at bare EOF
when inspected without that source context. These checks do not decode slices,
prove VBV conformance, or establish arbitrary-camera playback interoperability.

## Initial support limits

- Stable single-program 188-byte TS; exactly one supported MPEG-2 video stream,
  optional MPEG-1 Layer II audio, and supported private PES streams.
- 192/204-byte framing is detected but not exported. Program streams, elementary
  video, encryption, discontinuity recovery and ambiguous program changes fail.
- Cuts requiring PES fragmentation, arbitrary audio remuxing or invented timing
  fail preflight. Non-increasing audio PES timestamps are rejected.
- PES CRC chaining and PES/transport scrambling are unsupported for scene export.
- PCR spacing above 100 ms and payload on an undeclared PCR-only PID fail safely.
- Native HDV capture/playback and exact AUX-to-frame association remain unverified.
  The implementation does not promise identification of every camera stop/start.

## Manual verification, 2026-11-18

No unit or integration tests were created. Validate builds with:

```powershell
$env:CGO_ENABLED = "0"
go build ./...
go vet ./...
go mod verify
go build -o dvsplit.exe ./cmd/dvsplit
```

Manual media preparation and diagnostic utilities reside only under ignored
`.cache/manual`. These are individual manual probes, not an automated test suite.

| Probe | Observed result |
|---|---|
| Prepared TS: 3 independent MPEG-2 GOPs, 54 display frames at 30000/1001, 48 kHz MP2, and Sony-shaped AUX with a date jump | Scan detected 2 recording candidates; `split --min-duration 0s` wrote and verified both `.m2t` scenes. |
| Concatenated exported PES payloads by PID | Video, audio and AUX SHA-256 matched the original streams independently; no units were lost or duplicated. |
| TS renamed `.avi`, `.MPEG`, and without an extension; AVI renamed `.mpg` | Content selected the correct reader; conflicting recognized extensions warned. No scan destination was created. |
| Program-stream signature, invalid `.m2t`, and existing 192/204-byte TS samples | Explicit errors; no outputs created. |
| `--cut strict` for GOP-associated camera candidates | Rejected before creating the destination. |
| Existing PAL Type-2 AVI | Format/metadata matched the previous scan; export passed verification. Explicit `--cut` was rejected. |
| Cancel an active 106 MB prepared transport export | Failed/unverified result with no temporary or published output remaining. |
| Middle GOP without its own sequence header, with a date jump at frame 18 | GOP mode moved the cut to frame 36 and reported +18 frames; both exports verified and concatenated video/audio/AUX hashes matched. |
| Prepared PMT with an unknown program-level descriptor | Both exported scenes preserved the descriptor and passed readback. |
| Prepared source whose final sequence-end marker was replaced by unterminated user data | Unverified final GOP rejected before creating an output. |

The prepared video came from existing 480x480 MPEG-2 material. The AUX markers
were prepared from the documented layout, not read from a native Sony capture.
These probes establish structural behavior only. Real Sony AUX variants,
1080i/720p captures, native PAL HDV, multiple audio PIDs, native descriptor
variants, >4 GiB TS input/output, and player interoperability require further
manual verification before claiming coverage.
