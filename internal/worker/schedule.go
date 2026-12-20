package worker

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"
)

// DailySchedule is an immutable local wall-clock window, including its start
// and excluding its end. Overnight windows continue into the next calendar day.
type DailySchedule struct {
	start, end int
	zone       *time.Location
}

func ParseDailySchedule(window, zone string) (*DailySchedule, error) {
	parts := strings.Split(window, "-")
	if len(parts) != 2 || zone == "" || zone == "Local" {
		return nil, fmt.Errorf("schedule requires HH:MM-HH:MM and an IANA timezone")
	}
	clock := func(value string) (int, error) {
		if len(value) != 5 || value[2] != ':' {
			return 0, fmt.Errorf("invalid schedule time")
		}
		parsed, err := time.Parse("15:04", value)
		if err != nil || parsed.Format("15:04") != value {
			return 0, fmt.Errorf("invalid schedule time")
		}
		return parsed.Hour()*60 + parsed.Minute(), nil
	}
	start, err := clock(parts[0])
	if err != nil {
		return nil, err
	}
	end, err := clock(parts[1])
	if err != nil {
		return nil, err
	}
	if start == end {
		return nil, fmt.Errorf("schedule start and end must differ; use manual policy for all-day availability")
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return nil, fmt.Errorf("invalid schedule timezone")
	}
	return &DailySchedule{start: start, end: end, zone: location}, nil
}

func (s *DailySchedule) Allows(now time.Time) bool {
	// A missing location is unavailable rather than an implicit local-time policy.
	if s == nil || s.zone == nil {
		return false
	}
	local := now.In(s.zone)
	minute := local.Hour()*60 + local.Minute()
	if s.start < s.end {
		return minute >= s.start && minute < s.end
	}
	return minute >= s.start || minute < s.end
}
