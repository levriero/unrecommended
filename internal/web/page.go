package web

import (
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/levriero/unrecommended/internal/store"
)

var templates = parseTemplates()

func parseTemplates() map[string]*template.Template {
	shared := template.Must(template.New("").Funcs(template.FuncMap{
		"ago":            func(t time.Time) string { return ago(t, time.Now()) },
		"channelActions": func(c store.Channel, path string) any { return channelActions{c, path} },
		"day":            func(t time.Time) string { return t.Format("2 January 2006") },
		"duration":       duration,
		"picture":        newPicture,
		"static":         staticPath,
		"tier":           tierName,
	}).ParseFS(templateFS, "templates/shared/*.html"))

	pages := make(map[string]*template.Template)
	for _, file := range []string{"list.html", "watch.html", "channels.html", "channel.html"} {
		pages[file] = template.Must(template.Must(shared.Clone()).ParseFS(templateFS, path.Join("templates", file)))
	}

	return pages
}

type page struct {
	Title   string
	Section string
	Path    string

	Unseen unseenCounts
	Notice *notice
}

func (p *page) common() *page { return p }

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

type listPage struct {
	page

	List list
}

type watchPage struct {
	page

	Video card
	More  []card
}

type channelPage struct {
	page

	Channel store.Channel
	List    list
}

type channelActions struct {
	Channel store.Channel
	Path    string
}

type channelsPage struct {
	page

	Form        addForm
	Sections    []section
	LastChecked time.Time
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

func newList(p store.Page, path string, query url.Values) list {
	link := func(n int) string {
		if n == 1 {
			return path
		}

		q := url.Values{"p": {strconv.Itoa(n)}}
		maps.Copy(q, query)

		return path + "?" + q.Encode()
	}

	l := list{Number: p.Number, Pages: p.Pages, Total: p.Total, First: path}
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

func pageNumbers(current, pages int) []int {
	const most = 7

	var numbers []int

	from, to := current-1, current+1
	if current < 4 {
		to = 5
	}

	if current > pages-3 {
		from = pages - 4
	}

	for n := 1; n <= pages; n++ {
		if pages <= most || n == 1 || n == pages || (from <= n && n <= to) {
			numbers = append(numbers, n)
		}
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
	Small       bool
	Wide        bool
}

func cards(videos []store.Video, set func(i int, c *card)) []card {
	cards := make([]card, len(videos))
	for i, v := range videos {
		cards[i].Video = v
		set(i, &cards[i])
	}

	return cards
}

type picture struct {
	URL     string
	Initial string
	Size    int
}

func newPicture(url, name string, size int) picture {
	r, _ := utf8.DecodeRuneInString(name)
	return picture{url, strings.ToUpper(string(r)), size}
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
