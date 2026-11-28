package provider

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// FillReleaseDate sets ReleaseDateISO and ReleaseYear from ReleaseDate when
// the source did not give them.
func (d *Details) FillReleaseDate() {
	if d.ReleaseDateISO != "" && d.ReleaseYear != 0 {
		return
	}
	iso, year := ParseReleaseDate(d.ReleaseDate)
	if d.ReleaseDateISO == "" {
		d.ReleaseDateISO = iso
	}
	if d.ReleaseYear == 0 {
		if d.ReleaseDateISO != "" {
			year, _ = strconv.Atoi(d.ReleaseDateISO[:4])
		}
		d.ReleaseYear = year
	}
}

// ParseReleaseDate reads a release date as sources display it and returns
// it as "YYYY-MM-DD", "YYYY-MM" or "YYYY" depending on what it holds, and the
// year. It understands ISO dates, the formats of the Steam store in English,
// French, German, Spanish, Italian and Portuguese ("17 Sep, 2020", "Sep 17,
// 2020", "17 sept. 2020", "17. Sep. 2020"), and day/month/year numbers when
// unambiguous. Anything else ("Coming soon", "Q1 2021") gives at most the
// year, and nothing without one: a wrong date is worse than none.
func ParseReleaseDate(s string) (iso string, year int) {
	tokens := dateTokens(s)
	if len(tokens) == 0 {
		return "", 0
	}
	// Numeric dates: 2020-09-17, 2020-09, 17/09/2020.
	if allDigits(tokens) {
		nums := make([]int, len(tokens))
		for i, t := range tokens {
			nums[i], _ = strconv.Atoi(t)
		}
		switch {
		case len(tokens) == 1 && len(tokens[0]) == 4:
			return yearOnly(nums[0])
		case len(tokens[0]) == 4 && len(tokens) == 2:
			return format(nums[0], nums[1], 0)
		case len(tokens[0]) == 4 && len(tokens) == 3:
			return format(nums[0], nums[1], nums[2])
		case len(tokens) == 3 && len(tokens[2]) == 4:
			d, m := nums[0], nums[1]
			switch {
			case d > 12 && m <= 12:
				return format(nums[2], m, d)
			case m > 12 && d <= 12:
				return format(nums[2], d, m)
			}
			return yearOnly(nums[2])
		case len(tokens) == 2 && len(tokens[1]) == 4:
			return format(nums[1], nums[0], 0)
		}
	}
	year, month, day := 0, 0, 0
	for _, t := range tokens {
		if isDigits(t) {
			n, _ := strconv.Atoi(t)
			switch {
			case len(t) == 4 && year == 0:
				year = n
			case len(t) <= 2 && n >= 1 && n <= 31 && day == 0:
				day = n
			}
			continue
		}
		if m, ok := monthNames[foldAccents(t)]; ok && month == 0 {
			month = m
		}
	}
	if year == 0 {
		return "", 0
	}
	if month == 0 {
		return yearOnly(year)
	}
	return format(year, month, day)
}

func yearOnly(y int) (string, int) {
	if y < 1950 || y > 2200 {
		return "", 0
	}
	return strconv.Itoa(y), y
}

// format checks the date and formats what is known (day 0: month only).
func format(y, m, d int) (string, int) {
	if _, ok := yearOnly(y); ok == 0 {
		return "", 0
	}
	if m < 1 || m > 12 {
		return yearOnly(y)
	}
	if d == 0 {
		return fmt.Sprintf("%04d-%02d", y, m), y
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Day() != d { // 31 Feb
		return fmt.Sprintf("%04d-%02d", y, m), y
	}
	return t.Format("2006-01-02"), y
}

func dateTokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

func allDigits(ts []string) bool {
	for _, t := range ts {
		if !isDigits(t) {
			return false
		}
	}
	return true
}

func foldAccents(s string) string {
	return strings.NewReplacer("é", "e", "è", "e", "ê", "e", "û", "u", "ä", "a", "ç", "c").Replace(s)
}

// monthNames maps month names and the abbreviations the Steam store uses,
// accents removed, in the languages of ParseReleaseDate. No name means two
// different months across these languages.
var monthNames = func() map[string]int {
	names := [][]string{
		1:  {"jan", "january", "janv", "janvier", "januar", "ene", "enero", "gen", "gennaio", "janeiro"},
		2:  {"feb", "february", "fev", "fevr", "fevrier", "februar", "febrero", "febbraio", "fevereiro"},
		3:  {"mar", "march", "mars", "marz", "maerz", "marzo", "marco"},
		4:  {"apr", "april", "avr", "avril", "abr", "abril", "aprile"},
		5:  {"may", "mai", "mayo", "mag", "maggio", "maio"},
		6:  {"jun", "june", "juin", "juni", "junio", "giu", "giugno", "junho"},
		7:  {"jul", "july", "juil", "juillet", "juli", "julio", "lug", "luglio", "julho"},
		8:  {"aug", "august", "aout", "ago", "agosto"},
		9:  {"sep", "sept", "september", "septembre", "septiembre", "set", "settembre", "setembro"},
		10: {"oct", "october", "octobre", "okt", "oktober", "octubre", "ott", "ottobre", "out", "outubro"},
		11: {"nov", "november", "novembre", "noviembre", "novembro"},
		12: {"dec", "december", "decembre", "dez", "dezember", "dic", "diciembre", "dicembre", "dezembro"},
	}
	m := map[string]int{}
	for month, ns := range names {
		for _, n := range ns {
			m[n] = month
		}
	}
	return m
}()
