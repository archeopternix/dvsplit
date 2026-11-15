// Package scenes detects and merges exact frame intervals from DV metadata.
//
// Datecode detection compares whole recording seconds against rational elapsed
// frame time from a fixed anchor. Drift must strictly exceed the threshold plus
// a one-second precision allowance. Calendar arithmetic assigns no timezone.
// Timecode detection compares consecutive available labels across source frames,
// respecting PAL/NTSC timing, NTSC drop-frame rules, and normal 24-hour wraps.
// Unexpected jumps, resets, or drop/non-drop changes create boundaries.
//
// Missing metadata alone never creates a boundary. Comparisons span gaps and
// place discontinuities at the first resumed frame. Every boundary resets both
// anchors; auto mode combines simultaneous candidates into one boundary. Scene
// metadata comes from its exact first frame, without extrapolation. Detection
// retains summaries rather than payloads or a per-frame metadata index.
//
// Short-scene merging works left to right. A short first scene absorbs following
// scenes until it reaches the minimum or is the only scene; subsequent short
// scenes merge into their predecessor. Comparisons use exact rational duration.
// All frames remain covered exactly once, and merged scenes retain their earliest
// frame's metadata and reason. A scene equal to the minimum remains separate.
package scenes

import (
	"fmt"
	"time"

	"dvsplit/internal/media"
)

// Options selects the discontinuity signals and datecode tolerance.
type Options struct {
	Mode      string
	Threshold time.Duration
}

// Scene is a nonempty interval with an exclusive end frame.
type Scene struct {
	Index         int     `json:"index"`
	StartFrame    int64   `json:"start_frame"`
	EndFrame      int64   `json:"end_frame"`
	Recorded      *string `json:"recorded"`
	StartTimecode *string `json:"start_timecode"`
	Reason        string  `json:"reason"`
}

// Detector consumes ordered, validated frame metadata without retaining payloads.
type Detector struct {
	options                        Options
	profile                        media.Profile
	scenes                         []Scene
	dateAnchor, dateFrame          int64
	previousTC                     media.Clock
	timecodeFrame                  int64
	hasDate, hasTimecode           bool
	recordedFrames, timecodeFrames int64
}

// Result includes scene intervals and counts of usable metadata.
type Result struct {
	Scenes                         []Scene
	RecordedFrames, TimecodeFrames int64
}

// New constructs a detector for the source's validated DV timing.
func New(profile media.Profile, options Options) (*Detector, error) {
	if options.Mode != "auto" && options.Mode != "datecode" && options.Mode != "timecode" {
		return nil, fmt.Errorf("invalid detection mode %q", options.Mode)
	}
	if options.Threshold < 0 || profile.Rate == 0 || profile.Scale == 0 || (profile.System != "PAL" && profile.System != "NTSC") {
		return nil, fmt.Errorf("invalid detection timing")
	}
	return &Detector{options: options, profile: profile}, nil
}

// Add processes one frame, including frames whose metadata is unavailable.
func (d *Detector) Add(number int64, metadata media.Metadata) {
	date, clock, tc := metadata[media.RecordingDate], metadata[media.RecordingTime], metadata[media.TimecodeField]
	recorded := date.Valid && clock.Valid
	var seconds int64
	if recorded {
		v, c := date.Value.Date, clock.Value.Clock
		// UTC is only a calendar arithmetic convention, never an assigned zone.
		seconds = time.Date(v.Year, time.Month(v.Month), v.Day, c.Hours, c.Minutes, c.Seconds, 0, time.UTC).Unix()
		d.recordedFrames++
	}
	if tc.Valid {
		d.timecodeFrames++
	}
	reason := ""
	if d.options.Mode != "timecode" && recorded && d.hasDate {
		// Compare rational ticks, splitting seconds/remainders to avoid nanosecond
		// overflow on long sources. One second accommodates datecode precision.
		rate := int64(d.profile.Rate)
		drift := (seconds-d.dateAnchor)*rate - (number-d.dateFrame)*int64(d.profile.Scale)
		if drift < 0 {
			drift = -drift
		}
		limit := int64(d.options.Threshold/time.Second) + 1
		if drift/rate > limit || (drift/rate == limit && (drift%rate)*int64(time.Second) > int64(d.options.Threshold%time.Second)*rate) {
			reason = "recording_date_discontinuity"
		}
	}
	if d.options.Mode != "datecode" && tc.Valid && d.hasTimecode {
		current, day := tc.Value.Clock.Position(d.profile)
		previous, _ := d.previousTC.Position(d.profile)
		if tc.Value.Clock.Drop != d.previousTC.Drop || current != (previous+number-d.timecodeFrame)%day {
			if reason != "" {
				reason += "+"
			}
			reason += "timecode_discontinuity"
		}
	}
	if len(d.scenes) == 0 || reason != "" {
		if len(d.scenes) == 0 {
			reason = "start"
		} else {
			d.scenes[len(d.scenes)-1].EndFrame = number
		}
		s := Scene{Index: len(d.scenes) + 1, StartFrame: number, Reason: reason}
		if recorded {
			c := clock.Value.Clock
			value := fmt.Sprintf("%sT%02d:%02d:%02d", date.Value.Text(media.RecordingDate), c.Hours, c.Minutes, c.Seconds)
			s.Recorded = &value
		}
		if tc.Valid {
			value := tc.Value.Text(media.TimecodeField)
			s.StartTimecode = &value
		}
		d.scenes = append(d.scenes, s)
		d.hasDate, d.hasTimecode = false, false
	}
	if recorded && !d.hasDate {
		d.dateAnchor, d.dateFrame, d.hasDate = seconds, number, true
	}
	if tc.Valid {
		d.previousTC, d.timecodeFrame, d.hasTimecode = tc.Value.Clock, number, true
	}
}

// Finish validates exact frame coverage and returns a snapshot of the result.
func (d *Detector) Finish(frames int64) (Result, error) {
	if len(d.scenes) == 0 {
		return Result{}, fmt.Errorf("scene detection received no frames")
	}
	d.scenes[len(d.scenes)-1].EndFrame = frames
	end := int64(0)
	for _, s := range d.scenes {
		if s.StartFrame != end || s.EndFrame <= s.StartFrame || s.EndFrame > frames {
			return Result{}, fmt.Errorf("invalid scene coverage at scene %d", s.Index)
		}
		end = s.EndFrame
	}
	return Result{append([]Scene{}, d.scenes...), d.recordedFrames, d.timecodeFrames}, nil
}

// MergeShort merges short intervals without omitting frames or changing start metadata.
func MergeShort(scenes []Scene, minimum time.Duration, profile media.Profile) []Scene {
	short := func(s Scene) bool {
		ticks, rate := (s.EndFrame-s.StartFrame)*int64(profile.Scale), int64(profile.Rate)
		seconds := int64(minimum / time.Second)
		return ticks/rate < seconds || (ticks/rate == seconds && (ticks%rate)*int64(time.Second) < int64(minimum%time.Second)*rate)
	}
	merged := make([]Scene, 0, len(scenes))
	for _, s := range scenes {
		if len(merged) != 0 && ((len(merged) == 1 && short(merged[0])) || short(s)) {
			merged[len(merged)-1].EndFrame = s.EndFrame
			continue
		}
		s.Index = len(merged) + 1
		merged = append(merged, s)
	}
	return merged
}
