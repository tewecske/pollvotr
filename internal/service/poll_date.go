package service

import (
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // IANA zone names must validate without system zoneinfo
)

const (
	// MinPollSlots and MaxPollSlots bound a date poll's slots.
	MinPollSlots = 1
	MaxPollSlots = 30

	// AnswerNo, AnswerMaybe, and AnswerYes are the stored date poll answers.
	AnswerNo    = 0
	AnswerMaybe = 1
	AnswerYes   = 2

	slotDateLayout = "2006-01-02"
	slotTimeLayout = "15:04"
)

// SlotInput is one proposed slot: a date (YYYY-MM-DD) that is all day, or has
// a Start (HH:MM) and an optional End after it. All fields are in the poll's
// time zone. A slot with every field empty is ignored.
type SlotInput struct {
	Date  string
	Start string
	End   string
}

// DateTally counts a date poll's answers. Ballots lists every voter in vote
// order when names were requested.
type DateTally struct {
	Voters  int
	Options map[int64]SlotTally
	Ballots []DateBallot
}

// SlotTally counts the answers for one slot.
type SlotTally struct {
	Yes   int
	Maybe int
	No    int
}

// DateBallot is one voter's answers keyed by option ID. Name is empty for
// accounts without a display name.
type DateBallot struct {
	Name    string
	Answers map[int64]int
}

// ValidPollTimeZone reports whether name is an IANA zone name.
func ValidPollTimeZone(name string) bool {
	if name == "" || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// parseSlot validates one slot row. skip is true for a row with every field
// empty.
func parseSlot(slot SlotInput) (option PollOption, skip bool, err error) {
	date, start, end := strings.TrimSpace(slot.Date), strings.TrimSpace(slot.Start), strings.TrimSpace(slot.End)
	if date == "" && start == "" && end == "" {
		return PollOption{}, true, nil
	}
	if _, err := time.Parse(slotDateLayout, date); err != nil {
		return PollOption{}, false, ErrInvalidPollSlots
	}
	var startTime, endTime time.Time
	if start != "" {
		if startTime, err = time.Parse(slotTimeLayout, start); err != nil {
			return PollOption{}, false, ErrInvalidPollSlots
		}
	}
	if end != "" {
		if start == "" {
			return PollOption{}, false, ErrInvalidPollSlots
		}
		if endTime, err = time.Parse(slotTimeLayout, end); err != nil || !endTime.After(startTime) {
			return PollOption{}, false, ErrInvalidPollSlots
		}
	}
	return PollOption{SlotDate: date, StartsAt: start, EndsAt: end}, false, nil
}

// sortSlots orders slots by date and time and numbers their positions, so the
// earliest slot has the lowest position.
func sortSlots(options []PollOption) {
	sort.SliceStable(options, func(i, j int) bool {
		a, b := options[i], options[j]
		if a.SlotDate != b.SlotDate {
			return a.SlotDate < b.SlotDate
		}
		if a.StartsAt != b.StartsAt {
			return a.StartsAt < b.StartsAt
		}
		return a.EndsAt < b.EndsAt
	})
	for i := range options {
		options[i].Position = i
	}
}

// slotLabel is a slot as text for messages: "2026-01-02 18:00-19:00".
func slotLabel(option PollOption) string {
	label := option.SlotDate
	if option.StartsAt != "" {
		label += " " + option.StartsAt
	}
	if option.EndsAt != "" {
		label += "-" + option.EndsAt
	}
	return label
}

// dateOptions validates the time zone and slots of a new date poll and returns
// the slots as options ordered by date and time, so the earliest slot has the
// lowest position.
func dateOptions(timeZone string, slots []SlotInput) (string, []PollOption, error) {
	timeZone = strings.TrimSpace(timeZone)
	if !ValidPollTimeZone(timeZone) {
		return "", nil, ErrInvalidPollTimeZone
	}
	options := make([]PollOption, 0, len(slots))
	seen := make(map[PollOption]bool, len(slots))
	for _, slot := range slots {
		option, skip, err := parseSlot(slot)
		if err != nil {
			return "", nil, err
		}
		if skip {
			continue
		}
		if seen[option] {
			return "", nil, ErrInvalidPollSlots
		}
		seen[option] = true
		options = append(options, option)
	}
	if len(options) < MinPollSlots || len(options) > MaxPollSlots {
		return "", nil, ErrInvalidPollSlots
	}
	sortSlots(options)
	return timeZone, options, nil
}

// bestSlot returns the index of the slot with the most yes answers, then the
// most maybe answers, then the earliest position; -1 when nobody answered yes
// or maybe anywhere.
func bestSlot(options []PollOption, tally map[int64]SlotTally) int {
	best := -1
	for i, option := range options {
		counted := tally[option.ID]
		if counted.Yes == 0 && counted.Maybe == 0 {
			continue
		}
		if best < 0 {
			best = i
			continue
		}
		current := tally[options[best].ID]
		if counted.Yes > current.Yes || (counted.Yes == current.Yes && counted.Maybe > current.Maybe) {
			best = i
		}
	}
	return best
}
