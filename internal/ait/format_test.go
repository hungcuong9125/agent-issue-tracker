package ait

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateTitleCountsCharactersNotBytes(t *testing.T) {
	fits := "Đã sửa lỗi đăng nhập ở điện thoại" // 33 characters, 48 bytes
	if got := truncateTitle(fits, 45); got != fits {
		t.Errorf("a title that fits was cut: %q", got)
	}

	// Each offset puts the cut at a different byte of an accented letter.
	long := strings.Repeat("ế", 60)
	for pad := range 4 {
		got := truncateTitle(strings.Repeat("a", pad)+long, 45)
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) != 45 || !strings.HasSuffix(got, "ế…") {
			t.Errorf("pad %d: got %q", pad, got)
		}
	}
}
