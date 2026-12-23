package suppression

import (
	"errors"
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"
)

type Schedule struct {
	Name           string    `yaml:"name" json:"name"`
	Matchers       []Matcher `yaml:"matchers" json:"matchers"`
	Location       string    `yaml:"location" json:"location"`
	Weekdays       []string  `yaml:"weekdays" json:"weekdays"`
	Start          string    `yaml:"start" json:"start"`
	End            string    `yaml:"end" json:"end"`
	Mode           string    `yaml:"mode" json:"mode"`
	RepeatInterval string    `yaml:"repeat_interval" json:"repeatInterval,omitempty"`

	filter     Matchers
	zone       *time.Location
	days       [7]bool
	start, end int
	repeat     time.Duration
}

func (s *Schedule) compile() error {
	var err error
	if s.filter, err = Compile(s.Matchers); err != nil {
		return fmt.Errorf("matchers: %w", err)
	}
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

func minuteOfDay(value string) int {
	t, err := time.Parse("15:04", value)
	if err != nil || len(value) != 5 {
		return -1
	}
	return t.Hour()*60 + t.Minute()
}

func (s *Schedule) contains(at time.Time) bool {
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
