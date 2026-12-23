package web

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

type picture struct {
	URL     string
	Initial string
	Size    int
}

func newPicture(src, name string, size int) picture {
	r, _ := utf8.DecodeRuneInString(name)
	return picture{src, strings.ToUpper(string(r)), size}
}

func duration(d time.Duration) string {
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}

	return fmt.Sprintf("%d:%02d", m, s)
}
