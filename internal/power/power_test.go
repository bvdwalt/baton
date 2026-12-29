package power

import (
	"database/sql"
	"testing"
)

func TestParse(t *testing.T) {
	known := func(s string) sql.Null[string] { return sql.Null[string]{V: s, Valid: true} }
	for _, test := range []struct {
		battery, settings string
		want              sql.Null[string]
	}{
		{"Now drawing from 'AC Power'\n", " lowpowermode         0\n", known("mains")},
		{"Now drawing from 'Battery Power'\n", " lowpowermode         1\n", known("battery low")},
		{"Now drawing from 'Battery Power'\n", "", known("battery")},
		{"Now drawing from 'UPS Power'\n", " lowpowermode 1\n", sql.Null[string]{}},
	} {
		if got := parse(test.battery, test.settings); got != test.want {
			t.Errorf("parse(%q, %q) = %v, want %v", test.battery, test.settings, got, test.want)
		}
	}
}
