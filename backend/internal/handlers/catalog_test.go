package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aomarai/concession/internal/catalog"
	"github.com/aomarai/concession/internal/domain"
	"github.com/aomarai/concession/internal/tmdb"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func newCatalogRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/multi":
			if r.URL.Query().Get("query") == "boom" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"page":1,"results":[{"id":603,"media_type":"movie","title":"The Matrix"}]}`))
		case "/movie/603":
			_, _ = w.Write([]byte(`{"id":603,"title":"The Matrix","genres":[],"credits":{"cast":[]}}`))
		case "/tv/1396":
			_, _ = w.Write([]byte(`{"id":1396,"name":"Breaking Bad","genres":[],"seasons":[{"season_number":1}],"external_ids":{"tvdb_id":81189}}`))
		case "/tv/1396/season/1":
			_, _ = w.Write([]byte(`{"season_number":1,"episodes":[{"episode_number":1,"name":"Pilot"}]}`))
		case "/tv/500", "/tv/500/season/1":
			w.WriteHeader(http.StatusInternalServerError)
		case "/movie/500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/movie/popular":
			_, _ = w.Write([]byte(`{"page":1,"results":[{"id":603,"title":"The Matrix"}]}`))
		case "/tv/popular":
			if r.URL.Query().Get("page") == "9" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"page":1,"results":[{"id":1396,"name":"Breaking Bad"}]}`))
		case "/movie/603/recommendations", "/tv/1396/recommendations":
			_, _ = w.Write([]byte(`{"page":1,"results":[{"id":497,"title":"Sicario"}]}`))
		case "/movie/500/recommendations":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)

	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=private"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&domain.Movie{}, &domain.Show{}, &domain.Season{}, &domain.Episode{}, &domain.Genre{}, &domain.Review{}); err != nil {
		t.Fatal(err)
	}
	svc := catalog.NewService(db, tmdb.NewClient("tok", tmdb.WithBaseURL(upstream.URL)))
	r := gin.New()
	NewCatalogHandler(svc).RegisterRoutes(r.Group("/api/v1"))
	return r
}

func doGet(r *gin.Engine, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func TestCatalogHandlers(t *testing.T) {
	r := newCatalogRouter(t)

	cases := []struct {
		name, path string
		status     int
		code       string
	}{
		{"search ok", "/api/v1/search?q=matrix", 200, ""},
		{"search bad page", "/api/v1/search?q=x&page=0", 400, "bad_request"},
		{"movie ok", "/api/v1/movies/603", 200, ""},
		{"movie not found", "/api/v1/movies/999", 404, "not_found"},
		{"movie upstream failure", "/api/v1/movies/500", 502, "upstream_error"},
		{"movie bad id", "/api/v1/movies/abc", 400, "bad_request"},
		{"season bad number", "/api/v1/shows/1/seasons/x", 400, "bad_request"},
		{"season negative number", "/api/v1/shows/1/seasons/-1", 400, "bad_request"},
		{"show ok", "/api/v1/shows/1396", 200, ""},
		{"show not found", "/api/v1/shows/999", 404, "not_found"},
		{"show bad id", "/api/v1/shows/0", 400, "bad_request"},
		{"show upstream failure", "/api/v1/shows/500", 502, "upstream_error"},
		{"season ok", "/api/v1/shows/1396/seasons/1", 200, ""},
		{"season bad show id", "/api/v1/shows/x/seasons/1", 400, "bad_request"},
		{"season show not found", "/api/v1/shows/999/seasons/1", 404, "not_found"},
		{"season upstream failure", "/api/v1/shows/500/seasons/1", 502, "upstream_error"},
		{"search upstream failure", "/api/v1/search?q=boom", 502, "upstream_error"},
		{"search non-numeric page", "/api/v1/search?q=x&page=abc", 400, "bad_request"},
		{"search empty query", "/api/v1/search", 200, ""},
		{"search with page", "/api/v1/search?q=matrix&page=2", 200, ""},
		{"popular movies ok", "/api/v1/popular?kind=movie", 200, ""},
		{"popular shows ok", "/api/v1/popular?kind=show", 200, ""},
		{"popular missing kind", "/api/v1/popular", 400, "bad_request"},
		{"popular unknown kind", "/api/v1/popular?kind=comics", 400, "bad_request"},
		{"popular bad page", "/api/v1/popular?kind=movie&page=0", 400, "bad_request"},
		{"popular upstream failure", "/api/v1/popular?kind=show&page=9", 502, "upstream_error"},
		{"recommendations movies ok", "/api/v1/movies/603/recommendations", 200, ""},
		{"recommendations shows ok", "/api/v1/shows/1396/recommendations", 200, ""},
		{"recommendations bad id", "/api/v1/movies/abc/recommendations", 400, "bad_request"},
		{"recommendations bad page", "/api/v1/shows/1396/recommendations?page=x", 400, "bad_request"},
		{"recommendations upstream failure", "/api/v1/movies/500/recommendations", 502, "upstream_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := doGet(r, tc.path)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tc.status, w.Body)
			}
			if tc.code != "" {
				var e ErrorResponse
				if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Error.Code != tc.code {
					t.Errorf("error body = %s", w.Body)
				}
			}
		})
	}
}

func TestMovieEndpointReturnsStoredMovie(t *testing.T) {
	r := newCatalogRouter(t)
	w := doGet(r, "/api/v1/movies/603")
	var m domain.Movie
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.ID == 0 || m.TMDBID != 603 {
		t.Errorf("unexpected movie %+v", m)
	}
}

func TestShowAndSeasonEndpointsReturnStoredData(t *testing.T) {
	r := newCatalogRouter(t)

	var show domain.Show
	if err := json.Unmarshal(doGet(r, "/api/v1/shows/1396").Body.Bytes(), &show); err != nil {
		t.Fatal(err)
	}
	if show.TVDBID == nil || *show.TVDBID != 81189 || len(show.Seasons) != 1 {
		t.Errorf("unexpected show %+v", show)
	}

	var season domain.Season
	if err := json.Unmarshal(doGet(r, "/api/v1/shows/1396/seasons/1").Body.Bytes(), &season); err != nil {
		t.Fatal(err)
	}
	if len(season.Episodes) != 1 || season.Episodes[0].Title != "Pilot" {
		t.Errorf("unexpected season %+v", season)
	}
}

func TestPopularStampsMediaType(t *testing.T) {
	r := newCatalogRouter(t)

	var movies tmdb.SearchResponse
	if err := json.Unmarshal(doGet(r, "/api/v1/popular?kind=movie").Body.Bytes(), &movies); err != nil {
		t.Fatal(err)
	}
	if len(movies.Results) != 1 || movies.Results[0].MediaType != "movie" || movies.Results[0].Title != "The Matrix" {
		t.Errorf("popular movies = %+v", movies.Results)
	}

	var shows tmdb.SearchResponse
	if err := json.Unmarshal(doGet(r, "/api/v1/popular?kind=show").Body.Bytes(), &shows); err != nil {
		t.Fatal(err)
	}
	if len(shows.Results) != 1 || shows.Results[0].MediaType != "tv" || shows.Results[0].Name != "Breaking Bad" {
		t.Errorf("popular shows = %+v", shows.Results)
	}
}
