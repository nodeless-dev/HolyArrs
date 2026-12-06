package discover

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/webserver"
	"github.com/HolyArrs/holyarrs/app/backend/internal/metadata"
)

func (h *Handlers) seerrPersonLookup(w http.ResponseWriter, r *http.Request) (metadata.Person, string, metadata.PersonFilmographer, bool) {
	var zero metadata.Person
	id := r.PathValue("id")
	num, err := strconv.ParseInt(id, 10, 64)
	if err != nil || num <= 0 || num >= 1e12 {
		webserver.Fail(w, http.StatusBadRequest, "send a TMDB person ID")
		return zero, "", nil, false
	}
	if h.KidLimited(w, r) || !h.seerrAllowCatalogue(w, r) {
		return zero, "", nil, false
	}
	language := r.URL.Query().Get("language")
	if language != "" && !seerrLanguage.MatchString(language) {
		webserver.Fail(w, http.StatusBadRequest, "send a language code such as fr or fr-FR")
		return zero, "", nil, false
	}
	p, ok := metadata.PersonFilmographerFor(r.Context(), h.Metadata)
	if !ok {
		webserver.Fail(w, http.StatusNotImplemented, "person lookup is not available here")
		return zero, "", nil, false
	}
	person, err := p.PersonByLanguage(r.Context(), "tmdb:"+strconv.FormatInt(num, 10), language)
	if err != nil || person.Adult {
		if person.Adult {
			err = metadata.ErrNotFound
		}
		PeopleError(w, err)
		return zero, "", nil, false
	}
	return person, language, p, true
}

func (h *Handlers) seerrPerson(w http.ResponseWriter, r *http.Request) {
	p, _, _, ok := h.seerrPersonLookup(w, r)
	if !ok {
		return
	}
	id, _ := strconv.ParseInt(p.ID, 10, 64)
	webserver.WriteJSON(w, http.StatusOK, map[string]any{
		"id": id, "name": p.Name, "birthday": seerrNullable(p.Birthday), "deathday": seerrNullable(p.Deathday),
		"knownForDepartment": p.Department, "alsoKnownAs": append([]string{}, p.AlsoKnownAs...),
		"gender": p.Gender, "biography": p.Biography, "popularity": p.Popularity, "placeOfBirth": seerrNullable(p.Birthplace),
		"profilePath": seerrImage(p.Profile), "adult": false, "imdbId": seerrNullable(p.IMDbID), "homepage": seerrNullable(p.Homepage),
	})
}

func seerrNullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (h *Handlers) seerrPersonCredits(w http.ResponseWriter, r *http.Request) {
	p, language, provider, ok := h.seerrPersonLookup(w, r)
	if !ok {
		return
	}
	group, err := provider.PersonCombinedCredits(r.Context(), "tmdb:"+p.ID, language)
	if err != nil {
		PeopleError(w, err)
		return
	}
	items := make([]metadata.DiscoverItem, 0, len(group.Cast)+len(group.Crew))
	for _, credits := range [][]metadata.PersonTitleCredit{group.Cast, group.Crew} {
		for _, credit := range credits {
			if h.seerrPersonTitleVisible(r, credit.Title) {
				items = append(items, credit.Title)
			}
		}
	}
	rows, err := h.seerrRowsByTitle(r, items)
	if err != nil {
		webserver.Internal(w, "seerr person credits", err)
		return
	}
	shape := func(credits []metadata.PersonTitleCredit, cast bool) []map[string]any {
		out := make([]map[string]any, 0, len(credits))
		for _, credit := range credits {
			title, ok := rows[seerrItemKey(credit.Title)]
			if !ok {
				continue
			}
			row := seerrResult(credit.Title)
			seerrOriginalTitle(row, credit.Title.Kind, credit.OriginalLanguage, credit.OriginalName, credit.GenreIDs)
			row["creditId"], row["popularity"] = credit.CreditID, credit.Title.Popularity
			row["originCountry"], row["episodeCount"] = append([]string{}, credit.OriginCountry...), credit.EpisodeCount
			if info := title["mediaInfo"]; info != nil {
				row["mediaInfo"] = info
			}
			if cast {
				row["character"] = credit.Character
			} else {
				row["department"], row["job"] = credit.Department, credit.Job
			}
			out = append(out, row)
		}
		return out
	}
	id, _ := strconv.ParseInt(p.ID, 10, 64)
	webserver.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "cast": shape(group.Cast, true), "crew": shape(group.Crew, false)})
}

func (h *Handlers) seerrPersonTitleVisible(r *http.Request, item metadata.DiscoverItem) bool {
	if len(h.KindsOn(item.Kind)) == 0 {
		return false
	}
	if max := h.KidMax(r); max != "" {
		rating, ok := h.LibraryRating(r.Context(), item.Kind, item.TMDBID)
		return ok && metadata.RatingAllows(max, item.Kind, rating)
	}
	return true
}

func (h *Handlers) seerrMixedSearch(w http.ResponseWriter, r *http.Request, provider metadata.MultiSearcher, term string) bool {
	if !h.seerrAllowCatalogue(w, r) {
		return true
	}
	page, language, ok := seerrPageQuery(w, r)
	if !ok {
		return true
	}
	found, err := provider.SearchMulti(r.Context(), term, language, page)
	if errors.Is(err, metadata.ErrNotFound) {
		// Metadata mirrors without multi-search can still serve the
		// separate movie and series searches.
		return false
	}
	if err != nil {
		Fail(w, err)
		return true
	}
	items := make([]metadata.DiscoverItem, 0, len(found.Results))
	for _, match := range found.Results {
		if match.Title != nil && len(h.KindsOn(match.Title.Kind)) != 0 {
			items = append(items, *match.Title)
		}
		for _, known := range match.KnownFor {
			if h.seerrPersonTitleVisible(r, known) {
				items = append(items, known)
			}
		}
	}
	rows, err := h.seerrRowsByTitle(r, items)
	if err != nil {
		webserver.Internal(w, "seerr search", err)
		return true
	}
	out := make([]map[string]any, 0, len(found.Results))
	for _, match := range found.Results {
		if match.Person != nil {
			p := match.Person
			id, _ := strconv.ParseInt(p.ID, 10, 64)
			if id <= 0 || p.Adult {
				continue
			}
			knownFor := []map[string]any{}
			for _, known := range match.KnownFor {
				if h.seerrPersonTitleVisible(r, known) {
					if row := rows[seerrItemKey(known)]; row != nil {
						knownFor = append(knownFor, row)
					}
				}
			}
			out = append(out, map[string]any{"id": id, "name": p.Name, "mediaType": "person", "profilePath": seerrImage(p.Profile),
				"knownForDepartment": p.Department, "gender": p.Gender, "popularity": p.Popularity, "adult": false, "knownFor": knownFor})
		} else if match.Title != nil {
			if row := rows[seerrItemKey(*match.Title)]; row != nil {
				shaped := seerrResult(*match.Title)
				if info := row["mediaInfo"]; info != nil {
					shaped["mediaInfo"] = info
				}
				seerrOriginalTitle(shaped, match.Title.Kind, match.OriginalLanguage, match.OriginalName, match.GenreIDs)
				out = append(out, shaped)
			}
		}
	}
	if found.Page > 0 {
		page = found.Page
	}
	webserver.WriteJSON(w, http.StatusOK, map[string]any{"page": page, "totalPages": found.TotalPages, "totalResults": found.TotalResults, "results": out})
	return true
}

func seerrOriginalTitle(row map[string]any, kind, language, original string, genreIDs []int64) {
	row["originalLanguage"], row["genreIds"] = language, append([]int64{}, genreIDs...)
	if kind == "show" {
		row["originalName"] = original
	} else {
		row["originalTitle"] = original
	}
}

func seerrItemKey(item metadata.DiscoverItem) string {
	return seerrKindPath(item.Kind) + ":" + item.TMDBID
}

func (h *Handlers) seerrRowsByTitle(r *http.Request, items []metadata.DiscoverItem) (map[string]map[string]any, error) {
	out := make(map[string]map[string]any, len(items))
	unique := make([]metadata.DiscoverItem, 0, len(items))
	for _, item := range items {
		key := seerrItemKey(item)
		if _, seen := out[key]; !seen {
			unique = append(unique, item)
			out[key] = nil
		}
	}
	rows, err := h.seerrRows(r, unique)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		id, _ := row["id"].(int64)
		kind, _ := row["mediaType"].(string)
		out[kind+":"+strconv.FormatInt(id, 10)] = row
	}
	return out, nil
}
