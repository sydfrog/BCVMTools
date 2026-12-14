package nt

import (
	"fmt"
	"time"
)

// Window is a daily trading window on the local clock, e.g. 22:00-06:00 (it may wrap midnight).
type Window struct {
	StartH, StartM int
	EndH, EndM     int
}

func (w Window) String() string {
	return fmt.Sprintf("%02d:%02d-%02d:%02d", w.StartH, w.StartM, w.EndH, w.EndM)
}

func mins(h, m int) int { return h*60 + m }

// Contains reports whether t (in its own location) is inside the window.
func (w Window) Contains(t time.Time) bool {
	cur := mins(t.Hour(), t.Minute())
	s, e := mins(w.StartH, w.StartM), mins(w.EndH, w.EndM)
	switch {
	case s == e:
		return true // 24h
	case s < e:
		return cur >= s && cur < e
	default: // wraps midnight
		return cur >= s || cur < e
	}
}

// NextStart is the next time the window opens at or after t.
func (w Window) NextStart(t time.Time) time.Time {
	d := time.Date(t.Year(), t.Month(), t.Day(), w.StartH, w.StartM, 0, 0, t.Location())
	if !d.After(t) {
		d = d.AddDate(0, 0, 1)
	}
	return d
}
