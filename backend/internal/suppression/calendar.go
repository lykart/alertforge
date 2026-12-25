package suppression

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/prometheus/alertmanager/timeinterval"
)

type TimeInterval struct {
	Name          string                      `yaml:"name" json:"name"`
	TimeIntervals []timeinterval.TimeInterval `yaml:"time_intervals" json:"timeIntervals"`
}

func (p *Policy) interval(name string) *TimeInterval {
	if p == nil {
		return nil
	}
	if p.intervals != nil {
		return p.intervals[name]
	}
	for i := range p.TimeIntervals {
		if p.TimeIntervals[i].Name == name {
			return &p.TimeIntervals[i]
		}
	}
	return nil
}

func (p *Policy) HasTimeInterval(name string) bool {
	return p.interval(name) != nil
}

func (p *Policy) InTimeInterval(name string, at time.Time) bool {
	interval := p.interval(name)
	if interval == nil {
		return false
	}
	for _, window := range interval.TimeIntervals {
		if window.ContainsTime(at.UTC()) {
			return true
		}
	}
	return false
}

// Alertmanager reports every matching mute window, including overlapping ones.
func (p *Policy) MutedBy(active, mute []string, at time.Time) []string {
	var names []string
	if !slices.ContainsFunc(active, func(name string) bool { return p.InTimeInterval(name, at) }) {
		names = append(names, active...)
	}
	for _, name := range mute {
		if interval := p.interval(name); interval != nil {
			for _, window := range interval.TimeIntervals {
				if window.ContainsTime(at.UTC()) {
					names = append(names, name)
				}
			}
		}
	}
	return names
}

// NextChange returns the next possible calendar boundary, including DST folds.
func (p *Policy) NextChange(at time.Time) time.Time {
	if p == nil || (len(p.Schedules) == 0 && len(p.TimeIntervals) == 0) {
		return time.Time{}
	}
	return at.UTC().Truncate(time.Minute).Add(time.Minute)
}

type Schedule struct {
	Name           string    `yaml:"name" json:"name"`
	Matchers       []Matcher `yaml:"matchers" json:"matchers"`
	Location       string    `yaml:"location,omitempty" json:"location"`
	Weekdays       []string  `yaml:"weekdays,omitempty" json:"weekdays"`
	Start          string    `yaml:"start,omitempty" json:"start"`
	End            string    `yaml:"end,omitempty" json:"end"`
	Mode           string    `yaml:"mode" json:"mode"`
	RepeatInterval string    `yaml:"repeat_interval,omitempty" json:"repeatInterval,omitempty"`
	TimeIntervals  []string  `yaml:"time_intervals,omitempty" json:"timeIntervals,omitempty"`

	filter     Matchers
	zone       *time.Location
	days       [7]bool
	start, end int
	repeat     time.Duration
}

func (s *Schedule) compile(p *Policy) error {
	var err error
	if s.filter, err = Compile(s.Matchers); err != nil {
		return fmt.Errorf("matchers: %w", err)
	}
	if s.TimeIntervals != nil {
		if len(s.TimeIntervals) == 0 || s.Location != "" || s.Weekdays != nil || s.Start != "" || s.End != "" {
			return errors.New("expected nonempty time_intervals without location, weekdays, start or end")
		}
		for _, name := range s.TimeIntervals {
			if !p.HasTimeInterval(name) {
				return fmt.Errorf("unknown time interval %q", name)
			}
		}
	} else if err := s.compileWindow(); err != nil {
		return err
	}
	switch s.Mode {
	case "mute", "active":
		if s.RepeatInterval != "" {
			return errors.New("repeat_interval requires repeat mode")
		}
	case "repeat":
		s.repeat, err = time.ParseDuration(s.RepeatInterval)
		if err != nil || s.repeat <= 0 {
			return errors.New("repeat mode requires a positive repeat_interval")
		}
	default:
		return errors.New("mode must be mute, active or repeat")
	}
	return nil
}

func (s *Schedule) compileWindow() error {
	var err error
	if s.Location == "" || s.Location == "Local" || s.Location == "localtime" {
		return errors.New("location must be an explicit IANA time zone")
	}
	if s.zone, err = time.LoadLocation(s.Location); err != nil {
		return fmt.Errorf("location: %w", err)
	}
	for _, name := range s.Weekdays {
		day := time.Sunday
		for day <= time.Saturday && strings.ToLower(day.String()) != name {
			day++
		}
		if day > time.Saturday || s.days[day] {
			return fmt.Errorf("invalid or duplicate weekday %q", name)
		}
		s.days[day] = true
	}
	s.start, s.end = minuteOfDay(s.Start), minuteOfDay(s.End)
	if s.End == "24:00" {
		s.end = 24 * 60
	}
	if s.start < 0 || s.start >= s.end {
		return errors.New("expected HH:MM start < end (24:00 allowed for end)")
	}
	return nil
}

func minuteOfDay(value string) int {
	t, err := time.Parse("15:04", value)
	if err != nil || len(value) != 5 {
		return -1
	}
	return t.Hour()*60 + t.Minute()
}

func (s *Schedule) contains(p *Policy, at time.Time) bool {
	if len(s.TimeIntervals) > 0 {
		for _, name := range s.TimeIntervals {
			if p.InTimeInterval(name, at) {
				return true
			}
		}
		return false
	}
	local := at.In(s.zone)
	minute := local.Hour()*60 + local.Minute()
	return (len(s.Weekdays) == 0 || s.days[local.Weekday()]) && s.start <= minute && minute < s.end
}

func (p *Policy) applySchedules(labels map[string]string, open []bool, e *Effect) {
	active := false
	var closed []string
	for i := range p.Schedules {
		s := &p.Schedules[i]
		if !s.filter.Matches(labels) {
			continue
		}
		switch s.Mode {
		case "active":
			if open[i] {
				active = true
			} else {
				closed = append(closed, "inactive:"+s.Name)
			}
		case "mute":
			if open[i] {
				e.Reasons = append(e.Reasons, "mute:"+s.Name)
			}
		case "repeat":
			if open[i] && (e.Repeat == 0 || s.repeat < e.Repeat) {
				e.Repeat = s.repeat
			}
		}
	}
	if !active {
		e.Reasons = append(e.Reasons, closed...)
	}
}
