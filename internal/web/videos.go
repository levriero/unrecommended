package web

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/levriero/unrecommended/internal/store"
)

const (
	pageSize   = 24
	latestSize = 7
)

type videoList struct {
	store.Page

	After string
}

func (s *Server) unseen(tier store.Tier, title string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		after := r.FormValue("after")

		p, err := s.Store.Unseen(r.Context(), tier, after, pageSize)
		if err != nil {
			s.storeError(w, r, err)
			return
		}

		s.render(w, r, http.StatusOK, "unseen.html", view{Title: title, Path: r.URL.Path, Content: videoList{p, after}})
	}
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	after := r.FormValue("after")

	p, err := s.Store.History(r.Context(), after, pageSize)
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	s.render(w, r, http.StatusOK, "history.html", view{Title: "History", Path: "/history", Content: videoList{p, after}})
}

func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	v, err := s.Store.Video(r.Context(), r.PathValue("id"))
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	p, err := s.Store.ChannelVideos(r.Context(), v.ChannelID, "", latestSize+1)
	if err != nil {
		s.storeError(w, r, err)
		return
	}

	latest := slices.DeleteFunc(p.Videos, func(l store.Video) bool { return l.ID == v.ID })

	s.render(w, r, http.StatusOK, "watch.html", view{Title: v.Title, Content: struct {
		store.Video

		Latest []store.Video
	}{v, latest[:min(len(latest), latestSize)]}})
}

func (s *Server) markSeen(w http.ResponseWriter, r *http.Request) {
	s.update(w, r, s.Store.MarkSeen, cmp.Or(r.Referer(), "/"))
}

func (s *Server) markUnseen(w http.ResponseWriter, r *http.Request) {
	s.update(w, r, s.Store.MarkUnseen, cmp.Or(r.Referer(), "/"))
}
