package provider

import "testing"

func TestParseReleaseDate(t *testing.T) {
	for in, want := range map[string]struct {
		iso  string
		year int
	}{
		"17 Sep, 2020":    {"2020-09-17", 2020},
		"Sep 17, 2020":    {"2020-09-17", 2020},
		"17 sept. 2020":   {"2020-09-17", 2020},
		"3 févr. 2023":    {"2023-02-03", 2023},
		"1 août 2019":     {"2019-08-01", 2019},
		"17. Sep. 2020":   {"2020-09-17", 2020},
		"9. Dez. 2021":    {"2021-12-09", 2021},
		"17 SEP 2020":     {"2020-09-17", 2020},
		"17 set 2020":     {"2020-09-17", 2020},
		"17 out, 2020":    {"2020-10-17", 2020},
		"Sep 2020":        {"2020-09", 2020},
		"septembre 2020":  {"2020-09", 2020},
		"2020":            {"2020", 2020},
		"Q1 2021":         {"2021", 2021},
		"2020-09-17":      {"2020-09-17", 2020},
		"2020-09":         {"2020-09", 2020},
		"17/09/2020":      {"2020-09-17", 2020},
		"09/17/2020":      {"2020-09-17", 2020},
		"05/06/2020":      {"2020", 2020}, // day and month ambiguous
		"31 Feb, 2020":    {"2020-02", 2020},
		"Coming soon":     {"", 0},
		"To be announced": {"", 0},
		"":                {"", 0},
		"12345":           {"", 0},
		"1 January 1850":  {"", 0},
	} {
		iso, year := ParseReleaseDate(in)
		if iso != want.iso || year != want.year {
			t.Errorf("%q: %q %d, want %q %d", in, iso, year, want.iso, want.year)
		}
	}
}

func TestFillReleaseDate(t *testing.T) {
	d := Details{ReleaseDate: "17 Sep, 2020"}
	d.FillReleaseDate()
	if d.ReleaseDateISO != "2020-09-17" || d.ReleaseYear != 2020 {
		t.Errorf("%+v", d)
	}
	d = Details{ReleaseDate: "whatever", ReleaseDateISO: "2019-01-02"}
	d.FillReleaseDate()
	if d.ReleaseYear != 2019 {
		t.Errorf("year from the source ISO date: %+v", d)
	}
	merged := MergeDetails(Details{Source: "custom", Description: "x"}, Details{Source: "igdb", ReleaseDate: "2018-01-25", ReleaseDateISO: "2018-01-25", ReleaseYear: 2018})
	if merged.ReleaseDateISO != "2018-01-25" || merged.ReleaseYear != 2018 {
		t.Errorf("merged %+v", merged)
	}
	merged = MergeDetails(Details{Source: "custom", ReleaseDate: "2017"}, Details{Source: "igdb", ReleaseDate: "2018-01-25", ReleaseDateISO: "2018-01-25", ReleaseYear: 2018})
	merged.FillReleaseDate()
	if merged.ReleaseDateISO != "2017" || merged.ReleaseYear != 2017 {
		t.Errorf("typed date must win: %+v", merged)
	}
}
