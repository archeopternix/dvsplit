package main

import (
	"fmt"
	"time"
)

type scanOptions struct {
	mode      string
	threshold time.Duration
}

type scene struct {
	Index         int     `json:"index"`
	StartFrame    int64   `json:"start_frame"`
	EndFrame      int64   `json:"end_frame"`
	Recorded      *string `json:"recorded"`
	StartTimecode *string `json:"start_timecode"`
	Reason        string  `json:"reason"`
}

type sceneDetector struct {
	options                        scanOptions
	profile                        dvProfile
	scenes                         []scene
	dateAnchor, dateFrame          int64
	previousTC                     dvTime
	timecodeFrame                  int64
	hasDate, hasTimecode           bool
	recordedFrames, timecodeFrames int64
}

func (c dvTime) position(profile dvProfile) (position, day int64) {
	fps := int64(30)
	if profile.system == "PAL" {
		fps = 25
	}
	position = int64(c.hours*3600+c.minutes*60+c.seconds)*fps + int64(c.frames)
	day = 24 * 3600 * fps
	if c.drop {
		minutes := int64(c.hours*60 + c.minutes)
		position -= 2 * (minutes - minutes/10)
		day -= 2 * (24*60 - 24*6)
	}
	return position, day
}

func (d *sceneDetector) add(number int64, metadata dvMetadata) {
	date, clock, tc := metadata[dvRecordingDate], metadata[dvRecordingTime], metadata[dvTimecode]
	recorded := date.valid && clock.valid
	var seconds int64
	if recorded {
		v, c := date.value.date, clock.value.clock
		// UTC is only a calendar arithmetic convention, never an assigned zone.
		seconds = time.Date(v.year, time.Month(v.month), v.day, c.hours, c.minutes, c.seconds, 0, time.UTC).Unix()
		d.recordedFrames++
	}
	if tc.valid {
		d.timecodeFrames++
	}
	reason := ""
	if d.options.mode != "timecode" && recorded && d.hasDate {
		// Compare rational ticks, splitting seconds/remainders to avoid nanosecond
		// overflow on long sources. One second accommodates datecode precision.
		rate := int64(d.profile.rate)
		drift := (seconds-d.dateAnchor)*rate - (number-d.dateFrame)*int64(d.profile.scale)
		if drift < 0 {
			drift = -drift
		}
		limit := int64(d.options.threshold/time.Second) + 1
		if drift/rate > limit || (drift/rate == limit && (drift%rate)*int64(time.Second) > int64(d.options.threshold%time.Second)*rate) {
			reason = "recording_date_discontinuity"
		}
	}
	if d.options.mode != "datecode" && tc.valid && d.hasTimecode {
		current, day := tc.value.clock.position(d.profile)
		previous, _ := d.previousTC.position(d.profile)
		if tc.value.clock.drop != d.previousTC.drop || current != (previous+number-d.timecodeFrame)%day {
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
		s := scene{Index: len(d.scenes) + 1, StartFrame: number, Reason: reason}
		if recorded {
			c := clock.value.clock
			value := fmt.Sprintf("%sT%02d:%02d:%02d", date.value.text(dvRecordingDate), c.hours, c.minutes, c.seconds)
			s.Recorded = &value
		}
		if tc.valid {
			value := tc.value.text(dvTimecode)
			s.StartTimecode = &value
		}
		d.scenes = append(d.scenes, s)
		d.hasDate, d.hasTimecode = false, false
	}
	if recorded && !d.hasDate {
		d.dateAnchor, d.dateFrame, d.hasDate = seconds, number, true
	}
	if tc.valid {
		d.previousTC, d.timecodeFrame, d.hasTimecode = tc.value.clock, number, true
	}
}

func (d *sceneDetector) finish(frames int64) error {
	if len(d.scenes) == 0 {
		return fmt.Errorf("scene detection received no frames")
	}
	d.scenes[len(d.scenes)-1].EndFrame = frames
	end := int64(0)
	for _, s := range d.scenes {
		if s.StartFrame != end || s.EndFrame <= s.StartFrame || s.EndFrame > frames {
			return fmt.Errorf("invalid scene coverage at scene %d", s.Index)
		}
		end = s.EndFrame
	}
	return nil
}
