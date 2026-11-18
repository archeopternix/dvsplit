# gompeg integration plan

## Problem and approach

Replace dvsplit's hand-written DV25 AVI container reader and writer with
`github.com/archeopternix/gompeg`'s `avi` and `dv` packages. Keep dvsplit's
scene detection, DV recording-metadata interpretation, CLI, and safety behavior
as application-specific code. Implemented on 2026-11-17; the completed work and
manual verification are recorded below.

## Findings and expected impact

- The inspected gompeg revision is `ec015b23fdf2f446dee0045a9f2bd4c9b9bb62ca`.
  Its `avi` package supports the project's DV25 Type-1/Type-2, classic/OpenDML,
  separate PCM/extensible-PCM audio, recognized metadata, stream traversal,
  index validation, PCM interval mapping, and AVI writing. Its Go 1.27
  requirement matches dvsplit.
- The implementation baseline had 2,823 Go source lines. The custom
  `internal/media/avi.go` (648 lines) and `aviwrite.go` (891 lines) accounted for
  1,539 lines, about 55% of that total. These measurements supersede the initial
  estimate against an earlier source snapshot.
- gompeg does not interpret DV recording date/time or timecode packs. Keep
  dvsplit's metadata parser, field precedence/diagnostics, scene detector, and
  CLI/result model, adapting packet and inspection data from gompeg.
- gompeg deliberately leaves temporary-file cleanup, readback/hash verification,
  destination alias protection, and atomic publication to its caller. Retain
  those guarantees in dvsplit.
- The exact `--verbose` precomputed output-byte estimate is not supplied by
  gompeg's streaming writer. Per the clarified preference, remove that estimate
  from progress output rather than keep a custom AVI size/index planner or add a
  dry-run serialization pass. Keep frame intervals and verification reporting.
- Measured result: 1,606 Go source lines, down 1,217 lines (about 43%). Counts
  include blank/comment lines in the same nine application Go files, excluding
  dependencies and ignored manual tools. The adapters and application-specific
  metadata, verification, and publication logic remain.

## Completed implementation

1. Added the pinned gompeg dependency and adapted `media.Open` to fully traverse
   `avi.Reader`, map inspection/header data, and retain existing DV metadata
   interpretation and warnings. Captured the preservation `Reader.Header()` only
   after clean EOF so trailing INFO metadata is included.
2. Replaced `OutputPlan`'s AVI serialization with `avi.Writer` and
   `avi.PCMRange`; preserved exact frame/audio selection, temp-file cleanup,
   SHA-256 readback verification, and safe publication. Kept writer-configuration
   validation in planning so `scan` rejects unsupported output configurations
   without creating files or directories. Defined strict output-readback
   acceptance separately from the advisory diagnostics allowed for input.
3. Updated progress output and README/specification to describe the dependency
   and accurately document the preserved guarantees and removed byte estimate.
4. Verified formatting, build, vet, module checksums, and source-line reduction.
   Performed the manual verification below. No unit or integration tests were
   created.

The module is pinned to `v0.0.0-20261117125106-ec015b23fdf2` in `go.mod` and
`go.sum`. Downloaded `avi`/`dv` sources matched the inspected local checkout byte
for byte. This repository required exclusion from the public checksum service
during acquisition; authenticated Git access and `GOPRIVATE` may be needed on a
fresh machine. No local `replace` directive or vendored source is used.

Removed the custom RIFF walker, stream/index parser, AVI serialization/layout
planner, PCM arithmetic/format validator, duplicate DIF/profile validators,
`OutputPlan.ByteSize`, `Plan`'s segment-limit argument, and progress byte plumbing.
Metadata extraction now uses buffered, validated packets rather than issuing
separate metadata-region reads. Writer configuration is checked using an empty
memory-backed seekable destination that rejects writes.

## Preflight and output acceptance

- Preserve file-free export preflight for both `scan` and `split`. Validate the
  complete post-EOF header with `avi.NewWriter` against an empty in-memory
  `io.WriteSeeker` during planning, without serializing media. Reader acceptance
  alone is insufficient: nonzero AVI/stream preroll or stream start can be read
  but are rejected for writing. Validate frame/audio interval selection before
  reporting the scenes as planned.
- Finalize each output with a successful `Writer.Close()`, sync and close the
  temporary file, then reopen it for independent readback before publication.
  Writer finalization alone does not establish output verification.
- Consume readback to clean EOF and require `Inspection.Complete`,
  `IndexStatus == avi.IndexValid`, no diagnostics, and
  `SuppressedDiagnostics == 0`. Clean EOF and matching payload hashes alone
  must not accept invalid/unverified indexes or declared-count disagreements.
- Verify expected observed frame/sample counts and regenerated declared lengths,
  DV profile and Type-1/Type-2 layout, stream order/configuration, recognized
  file/stream metadata, and selected packet order and sizes. Compare preserved
  header fields while allowing the writer's regenerated sizes, counts, indexes,
  and other documented output fields to differ.
- Compare independent source-selection and readback SHA-256 hashes for the DV
  stream and each separate audio stream. Verify audio sample counts and timing
  against the planned PCM intervals. Publish only after every check succeeds;
  preserve destination checks, cancellation handling, and temporary-file cleanup.

## Manual verification

Use available representative media to compare scan results, scene boundaries,
exported payloads, and publication behavior with the current implementation.
Include trailing INFO preservation, rejection of unsupported writer start/preroll
settings during file-free `scan`, and refusal to publish outputs with bad indexes,
declared lengths, metadata, or payloads. Cover PCM boundaries, classic/OpenDML
output, destination conflicts, and cancellation where suitable media and manual
probes are available. Record commands, samples, outcomes, and remaining gaps;
do not claim scenarios without suitable samples or probes as validated.

### Results on 2026-11-17

Build commands used workspace-local Go caches and temporary storage. These passed:

```powershell
gofmt -w cmd/dvsplit internal/app internal/media
go build ./...
go vet ./...
go mod verify
```

The executable was built as `.cache/manual/dvsplit-after.exe`; the original
implementation was retained as `dvsplit-before.exe` for comparison. Source media
came from the sibling gompeg checkout's `.cache/manual` directory. Temporary media
preparation and intervention programs were kept under ignored `.cache/manual`.

| Manual invocation or probe | Observed result |
|---|---|
| `scan ../gompeg/.cache/manual/avi-type2-classic.avi --output .cache/manual/scenes --json`, before and after | Same scene preview, format, and metadata summary; inspection differed only in index-description wording. No destination directory was created. |
| `split ../gompeg/.cache/manual/type2-original.avi --output .cache/manual/export-original --verbose --json` | PAL Type-2 export verified. The source's invalid optional index remained advisory; output indexes were valid. |
| Split `avi-classic.avi` and `avi-opendml.avi` from the same sample directory | Both PAL Type-1 inputs exported and verified; Auto produced classic AVI for these small outputs. |
| Split `avi-type2-auto.avi` with `--min-duration 1h` | OpenDML output triggered by the index-entry limit passed strict readback. |
| Append a trailing INFO/INAM chunk to a copy of `avi-classic.avi`, then split | The `tail-info` payload was retained and the export verified. |
| Patch copies of `grouped-pcm.avi` to have AVI preroll, stream preroll, or stream start; scan each with a nonexistent destination | All three failed writer-configuration preflight, exit 1, without creating destinations. |
| Repeat one PAL Type-2 frame 40 times, place the corresponding 76,800 PCM samples in one chunk, then `split .cache/manual/grouped-pcm.avi --output .cache/manual/export-grouped --min-duration 0s --json` | All 40 adjacent one-frame scenes verified. Concatenated output DV and PCM SHA-256 hashes matched the source streams independently. |
| Repeat one PAL Type-1 frame 31,000 times, then `split .cache/manual/large-source.avi --output .cache/manual/export-large --min-duration 100h --verbose --json` | A 4,464,632,428-byte OpenDML source and output passed complete traversal, observed/declared counts, indexes, metadata, and payload hashes. Independent output inspection also reported valid indexes and no diagnostics. |
| Existing destination, explicit `--overwrite`, and a destination hard-linked to the source | Default overwrite and source alias were rejected; explicit replacement of an unrelated regular destination verified. |
| Cancel while a large temporary export was actively writing | Failed/unverified result; no temporary or published files remained. |
| Manually flip a compressed-payload byte in an active large temporary export | SHA-256 mismatch prevented publication; temporary output was removed. |
| Manually alter a final OpenDML index entry during readback | Invalid-index diagnostics prevented publication; temporary output was removed. |
| Manually alter a DVINFO format byte in an active temporary export | Stream-configuration mismatch prevented publication; temporary output was removed. |

The grouped recording's source and concatenated-scene hashes were:

```text
DV:  db2237758db338baa4a1c1595d9812a34a187772238631fac9bde812a9b943e9
PCM: 09303c0ec1eba67236841e9fc5a98649de56bda8749e1b25d892debbb1d90d32
```

Remaining gaps: this integration has not been checked with real-world NTSC,
extensible PCM, multiple separate audio streams, large camera-source files, or
player interoperability. Separate manual corruption probes for declared lengths,
diagnostic-budget exhaustion, filesystem publication races, and symlink targets
were not repeated; the strict code checks are present but those cases are not
claimed as manually validated. No automated regression suite was created.

## Notes and considerations

- The gompeg AVI reader completes source-wide validation only after clean EOF.
  The adapter must consume to EOF before exposing a validated summary.
- Metadata should be extracted from validated complete DV packets without
  requiring changes to gompeg's public API.
- Map gompeg's index/ancillary diagnostics into dvsplit's existing warning and
  inspection format without claiming stricter validation than gompeg reports.
- The inspected gompeg README says its automated local-file test suite is not
  implemented yet. Document manual verification of dvsplit's adapter and
  publication path, plus any remaining validation gaps. This does not authorize
  creating automated tests.
- Update dependency claims in both README and the technical specification;
  no unrelated CLI or scene-detection behavior is in scope.
