package main

import (
	"math"
	"testing"
)

func TestRoundTenthKeepsHugeFinite(t *testing.T) {
	if got := roundTenth(12.34); got != 12.3 {
		t.Errorf("roundTenth(12.34) = %v", got)
	}
	if got := roundTenth(1e308); math.IsInf(got, 0) || got != 1e308 {
		t.Errorf("roundTenth(1e308) = %v, want the finite input", got)
	}
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		n    uint64
		want string
	}{
		{0, "0B"},
		{1023, "1023B"},
		{1024, "1.0K"},
		{14880 * 1024, "15M"},
		{512 * 1024, "512K"},
		{1000 * 1024, "1.0M"},
		{1536 * 1024 * 1024, "1.5G"},
		{2 << 30, "2.0G"},
		{100 << 30, "100G"},
		{1 << 40, "1.0T"},
	}
	for _, tt := range tests {
		if got := formatBytes(tt.n); got != tt.want {
			t.Errorf("formatBytes(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func TestTruncateAndPad(t *testing.T) {
	if got := truncate("Google Chrome", 6); got != "Googl…" {
		t.Errorf("truncate = %q", got)
	}
	if got := truncate("short", 10); got != "short" {
		t.Errorf("truncate = %q", got)
	}
	if got := truncate("anything", 0); got != "" {
		t.Errorf("truncate to 0 = %q", got)
	}
	if got := pad("Café", 6); got != "Café  " {
		t.Errorf("pad = %q", got)
	}
}

func TestWideAndCombiningWidth(t *testing.T) {
	const nfd = "Übersicht" // Übersicht with a combining diaeresis
	tests := []struct {
		s    string
		want int
	}{
		{"Xcode", 5},
		{nfd, 9},
		{"漢字漢字漢", 10},
		{"ｶﾀｶﾅ", 4}, // halfwidth katakana
		{"ＡＢ", 4},
		{"한글", 4},
		{"🌡", 2}, // U+1F321 is Neutral in East Asian Width, two columns on screen
		{"🚀", 2}, // U+1F680 is Wide and outside the hand-listed emoji blocks
		{"✨", 2},
		{"🪐", 2},
		{"⚠️", 2}, // U+26A0 is Neutral; VS16 makes it an emoji, two columns
		{"❤️", 2},
		{"™️", 2},
		{"☺️", 2},
		{"❄️", 2},
		{"1️⃣", 2}, // keycap: digit, VS16, enclosing keycap
		{"👍🏻", 2},  // skin tone is drawn on the thumbs-up, not beside it
		{"⚠", 1},   // text presentation stays one column
	}
	for _, tt := range tests {
		if got := displayWidth(tt.s); got != tt.want {
			t.Errorf("displayWidth(%q) = %d, want %d", tt.s, got, tt.want)
		}
	}

	if got := pad(nfd, 12); got != nfd+"   " {
		t.Errorf("pad NFD = %q", got)
	}
	if got := pad("漢字", 6); got != "漢字  " {
		t.Errorf("pad wide = %q", got)
	}
	// A wide character that does not fit before the ellipsis is dropped
	// whole, and pad fills the column it leaves.
	if got := truncate("漢字漢字漢", 6); got != "漢字…" {
		t.Errorf("truncate wide = %q", got)
	}
	if got := pad("漢字漢字漢", 6); got != "漢字… " {
		t.Errorf("pad wide = %q", got)
	}
	// Combining marks stay with the letter they belong to.
	if got := truncate(nfd, 3); got != "Üb…" {
		t.Errorf("truncate NFD = %q", got)
	}
	// A wide emoji reserves two columns, same as one CJK character.
	if got := pad("🚀", 4); got != "🚀  " {
		t.Errorf("pad rocket = %q", got)
	}
	if got := truncate("🚀ab", 2); got != "…" {
		t.Errorf("truncate rocket = %q", got)
	}
	// VS16 emoji are two columns too: "❤️x" is three columns, so a
	// two-column field cannot keep the heart and the x.
	if got := displayWidth("❤️x"); got != 3 {
		t.Errorf("displayWidth heart+x = %d, want 3", got)
	}
	if got := truncate("❤️x", 2); got != "…" {
		t.Errorf("truncate heart = %q", got)
	}
	if got := pad("⚠️", 4); got != "⚠️  " {
		t.Errorf("pad warning = %q", got)
	}
	if got := truncate("⚠️ab", 3); got != "⚠️…" {
		t.Errorf("truncate warning = %q", got)
	}
	if got := pad("👍🏻", 4); got != "👍🏻  " {
		t.Errorf("pad thumbs = %q", got)
	}
}

func TestSanitizeTerm(t *testing.T) {
	const nfd = "Übersicht" // Übersicht with a combining diaeresis
	tests := map[string]string{
		"Google Chrome":       "Google Chrome",
		nfd:                   nfd,
		"漢字":                  "漢字",
		"Bad\x1b]0;pwned\x07": "Bad?]0;pwned?",
		"a\u202Ebc":           "a?bc",
		"a\u061Cbc":           "a?bc",
		"line\u2028break":     "line?break",
		"ok\xffbad":           "ok?bad",
		"keep\uFFFD":          "keep\uFFFD",
		"a\u200Db":            "a\u200Db", // ZWJ joins emoji; it is not a bidi control
	}
	for in, want := range tests {
		if got := sanitizeTerm(in); got != want {
			t.Errorf("sanitizeTerm(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestJoinPIDs(t *testing.T) {
	if got := joinPIDs([]int{612, 640, 641}, " "); got != "612 640 641" {
		t.Errorf("joinPIDs = %q", got)
	}
	if got := joinPIDs(nil, " "); got != "" {
		t.Errorf("joinPIDs(nil) = %q", got)
	}
}
