package metadata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestExploreListAndPersonCredits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/genre/movie/list", "/3/genre/tv/list":
			_, _ = w.Write([]byte(`{"genres":[{"id":18,"name":"Drama"}]}`))
		case "/3/movie/7/recommendations":
			if got := r.URL.Query(); got.Get("language") != "fr-FR" || got.Get("page") != "2" {
				t.Errorf("paged query: %v", got)
			}
			_, _ = w.Write([]byte(`{"page":2,"total_pages":5,"total_results":91,"results":[{"id":99,"title":"B"}]}`))
		case "/3/movie/7/similar":
			_, _ = w.Write([]byte(`{"results":[{"id":1,"title":"A","release_date":"2024-05-01","genre_ids":[18],"popularity":12.5,"vote_average":7.9,"vote_count":800}]}`))
		case "/3/search/multi":
			if q := r.URL.Query(); q.Get("page") != "2" || q.Get("language") != "fr-FR" || q.Get("include_adult") != "false" || q.Get("query") != "Dee" {
				t.Errorf("multi search query: %v", q)
			}
			_, _ = w.Write([]byte(`{"page":2,"total_pages":5,"total_results":91,"results":[
				{"id":55,"media_type":"person","name":"Dee","gender":2,"profile_path":"/dee.jpg","known_for":[{"id":3,"media_type":"tv","name":"High","genre_ids":[18]}]},
				{"id":2,"media_type":"movie","title":"Low","original_title":"Origin","genre_ids":[18]},
				{"id":56,"media_type":"person","name":"Filtered","adult":true}]}`))
		case "/3/person/55":
			_, _ = w.Write([]byte(`{"id":55,"name":"Dee","birthday":"1980-03-01","known_for_department":"Acting","also_known_as":["D"],"gender":2,"imdb_id":"nm0000055","popularity":3.5}`))
		case "/3/search/person":
			if r.URL.Query().Get("query") != "Dee" {
				t.Errorf("person query %v", r.URL.Query())
			}
			_, _ = w.Write([]byte(`{"results":[{"id":55}]}`))
		case "/3/person/55/combined_credits":
			_, _ = w.Write([]byte(`{"cast":[{"id":2,"media_type":"movie","title":"Low","popularity":1,"character":"Hero","credit_id":"cast"},{"id":3,"media_type":"tv","name":"High","popularity":9,"episode_count":4},{"id":9,"media_type":"movie","title":"Thanks","character":"Thanks"}],
				"crew":[{"id":2,"media_type":"movie","title":"Low","popularity":1,"job":"Director","credit_id":"crew"},{"id":11,"media_type":"movie","title":"Adult credit","adult":true}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	p := newTMDB(srv, fakeCred)
	var _ ExploreLister = p
	ctx := context.Background()
	items, err := p.ExploreList(ctx, "movie", "/movie/7/similar", nil)
	if err != nil || len(items) != 1 {
		t.Fatalf("similar: %v %v", items, err)
	}
	it := items[0]
	if it.Popularity != 12.5 || it.VoteAverage != 7.9 || it.VoteCount != 800 || it.Released != "2024-05-01" || it.Genres[0] != "Drama" {
		t.Fatalf("scoring fields not read: %+v", it)
	}
	if _, err := p.ExploreList(ctx, "movie", "/person/1", url.Values{}); err == nil {
		t.Fatal("a path outside the list allowlist was read")
	}
	page, err := p.ExploreListPage(ctx, "movie", "/movie/7/recommendations", url.Values{"page": {"2"}, "language": {"fr-FR"}})
	if err != nil || page.Page != 2 || page.TotalPages != 5 || page.TotalResults != 91 || len(page.Items) != 1 || page.Items[0].TMDBID != "99" {
		t.Fatalf("recommendations page: %+v %v", page, err)
	}
	cr, err := p.PersonCredits(ctx, "Dee")
	if err != nil || len(cr) != 2 || cr[0].Name != "High" || cr[0].Kind != "show" || cr[1].Kind != "movie" {
		t.Fatalf("credits: %+v %v", cr, err)
	}
	search, err := p.SearchMulti(ctx, "Dee", "fr-FR", 2)
	if err != nil || search.Page != 2 || search.TotalResults != 91 || len(search.Results) != 2 || search.Results[0].Person == nil ||
		search.Results[0].Person.Name != "Dee" || len(search.Results[0].KnownFor) != 1 || search.Results[0].KnownFor[0].Kind != "show" ||
		search.Results[1].Title == nil || search.Results[1].OriginalName != "Origin" || len(search.Results[1].GenreIDs) != 1 {
		t.Fatalf("multi search: %+v %v", search, err)
	}
	person, err := p.PersonByLanguage(ctx, "tmdb:55", "fr-FR")
	if err != nil || person.Name != "Dee" || person.Birthday != "1980-03-01" || person.IMDbID != "nm0000055" || person.Popularity != 3.5 ||
		len(person.AlsoKnownAs) != 1 {
		t.Fatalf("person: %+v %v", person, err)
	}
	combined, err := p.PersonCombinedCredits(ctx, "tmdb:55", "fr-FR")
	if err != nil || len(combined.Cast) != 2 || len(combined.Crew) != 1 || combined.Cast[0].Character != "Hero" ||
		combined.Cast[1].EpisodeCount != 4 || combined.Crew[0].Job != "Director" || combined.Cast[0].Title.TMDBID != combined.Crew[0].Title.TMDBID {
		t.Fatalf("combined credits: %+v %v", combined, err)
	}

}
