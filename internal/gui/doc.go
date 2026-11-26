// Package gui runs dvsplit's native desktop application. It accepts one DV AVI
// or HDV MPEG transport recording from the native file picker or an OS drop.
// The app uses the existing lossless scan and export pipeline.
//
// # Running dvsplit
//
// The source directory is the initial output directory. The filename pattern
// defaults to <name>_0000. The example follows the current inputs until a run
// resolves the actual format and first planned filename. Recording detection
// uses auto mode with a two-second threshold, a one-second minimum scene
// duration, and the default HDV GOP cut policy. Existing outputs are protected
// from replacement.
//
// Simulation scans and collects destination and scene conflicts without
// creating media or export directories. Split files repeats preflight and
// verifies each output before publication. One run can be active at a time.
// While scanning, the window shows an indeterminate indicator. During export,
// the progress bar counts verified scenes. Editing the inputs resets the
// progress and filename preview. Long source paths and status messages can
// be scrolled horizontally.
//
// A cancellable worker publishes snapshots for the GoGPU event loop. Closing
// the window during processing prompts for confirmation and waits for cleanup.
// Cancellation retains previously verified scenes. A separate error during
// cancellation is reported as a failure with its original cause.
//
// # Logs
//
// Each run opens a unique UTF-8 log in the selected output directory when that
// directory exists and is writable. Otherwise logs go under dvsplit/logs in
// the user configuration directory. Logs include the source and output paths,
// format, scene bounds, filename plan, preflight issues, metadata and cut
// warnings, verification results, and the final outcome.
//
// The main window shows the five most recent log lines. The read-only viewer
// reads bounded pages from the file, supports copying the entire log, and
// follows new entries while the user stays at the tail.
//
// # Windows runtime
//
// The desktop app is verified on Windows amd64 with CGO disabled. Windows
// defaults to GoGPU's Vulkan backend and needs a compatible graphics driver.
// The tested build ran with Windows system libraries and the installed graphics
// driver. Direct3D 12 yielded a blank client area in rendering checks.
//
// GoGPU's desktop renderer attaches to the primary window, so the log viewer
// uses a full-window overlay. The source and output pickers and OS drops use
// GoGPU's native APIs. On Windows, the close handler intercepts the close
// message on GoGPU's own window thread so the event loop stays open during
// confirmation and cleanup.
//
// Manual Windows verification used DV and HDV fixtures to check file drops,
// picker and output defaults, simulation, log fallback and browsing, filename
// patterns, conflicts, verified export, source hashes, and orderly cancellation.
// A 200-scene simulation reported conflicts near the start and end of its plan.
// Holding an export's temporary file open confirmed that cancellation reports
// both the cancellation and the cleanup error.
package gui
