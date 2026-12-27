package finance

import (
	"fmt"
	"time"
)

// Dates are "YYYY-MM-DD" strings, which sort and compare correctly as text.
const dateFmt = "2006-01-02"

// ValidDate reports whether s is a real YYYY-MM-DD date.
func ValidDate(s string) bool {
	_, err := time.Parse(dateFmt, s)
	return err == nil
}

func parse(s string) time.Time {
	t, _ := time.Parse(dateFmt, s)
	return t
}

func addDays(s string, n int) string { return parse(s).AddDate(0, 0, n).Format(dateFmt) }

func daysIn(y int, m time.Month) int { return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day() }

// month is a count of months, so adding and comparing is plain arithmetic.
type month int

func monthOf(date string) month {
	t := parse(date)
	return month(t.Year()*12 + int(t.Month()) - 1)
}

func (m month) split() (int, time.Month) { return int(m) / 12, time.Month(int(m)%12 + 1) }

func (m month) String() string {
	y, mo := m.split()
	return fmt.Sprintf("%04d-%02d", y, mo)
}

// on returns the month's given day, or its last day when the month is shorter.
func (m month) on(day int) string {
	y, mo := m.split()
	return time.Date(y, mo, min(day, daysIn(y, mo)), 0, 0, 0, 0, time.UTC).Format(dateFmt)
}

// isHoliday follows the US Federal Reserve calendar, which is when banks move money: a
// holiday on a Sunday is observed on Monday, and one on a Saturday isn't moved.
func isHoliday(t time.Time) bool {
	m, d, wd := t.Month(), t.Day(), t.Weekday()
	for _, f := range [...]struct {
		m time.Month
		d int
	}{{time.January, 1}, {time.June, 19}, {time.July, 4}, {time.November, 11}, {time.December, 25}} {
		if m == f.m && d == f.d {
			return true
		}
		if wd == time.Monday {
			if y := t.AddDate(0, 0, -1); y.Month() == f.m && y.Day() == f.d {
				return true
			}
		}
	}
	nth := (d-1)/7 + 1
	switch {
	case wd == time.Monday:
		return (m == time.January || m == time.February) && nth == 3 ||
			m == time.May && d+7 > 31 ||
			m == time.September && nth == 1 ||
			m == time.October && nth == 2
	case wd == time.Thursday:
		return m == time.November && nth == 4
	}
	return false
}

// businessDay returns date, or the closest business day before it.
func businessDay(date string) string {
	t := parse(date)
	for t.Weekday() == time.Saturday || t.Weekday() == time.Sunday || isHoliday(t) {
		t = t.AddDate(0, 0, -1)
	}
	return t.Format(dateFmt)
}

// Payday is one of a month's two paydays. Occ ("2026-12/2") names it even if the plan's
// payday dates change later.
type Payday struct {
	Date string `json:"date"`
	Occ  string `json:"occ"`
}

// payday returns the n-th payday, counting two per month.
func (p *Paydays) payday(n int) Payday {
	m := month(n / 2)
	if n%2 == 0 {
		return Payday{businessDay(m.on(p.FirstDay)), m.String() + "/1"}
	}
	day := 31
	if p.Second == SecondDayOfMonth {
		day = p.SecondDay
	}
	return Payday{businessDay(m.on(day)), m.String() + "/2"}
}
