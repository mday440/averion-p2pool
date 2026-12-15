// Package rules decides whether a fleet machine may mine right now, from the
// rules set on the host dashboard and what the machine reports about itself.
package rules

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Rules for one machine. The zero value means "always mine, automatic threads".
type Rules struct {
	Threads        int    `json:"threads"`     // 0 = automatic
	ScheduleOn     bool   `json:"schedule_on"` // only mine between Start and End
	Start          string `json:"start"`       // "HH:MM", machine's local time
	End            string `json:"end"`         // "HH:MM"; may be earlier than Start (overnight)
	PauseOnBattery bool   `json:"pause_on_battery"`
	IdleOnly       bool   `json:"idle_only"`    // only mine when nobody is using the computer
	IdleMinutes    int    `json:"idle_minutes"` // how long without keyboard/mouse counts as idle
}

// Validate checks rules entered on the dashboard.
func (r Rules) Validate() error {
	if r.Threads < 0 || r.Threads > 1024 {
		return fmt.Errorf("threads must be 0 (automatic) or a positive number")
	}
	if r.ScheduleOn {
		if _, err := parseHM(r.Start); err != nil {
			return fmt.Errorf("start time: %w", err)
		}
		if _, err := parseHM(r.End); err != nil {
			return fmt.Errorf("end time: %w", err)
		}
	}
	if r.IdleOnly && (r.IdleMinutes < 1 || r.IdleMinutes > 240) {
		return fmt.Errorf("idle minutes must be between 1 and 240")
	}
	return nil
}

// Machine is what a worker knows about itself right now.
type Machine struct {
	OnBattery bool // running on battery power
	IdleSecs  int  // seconds since last keyboard/mouse input; -1 if unknown
}

// Allowed reports whether mining is allowed and, if not, why (in plain words).
func Allowed(r Rules, m Machine, now time.Time) (bool, string) {
	if r.ScheduleOn {
		in, err := InWindow(r.Start, r.End, now)
		if err == nil && !in {
			return false, fmt.Sprintf("outside mining hours (%s–%s)", r.Start, r.End)
		}
	}
	if r.PauseOnBattery && m.OnBattery {
		return false, "on battery power"
	}
	if r.IdleOnly && m.IdleSecs >= 0 && m.IdleSecs < r.IdleMinutes*60 {
		return false, "someone is using this computer"
	}
	return true, ""
}

// InWindow reports whether now's local clock time is in [start, end).
// If start == end the window is all day. If end < start it runs overnight.
func InWindow(start, end string, now time.Time) (bool, error) {
	s, err := parseHM(start)
	if err != nil {
		return false, err
	}
	e, err := parseHM(end)
	if err != nil {
		return false, err
	}
	n := now.Hour()*60 + now.Minute()
	switch {
	case s == e:
		return true, nil
	case s < e:
		return n >= s && n < e, nil
	default:
		return n >= s || n < e, nil
	}
}

func parseHM(v string) (int, error) {
	h, m, ok := strings.Cut(strings.TrimSpace(v), ":")
	if !ok {
		return 0, fmt.Errorf("use HH:MM, like 22:00")
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, fmt.Errorf("use HH:MM, like 22:00")
	}
	return hh*60 + mm, nil
}
