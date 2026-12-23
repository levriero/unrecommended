package web

import (
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/levriero/unrecommended/internal/store"
)

var sharedTemplates = template.Must(template.New("").Funcs(template.FuncMap{
	"ago":            func(t time.Time) string { return ago(t, time.Now()) },
	"channelActions": func(c store.Channel, returnTo string) channelActions { return channelActions{c, returnTo} },
	"day":            func(t time.Time) string { return t.Format("2 January 2006") },
	"duration":       duration,
	"picture":        newPicture,
	"static":         staticPath,
	"tier":           tierName,
}).ParseFS(templateFS, "templates/shared/*.html"))

var (
	listTemplate     = parsePage("list.html")
	watchTemplate    = parsePage("watch.html")
	channelsTemplate = parsePage("channels.html")
	channelTemplate  = parsePage("channel.html")
)

func parsePage(file string) *template.Template {
	return template.Must(template.Must(sharedTemplates.Clone()).ParseFS(templateFS, "templates/"+file))
}

type page struct {
	Title   string
	Section string
	Path    string

	Notice  notice
	Content any

	Unseen unseenCounts
}

type unseenCounts struct {
	Subscribed int `json:"subscribed"`
	Followed   int `json:"followed"`
}

type notice struct {
	Text       string
	Link       string
	UndoAction string
	UndoTier   store.Tier
}

type watchPage struct {
	Video store.Video
	More  []card
}

type channelPage struct {
	Channel store.Channel
	List    list
}

type channelActions struct {
	Channel store.Channel
	Path    string
}

type channelsPage struct {
	Form     addForm
	Sections []section
	Checked  time.Time
	Failing  int
}

type addForm struct {
	URL   string
	Tier  store.Tier
	Error string
}

type section struct {
	Tier     store.Tier
	Channels []store.Channel
}

type list struct {
	Cards   []card
	Empty   string
	History bool

	Number, Pages, Total  int
	First, Previous, Next string
	Links                 []pageLink
}

type pageLink struct {
	Number int
	URL    string
}

func newList(p store.Page, base string, query url.Values) list {
	link := func(n int) string {
		if n == 1 {
			return base
		}

		q := url.Values{"p": {strconv.Itoa(n)}}
		maps.Copy(q, query)

		return base + "?" + q.Encode()
	}

	l := list{Number: p.Number, Pages: p.Pages, Total: p.Total, First: base}
	if p.Number > 1 {
		l.Previous = link(p.Number - 1)
	}

	if p.Number < p.Pages {
		l.Next = link(p.Number + 1)
	}

	last := 0

	for _, n := range pageNumbers(p.Number, p.Pages) {
		if n > last+1 {
			l.Links = append(l.Links, pageLink{})
		}

		l.Links = append(l.Links, pageLink{n, link(n)})
		last = n
	}

	return l
}

func newHistoryList(p store.Page) list {
	l := newList(p, "/history", nil)
	if len(p.Videos) == 0 {
		return l
	}

	link := func(n int, side string, v store.Video) string {
		at := strconv.FormatInt(v.SeenAt.UnixMilli(), 10) + "." + v.ID
		return "/history?" + url.Values{"p": {strconv.Itoa(n)}, side: {at}}.Encode()
	}

	if l.Previous != "" {
		l.Previous = link(p.Number-1, "before", p.Videos[0])
	}

	if l.Next != "" {
		l.Next = link(p.Number+1, "after", p.Videos[len(p.Videos)-1])
	}

	for i, k := range l.Links {
		switch k.Number {
		case 0:
		case p.Number - 1:
			l.Links[i].URL = l.Previous
		case p.Number + 1:
			l.Links[i].URL = l.Next
		}
	}

	return l
}

func pageNumbers(current, pages int) []int {
	const most = 7

	from, to := current-1, current+1
	if current < 4 {
		to = 5
	}

	if current > pages-3 {
		from = pages - 4
	}

	if pages <= most {
		from, to = 1, pages
	}

	numbers := []int{1}
	for n := max(from, 2); n <= min(to, pages-1); n++ {
		numbers = append(numbers, n)
	}

	if pages > 1 {
		numbers = append(numbers, pages)
	}

	return numbers
}

func pageNumber(r *http.Request) int {
	n, err := strconv.Atoi(r.FormValue("p"))
	if err != nil {
		return 1
	}

	return n
}

type card struct {
	store.Video

	Return      string
	ShowChannel bool
	ShowSeenAt  bool
}

type picture struct {
	URL     string
	Initial string
	Size    int
}

func newPicture(src, name string, size int) picture {
	r, _ := utf8.DecodeRuneInString(name)
	return picture{src, strings.ToUpper(string(r)), size}
}

func staticPath(name string) (string, error) {
	v, ok := staticVersions[name]
	if !ok {
		return "", fmt.Errorf("no static file %q", name)
	}

	return "/static/" + name + "?v=" + v, nil
}

func tierName(t store.Tier) string {
	if t == store.Followed {
		return "Followed"
	}

	return "Subscribed"
}

func tierPath(t store.Tier) string {
	if t == store.Followed {
		return "/followed"
	}

	return "/"
}

func channelPath(id string) string {
	return "/channels/" + url.PathEscape(id)
}

func duration(d time.Duration) string {
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}

	return fmt.Sprintf("%d:%02d", m, s)
}

func ago(t, now time.Time) string {
	const day = 24 * time.Hour

	d := now.Sub(t)

	var (
		n    int
		unit string
	)

	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		n, unit = int(d/time.Minute), "minute"
	case d < day:
		n, unit = int(d/time.Hour), "hour"
	case d < 14*day:
		n, unit = int(d/day), "day"
	case d < 60*day:
		n, unit = int(d/(7*day)), "week"
	case d < 12*30*day:
		n, unit = int(d/(30*day)), "month"
	default:
		n, unit = max(int(d/(365*day)), 1), "year"
	}

	if n != 1 {
		unit += "s"
	}

	return fmt.Sprintf("%d %s ago", n, unit)
}
