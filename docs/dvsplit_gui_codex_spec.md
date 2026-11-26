# dvsplit GUI — Codex Implementation Specification

## 1. Objective

Extend the existing `archeopternix/dvsplit` repository with a minimal native desktop GUI for automatic, lossless scene splitting of supported DV AVI and HDV MPEG transport recordings. Preserve the existing CLI, detection algorithms, media validation and lossless export guarantees.

The application is a local file-processing utility, not a video editor. It must not upload media to a server, decode or display video, play audio, provide a timeline, or offer manual cutting.

## 2. Engineering constraints

- Go 1.27, idiomatic Go, minimal code and dependencies.
- `CGO_ENABLED=0` is mandatory. Windows is the primary target; preserve portability where practical.
- Use `github.com/gogpu/gogpu` and `github.com/gogpu/ui` if the technical gate below succeeds. Pin compatible versions. Do not directly use low-level rendering packages unless genuinely necessary.
- No FFmpeg, external media tools, web server, database, dependency injection framework, event bus, or new media decoder.
- Use concrete structs and functions; introduce interfaces only at actual boundaries where necessary.
- Reuse existing application, media, and scene packages. Do not invoke the CLI as a subprocess.
- Do not redesign existing code or add automated tests unless explicitly requested. Preserve existing tests. Use gofmt, builds and the manual acceptance checks in this document.
- Keep changes focused, with one coherent commit per completed phase. Do not change unrelated files.

## 3. Technical gate: GoGPU

Before implementing the application, inspect current GoGPU and GoGPU UI documentation, source and examples. Do not invent API names. Build a minimal disposable proof of concept using the pinned versions and verify:

1. Windows GUI builds with CGO disabled and runs on the target machine.
2. A native file chooser and OS file drag-and-drop return local file paths.
3. Text inputs, buttons, a progress indicator and a scrollable monospace text area work.
4. Background work can safely update UI state via the framework's supported UI-thread mechanism.
5. A log viewer can be opened and closed without interrupting processing. Prefer a separate window; use a modal or full-window overlay if multi-window support is unavailable.
6. No additional redistributable framework DLLs are needed. Document any OS graphics/runtime requirements.

If file selection or drag-and-drop is not directly supported, investigate a minimal CGO-free native integration (Windows file dialog and drop handling) compatible with GoGPU's window ownership and event loop. Do not implement an independent windowing system. If the mandatory requirements cannot be satisfied cleanly, stop and report the blocker and alternatives instead of silently dropping functionality or switching frameworks. Do not claim runtime compatibility based on compilation alone.

## 4. User interface

Single compact, resizable main window. English UI labels. No menus or secondary settings page are required.

```text
+----------------------------------------------------------------+
| dvsplit - Scene Splitter                                        |
+----------------------------------------------------------------+
|                                                                |
|              Drop a DV / HDV video file here                   |
|                       [ Browse... ]                            |
|                                                                |
| Source:  D:\Videos\Tape001.avi                                  |
| Output:  [ D:\Videos                         ] [ Browse... ]   |
|                                                                |
| Output filename format                                         |
| [ <name>_0000                                               ]  |
| Example: Tape001_0001.avi                                      |
|                                                                |
| [ Simulation ]        [ Split files ]        [ Cancel ]         |
| [=======================             ]  Processing scene 8/24 |
|                                                                |
| Processing log                            [ Open full log ]   |
| 11:09:01 INFO  Source opened                                    |
| 11:09:02 INFO  Scanning metadata                                |
| 11:09:04 INFO  24 scenes detected                               |
| 11:09:05 INFO  Validating output names                          |
+----------------------------------------------------------------+
```

### 4.1 Input and output

- Accept exactly one local source file through the native file chooser or OS drag-and-drop. Reject multiple files and directories with a clear message.
- Display the selected path. File chooser filters may include `.avi`, `.m2t`, `.ts`, `.mts`, `.m2ts`, `.mpg`, `.mpeg` and All Files. The existing content-based media detection remains authoritative.
- Default the output directory to the source directory when selecting a new source. Allow the user to select or edit another directory.
- Default the naming pattern to `<name>_0000` in the GUI. Preserve the existing CLI default (`<name>_000`) for backwards compatibility.
- Show an illustrative filename before scanning; label it as an example if date metadata is not known. After a successful scan, use the first actual planned filename if the inputs have not changed.
- Use existing detection defaults: mode `auto`, threshold `2s`, minimum scene duration `1s`, HDV GOP cut policy. Do not expose advanced detection options in V1. Do not pass an explicit HDV cut option for AVI.
- No overwrite checkbox in V1. Existing output files must not be overwritten.

### 4.2 Execution

**Simulation:** run existing scan and preflight logic; report detected scenes, planned filenames, warnings and conflicts. Write a log file but no media outputs. Do not create the chosen output directory merely to perform a simulation.

**Split files:** run existing split logic with exactly the displayed input settings. Revalidate the source, naming plan and destinations before writing. Preserve verified publication, source read-only behavior, cancellation cleanup and retention of successfully completed scenes.

A simulation is optional, not a prerequisite for a real run. Changes to source, output directory or pattern invalidate any previously displayed scan results.

- Disable source selection, drop handling, naming inputs and start buttons during a run. Enable Cancel only while running.
- Execute scan/export in a background goroutine using `context.Context` and `context.CancelFunc`. Allow only one active run.
- Update widgets only through the framework's supported thread-safe dispatch mechanism. Throttle/coalesce progress and log updates if necessary.
- Use an indeterminate progress indicator during scanning when no meaningful total is available. For export use actual completed/total scene counts if available; never invent percentages.
- On completion show result status, scene count, warnings and error summary. On cancellation show cancelled, not completed or failed unless a separate failure occurred.
- When closing during processing, ask whether to cancel; cancel and let cleanup complete before closing. Do not abruptly terminate active writes.

## 5. Filename format

Implement shared filename formatting in the application layer, not in the GUI. Both scan and split must use the same formatter and preflight.

| Token | Meaning | Example |
|---|---|---|
| `<name>` | Source basename without final extension | Tape001 |
| `0`, `00`, `000`, `0000` (or longer contiguous zero run) | One-based scene number, minimum width | 0001 |
| `yyyy`, `yy` | Recording year | 2001, 01 |
| `MM` | Recording month | 07 |
| `dd` | Recording day | 14 |
| `hh` | Recording hour, 24-hour clock | 15 |
| `mm` | Recording minute | 42 |
| `ss` | Recording second | 23 |
| `sss` | Millisecond placeholder | 000 |

Token matching is case-sensitive and longest-first (`sss` before `ss`, `yyyy` before `yy`). Parse the pattern once, then render tokens without recursively interpreting substituted values. All other text is literal. Reserve single quotes for literal text, with doubled single quotes representing a literal quote; reject unterminated quoted strings. Reject unknown angle-bracket placeholders and empty patterns. Numbering follows the final planned export order, starting at 1, without truncating numbers wider than the minimum width.

Use the existing scene recording date/time metadata, not filesystem timestamps or the current time. Do not assign a timezone. For unavailable recording metadata, replace date/time tokens with `unknown`; for `sss`, use `000` only when a recording timestamp is present but has no subsecond precision, and document that it is padding, not measured precision. Do not infer date/time from a nearby scene. Preserve the existing HDV metadata precision semantics and log any relevant limitation.

Examples for scene 1, source `Tape001.avi`, recorded `2001-07-14T15:42:23`:

| Pattern | Output |
|---|---|
| `<name>_0000` | `Tape001_0001.avi` |
| `0000` | `0001.avi` |
| `dd.MM.yyyy hh:mm:ss.sss` | `14.07.2001 15-42-23.000.avi` |
| `yyyy-MM-dd_hh-mm-ss_0000` | `2001-07-14_15-42-23_0001.avi` |
| `<name>_yyyy-MM-dd_000` | `Tape001_2001-07-14_001.avi` |

Note: the conventional hour-minute-second notation is `hh:mm:ss`, not `hh:ss`. The output is normalized for Windows-compatible filenames.

### 5.1 Filename safety

- Automatically append the existing correct output extension (`.avi` or `.m2t`). The pattern describes the filename stem only.
- Treat the pattern as a basename, not a path. Reject `/`, `\\` and traversal intent in the pattern. Do not allow output paths outside the chosen directory.
- Replace Windows-invalid filename characters (including `:`) and control characters with `-` in the generated stem. Trim trailing spaces/dots; reject empty, dot-only or reserved device names (including `CON`, `NUL`, `COM1`, `LPT1`, etc., with extensions).
- Validate final destination names, path lengths where applicable, source aliases, existing files, symlinks and directory targets using the existing preflight safeguards.
- Detect duplicate final filenames after normalization, including case-insensitive collisions for Windows-compatible output. Report the conflicting scene numbers and names. Do not silently append counters or overwrite files.
- Log normalization and missing metadata warnings when relevant. A date-only pattern may legitimately collide; the user can add a numbering token to resolve it.

### 5.2 CLI integration

Add `--pattern <pattern>` to both existing commands. Keep all other existing flags, defaults, JSON schema semantics and exit behavior unchanged. An omitted pattern uses the original naming behavior.

```powershell
dvsplit scan Tape001.avi --pattern '<name>_0000' --json
dvsplit split Tape001.avi --pattern 'yyyy-MM-dd_hh-mm-ss_0000'
```

## 6. Persistent logging and viewer

Use Go's standard `log/slog` with a text handler. Each GUI run writes one UTF-8 log file and streams the same messages to the GUI. CLI logging behavior remains unchanged unless explicitly enabled by existing functionality.

### 6.1 Log location

Prefer the selected output directory if it already exists and is writable. Otherwise store the run log under a `dvsplit/logs` subdirectory of `os.UserConfigDir()`; create only this log directory if needed. This allows simulations with nonexistent output directories and failed preflight runs to remain logged without creating export directories. Display the actual log path. If no log can be opened, report the error before starting the run.

Use unique filenames, e.g.:

```text
Tape001_20261126_110901.123_simulation.log
Tape001_20261126_111023.456_split.log
```

Create exclusively; handle collisions without overwriting logs. Sanitize the log basename independently of the user output pattern. Close the log on all completion paths. Do not delete logs automatically.

### 6.2 Log content

Include timestamp, severity, run mode, source and output paths, naming pattern, format, scan result, scene frame intervals (end exclusive), recording metadata and precision where known, planned output filename, HDV adjustments/warnings, actual export and verification status, final result, elapsed time and errors. Never report a file as verified unless the existing exporter verified it. Use actual event data; do not parse human-readable CLI output to reconstruct progress.

### 6.3 Main window log excerpt

Display the last five log lines in a bounded in-memory buffer, updating during processing. Clicking anywhere in the log area or its Open full log action opens the log viewer. Show an empty state before the first run.

### 6.4 Log viewer

The term log browser means a native read-only log viewer, not a web browser. Prefer a separate window; a modal/overlay is acceptable if required by GoGPU. Provide vertical and horizontal scrolling, monospace text, full path, Copy log and Close actions. Optionally provide Open in default editor if it can be implemented safely and simply. Allow live updates while a run is active and follow the tail only when the user has not scrolled away. Read the persistent file for full content; keep the main-window buffer bounded. Avoid unbounded UI widget creation for large logs (use virtualization or a bounded incremental view with access to the full file). Handle missing/unreadable log files gracefully.

## 7. Implementation architecture

Inspect the actual repository before editing. Existing known packages are `internal/app`, `internal/media`, `internal/scenes`, and `cmd/dvsplit`; the application layer already exposes `Scan` and `Split`, and scanning retains the existing media validation and scene planning logic. Use the actual signatures and types rather than assuming proposed signatures are already present.

Suggested minimal layout (adapt to actual existing files):

```text
cmd/dvsplit/                 existing CLI
cmd/dvsplit-gui/main.go      new desktop entry point
internal/app/               existing shared application logic
  filename.go               new shared pattern parser/formatter
internal/media/             unchanged media handling
internal/scenes/            unchanged detection
internal/gui/
  gui.go                    main window, state, event handlers
  run.go                    background execution and log lifecycle
  logviewer.go              log viewer
```

Add a naming option to existing `app.SplitOptions` (suggested `FilenamePattern string`). Reuse the existing progress callback and result data wherever possible. Add only the minimal optional structured progress/logging hook needed to expose scan and export events; an optional `*slog.Logger` or callback is acceptable if it fits the actual API. Keep nil/zero options compatible with existing callers. Do not create a session abstraction or a second export implementation. Centralize formatting before existing destination preflight. If the current pipeline computes final HDV cut bounds before naming, preserve that ordering and use metadata from the actual planned scene as available.

Use a small concrete GUI state struct containing selected paths, pattern, running state, cancellation function, progress, latest result, log path and recent log lines. Keep widget state and worker-owned data separate; dispatch immutable event snapshots. No global mutable singleton.

## 8. Implementation phases

1. **Inspect and validate GoGPU:** inspect repository and dependency APIs, complete technical gate; record pinned versions, supported features and blockers in `docs/`. Do not proceed if mandatory features are unavailable.
2. **Shared filename formatting:** implement parser, safe rendering, default compatibility and duplicate preflight; add CLI `--pattern`; build CLI and manually exercise scan/split naming.
3. **Main GUI:** implement source chooser/drop, output directory, pattern input, example filename and controls. Verify no-CGO build and launch.
4. **Execution and logging:** connect Scan/Split, cancellation, real progress, log persistence, bounded excerpt and full viewer. Keep the existing lossless export pipeline intact.
5. **Packaging and documentation:** extend Windows build script to produce `dvsplit.exe` and `dvsplit-gui.exe`; use the Windows GUI subsystem for the GUI binary if appropriate. Preserve CLI build behavior. Document usage, patterns, log locations, platform requirements and known limitations in README. Run gofmt and CGO-free builds.

Suggested Windows build commands (adapt to existing build flags):

```powershell
$env:CGO_ENABLED = '0'
go build -o dvsplit.exe ./cmd/dvsplit
go build -ldflags '-H=windowsgui' -o dvsplit-gui.exe ./cmd/dvsplit-gui
```

## 9. Manual acceptance checks

Do not add automated test files unless separately requested. Use available representative media and record actual results. If media or an operating system is unavailable, mark the corresponding check as not verified rather than claiming success.

| ID | Check | Expected result |
|---|---|---|
| A01 | Build both binaries with CGO disabled | Successful builds |
| A02 | Launch GUI on Windows | Main window is usable, no console required |
| A03 | Choose file and drag/drop a file | Same local source selection behavior |
| A04 | Drop directory or multiple files | Clear rejection |
| A05 | Simulate valid DV source | Planned scenes and names; log only, no media outputs |
| A06 | Simulate with nonexistent output folder | No export folder created; log fallback visible |
| A07 | Split valid DV source | Existing verification succeeds; source unchanged |
| A08 | Split supported HDV source | Existing GOP/PES/audio rules and warnings preserved |
| A09 | Number and date patterns, literal quoting, source name containing tokens | Correct nonrecursive rendering and automatic extension |
| A10 | Missing metadata and duplicate date-based names | Explicit warnings; collisions prevent export |
| A11 | Invalid path, reserved name, existing destination, source alias | Safe rejection; no overwrite |
| A12 | Cancel scan and export | Responsive UI; existing temporary-file cleanup and verified output retention |
| A13 | Open viewer during and after processing | Full log, scrolling, copying and live updates work |
| A14 | Repeated simulation/split runs | Unique persistent logs and correct run state |
| A15 | Existing CLI invocation without --pattern | Original naming and behavior preserved |
| A16 | Existing JSON output with --pattern | Correct filenames; stdout remains valid JSON |
| A17 | Close while processing | Confirmation and orderly cancellation/cleanup |
| A18 | Invalid or unsupported media | Clear error; log persisted; no unsafe output |

## 10. Definition of done

The GUI is a compact, native, CGO-free utility that accepts one source file, previews a configurable output filename pattern, runs simulation or lossless export, reports progress, and persists a browsable log. Existing CLI workflows and safety guarantees remain intact. No video playback or manual editing is introduced. Both binaries build, manual checks are documented with actual outcomes, and all known limitations are explicitly reported.

## 11. Scope decisions and open verification items

- Windows-first; Linux/macOS runtime support must not be claimed without verification.
- GoGPU is a proposed framework, not a verified integration. Native file dialogs, OS drop events, scrolling and log viewer capabilities are mandatory technical gate items.
- Separate native log viewer preferred; modal fallback permitted. No web server.
- GUI numbering defaults to four digits; existing CLI default remains three digits.
- Simulation writes logs but not media files or new export directories. Log fallback location is an intentional design decision.
- Advanced scene settings, overwrite controls, batch processing, persistent preferences, video display and manual cuts are outside V1.
- No repository edits or runtime verification were performed when drafting this specification.
