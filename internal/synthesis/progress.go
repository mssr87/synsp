// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import "time"

// Progress carries optional notifications from synthesis to its caller.
type Progress struct {
	Status          func(format string, args ...any)
	Detail          func(format string, args ...any)
	Intervals       func(completed, total int) error
	TargetIntervals func(id string) func(completed, total int) error
	Warning         func(message string)
	Completed       func(out string, samples int, elapsed time.Duration)
}

func (p Progress) statusf(format string, args ...any) {
	if p.Status != nil {
		p.Status(format, args...)
	}
}

func (p Progress) detailf(format string, args ...any) {
	if p.Detail != nil {
		p.Detail(format, args...)
	}
}
