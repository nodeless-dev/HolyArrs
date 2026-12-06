package metadata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// MultiSearchResult keeps the provider order and distinguishes the two
// title kinds from people.
type MultiSearchResult struct {
	Title            *DiscoverItem
	Person           *Person
	KnownFor         []DiscoverItem
	GenreIDs         []int64
	OriginalLanguage string
	OriginalName     string
}

type MultiSearchPage struct {
	Results                        []MultiSearchResult
	Page, TotalPages, TotalResults int
}

type MultiSearcher interface {
	SearchMulti(ctx context.Context, term, language string, page int) (MultiSearchPage, error)
}

func MultiSearcherFor(ctx context.Context, provider Provider) (MultiSearcher, bool) {
	p, ok := selectedProvider(ctx, provider).(MultiSearcher)
	return p, ok
}

type PersonFilmographer interface {
	PersonByLanguage(ctx context.Context, id, language string) (Person, error)
	PersonCombinedCredits(ctx context.Context, id, language string) (CombinedPersonCredits, error)
}

func PersonFilmographerFor(ctx context.Context, provider Provider) (PersonFilmographer, bool) {
	p, ok := selectedProvider(ctx, provider).(PersonFilmographer)
	return p, ok
}

func selectedProvider(ctx context.Context, provider Provider) Provider {
	if sw, ok := provider.(*Switch); ok {
		return sw.pick(ctx)
	}
	return provider
}

type tmdbMultiTitle struct {
	tmdbListItem
	OriginalLanguage string `json:"original_language"`
	OriginalTitle    string `json:"original_title"`
	OriginalName     string `json:"original_name"`
}

func (t *TMDB) mixedTitle(raw tmdbListItem, genres map[string]map[int64]string) (DiscoverItem, bool) {
	kind := raw.MediaType
	if kind == "tv" {
		kind = "show"
	}
	if kind != "movie" && kind != "show" {
		return DiscoverItem{}, false
	}
	items := t.items(kind, []tmdbListItem{raw}, genres[kind], 1)
	if len(items) == 0 {
		return DiscoverItem{}, false
	}
	return items[0], true
}

func (t *TMDB) mixedGenres(ctx context.Context) (map[string]map[int64]string, error) {
	out := make(map[string]map[int64]string, 2)
	for _, kind := range []string{"movie", "show"} {
		names, err := t.genreNames(ctx, kind)
		if err != nil {
			return nil, err
		}
		out[kind] = names
	}
	return out, nil
}

func (t *TMDB) SearchMulti(ctx context.Context, term, language string, page int) (MultiSearchPage, error) {
	term = strings.TrimSpace(term)
	if term == "" || page < 1 || page > 500 {
		return MultiSearchPage{}, ErrNotFound
	}
	q := url.Values{"query": {term}, "page": {strconv.Itoa(page)}, "include_adult": {"false"}}
	if language != "" {
		q.Set("language", language)
	}
	body, err := t.get(ctx, "/search/multi", q)
	if err != nil {
		return MultiSearchPage{}, err
	}
	var raw struct {
		Results      []json.RawMessage `json:"results"`
		Page         int               `json:"page"`
		TotalPages   int               `json:"total_pages"`
		TotalResults int               `json:"total_results"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return MultiSearchPage{}, fmt.Errorf("TMDB: odd multi-search answer: %w", err)
	}
	genres, err := t.mixedGenres(ctx)
	if err != nil {
		return MultiSearchPage{}, err
	}
	out := MultiSearchPage{Page: raw.Page, TotalPages: raw.TotalPages, TotalResults: raw.TotalResults, Results: []MultiSearchResult{}}
	for _, entry := range raw.Results {
		var media tmdbMultiTitle
		if err := json.Unmarshal(entry, &media); err != nil {
			return MultiSearchPage{}, fmt.Errorf("TMDB: odd multi-search result: %w", err)
		}
		if media.Adult {
			continue
		}
		if media.MediaType == "person" {
			var p struct {
				tmdbPerson
				Known []tmdbListItem `json:"known_for"`
			}
			if err := json.Unmarshal(entry, &p); err != nil {
				return MultiSearchPage{}, fmt.Errorf("TMDB: odd search person: %w", err)
			}
			if p.ID <= 0 || p.Name == "" {
				continue
			}
			person := p.person(t.images())
			result := MultiSearchResult{Person: &person, KnownFor: []DiscoverItem{}}
			for _, known := range p.Known {
				if item, ok := t.mixedTitle(known, genres); ok {
					result.KnownFor = append(result.KnownFor, item)
				}
			}
			out.Results = append(out.Results, result)
			continue
		}
		if item, ok := t.mixedTitle(media.tmdbListItem, genres); ok {
			name := media.OriginalTitle
			if item.Kind == "show" {
				name = media.OriginalName
			}
			out.Results = append(out.Results, MultiSearchResult{Title: &item, GenreIDs: media.GenreIDs,
				OriginalLanguage: media.OriginalLanguage, OriginalName: name})
		}
	}
	return out, nil
}

// CombinedPersonCredits preserves different roles on the same title.
type CombinedPersonCredits struct {
	Cast, Crew []PersonTitleCredit
}

type PersonTitleCredit struct {
	Title                                DiscoverItem
	GenreIDs                             []int64
	CreditID, Character, Job, Department string
	OriginalLanguage, OriginalName       string
	OriginCountry                        []string
	EpisodeCount                         int
}

func (t *TMDB) PersonCombinedCredits(ctx context.Context, id, language string) (CombinedPersonCredits, error) {
	n, err := tmdbNumericID(id)
	if err != nil {
		return CombinedPersonCredits{}, err
	}
	var q url.Values
	if language != "" {
		q = url.Values{"language": {language}}
	}
	b, err := t.get(ctx, "/person/"+strconv.FormatInt(n, 10)+"/combined_credits", q)
	if err != nil {
		return CombinedPersonCredits{}, err
	}
	type wireCredit struct {
		tmdbMultiTitle
		CreditID      string   `json:"credit_id"`
		Character     string   `json:"character"`
		Job           string   `json:"job"`
		Department    string   `json:"department"`
		OriginCountry []string `json:"origin_country"`
		EpisodeCount  int      `json:"episode_count"`
	}
	var raw struct {
		Cast []wireCredit `json:"cast"`
		Crew []wireCredit `json:"crew"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return CombinedPersonCredits{}, fmt.Errorf("TMDB: odd combined credits: %w", err)
	}
	genres, err := t.mixedGenres(ctx)
	if err != nil {
		return CombinedPersonCredits{}, err
	}
	mapCredits := func(credits []wireCredit) []PersonTitleCredit {
		out := make([]PersonTitleCredit, 0, len(credits))
		for _, c := range credits {
			if c.Character == "Thanks" || c.Job == "Thanks" {
				continue
			}
			item, ok := t.mixedTitle(c.tmdbListItem, genres)
			if !ok {
				continue
			}
			name := c.OriginalTitle
			if item.Kind == "show" {
				name = c.OriginalName
			}
			out = append(out, PersonTitleCredit{Title: item, GenreIDs: c.GenreIDs, CreditID: c.CreditID,
				Character: c.Character, Job: c.Job, Department: c.Department, OriginalLanguage: c.OriginalLanguage,
				OriginalName: name, OriginCountry: c.OriginCountry, EpisodeCount: c.EpisodeCount})
		}
		return out
	}
	return CombinedPersonCredits{Cast: mapCredits(raw.Cast), Crew: mapCredits(raw.Crew)}, nil
}
