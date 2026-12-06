package discover

import (
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/webserver"
	"github.com/HolyArrs/holyarrs/app/backend/internal/metadata"
)

var (
	seerrLanguage     = regexp.MustCompile(`^[a-z]{2}(-[A-Z]{2})?$`)
	seerrLanguageCode = regexp.MustCompile(`^[a-z]{2}$`)
)

func (h *Handlers) seerrRelated(kind, relation string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 || id >= 1e12 {
			webserver.Fail(w, http.StatusBadRequest, "send a TMDB ID")
			return
		}
		if h.KidMax(r) != "" {
			if _, ok := h.seerrTitle(w, r, kind); !ok {
				return
			}
		}
		h.seerrDiscoverPage(w, r, kind, "/"+seerrKindPath(kind)+"/"+strconv.FormatInt(id, 10)+"/"+relation, nil)
	}
}

func (h *Handlers) seerrFilteredDiscover(kind, param, field string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := url.Values{"include_adult": {"false"}, "sort_by": {"popularity.desc"}}
		value := r.PathValue(param)
		if param == "language" {
			if !seerrLanguageCode.MatchString(value) {
				webserver.Fail(w, http.StatusBadRequest, "send a two-letter language code")
				return
			}
		} else {
			id, err := strconv.ParseInt(value, 10, 64)
			if err != nil || id <= 0 || id >= 1e12 {
				webserver.Fail(w, http.StatusBadRequest, "send a TMDB ID")
				return
			}
			value = strconv.FormatInt(id, 10)
		}
		q.Set(field, value)
		h.seerrDiscoverPage(w, r, kind, "/discover/"+seerrKindPath(kind), q)
	}
}

func (h *Handlers) seerrUpcoming(kind, dateField string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := url.Values{dateField: {time.Now().Format(time.DateOnly)}, "include_adult": {"false"}}
		h.seerrDiscoverPage(w, r, kind, "/discover/"+seerrKindPath(kind), q)
	}
}

type seerrGenre struct {
	ID        int64    `json:"id"`
	Name      string   `json:"name"`
	Backdrops []string `json:"backdrops"`
}

func (h *Handlers) seerrGenreSliders(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out := []seerrGenre{}
		if len(h.KindsOn(kind)) == 0 {
			webserver.WriteJSON(w, http.StatusOK, out)
			return
		}
		if !h.Cache.Allow(h.UserID(r), time.Now()) {
			webserver.Fail(w, http.StatusTooManyRequests, "too many Explore requests")
			return
		}
		ctx := r.Context()
		catalog, ok := metadata.ExploreGenreCatalogFor(ctx, h.Metadata)
		pager, hasPager := metadata.ExplorePagerFor(ctx, h.Metadata)
		if !ok || !hasPager {
			webserver.Fail(w, http.StatusNotImplemented, "genre discovery is not available here")
			return
		}
		language := r.URL.Query().Get("language")
		if language == "" {
			language = "en-US"
		} else if !seerrLanguage.MatchString(language) {
			webserver.Fail(w, http.StatusBadRequest, "send a language code such as fr or fr-FR")
			return
		}
		genres, err := catalog.ExploreGenres(ctx, kind, language)
		if err != nil {
			Fail(w, err)
			return
		}
		for id, name := range genres {
			if id > 0 && name != "" {
				out = append(out, seerrGenre{ID: id, Name: name, Backdrops: []string{}})
			}
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Name == out[j].Name {
				return out[i].ID < out[j].ID
			}
			return out[i].Name < out[j].Name
		})
		max := h.KidMax(r)
		// Limit concurrent lookups on a cold cache. The TMDB cache then
		// reuses the same lists the genre's own page asks for.
		for start := 0; start < len(out); start += 4 {
			var group sync.WaitGroup
			var pages [4]metadata.ExplorePage
			var failures [4]error
			end := min(start+4, len(out))
			for i := start; i < end; i++ {
				group.Go(func() {
					q := url.Values{"with_genres": {strconv.FormatInt(out[i].ID, 10)}, "include_adult": {"false"}, "sort_by": {"popularity.desc"}, "page": {"1"}}
					pages[i-start], failures[i-start] = pager.ExploreListPage(ctx, kind, "/discover/"+seerrKindPath(kind), q)
				})
			}
			group.Wait()
			for i := start; i < end; i++ {
				if err := failures[i-start]; err != nil {
					Fail(w, err)
					return
				}
				items := pages[i-start].Items
				for _, item := range h.KidItems(ctx, max, items, len(items)) {
					if img, ok := seerrImage(item.Backdrop).(string); ok {
						out[i].Backdrops = append(out[i].Backdrops, img)
					}
				}
			}
		}
		webserver.WriteJSON(w, http.StatusOK, out)
	}
}

func seerrKindPath(kind string) string {
	if kind == "show" {
		return "tv"
	}
	return "movie"
}

func (h *Handlers) seerrDiscoverPage(w http.ResponseWriter, r *http.Request, kind, path string, q url.Values) {
	if !h.seerrAllowCatalogue(w, r) {
		return
	}
	if len(h.KindsOn(kind)) == 0 {
		webserver.WriteJSON(w, http.StatusOK, map[string]any{"page": 1, "totalPages": 0, "totalResults": 0, "results": []any{}})
		return
	}
	if q == nil {
		q = make(url.Values)
	}
	n, language, ok := seerrPageQuery(w, r)
	if !ok {
		return
	}
	q.Set("page", strconv.Itoa(n))
	if language != "" {
		q.Set("language", language)
	}
	provider, ok := metadata.ExplorePagerFor(r.Context(), h.Metadata)
	if !ok {
		webserver.Fail(w, http.StatusNotImplemented, "paged discovery is not available here")
		return
	}
	page, err := provider.ExploreListPage(r.Context(), kind, path, q)
	if err != nil {
		Fail(w, err)
		return
	}
	rows, err := h.seerrRows(r, page.Items)
	if err != nil {
		webserver.Internal(w, "seerr discover page", err)
		return
	}
	webserver.WriteJSON(w, http.StatusOK, map[string]any{"page": n, "totalPages": page.TotalPages, "totalResults": page.TotalResults, "results": rows})
}

func (h *Handlers) seerrAllowCatalogue(w http.ResponseWriter, r *http.Request) bool {
	if !h.Cache.Allow(h.UserID(r), time.Now()) {
		webserver.Fail(w, http.StatusTooManyRequests, "too many Explore requests")
		return false
	}
	return true
}

func seerrPageQuery(w http.ResponseWriter, r *http.Request) (int, string, bool) {
	n := 1
	if value := r.URL.Query().Get("page"); value != "" {
		page, err := strconv.Atoi(value)
		if err != nil || page < 1 || page > 500 {
			webserver.Fail(w, http.StatusBadRequest, "page must be between 1 and 500")
			return 0, "", false
		}
		n = page
	}
	language := r.URL.Query().Get("language")
	if language != "" && !seerrLanguage.MatchString(language) {
		webserver.Fail(w, http.StatusBadRequest, "send a language code such as fr or fr-FR")
		return 0, "", false
	}
	return n, language, true
}
