package catalog

import (
	"strconv"

	"holyarrs-tv-proxy-go/internal/route"
	"holyarrs-tv-proxy-go/internal/views"
)

// title is Python Titles.title/season: every part through the title partition with the title
// limits; a 400 or 404 on a final path (the page, the season) is Absent. It returns the body, the
// required part whose refusal makes ErrUnavailable a 429 (the first one missing, as gather
// checks), and the view's error.
func (q *request) title(kind route.Kind, a, b string) ([]byte, []string, error) {
	c := q.c
	load := q.limited(partTitle, final, limit{lim: c.titleLim, slot: true})
	if kind == route.KindTitle {
		main, err := views.TitleMainSpec(a, b, c.cfg.TitleLabel)
		if err != nil {
			return nil, nil, err
		}
		_, body, err := views.TitlePage(a, b, c.cfg.TitleLabel, load)
		return body, []string{main.Name}, err
	}
	main, err := views.TitleMainSpec("show", a, c.cfg.TitleLabel)
	if err != nil {
		return nil, nil, err
	}
	_, body, err := views.SeasonPage(a, b, c.cfg.TitleLabel, load)
	needed := main.Name
	if q.delivered(main.Name) {
		number, _ := strconv.Atoi(b)
		needed = c.cfg.TitleLabel("season "+strconv.Itoa(number), "show", a)
	}
	return body, []string{needed}, err
}
