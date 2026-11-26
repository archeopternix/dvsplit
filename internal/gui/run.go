package gui

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"dvsplit/internal/app"
)

const recentLines = 5

type runSettings struct {
	source, output, pattern string
	simulation              bool
}

type runUpdate struct {
	logPath          string
	recent           [recentLines]string
	logRevision      uint64
	stage            string
	completed, total int
	done             bool
	cancelled        bool
	result           *app.SplitResult
	err              error
}

// The worker publishes the latest snapshot. Only the event loop touches widgets.
type runUpdates struct {
	mu       sync.Mutex
	snapshot runUpdate
	dirty    bool
	finished chan struct{}
}

func (u *runUpdates) publish(change func(*runUpdate)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	change(&u.snapshot)
	u.dirty = true
}

func (u *runUpdates) take() (runUpdate, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	dirty := u.dirty
	u.dirty = false
	return u.snapshot, dirty
}

type runLog struct {
	file    *os.File
	updates *runUpdates
	err     error
}

func (l *runLog) Write(p []byte) (int, error) {
	n, err := l.file.Write(p)
	if err != nil {
		l.err = err
		return n, err
	}
	line := strings.TrimSuffix(string(p), "\n")
	l.updates.publish(func(u *runUpdate) {
		if u.logRevision < recentLines {
			u.recent[u.logRevision] = line
		} else {
			copy(u.recent[:], u.recent[1:])
			u.recent[recentLines-1] = line
		}
		u.logRevision++
	})
	return n, nil
}

func run(ctx context.Context, settings runSettings, updates *runUpdates) {
	defer close(updates.finished)
	started := time.Now()
	mode := "split"
	if settings.simulation {
		mode = "simulation"
	}
	var result *app.SplitResult
	var cancelled bool
	file, err := openRunLog(settings, started, mode)
	if err == nil {
		updates.publish(func(u *runUpdate) { u.logPath = file.Name() })
		output := &runLog{file: file, updates: updates}
		logger := slog.New(slog.NewTextHandler(output, nil)).With("mode", mode)
		logger.Info("Run started", "source", settings.source, "output", settings.output, "pattern", settings.pattern)
		if output.err == nil {
			options := app.SplitOptions{
				ScanOptions: app.ScanOptions{Mode: "auto", Threshold: 2 * time.Second},
				Output:      settings.output, MinDuration: time.Second, FilenamePattern: &settings.pattern, Logger: logger,
			}
			if settings.simulation {
				result, err = app.Simulate(ctx, settings.source, options)
			} else {
				result, err = app.Split(ctx, settings.source, options, func(p app.Progress) error {
					updates.publish(func(u *runUpdate) {
						u.stage, u.total = p.Stage, p.Total
						if p.Stage == "verified" {
							u.completed++
						}
					})
					return ctx.Err()
				})
			}
		}
		elapsed := time.Since(started).Round(time.Millisecond)
		cancelled = onlyCancellation(err)
		switch {
		case output.err != nil:
		case cancelled:
			logger.Info("Run cancelled", "elapsed", elapsed)
		case err != nil:
			logger.Error("Run failed", "elapsed", elapsed, "error", err)
		case len(result.PreflightIssues) > 0:
			logger.Warn("Simulation found preflight issues", "elapsed", elapsed, "scenes", len(result.Scenes),
				"issues", len(result.PreflightIssues), "warnings", len(result.Warnings))
		default:
			logger.Info("Run completed", "elapsed", elapsed, "scenes", len(result.Scenes), "warnings", len(result.Warnings))
		}
		if closeErr := file.Close(); closeErr != nil && output.err == nil {
			output.err = closeErr
		}
		if output.err != nil {
			err = errors.Join(fmt.Errorf("write run log: %w", output.err), err)
			cancelled = false
		}
	}
	updates.publish(func(u *runUpdate) {
		u.done, u.cancelled, u.result, u.err = true, cancelled, result, err
	})
}

// Export can join a cancellation with an independent cleanup failure.
func onlyCancellation(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		for _, cause := range causes {
			if !onlyCancellation(cause) {
				return false
			}
		}
		return len(causes) != 0
	}
	if cause := errors.Unwrap(err); cause != nil {
		return onlyCancellation(cause)
	}
	return errors.Is(err, context.Canceled)
}

func openRunLog(settings runSettings, started time.Time, mode string) (*os.File, error) {
	base := filepath.Base(settings.source)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	runes := []rune(strings.Map(func(r rune) rune {
		if r == '-' || unicode.IsLetter(r) || unicode.IsNumber(r) {
			return r
		}
		return '_'
	}, base))
	if len(runes) > 64 {
		runes = runes[:64]
	}
	stem := string(runes)
	if stem == "" {
		stem = "dvsplit"
	}
	stem += "_" + started.Format("20060102_150405.000") + "_" + mode
	file, outputErr := createRunLog(settings.output, stem)
	if outputErr == nil {
		return file, nil
	}
	config, err := os.UserConfigDir()
	if err == nil {
		dir := filepath.Join(config, "dvsplit", "logs")
		err = os.MkdirAll(dir, 0700)
		if err == nil {
			file, err = createRunLog(dir, stem)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("open run log: %w", errors.Join(outputErr, err))
	}
	return file, nil
}

func createRunLog(dir, stem string) (*os.File, error) {
	for n := 0; ; n++ {
		name := stem + ".log"
		if n != 0 {
			name = fmt.Sprintf("%s_%d.log", stem, n)
		}
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if !os.IsExist(err) {
			return file, err
		}
	}
}
