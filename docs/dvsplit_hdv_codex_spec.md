# dvsplit — HDV / MPEG-TS Extension Specification for Codex

**Version:** 1.1  
**Target:** Existing `dvsplit` repository; **not** a separate module or standalone MPEG library  
**Language:** Go 1.27  
**Runtime:** Native Go binary, `CGO_ENABLED=0`; no FFmpeg, shell-outs, or external executables  
**Primary dependency:** `github.com/k-danil/go-astits/v3` (pin an inspected release in `go.mod`/`go.sum`)  
**Platform:** Windows first, cross-platform where ordinary Go I/O permits

## 1. Objective

Extend the existing `dvsplit` application, which analyzes and losslessly splits DVSD-in-AVI using camera recording metadata, to also inspect, scan, and losslessly split **HDV recordings stored as MPEG-2 Transport Streams**.

- Preserve all existing DVSD/AVI CLI and MCP behavior.
- Use `go-astits/v3` directly in the existing project for MPEG-TS transport handling.
- Implement only the HDV-specific auxiliary metadata parser, minimal MPEG-2 GOP inspection, audio alignment/cut orchestration, and integration logic not provided by the dependency.
- Do **not** create `gompeg`, a reusable MPEG-2/MP2 package, an extra Go module, or a general-purpose codec framework.
- Do not decode/re-encode video or audio. Preserve elementary-stream payloads and HDV private auxiliary data.
- Do not claim exact camera boundaries are always recoverable, or that an arbitrary frame is a safe independent MPEG-2 cut.

## 2. Scope and explicit non-goals

### Initial support

- HDV MPEG-2 **Transport Stream** files, typically `.m2t` and `.ts`.
- MPEG-TS **188-byte packets** for validated splitting. Detect 192/204-byte packet variants and report them; support splitting only after explicitly verified handling of their prefixes/trailers.
- MPEG-2 video (PMT stream type `0x02`).
- MPEG-1 Layer II audio (typically stream type `0x03`; validate headers, do not assume all MPEG audio is MP2).
- Sony-style HDV AUX private metadata when positively identified, including private PMT types commonly documented as `0xA1` and optionally `0xA0`.
- PAL/NTSC HDV timing, MPEG-2 GOP cut analysis, synchronized TS export.
- Large files using streaming/bounded memory and `int64` offsets.

### Explicit non-goals

- MPEG Program Stream (`.mpg` / `.mpeg` may contain PS; inspect or reject it explicitly).
- Arbitrary MPEG-2 decoding, encoding, image-based scene detection, MP2 audio decoding/encoding.
- Remuxing into AVI, MP4, or new video formats.
- Automatic support for every camera manufacturer's private AUX format.
- A reusable standalone MPEG library, separate repository, GUI, or service.
- Native HDV tape capture.

## 3. Dependency selection and boundaries

Use module `github.com/k-danil/go-astits/v3`; **do not use** the incompatible original `github.com/asticode/go-astits` or the v2 API.

Relevant v3 packages (verify exact APIs against the version actually pinned):

| Package | Purpose in dvsplit |
| --- | --- |
| `ts` | Transport packets, adaptation fields, PCR, continuity information, raw packet handling |
| `tsio` | Buffered/seekable reader support |
| `demux` | PES reassembly, PSI updates, stream discovery and packet spans |
| `psi` | PAT/PMT inspection and stream types |
| `pes` | PES headers including PTS/DTS |
| `mux` | TS muxing, tables, PES packetization or validated raw packet passthrough |

The documented v3 API includes `demux.New`, `mux.New`, event-based demuxing, `mux.WritePacket`, and 27 MHz `ts.ClockReference` values. **Inspect the pinned module's actual source and examples before writing adapters; do not invent method signatures.**

Do not build a duplicate TS parser, PES assembler, PSI parser or multiplexer. If preserving original packets with minimal modifications is preferable, use the library's raw packet path after verifying continuity-counter and table behavior. Any required packet rewriting must remain narrowly scoped to the writer.

The library is an ordinary Go source dependency, compiled into `dvsplit.exe`; it does **not** imply CGO or launching another program. Inspect and retain its transitive dependencies in `go.sum`.

## 4. Existing application integration

Keep existing commands and automatic input detection:

```powershell
dvsplit inspect "D:\HDV\Tape001.m2t"
dvsplit scan "D:\HDV\Tape001.m2t" --mode auto --json
dvsplit split "D:\HDV\Tape001.m2t" --output "D:\HDV\Scenes" --cut gop
```

Existing AVI/DVSD files must follow their existing reader/writer. Detect format from file contents, not extension alone.

New optional flag for HDV:

- `--cut gop|strict` (default `gop` for HDV; not applicable to DVSD).
  - `gop`: select documented independently decodable access points and report deviations from detected camera boundaries.
  - `strict`: if an exact independent cut at the requested boundary is impossible, fail without exporting an apparently valid but broken scene.

Keep original `--mode auto|datecode|timecode`, `--threshold`, `--output`, `--dry-run`, `--overwrite`, `--json`, etc., insofar as they already exist. Do not introduce duplicate commands or incompatible flags.

If the existing MCP server provides `dv_inspect`, `dv_scan`, `dv_split`, extend those same tool definitions and output schemas. Do **not** spawn the CLI from MCP; invoke the shared Go functions. Preserve stdout exclusively for MCP protocol messages in MCP mode.

## 5. Minimal source organization

Integrate into the **current** repository layout. Suggested additions only:

```text
dvsplit/
  ts.go       # go-astits/v3 adapter, TS inspection, stream/timestamp metadata
  hdv.go      # camera AUX metadata extraction and validation
  mpeg2.go    # minimal MPEG-2 picture/GOP boundary inspection
  hdvsplit.go # aligned export, TS remux/passthrough, verification
```

Reuse existing `main.go`, CLI/MCP handlers, shared scene structures and scene detection where possible. Do not move existing code or create extra packages without a concrete need.

## 6. MPEG-TS inspection (`ts.go`)

1. Open the file with `os.Open`; read progressively with bounded memory.
2. Detect TS structure/packet size using `go-astits/v3`; for v1 export accept validated 188-byte TS only.
3. Parse PAT/PMT and discover all programs and stream PIDs; reject ambiguous unsupported multi-program HDV scenarios explicitly.
4. Identify MPEG-2 video, MPEG audio, PCR PID, private AUX PIDs, and other PIDs to preserve.
5. Read PES/PTS/DTS and PCR using the library, respecting timestamp rollover and 27 MHz tick representation.
6. Collect stream metadata and frame/GOP mapping without buffering whole files.
7. Report damaged/truncated packets, continuity anomalies, missing tables and unsupported streams with offsets/PIDs where available.
8. Track byte/packet offsets reliably. Use the library's packet-span metadata if available in pinned version.
9. Do not infer that an unknown private PID is disposable.

`inspect` must report container `MPEG-TS`, video/audio codecs and PIDs, frame-rate rational, resolution when derivable, AUX availability, packet size and transport warnings. Never fabricate recording date or timecode.

## 7. HDV AUX metadata (`hdv.go`)

Implement the smallest parser needed for **verified Sony-style** HDV auxiliary metadata, based on actual captured sample bytes and published layout references. Camera data is not universally standardized across all HDV brands.

- Identify the relevant private stream via the PMT (not a blind byte search across all TS packets).
- Reassemble/parse the appropriate private PES payload with `go-astits/v3`.
- Validate known pack markers and layouts before decoding BCD fields.
- Extract original camera date, time of day, and tape SMPTE timecode when present.
- Distinguish **recording wall-clock** from transport PTS/DTS/PCR and MPEG GOP header timecode.
- Detect invalid BCD values, missing fields, repeated fields, contradictory values, timecode resets and date jumps.
- Do not assume timezone: represent camera-local wall-clock without inventing UTC offsets.
- Associate valid metadata with video positions/GOP positions using known timebase relationships; report mapping uncertainty.
- Preserve private AUX packets across export, including unrecognized private PIDs if within the selected program and safe to carry.

**Caution:** Some Sony HDV footage uses MPEG GOP header timecode values that are non-informative; do not use that field as camera-recording timecode without positive validation.

If metadata is unavailable: permit TS/GOP inspection and return a single scene or clearly flagged heuristic candidate boundaries as defined by existing behavior; do **not** invent original camera cuts.

## 8. Minimal MPEG-2 elementary stream parser (`mpeg2.go`)

Parse only the compressed video structure necessary to locate reliable output boundaries; no pixel decoding:

- Handle start codes crossing PES boundaries.
- Read sequence headers `0x000001B3`, extensions `0x000001B5`, GOP headers `0x000001B8`, and picture headers `0x00000100`.
- Extract frame-rate parameters, picture coding type, temporal reference, GOP flags (`closed_gop`, `broken_link`) and needed sequence context.
- Associate coded access units with PES/TS packet offsets and PTS/DTS where present.
- Account for B-frame display order versus coded order and open-GOP references.
- A GOP header or I-picture by itself is **not** sufficient proof of an independently decodable scene start. Check required sequence information and dependency conditions.
- Identify cut candidates that can start an independently decodable TS output with complete video access units.
- Where safety cannot be proven, do not cut silently; return an explanatory error or conservative adjustment.

Keep this parser internal to `dvsplit`; do not provide a generic MPEG-2 decoding API.

## 9. MP2 audio handling

Do **not** create a standalone MP2 library or decoder. Use `go-astits/v3` to handle MPEG-TS/PES transport, and implement a minimal local MP2 frame-header reader only where required to check synchronization or establish exact audio-frame boundaries.

Required validation:

- MPEG version/layer, bitrate, sample rate, channel mode, padding and frame size.
- Audio-frame integrity/boundaries and sample counts (Layer II normally 1,152 samples/frame).
- Rational audio timing; preserve PES PTS relationships.
- No conversion to PCM and no re-encoding.
- Align or remux complete audio frames as needed, and report any deliberate timing/cut adjustments.

Do not assume a fixed number of MP2 frames per video frame.

## 10. Scene detection and cut policy

Reuse the existing scene detector's representation and datecode/timecode rules, with mapping from HDV video positions into source time.

- Date/time jumps and tape timecode discontinuities are **signals**, not proof of every camera stop/start.
- Handle normal consecutive timestamps, duplicates at one-second precision, midnight rollover and genuine resets.
- Preserve all source media covered by the export plan: no unnoticed dropped or duplicated video access units.
- Record both **detected recording boundary** and **actual output cut boundary**.
- Report reason, confidence/uncertainty if available, and cut adjustment in frames/timestamps.
- In `gop` mode choose an independently decodable boundary deterministically. Make scene assignment unambiguous and avoid duplicating or dropping GOPs between outputs.
- In `strict` mode reject non-exact safe boundaries.

With non-frame-exact GOP mode, original recording metadata boundaries may fall inside a GOP. Never claim exports are frame-exact when they are not.

## 11. TS output (`hdvsplit.go`)

Use `go-astits/v3` mux functionality; prefer validated original-packet passthrough where this preserves private HDV AUX and elementary-stream data better than a generic PES remux.

Requirements:

1. Produce independently readable `.m2t` or `.ts` files with usable PAT/PMT available at the beginning of each output.
2. Include all required streams and original relevant descriptors, especially private HDV AUX. The presence of an unknown private stream must not silently cause its removal.
3. Preserve compressed MPEG-2 video and MP2 audio **elementary-stream payload bytes** and the camera metadata payload, except where a documented boundary policy necessitates excluding a complete unit from one scene and assigning it to an adjacent scene.
4. Ensure complete PES, GOP/access-unit and audio-frame alignment as applicable.
5. Correct continuity counters per PID on output; retain coherent PCR/PTS/DTS or implement verified timestamp rebasing. Handle timestamp rollover.
6. Preserve audio/video synchronization and relevant private-data association.
7. Handle source discontinuities explicitly; do not erase evidence of corruption by blindly rewriting counters.
8. Use streaming I/O, `int64` offsets and bounded memory.
9. Use temporary destination files; finalize, validate, then rename. Do not overwrite without explicit approval.
10. Support cancellation with `context.Context` and remove incomplete temporary outputs.

**Important:** A packet-copy remux is lossless at the MPEG elementary-stream level; TS headers, PSI tables and continuity counters may legitimately change. Do not promise byte-identical `.m2t` files.

## 12. Output and JSON compatibility

Keep the current CLI output and existing JSON fields for DVSD where possible. Add optional HDV-specific details rather than changing meaning of existing fields.

Suggested HDV scene fields:

```json
{
  "index": 2,
  "recorded": "2005-08-12T10:25:42",
  "start_timecode": "00:01:42:00",
  "boundary_reason": "recording_date_discontinuity",
  "detected_start_frame": 2550,
  "export_start_frame": 2556,
  "cut_adjustment_frames": 6,
  "cut_policy": "gop",
  "cut_is_independent": true
}
```

These values are illustrative. Missing metadata should be omitted or `null`, never guessed. Recording timestamps must not receive an invented timezone.

Name outputs using verified camera-local date/time when available; otherwise use source basename plus sequence number. Preserve existing collision and overwrite behavior.

## 13. Implementation phases for Codex

Each phase must compile before proceeding. Commit in coherent steps only if this repository's workflow calls for commits.

### Phase 1 — Dependency and TS inspection

- Inspect current `dvsplit` architecture and `AGENTS.md` first.
- Pin a `go-astits/v3` version and review its real API examples.
- Implement TS file detection, packet size checks, PAT/PMT/PES discovery, codec/PID info and inspect command integration.
- No splitting yet.

**Acceptance:** `dvsplit inspect` accurately identifies representative 188-byte HDV `.m2t` streams and leaves AVI unchanged.

### Phase 2 — HDV recording metadata

- Implement supported private AUX parsing and metadata validity reporting.
- Connect metadata to video position and shared scene detector.
- Extend `scan` and JSON output.

**Acceptance:** On a verified Sony HDV sample, dates/timecodes and discontinuity candidates are correct; unsupported AUX is reported honestly.

### Phase 3 — GOP and audio alignment

- Implement minimal MPEG-2 GOP and MP2 framing inspection.
- Build a deterministic safe-cut plan with `gop` / `strict` behavior.
- Display adjustments in scan/dry-run output.

**Acceptance:** Cuts do not start inside incomplete GOPs/PES or at unsupported decoder-dependent access points.

### Phase 4 — Lossless TS export

- Use the pinned v3 mux/raw-packet primitives.
- Preserve video, audio and private AUX streams; ensure tables, counters and timestamps are valid.
- Add safe temp files, errors, overwrite handling and verification.

**Acceptance:** Output scenes can be opened independently, remain A/V synchronized and retain supported camera metadata.

### Phase 5 — MCP and robustness

- Extend existing MCP tool schemas; avoid duplicate handlers.
- Handle large files, corrupt TS/PES, timestamps rolling over, missing metadata, interruptions and unsupported inputs.
- Document feature limitations and manual validation results.

**Acceptance:** Existing DVSD functionality is unchanged, HDV commands work, and `CGO_ENABLED=0 go build ./...` succeeds.

## 14. Verification and acceptance scenarios

Do **not** add automated `*_test.go` files unless the user explicitly orders them. Use representative real-world media for manual verification; do not claim successful validation without actual samples.

| Scenario | Required result |
| --- | --- |
| PAL HDV 1080i, Sony AUX | Correct inspection, datecode scan and playable split |
| NTSC HDV | Correct rational timing and timecode behavior |
| Source >4 GB | Streaming operation with bounded memory |
| No datecode/timecode | Honest limitations, no invented cuts |
| Continuous timecode across a recording stop | Do not force a cut without supporting evidence |
| Open GOP | Conservative safe cut or explicit failure |
| Private `0xA1` metadata | Preserved after output and re-readable |
| Unrecognized private PID | Preserved if required, otherwise explicit unsupported error |
| Video and MP2 audio | No re-encode, A/V synchronization maintained |
| PCR/PTS rollover | Correct timeline handling |
| Corrupted TS / continuity loss | Diagnostic warning/error, not silent repair |
| Unsupported PS / packet variant | Explicit unsupported-format message |
| Existing DVSD AVI | No regression |
| Output already exists | Refuse unless overwrite explicitly requested |
| Cancelled split | No misleading completed output |

To validate losslessness, compare ordered compressed **elementary-stream payloads** from source intervals against exports, accounting for documented cut assignment. Verify preserved AUX fields, stream timing and independent playback with available external **manual** validation tools if desired; the application itself must not invoke them.

## 15. Build and documentation

```powershell
$env:CGO_ENABLED = "0"
go mod tidy
gofmt -w .
go build ./...
go vet ./...
go build -o dvsplit.exe .
```

- Document supported HDV profiles, TS packet types, private metadata variants and known limitations.
- Explain why GOP-based lossless cuts may move a scene boundary.
- Keep dependency pinned; document its license and any required notices.
- Keep source files concise; use concrete structs, no DI frameworks, no reflection, no speculative plugin system, no unrelated refactoring.
- Do not create a separate `gompeg` repository/package or an external executable.

## 16. Definition of done

The feature is done only when:

1. The same `dvsplit` binary handles existing DVSD AVI and supported HDV TS inputs.
2. HDV parsing and muxing use `go-astits/v3`, not duplicate TS infrastructure.
3. Camera date/time and SMPTE timecode are correctly extracted for verified supported HDV AUX formats.
4. Scene detection produces deterministic proposed boundaries and reports uncertainty.
5. HDV exports are GOP-safe, independently playable and maintain A/V sync.
6. MPEG-2, MP2 and private AUX payloads are preserved according to a documented lossless cut policy.
7. Large source files stream with bounded memory.
8. Existing CLI and MCP tools remain compatible.
9. Build succeeds with CGO disabled and no external executable.
10. Unsupported inputs fail explicitly and no existing DVSD behavior regresses.

## 17. References for implementers

- `go-astits/v3` module and v3 migration/API: https://pkg.go.dev/github.com/k-danil/go-astits/v3
- v3 `mux` package: https://pkg.go.dev/github.com/k-danil/go-astits/v3/mux
- v3 `demux` package: https://pkg.go.dev/github.com/k-danil/go-astits/v3/demux
- Sony HDV AUX byte-level notes (reference, not universal specification): https://github.com/xingrz/hdvmerge/blob/master/docs/hdv-internals.md

**Codex instruction:** Implement in the current `dvsplit` repository in phases. First read its existing code, established CLI/MCP contracts, and `AGENTS.md`. Make the smallest changes needed. Do not create a standalone library. Do not generate automated tests unless explicitly requested.
