package handlers

import (
	"net/http"
	"testing"
	"time"

	"github.com/aomarai/concession/internal/domain"
	"github.com/aomarai/concession/internal/progress"
	"github.com/aomarai/concession/internal/testutil"
	"github.com/google/uuid"
)

type progressList struct {
	Progress []progress.View `json:"progress"`
	Page     int             `json:"page"`
	PerPage  int             `json:"per_page"`
	Total    int64           `json:"total"`
}

func TestProgressLifecycle(t *testing.T) {
	a := newAPI(t)
	u, other := uuid.New(), uuid.New()

	w := a.do(u, http.MethodPut, "/me/progress/movies/603", map[string]any{"status": "completed"})
	a.expect(w, http.StatusOK, "")
	if v := decode[progress.View](t, w); v.Status != domain.StatusCompleted || v.Movie == nil || v.Movie.Title != "Movie 603" {
		t.Errorf("set movie: %+v", v)
	}
	w = a.do(u, http.MethodPut, "/me/progress/shows/1396", map[string]any{"status": "watching", "last_season_num": 2, "last_episode_num": 5})
	a.expect(w, http.StatusOK, "")
	if v := decode[progress.View](t, w); v.LastSeasonNum != 2 || v.LastEpisodeNum != 5 || v.Show == nil {
		t.Errorf("set show: %+v", v)
	}
	a.do(other, http.MethodPut, "/me/progress/movies/603", map[string]any{"status": "dropped"})

	if v := decode[progress.View](t, a.do(u, http.MethodGet, "/me/progress/shows/1396", nil)); v.Status != domain.StatusWatching {
		t.Errorf("get: %+v", v)
	}

	all := decode[progressList](t, a.do(u, http.MethodGet, "/me/progress", nil))
	if len(all.Progress) != 2 || all.Total != 2 || all.Page != 1 || all.PerPage != 20 {
		t.Errorf("all: %+v", all)
	}
	second := decode[progressList](t, a.do(u, http.MethodGet, "/me/progress?page=2&per_page=1", nil))
	if len(second.Progress) != 1 || second.Total != 2 || second.Page != 2 || second.PerPage != 1 {
		t.Errorf("second page: %+v", second)
	}
	a.expect(a.do(u, http.MethodGet, "/me/progress?page=abc", nil), http.StatusBadRequest, "bad_request")
	a.expect(a.do(u, http.MethodGet, "/me/progress?per_page=-1", nil), http.StatusBadRequest, "bad_request")
	shows := decode[progressList](t, a.do(u, http.MethodGet, "/me/progress?kind=shows", nil))
	if len(shows.Progress) != 1 || shows.Progress[0].Show == nil {
		t.Errorf("shows: %+v", shows)
	}
	done := decode[progressList](t, a.do(u, http.MethodGet, "/me/progress?status=completed", nil))
	if len(done.Progress) != 1 {
		t.Errorf("completed: %+v", done)
	}

	a.expect(a.do(u, http.MethodDelete, "/me/progress/movies/603", nil), http.StatusNoContent, "")
	a.expect(a.do(u, http.MethodGet, "/me/progress/movies/603", nil), http.StatusNotFound, "not_found")
	a.expect(a.do(u, http.MethodDelete, "/me/progress/movies/603", nil), http.StatusNotFound, "not_found")
}

func TestProgressRequestErrors(t *testing.T) {
	a := newAPI(t)
	u := uuid.New()
	for _, tc := range []struct {
		name, method, path string
		body               any
		status             int
		code               string
	}{
		{"list: bad kind", http.MethodGet, "/me/progress?kind=books", nil, 400, "bad_request"},
		{"list: bad status", http.MethodGet, "/me/progress?status=binged", nil, 400, "bad_request"},
		{"get: bad kind", http.MethodGet, "/me/progress/books/1", nil, 400, "bad_request"},
		{"get: bad id", http.MethodGet, "/me/progress/movies/abc", nil, 400, "bad_request"},
		{"get: not tracked", http.MethodGet, "/me/progress/movies/1", nil, 404, "not_found"},
		{"set: bad json", http.MethodPut, "/me/progress/movies/1", "{", 400, "bad_request"},
		{"set: bad status", http.MethodPut, "/me/progress/movies/1", map[string]any{"status": "binged"}, 400, "bad_request"},
		{"set: movie with season", http.MethodPut, "/me/progress/movies/1", map[string]any{"status": "watching", "last_season_num": 1}, 400, "bad_request"},
		{"set: negative season", http.MethodPut, "/me/progress/shows/1", map[string]any{"status": "watching", "last_season_num": -1}, 400, "bad_request"},
		{"set: bad kind", http.MethodPut, "/me/progress/books/1", map[string]any{"status": "watching"}, 400, "bad_request"},
		{"set: TMDB has no such title", http.MethodPut, "/me/progress/movies/404", map[string]any{"status": "watching"}, 404, "not_found"},
		{"set: TMDB unreachable", http.MethodPut, "/me/progress/shows/502", map[string]any{"status": "watching"}, 502, "upstream_error"},
		{"delete: bad kind", http.MethodDelete, "/me/progress/books/1", nil, 400, "bad_request"},
		{"delete: not tracked", http.MethodDelete, "/me/progress/shows/1", nil, 404, "not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a.expect(a.do(u, tc.method, tc.path, tc.body), tc.status, tc.code)
		})
	}
}

func TestProgressServerError(t *testing.T) {
	a := newAPI(t)
	u := uuid.New()
	testutil.FailOn(t, a.db, "query", "user_watch_progresses")
	a.expect(a.do(u, http.MethodGet, "/me/progress", nil), http.StatusInternalServerError, "internal_error")
}

type nextEpisodeBody struct {
	NextEpisode *progress.NextEpisode `json:"next_episode"`
}

func TestNextEpisodeRoute(t *testing.T) {
	a := newAPI(t)
	u := uuid.New()
	a.do(u, http.MethodPut, "/me/progress/shows/1396", map[string]any{"status": "watching", "last_season_num": 1, "last_episode_num": 1})

	var show domain.Show
	if err := a.db.Where("tmdb_id = ?", 1396).First(&show).Error; err != nil {
		t.Fatal(err)
	}
	season := domain.Season{ShowID: show.ID, SeasonNumber: 1}
	if err := a.db.Create(&season).Error; err != nil {
		t.Fatal(err)
	}
	air := time.Date(2008, 1, 27, 0, 0, 0, 0, time.UTC)
	for _, ep := range []domain.Episode{
		{SeasonID: season.ID, ShowID: show.ID, Title: "Pilot", EpisodeNumber: 1, SeasonNumber: 1},
		{SeasonID: season.ID, ShowID: show.ID, Title: "The Cat", EpisodeNumber: 2, SeasonNumber: 1, AirDate: air},
	} {
		if err := a.db.Create(&ep).Error; err != nil {
			t.Fatal(err)
		}
	}

	w := a.do(u, http.MethodGet, "/me/progress/shows/1396/next-episode", nil)
	a.expect(w, http.StatusOK, "")
	got := decode[nextEpisodeBody](t, w)
	if got.NextEpisode == nil || got.NextEpisode.SeasonNumber != 1 || got.NextEpisode.EpisodeNumber != 2 ||
		got.NextEpisode.Title != "The Cat" || got.NextEpisode.AirDate == nil || !got.NextEpisode.AirDate.Equal(air) {
		t.Fatalf("next = %+v", got.NextEpisode)
	}

	// Watched to the newest stored episode: null, not 404.
	a.do(u, http.MethodPut, "/me/progress/shows/1396", map[string]any{"status": "watching", "last_season_num": 1, "last_episode_num": 2})
	w = a.do(u, http.MethodGet, "/me/progress/shows/1396/next-episode", nil)
	a.expect(w, http.StatusOK, "")
	if got := decode[nextEpisodeBody](t, w); got.NextEpisode != nil {
		t.Errorf("next = %+v, want null", got.NextEpisode)
	}

	a.expect(a.do(uuid.New(), http.MethodGet, "/me/progress/shows/999/next-episode", nil), http.StatusNotFound, "not_found")
	a.expect(a.do(u, http.MethodGet, "/me/progress/movies/603/next-episode", nil), http.StatusBadRequest, "bad_request")
	a.expect(a.do(u, http.MethodGet, "/me/progress/books/1/next-episode", nil), http.StatusBadRequest, "bad_request")
	a.expect(a.do(u, http.MethodGet, "/me/progress/shows/abc/next-episode", nil), http.StatusBadRequest, "bad_request")
}
