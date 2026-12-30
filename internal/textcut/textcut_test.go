package textcut

import (
	"testing"
	"unicode/utf8"
)

func TestCutsNeverSplitACharacter(t *testing.T) {
	const s = "確かめるのを待つ🙂abc"
	for n := 0; n <= len(s)+1; n++ {
		if b := Bytes(s, n); !utf8.ValidString(b) || len(b) > n {
			t.Errorf("Bytes(%d) = %q", n, b)
		}
		if r := Runes(s, n); !utf8.ValidString(r) {
			t.Errorf("Runes(%d) = %q", n, r)
		}
	}
	if got := Runes(s, 4); got != "確かめる…" {
		t.Errorf("Runes counts characters: %q", got)
	}
	if got := Runes("待つ", 2); got != "待つ" {
		t.Errorf("short text changed: %q", got)
	}
}
