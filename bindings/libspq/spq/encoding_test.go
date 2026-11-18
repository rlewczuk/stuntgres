package spq

import "testing"

func TestSPQEncodingNames(t *testing.T) {
	t.Run("EncodingToChar", func(t *testing.T) {
		cases := []struct {
			id   int
			want string
		}{
			{0, "SQL_ASCII"},
			{6, "UTF8"},
			{8, "LATIN1"},
			{41, "SHIFT_JIS_2004"},
			{-1, ""},
			{42, ""},
		}
		for _, tc := range cases {
			if got := EncodingToChar(tc.id); got != tc.want {
				t.Errorf("EncodingToChar(%d) = %q, want %q", tc.id, got, tc.want)
			}
		}
	})

	t.Run("CharToEncoding", func(t *testing.T) {
		cases := []struct {
			name string
			want int
		}{
			{"UTF8", 6},
			{"utf-8", 6},
			{"Unicode", 6},
			{"LATIN1", 8},
			{"iso_8859-1", 8},
			{"win1252", 24},
			{"SJIS", 35},
			{"SQL_ASCII", 0},
			{"nope", -1},
			{"", -1},
		}
		for _, tc := range cases {
			if got := CharToEncoding(tc.name); got != tc.want {
				t.Errorf("CharToEncoding(%q) = %d, want %d", tc.name, got, tc.want)
			}
		}
	})
}
