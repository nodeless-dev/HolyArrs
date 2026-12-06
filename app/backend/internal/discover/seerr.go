package discover

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/webserver"
	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
	"github.com/HolyArrs/holyarrs/app/backend/internal/mediafiles"
	"github.com/HolyArrs/holyarrs/app/backend/internal/metadata"
	"github.com/HolyArrs/holyarrs/app/backend/internal/requests"
)

func (h *Handlers) SeerrRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /search", h.seerrSearch)
	api.HandleFunc("GET /discover/trending", h.seerrDiscover("trending", ""))
	api.HandleFunc("GET /discover/movies", h.seerrDiscover("popular", "movie"))
	api.HandleFunc("GET /discover/tv", h.seerrDiscover("popular", "show"))
	api.HandleFunc("GET /movie/{id}", h.seerrDetails("movie"))
	api.HandleFunc("GET /tv/{id}", h.seerrDetails("show"))
	api.HandleFunc("GET /tv/{id}/season/{number}", h.seerrSeason)
}

func seerrImage(raw string) any {
	u, err := url.Parse(raw)
	if err == nil && u.Hostname() == "image.tmdb.org" {
		if _, tail, ok := strings.Cut(u.Path, "/t/p/"); ok {
			if _, file, ok := strings.Cut(tail, "/"); ok && file != "" && !strings.Contains(file, "/") {
				return "/" + file
			}
		}
	}
	return nil
}

func seerrResult(v metadata.DiscoverItem) map[string]any {
	id, _ := strconv.ParseInt(v.TMDBID, 10, 64)
	out := map[string]any{"id": id, "overview": v.Overview, "posterPath": seerrImage(v.Poster),
		"backdropPath": seerrImage(v.Backdrop), "adult": false, "voteAverage": v.VoteAverage, "voteCount": v.VoteCount, "genreIds": []int{}}
	if v.Kind == "show" {
		out["mediaType"], out["name"], out["firstAirDate"] = "tv", v.Name, v.Released
	} else {
		out["mediaType"], out["title"], out["releaseDate"] = "movie", v.Name, v.Released
	}
	return out
}

func (h *Handlers) seerrMedia(r *http.Request, v ItemView) (map[string]any, error) {
	out := map[string]any{"id": v.TitleID, "status": 1, "status4k": 1, "requests": []any{}, "seasons": []any{}}
	if v.Ask != nil {
		status, requestStatus := 2, 1
		if v.Ask.State == "approved" {
			status, requestStatus = 3, 2
		}
		out["status"] = status
		if out["id"] == int64(0) {
			out["id"] = v.Ask.ID
		}
		if v.Ask.Mine {
			out["requests"] = []any{map[string]any{"id": v.Ask.ID, "status": requestStatus, "requestedBy": map[string]int64{"id": h.UserID(r)}}}
		}
	}
	if len(v.OwnedOn) != 0 {
		out["status"] = 5
	}
	if !v.InLibrary {
		return out, nil
	}
	ctx, db := r.Context(), h.Store.Read()
	if v.Kind == "movie" {
		files, err := library.MovieMainFiles(ctx, db, []int64{v.TitleID})
		if len(files) > 0 {
			out["status"] = 5
		} else if out["status"] != 5 {
			out["status"] = 3
		}
		return out, err
	}
	counts, err := library.SeasonCounts(ctx, db, []int64{v.TitleID}, time.Now())
	if err != nil {
		return nil, err
	}
	seasons := make([]map[string]int, 0, len(counts))
	total, available := 0, 0
	for _, c := range counts {
		status := 1
		if c.WithFile > 0 {
			status = 4
			if c.WithFile == c.Total {
				status = 5
			}
		}
		seasons = append(seasons, map[string]int{"seasonNumber": c.Season, "status": status, "status4k": 1})
		if c.Season != 0 {
			total += c.Total
			available += c.WithFile
		}
	}
	out["seasons"] = seasons
	if out["status"] != 5 {
		switch {
		case total > 0 && available == total:
			out["status"] = 5
		case available > 0:
			out["status"] = 4
		default:
			out["status"] = 3
		}
	}
	return out, nil
}

func (h *Handlers) seerrItems(w http.ResponseWriter, r *http.Request, items []metadata.DiscoverItem) {
	items = h.KidItems(r.Context(), h.KidMax(r), items, len(items))
	views, err := h.JoinItems(r.Context(), items, h.UserID(r), len(items))
	if err != nil {
		webserver.Internal(w, "seerr discover", err)
		return
	}
	out := make([]map[string]any, 0, len(views))
	for _, v := range views {
		if v.TMDBID == "" {
			continue
		}
		row := seerrResult(v.DiscoverItem)
		if v.InLibrary || v.Ask != nil || len(v.OwnedOn) != 0 {
			row["mediaInfo"], err = h.seerrMedia(r, v)
			if err != nil {
				webserver.Internal(w, "seerr discover", err)
				return
			}
		}
		out = append(out, row)
	}
	requests.SeerrPage(w, r, out, 20)
}

func (h *Handlers) seerrSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("query"))
	if q == "" || len(q) > 200 {
		webserver.Fail(w, http.StatusBadRequest, "send a search query of up to 200 characters")
		return
	}
	if h.KidLimited(w, r) {
		return
	}
	ctx := r.Context()
	items := []metadata.DiscoverItem{}
	for _, kind := range h.KindsOn("") {
		if kind == "movie" {
			movies, err := h.Metadata.Search(ctx, q, 0)
			if err != nil {
				Fail(w, err)
				return
			}
			for _, m := range movies {
				v := metadata.DiscoverItem{TMDBID: m.IDs["tmdb"], Kind: kind, Name: m.Name, Overview: m.Overview, Poster: m.Poster, Backdrop: m.Backdrop, Year: m.Year}
				if m.CinemaDate != nil {
					v.Released = m.CinemaDate.Format(time.DateOnly)
				}
				items = append(items, v)
			}
		} else {
			src, err := h.ShowSource("tmdb")
			if err != nil {
				Fail(w, err)
				return
			}
			shows, err := src.SearchShows(ctx, q)
			if err != nil {
				Fail(w, err)
				return
			}
			for _, m := range shows {
				items = append(items, metadata.DiscoverItem{TMDBID: m.IDs["tmdb"], Kind: kind, Name: m.Name, Overview: m.Overview, Poster: m.Poster, Backdrop: m.Backdrop, Year: m.Year})
			}
		}
	}
	h.seerrItems(w, r, items)
}

func (h *Handlers) seerrDiscover(row, kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.Cache.Allow(h.UserID(r), time.Now()) {
			webserver.Fail(w, http.StatusTooManyRequests, "too many Explore requests")
			return
		}
		d, ok := metadata.DiscovererFor(r.Context(), h.Metadata)
		if !ok {
			webserver.Fail(w, http.StatusNotImplemented, "Explore is not available here")
			return
		}
		items := []metadata.DiscoverItem{}
		for _, k := range h.KindsOn(kind) {
			v, err := h.CachedRow(r.Context(), d, row, k, "", "")
			if err != nil {
				Fail(w, err)
				return
			}
			items = append(items, v...)
		}
		h.seerrItems(w, r, items)
	}
}

func (h *Handlers) seerrTitle(w http.ResponseWriter, r *http.Request, kind string) (metadata.Details, bool) {
	id := r.PathValue("id")
	if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 {
		webserver.Fail(w, http.StatusBadRequest, "send a TMDB ID")
		return metadata.Details{}, false
	}
	if len(h.KindsOn(kind)) == 0 {
		webserver.Fail(w, http.StatusConflict, "that part is off")
		return metadata.Details{}, false
	}
	if h.KidLimited(w, r) {
		return metadata.Details{}, false
	}
	d, ok := metadata.DiscovererFor(r.Context(), h.Metadata)
	if !ok {
		webserver.Fail(w, http.StatusNotImplemented, "title details are not available here")
		return metadata.Details{}, false
	}
	ctx := r.Context()
	key := "details|" + kind + "|" + id
	e, cached := h.Cache.Get(key)
	if !cached || e.Details == nil {
		if kept, ok := metadata.LoadKept[metadata.Details](ctx, h.Store, key); ok {
			e, cached = Entry{At: kept.At, Details: &kept.V}, true
			h.Cache.Put(key, e)
		}
	}
	if !cached || e.Details == nil || time.Since(e.At) >= DetailsTTL(e) {
		det, err := d.Details(ctx, kind, id)
		if err != nil {
			if e.Details == nil || !StaleOK(err) {
				Fail(w, err)
				return metadata.Details{}, false
			}
		} else {
			e = Entry{At: time.Now(), Details: &det}
			h.Cache.Put(key, e)
			metadata.KeepOnDisk(ctx, h.Store, key, det)
		}
	}
	if max := h.KidMax(r); max != "" {
		rating, found := h.LibraryRating(ctx, kind, id)
		if !found {
			rating = e.Details.Rating
		}
		if !metadata.RatingAllows(max, kind, rating) {
			webserver.Fail(w, http.StatusForbidden, metadata.AboveLimit)
			return metadata.Details{}, false
		}
	}
	return *e.Details, true
}

func (h *Handlers) seerrDetails(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d, ok := h.seerrTitle(w, r, kind)
		if !ok {
			return
		}
		v, _, err := h.LibraryJoin(r.Context(), d.DiscoverItem, h.UserID(r))
		if err != nil {
			webserver.Internal(w, "seerr title", err)
			return
		}
		out := seerrResult(d.DiscoverItem)
		out["mediaInfo"], err = h.seerrMedia(r, v)
		if err != nil {
			webserver.Internal(w, "seerr title", err)
			return
		}
		out["tagline"], out["status"], out["runtime"], out["voteAverage"], out["voteCount"] = d.Tagline, d.Status, d.RuntimeMinutes, d.Score, d.Votes
		original := d.OriginalTitle
		if original == "" {
			original = d.Name
		}
		out["originalTitle"], out["originalName"], out["originalLanguage"] = original, original, d.OriginalLanguage
		out["budget"], out["revenue"] = d.Budget, d.Revenue
		// Streamyfin calls .some() and .find() on these properties even
		// for movies and for titles whose metadata contains neither.
		keywords := make([]map[string]any, 0, len(d.Keywords))
		for _, name := range d.Keywords {
			keyword := map[string]any{"name": name}
			if id := d.KeywordIDs[name]; id > 0 {
				keyword["id"] = id
			}
			keywords = append(keywords, keyword)
		}
		languages := []map[string]string{}
		if d.OriginalLanguage != "" {
			languages = append(languages, map[string]string{"iso_639_1": d.OriginalLanguage, "name": mediafiles.LanguageName(d.OriginalLanguage)})
		}
		out["keywords"], out["spokenLanguages"] = keywords, languages
		if d.Dates != nil {
			out["firstAirDate"], out["lastAirDate"], out["releaseDate"] = d.Dates.FirstAir, d.Dates.LastAir, d.Dates.Theaters
		}
		seasons := make([]map[string]any, 0, len(d.Seasons))
		for _, s := range d.Seasons {
			seasons = append(seasons, map[string]any{"id": s.Number, "seasonNumber": s.Number, "episodeCount": s.EpisodeCount})
		}
		out["seasons"], out["numberOfSeasons"] = seasons, len(seasons)
		cast, crew, genres := []map[string]any{}, []map[string]any{}, []map[string]string{}
		for _, p := range d.People {
			id, _ := strconv.ParseInt(p.ID, 10, 64)
			person := map[string]any{"id": id, "name": p.Name, "character": p.Character, "profilePath": seerrImage(p.Profile), "job": p.Role}
			if p.Role == "actor" {
				cast = append(cast, person)
			} else {
				crew = append(crew, person)
			}
		}
		for _, g := range d.Genres {
			genres = append(genres, map[string]string{"name": g})
		}
		out["credits"], out["genres"] = map[string]any{"cast": cast, "crew": crew}, genres
		similar := []map[string]any{}
		for _, v := range h.KidItems(r.Context(), h.KidMax(r), d.Similar, len(d.Similar)) {
			similar = append(similar, seerrResult(v))
		}
		out["relatedVideos"], out["similar"], out["recommendations"] = []any{}, map[string]any{"results": similar}, map[string]any{"results": similar}
		webserver.WriteJSON(w, http.StatusOK, out)
	}
}

func (h *Handlers) seerrSeason(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("number"))
	if err != nil || n < 0 || n > 999 {
		webserver.Fail(w, http.StatusBadRequest, "send a season number")
		return
	}
	if _, ok := h.seerrTitle(w, r, "show"); !ok {
		return
	}
	l, ok := metadata.SeasonListerFor(r.Context(), h.Metadata)
	if !ok {
		webserver.Fail(w, http.StatusNotImplemented, "seasons are not available here")
		return
	}
	eps, err := l.SeasonEpisodes(r.Context(), r.PathValue("id"), n)
	if err != nil {
		Fail(w, err)
		return
	}
	out := make([]map[string]any, 0, len(eps))
	for _, ep := range eps {
		out = append(out, map[string]any{"id": ep.Number, "episodeNumber": ep.Number, "seasonNumber": n, "name": ep.Name,
			"overview": ep.Overview, "airDate": ep.AirDay, "runtime": ep.Runtime, "stillPath": seerrImage(ep.Still)})
	}
	webserver.WriteJSON(w, http.StatusOK, map[string]any{"id": n, "seasonNumber": n, "episodes": out})
}
