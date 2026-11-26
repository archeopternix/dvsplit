# GoGPU Phase 1 validation

The [technical gate](dvsplit_gui_codex_spec.md#3-technical-gate-gogpu) passed on 26 November 2026 using Vulkan on the Windows target (26H2, build 26300.10075, amd64, Intel integrated graphics). Use Vulkan as the verified backend for the initial GUI implementation.

## Dependency versions

| Module | Version |
| --- | --- |
| `github.com/gogpu/ui` | `v0.1.55` |
| `github.com/gogpu/gogpu` | `v0.54.1` |
| `github.com/gogpu/gg` | `v0.52.6` |

The last two versions come from the [UI release manifest](https://github.com/gogpu/ui/blob/v0.1.55/go.mod). The prototype uses the UI toolkit's managed desktop renderer and the acceleration import used by its [file-drop example](https://github.com/gogpu/ui/blob/v0.1.55/examples/filedrop/main.go).

## Windows runtime checks

| Gate | Observed result |
| --- | --- |
| CGO-free Windows launch | Go 1.27.0 built the prototype with `CGO_ENABLED=0`. Binary metadata confirmed Windows amd64 and the Windows GUI subsystem. The window rendered and responded to input. The existing CLI also built with CGO disabled. |
| Native file and folder selection | The Windows picker returned the absolute path to `Tape ü 01.avi`. Cancelling returned an empty selection. Folder mode returned the chosen directory. |
| Explorer file drops | A real Explorer drag returned the same absolute Unicode file path. The prototype rejected a directory and a two-file drop with explicit messages. |
| Widgets and scrolling | Typing updated the editable pattern field. Start and Cancel controlled the dummy worker, and its count drove the progress indicator. The read-only viewer rendered Consolas text and scrolled in both directions. |
| Background updates | The worker sent integer snapshots over a channel and called GoGPU's goroutine-safe `RequestRedraw`. The `OnUpdate` callback applied the snapshots to UI signals. New log rows appeared in the open viewer, and the worker continued after closing it. |
| Runtime dependencies | The Vulkan run used the locally installed `vulkan-1.dll` and Intel driver. The prototype used the Windows copy of Consolas and launched without a GoGPU or wgpu redistributable DLL beside the executable. |

## Integration findings

- The pinned GoGPU version exposes `App.ShowOpenFileDialog` for files and directories. Its Windows implementation calls `IFileOpenDialog` with the GoGPU window as owner. The managed UI runner forwards Windows `WM_DROPFILES` events to the UI drop manager. Both paths worked using the existing framework integration. [GoGPU Windows picker](https://github.com/gogpu/gogpu/blob/v0.54.1/internal/platform/dialog_windows.go) · [UI desktop runner](https://github.com/gogpu/ui/blob/v0.1.55/desktop/desktop.go)
- GoGPU exposes secondary native windows. The pinned managed UI runner attaches its drawing and event bridge to the primary window. The stock UI dialog displayed a blank scrollable body, so the prototype uses a full-window widget overlay with the toolkit's overlay manager. [GoGPU window API](https://github.com/gogpu/gogpu/blob/v0.54.1/window_manager.go) · [UI dialog implementation](https://github.com/gogpu/ui/blob/v0.1.55/core/dialog/widget.go)
- Direct3D 12 initialized and processed input and drop callbacks. Both window and desktop capture showed a black client area, so rendering on that backend remains unverified. Vulkan emitted a texture-transition warning on startup and after the DPI change, and both the main window and viewer rendered correctly in the observed checks.

## Local proof of concept

The disposable source, module, binary, screenshots, and runtime logs are in the workspace's ignored `.cache/gogpu-phase1` directory. The final Vulkan desktop run is recorded in `vulkan-desktop-runtime.log`. Run the following from the repository root while those local artifacts are available.

```powershell
$env:CGO_ENABLED = '0'
$env:GOGPU_GRAPHICS_API = 'vulkan'
go -C .cache/gogpu-phase1 build -mod=readonly -trimpath -ldflags=-H=windowsgui -o phase1.exe .
& .\.cache\gogpu-phase1\phase1.exe
```
