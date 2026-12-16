package edit

import (
	"strings"
	"testing"
)

func TestMapRange(t *testing.T) {
	old := strings.Split("a\n\np1\np2\n\nb1\nb2\n\nc", "\n")
	cases := []struct {
		name    string
		new     string
		r       LineRange
		want    LineRange
		touched bool
	}{
		{"unchanged", "a\n\np1\np2\n\nb1\nb2\n\nc", LineRange{3, 4}, LineRange{3, 4}, false},
		{"moved down by an insert above", "a\nNEW\nNEW\n\np1\np2\n\nb1\nb2\n\nc", LineRange{3, 4}, LineRange{5, 6}, false},
		{"edited inside", "a\n\np1\np2 changed\n\nb1\nb2\n\nc", LineRange{3, 4}, LineRange{3, 4}, true},
		{"line added inside", "a\n\np1\nmid\np2\n\nb1\nb2\n\nc", LineRange{3, 4}, LineRange{3, 5}, true},
		{"edit elsewhere only", "a\n\np1\np2\n\nb1 changed\nb2\n\nc", LineRange{3, 4}, LineRange{3, 4}, false},
		{"deleted", "a\n\n\nb1\nb2\n\nc", LineRange{3, 4}, LineRange{3, 2}, true},
		{"rewritten whole", "a\n\nq1\nq2\nq3\n\nb1\nb2\n\nc", LineRange{3, 4}, LineRange{3, 5}, true},
	}
	for _, c := range cases {
		got, touched := MapRange(old, strings.Split(c.new, "\n"), c.r)
		if got != c.want || touched != c.touched {
			t.Errorf("%s: got %v touched=%v, want %v touched=%v", c.name, got, touched, c.want, c.touched)
		}
	}
}
