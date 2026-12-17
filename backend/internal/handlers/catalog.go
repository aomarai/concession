package handlers

import (
	"net/http"
	"strconv"

	"github.com/aomarai/concession/internal/catalog"
	"github.com/gin-gonic/gin"
)

type CatalogHandler struct {
	svc *catalog.Service
}

func NewCatalogHandler(svc *catalog.Service) *CatalogHandler {
	return &CatalogHandler{svc: svc}
}

// RegisterRoutes mounts the catalog endpoints on r.
func (h *CatalogHandler) RegisterRoutes(r gin.IRoutes) {
	r.GET("/search", h.Search)
	r.GET("/popular", h.Popular)
	r.GET("/movies/:tmdb_id", h.GetMovie)
	r.GET("/movies/:tmdb_id/recommendations", h.RecommendMovies)
	r.GET("/shows/:tmdb_id", h.GetShow)
	r.GET("/shows/:tmdb_id/seasons/:season", h.GetSeason)
	r.GET("/shows/:tmdb_id/recommendations", h.RecommendShows)
}

func (h *CatalogHandler) fail(c *gin.Context, err error) { RespondServiceError(c, err) }

func parseID(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		RespondError(c, http.StatusBadRequest, "bad_request", "Invalid "+name)
		return 0, false
	}
	return id, true
}

// pageQuery reads the optional ?page parameter; invalid values answer 400.
func pageQuery(c *gin.Context) (int, bool) {
	page := 1
	if p := c.Query("page"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 {
			RespondError(c, http.StatusBadRequest, "bad_request", "Invalid page")
			return 0, false
		}
		page = n
	}
	return page, true
}

func (h *CatalogHandler) Search(c *gin.Context) {
	page, ok := pageQuery(c)
	if !ok {
		return
	}
	res, err := h.svc.Search(c.Request.Context(), c.Query("q"), page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// kindQuery reads the required ?kind parameter of the discovery endpoints.
func kindQuery(c *gin.Context) (string, bool) {
	kind := c.Query("kind")
	if kind != "movie" && kind != "show" {
		RespondError(c, http.StatusBadRequest, "bad_request", "kind must be movie or show")
		return "", false
	}
	return kind, true
}

func (h *CatalogHandler) Popular(c *gin.Context) {
	kind, ok := kindQuery(c)
	if !ok {
		return
	}
	page, ok := pageQuery(c)
	if !ok {
		return
	}
	res, err := h.svc.Popular(c.Request.Context(), kind, page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *CatalogHandler) RecommendMovies(c *gin.Context) { h.recommend(c, "movie") }

func (h *CatalogHandler) RecommendShows(c *gin.Context) { h.recommend(c, "show") }

func (h *CatalogHandler) recommend(c *gin.Context, kind string) {
	id, ok := parseID(c, "tmdb_id")
	if !ok {
		return
	}
	page, ok := pageQuery(c)
	if !ok {
		return
	}
	res, err := h.svc.Recommendations(c.Request.Context(), kind, id, page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

func (h *CatalogHandler) GetMovie(c *gin.Context) {
	id, ok := parseID(c, "tmdb_id")
	if !ok {
		return
	}
	movie, err := h.svc.EnsureMovie(c.Request.Context(), id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, movie)
}

func (h *CatalogHandler) GetShow(c *gin.Context) {
	id, ok := parseID(c, "tmdb_id")
	if !ok {
		return
	}
	show, err := h.svc.EnsureShow(c.Request.Context(), id)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, show)
}

func (h *CatalogHandler) GetSeason(c *gin.Context) {
	id, ok := parseID(c, "tmdb_id")
	if !ok {
		return
	}
	n, err := strconv.Atoi(c.Param("season"))
	if err != nil || n < 0 {
		RespondError(c, http.StatusBadRequest, "bad_request", "Invalid season")
		return
	}
	season, err := h.svc.EnsureSeason(c.Request.Context(), id, n)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, season)
}
