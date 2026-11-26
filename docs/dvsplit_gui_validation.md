# Desktop GUI validation

Manual checks ran on 26 November 2026 with Go 1.27.0 on Windows amd64
(26H2, build 26300.10075), using Vulkan on Intel integrated graphics.
DV25 AVI and HDV MPEG-TS fixtures came from the local workspace. Processing
fixtures and screenshots are in the ignored `.cache/gui` directory.
The [Phase 1 report](dvsplit_gui_phase1.md) records the pinned GoGPU versions
and graphics runtime findings.

| Check | Observed result |
| --- | --- |
| A01 | `build.cmd` produced the Windows CLI and GUI binaries. Both report `CGO_ENABLED=0`. |
| A02 | The GUI launched and rendered with its native title bar. The binary uses the Windows GUI subsystem. |
| A03 | The Windows picker selected a DV file and defaulted the output to its directory. An Explorer drop selected a path containing spaces and Unicode. |
| A04 | Explorer drops of a directory and two files showed rejection messages and left the previous source selected. |
| A05 | DV simulation detected 40 intervals and planned one scene after the minimum-duration merge. It wrote a log with the planned filename and produced no media. |
| A06 | Simulation with a nonexistent output directory used the configuration log directory. The requested output directory stayed absent. |
| A07 | DV export published a verified AVI. The source SHA-256 remained unchanged. |
| A08 | HDV export published a verified MPEG-TS file, with GOP policy, audio adjustment and metadata precision recorded in the log. The source SHA-256 remained unchanged. |
| A09 | A pattern combining a literal, date and time tokens, and a four-digit scene number produced `yyyy0000_yyyy_22.01.2003 16-37-41.000_0001.avi`. The source name contained token-like text that remained literal. |
| A10 | An HDV fixture with unavailable camera metadata produced `unknown_unknown_0001.m2t` and a warning. A date-only pattern with duplicate scenes failed before export and named both scenes. |
| A11 | Traversal, a reserved device name with an extension, an existing destination, and a source alias all failed preflight. The source alias was rejected even with CLI overwrite enabled. |
| A12 | Cancelling during an HDV scan logged cancellation. Cancelling during HDV export retained the three verified outputs and left no temporary files. |
| A13 | The log viewer opened while the 200-scene HDV scan was active. It showed the final tail, supported vertical and horizontal scrolling, navigated a log over 100 KB in both directions, and copied a completed run log. |
| A14 | Repeated runs produced separate persistent files, including two split attempts in the same second. The latest run replaced the displayed excerpt and status. |
| A15 | The existing CLI invocation planned `yyyy0000_001.avi` with its three-digit default. |
| A16 | CLI scan JSON parsed successfully with an explicit pattern and contained the expected filename. |
| A17 | The native close button prompted while a run was active. Confirming during HDV export logged cancellation, kept all 23 verified outputs, removed temporary files, and closed the application. |
| A18 | An invalid MPEG transport source reported the format error and persisted a log without publishing media. |

GoGPU v0.54.1 sets its Win32 shutdown flag before the close veto is evaluated.
The GUI intercepts the close message on the thread that owns GoGPU's window
using Windows' common-controls subclass API. The worker publishes snapshots
for the event loop to read and can finish cleanup after the native window
shuts down. [Pinned GoGPU run loop](https://github.com/gogpu/gogpu/blob/v0.54.1/app_run_native.go) · [Windows subclass API](https://learn.microsoft.com/en-us/windows/win32/api/commctrl/nf-commctrl-setwindowsubclass)
