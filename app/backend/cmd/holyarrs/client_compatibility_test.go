package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HolyArrs/holyarrs/app/backend/internal/accounts"
	"github.com/HolyArrs/holyarrs/app/backend/internal/arrapi"
	"github.com/HolyArrs/holyarrs/app/backend/internal/core/database"
	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
	"github.com/HolyArrs/holyarrs/app/backend/internal/metadata"
)

func TestRuddarrInstanceContract(t *testing.T) {
	f := newOldAppFix(t, "/holyarrs")
	f.turnOn()
	for side, key := range map[string]string{"sonarr": f.sonarrKey, "radarr": f.radarrKey} {
		for _, route := range []string{"system/status", "rootfolder", "qualityprofile", "tag"} {
			path := "/" + side + "/api/v3/" + route
			code, _, body := f.call(http.DefaultClient, "", "GET", path, "", "X-Api-Key", key)
			if code != http.StatusOK {
				t.Fatalf("%s: %d %s", path, code, body)
			}
			if route != "qualityprofile" {
				continue
			}
			var profiles []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			}
			if err := json.Unmarshal([]byte(body), &profiles); err != nil || len(profiles) == 0 {
				t.Fatalf("%s: profiles %v, decode %v", path, profiles, err)
			}
			for _, p := range profiles {
				if p.ID <= 0 || p.Name == "" {
					t.Fatalf("%s: invalid profile %+v", path, p)
				}
			}
		}
	}
}

func TestLidarrAuthenticatedRoutes(t *testing.T) {
	f := newOldAppFix(t, "/holyarrs")
	const base = "/lidarr/api/v1"
	call := func(key, method, path, body string, want int) {
		t.Helper()
		status, headers, response := f.call(http.DefaultClient, "", method, path, body, "X-Api-Key", key)
		if status != want {
			t.Fatalf("%s %s: %d want %d: %s", method, path, status, want, response)
		}
		if status == http.StatusOK && headers.Get("X-Application-Version") != arrapi.LidarrVersion {
			t.Fatalf("Lidarr version header: %q", headers.Get("X-Application-Version"))
		}
	}
	call("not-a-key", "GET", base+"/artist", "", 404)
	f.turnOn()
	status, body := f.session("POST", "/api/v1/settings/old-app-api/keys/lidarr", "")
	if status != http.StatusCreated {
		t.Fatalf("create Lidarr key: %d %s", status, body)
	}
	key := aiField(body, "key")
	if key == "" {
		t.Fatal("empty Lidarr key")
	}
	call(f.radarrKey, "GET", base+"/artist", "", 401)
	call(f.radarrKey, "PUT", base+"/artist/999999", `{"monitored":true}`, 401)
	call(f.radarrKey, "GET", base+"/queue", "", 401)
	call(f.radarrKey, "DELETE", base+"/queue/999999", "", 401)
	call(key, "GET", "/radarr/api/v3/movie", "", 401)
	for _, path := range []string{"/artist", "/album", "/qualityprofile", "/system/task", "/queue", "/queue/details", "/queue/status", "/history"} {
		call(key, "GET", base+path, "", 200)
	}
	call(key, "PUT", base+"/album/monitor", `{"albumIds":[999999],"monitored":false}`, 404)
	call(key, "PUT", base+"/artist/999999", `{"monitored":true}`, 404)
	call(key, "POST", base+"/tag", `{"label":"music automation"}`, 201)
	call(key, "DELETE", base+"/artist/999999", "", 404)
	call(key, "DELETE", base+"/queue/999999", "", 404)
}

type seerrTestMetadata struct{ *metadata.Static }

func (s seerrTestMetadata) Discover(_ context.Context, _, kind, _, _ string) ([]metadata.DiscoverItem, error) {
	if kind == "movie" {
		return []metadata.DiscoverItem{{TMDBID: "693134", Kind: "movie", Name: "Dune: Part Two", Poster: metadata.ImageBase + "/w342/dune.jpg"}}, nil
	}
	return nil, nil
}

func (s seerrTestMetadata) SearchMulti(_ context.Context, term, language string, page int) (metadata.MultiSearchPage, error) {
	if term == "Dune" && language == "" && page == 1 {
		return metadata.MultiSearchPage{}, metadata.ErrNotFound
	}
	if term != "Performer" || language != "fr-FR" || page != 2 {
		return metadata.MultiSearchPage{}, fmt.Errorf("unexpected multi-search %q %q %d", term, language, page)
	}
	p := metadata.Person{ID: "55", Name: "Performer", Profile: metadata.ImageBase + "/w185/dee.jpg"}
	movie := metadata.DiscoverItem{TMDBID: "693134", Kind: "movie", Name: "Dune: Part Two"}
	tv := metadata.DiscoverItem{TMDBID: "100", Kind: "show", Name: "Test show"}
	return metadata.MultiSearchPage{Page: 2, TotalPages: 5, TotalResults: 91, Results: []metadata.MultiSearchResult{
		{Person: &p, KnownFor: []metadata.DiscoverItem{tv}},
		{Title: &movie, GenreIDs: []int64{12}},
		{Title: &tv},
	}}, nil
}

func (s seerrTestMetadata) PersonByLanguage(_ context.Context, id, language string) (metadata.Person, error) {
	if id != "tmdb:55" || language != "fr-FR" {
		return metadata.Person{}, metadata.ErrNotFound
	}
	return metadata.Person{ID: "55", Name: "Performer", Birthday: "1970-01-01", Profile: metadata.ImageBase + "/w185/dee.jpg"}, nil
}

func (s seerrTestMetadata) PersonCombinedCredits(_ context.Context, id, language string) (metadata.CombinedPersonCredits, error) {
	if id != "tmdb:55" || language != "fr-FR" {
		return metadata.CombinedPersonCredits{}, metadata.ErrNotFound
	}
	movie := metadata.DiscoverItem{TMDBID: "693134", Kind: "movie", Name: "Dune: Part Two"}
	return metadata.CombinedPersonCredits{
		Cast: []metadata.PersonTitleCredit{{Title: movie, Character: "Hero"}},
		Crew: []metadata.PersonTitleCredit{{Title: movie, Department: "Directing", Job: "Director"}},
	}, nil
}

func (s seerrTestMetadata) ExploreGenres(_ context.Context, _, _ string) (map[int64]string, error) {
	return map[int64]string{18: "Drama"}, nil
}

func (s seerrTestMetadata) ExploreListPage(_ context.Context, kind, path string, q url.Values) (metadata.ExplorePage, error) {
	if q.Get("with_genres") == "18" && q.Get("page") == "1" {
		return metadata.ExplorePage{Page: 1, TotalPages: 1, TotalResults: 1,
			Items: []metadata.DiscoverItem{{TMDBID: "444", Kind: kind, Name: "Drama", Backdrop: metadata.ImageBase + "/w1280/drama.jpg"}}}, nil
	}
	if q.Get("primary_release_date.gte") != "" || q.Get("first_air_date.gte") != "" {
		return metadata.ExplorePage{Page: 1, TotalPages: 1, TotalResults: 1,
			Items: []metadata.DiscoverItem{{TMDBID: "445", Kind: kind, Name: "Upcoming"}}}, nil
	}
	want := map[string]string{
		"/movie/693134/similar":         "related",
		"/movie/693134/recommendations": "recommended",
	}
	name := want[path]
	switch {
	case path == "/discover/movie" && q.Get("with_companies") == "2":
		name = "studio"
	case path == "/discover/tv" && q.Get("with_networks") == "213":
		name = "network"
	}
	if name == "" || q.Get("page") != "2" || q.Get("language") != "fr-FR" {
		return metadata.ExplorePage{}, fmt.Errorf("unexpected list %s %s %v", kind, path, q)
	}
	return metadata.ExplorePage{Page: 2, TotalPages: 5, TotalResults: 89,
		Items: []metadata.DiscoverItem{{TMDBID: "444", Kind: kind, Name: name}}}, nil
}

func (s seerrTestMetadata) Details(_ context.Context, kind, id string) (metadata.Details, error) {
	if kind == "movie" && id == "693134" {
		return metadata.Details{
			DiscoverItem: metadata.DiscoverItem{TMDBID: id, Kind: kind, Name: "Dune: Part Two",
				Poster: metadata.ImageBase + "/w500/dune.jpg", Backdrop: metadata.ImageBase + "/w1280/dune-wide.jpg"},
			Keywords: []string{"desert"}, KeywordIDs: map[string]int64{"desert": 18035},
			OriginalLanguage: "en", LanguageDetails: []metadata.DetailLanguage{{Code: "en", Name: "English", English: "English"}, {Code: "fr", Name: "Français", English: "French"}},
			Videos: []metadata.DetailVideo{{Key: "abcDEF12345", Name: "Trailer", Type: "Trailer"}, {Key: "bad&url", Type: "Trailer"}},
		}, nil
	}
	if kind == "show" && id == "100" {
		return metadata.Details{DiscoverItem: metadata.DiscoverItem{TMDBID: id, Kind: kind, Name: "Test show"},
			Seasons: []metadata.DetailSeason{{Number: 1, EpisodeCount: 2}}}, nil
	}
	return metadata.Details{}, metadata.ErrNotFound
}

func (s seerrTestMetadata) SeasonEpisodes(_ context.Context, _ string, _ int) ([]metadata.DetailEpisode, error) {
	return []metadata.DetailEpisode{{Number: 1, Name: "Pilot"}}, nil
}

func TestStreamyfinSeerrFlow(t *testing.T) {
	f := newOldAppFixWithMetadata(t, seerrTestMetadata{metadata.Lab()}, "/holyarrs")
	const api = "/seer/api/v1"
	var quickAuthorized atomic.Bool
	jellyfin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Users/AuthenticateByName":
			var in struct{ Username, Pw string }
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Username != "viewer" || in.Pw != "jellyfin password" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"User":{"Id":"c5e76e37abb540e091bd6bdfdf642aa1","Name":"viewer"},"AccessToken":"fake"}`)
		case "/QuickConnect/Initiate":
			if r.Method != http.MethodPost {
				t.Errorf("Quick Connect initiate method: %s", r.Method)
			}
			_, _ = fmt.Fprint(w, `{"Code":"123456","Secret":"example-secret"}`)
		case "/QuickConnect/Connect":
			if r.Method != http.MethodGet || r.URL.Query().Get("secret") != "example-secret" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = fmt.Fprintf(w, `{"Authenticated":%t,"Secret":"example-secret"}`, quickAuthorized.Load())
		case "/Users/AuthenticateWithQuickConnect":
			var in struct{ Secret string }
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Secret != "example-secret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = fmt.Fprint(w, `{"User":{"Id":"c5e76e37abb540e091bd6bdfdf642aa1","Name":"viewer"},"AccessToken":"fake"}`)
		case "/Sessions/Logout":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(jellyfin.Close)
	settings := fmt.Sprintf(`{"jellyfin":{"on":true,"url":%q,"join":"list","allow":"viewer"}}`, jellyfin.URL)
	if code, body := f.session("PUT", "/api/v1/auth/settings", settings); code != http.StatusOK {
		t.Fatalf("Jellyfin settings: %d %s", code, body)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	check := func(method, path, body string, want int, headers ...string) (http.Header, string) {
		t.Helper()
		code, h, out := f.call(client, "", method, api+path, body, headers...)
		if code != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, code, want, out)
		}
		return h, out
	}

	check("GET", "/status", "", 200)
	_, settingsJSON := check("GET", "/settings/public", "", 200)
	if !strings.Contains(settingsJSON, `"cacheImages":true`) {
		t.Fatalf("Seerr image cache not advertised: %s", settingsJSON)
	}
	for _, size := range []string{"w342", "w780", "w1280"} {
		image := library.ArtworkName(metadata.ImageBase + "/" + size + "/dune.jpg")
		if err := os.WriteFile(filepath.Join(f.art.Dir, image), []byte("poster"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, size := range []string{"w300_and_h450_face", "w1000_and_h450_multi_faces", "w780_filter(duotone,9D174D,F9A8D4)"} {
		code, headers, body := f.call(http.DefaultClient, "", "GET", "/seer/imageproxy/tmdb/t/p/"+size+"/dune.jpg", "")
		if code != 200 || headers.Get("Content-Type") != "image/jpeg" || body != "poster" {
			t.Fatalf("anonymous image %s: %d %q %q", size, code, headers.Get("Content-Type"), body)
		}
	}
	if code, _, _ := f.call(http.DefaultClient, "", "GET", "/seer/imageproxy/tmdb/t/p/w342/dune.exe", ""); code != 404 {
		t.Fatalf("unsupported artwork type: %d", code)
	}
	check("GET", "/request", "", 401)
	check("POST", "/auth/jellyfin", `{"username":"viewer","password":"wrong"}`, 401)
	h, body := check("POST", "/auth/jellyfin", `{"username":"viewer","password":"jellyfin password"}`, 200)
	var user struct {
		ID          int64
		Permissions int
	}
	if err := json.Unmarshal([]byte(body), &user); err != nil || user.ID <= 0 || user.Permissions != 32 {
		t.Fatalf("member shape: %s (%v)", body, err)
	}
	csrf := ""
	for _, c := range (&http.Response{Header: h}).Cookies() {
		if c.Name == "XSRF-TOKEN" && c.Path == "/holyarrs/" {
			csrf = c.Value
		}
	}
	if csrf == "" {
		t.Fatal("missing Seerr CSRF cookie under the URL base")
	}
	check("GET", "/auth/me", "", 200)
	for _, tc := range []struct{ path, match string }{
		{"/settings/discover", `"type":4`},
		{"/discover/trending", `"title":"Dune: Part Two"`},
		{"/search?query=Dune", `"mediaType":"movie"`},
		{"/tv/100", `"seasonNumber":1`},
		{"/tv/100/season/1", `"name":"Pilot"`},
	} {
		if _, result := check("GET", tc.path, "", 200); !strings.Contains(result, tc.match) {
			t.Fatalf("%s: need %s in %s", tc.path, tc.match, result)
		}
	}
	_, movie := check("GET", "/movie/693134", "", 200)
	var details struct {
		PosterPath      string
		Keywords        []struct{ ID int64 }
		SpokenLanguages []struct {
			ISO string `json:"iso_639_1"`
		}
	}
	if err := json.Unmarshal([]byte(movie), &details); err != nil ||
		details.PosterPath != "/dune.jpg" ||
		len(details.Keywords) != 1 || details.Keywords[0].ID != 18035 ||
		len(details.SpokenLanguages) != 2 || details.SpokenLanguages[0].ISO != "en" || details.SpokenLanguages[1].ISO != "fr" ||
		!strings.Contains(movie, "https://www.youtube.com/watch?v=abcDEF12345") || strings.Contains(movie, "bad&url") {
		t.Fatalf("Streamyfin movie details: %s (%v)", movie, err)
	}
	_, series := check("GET", "/tv/100", "", 200)
	if !strings.Contains(series, `"keywords":[]`) || !strings.Contains(series, `"spokenLanguages":[]`) {
		t.Fatalf("Streamyfin needs arrays even with no metadata: %s", series)
	}
	for path, label := range map[string]string{
		"/movie/693134/similar": "related", "/movie/693134/recommendations": "recommended",
		"/discover/movies/studio/2": "studio", "/discover/tv/network/213": "network",
	} {
		_, body := check("GET", path+"?page=2&language=fr-FR", "", 200)
		if !strings.Contains(body, `"totalResults":89`) || !strings.Contains(body, `"page":2`) ||
			!strings.Contains(body, `"`+label+`"`) {
			t.Fatalf("Seerr related results %s: %s", path, body)
		}
	}
	for _, kind := range []string{"movie", "tv"} {
		_, genres := check("GET", "/discover/genreslider/"+kind, "", 200)
		if !strings.Contains(genres, `"id":18`) || !strings.Contains(genres, `"backdrops":["/drama.jpg"]`) {
			t.Fatalf("Seerr genre sliders: %s", genres)
		}
	}
	for _, path := range []string{"/discover/movies/upcoming", "/discover/tv/upcoming"} {
		_, body := check("GET", path, "", 200)
		if !strings.Contains(body, `"Upcoming"`) {
			t.Fatalf("Seerr upcoming %s: %s", path, body)
		}
	}
	_, slides := check("GET", "/settings/discover", "", 200)
	for _, kind := range []int{6, 7, 10, 11} {
		if !strings.Contains(slides, fmt.Sprintf(`"type":%d`, kind)) {
			t.Fatalf("Seerr discover row %d missing: %s", kind, slides)
		}
	}

	check("GET", "/movie/693134/similar?page=501", "", 400)
	check("GET", "/discover/movies/studio/abc", "", 400)

	_, search := check("GET", "/search?query=Performer&language=fr-FR&page=2", "", 200)
	var searchResult struct {
		Page, TotalResults int
		Results            []struct {
			ID        int64
			MediaType string
			KnownFor  []struct{ ID int64 }
		}
	}
	if err := json.Unmarshal([]byte(search), &searchResult); err != nil || searchResult.Page != 2 ||
		searchResult.TotalResults != 91 || len(searchResult.Results) != 3 || searchResult.Results[0].MediaType != "person" ||
		len(searchResult.Results[0].KnownFor) != 1 || searchResult.Results[0].KnownFor[0].ID != 100 ||
		searchResult.Results[1].MediaType != "movie" || searchResult.Results[2].MediaType != "tv" {
		t.Fatalf("Seerr mixed search: %s (%v)", search, err)
	}
	_, person := check("GET", "/person/55?language=fr-FR", "", 200)
	if !strings.Contains(person, `"birthday":"1970-01-01"`) || !strings.Contains(person, `"profilePath":"/dee.jpg"`) {
		t.Fatalf("Seerr person: %s", person)
	}
	_, credits := check("GET", "/person/55/combined_credits?language=fr-FR", "", 200)
	var filmography struct {
		ID   int64
		Cast []struct {
			ID        int64
			Character string
		}
		Crew []struct {
			ID  int64
			Job string
		}
	}
	if err := json.Unmarshal([]byte(credits), &filmography); err != nil || filmography.ID != 55 || len(filmography.Cast) != 1 ||
		len(filmography.Crew) != 1 || filmography.Cast[0].ID != filmography.Crew[0].ID || filmography.Cast[0].Character != "Hero" ||
		filmography.Crew[0].Job != "Director" {
		t.Fatalf("Seerr filmography: %s (%v)", credits, err)
	}

	check("GET", fmt.Sprintf("/user/%d/quota", user.ID), "", 200)

	const request = `{"mediaType":"movie","mediaId":693134,"is4k":false}`
	check("POST", "/request", request, 403)
	check("POST", "/request", request, 403, "XSRF-TOKEN", "wrong")
	check("POST", "/request", request, 403, "XSRF-TOKEN", csrf, "Origin", "https://example.test")
	_, body = check("POST", "/request", request, 200, "XSRF-TOKEN", csrf)
	var result struct{ ID, Status int64 }
	if err := json.Unmarshal([]byte(body), &result); err != nil || result.ID <= 0 || result.Status != 1 {
		t.Fatalf("request shape: %s (%v)", body, err)
	}
	check("POST", fmt.Sprintf("/request/%d/approve", result.ID), "", 403, "XSRF-TOKEN", csrf)
	_, body = check("GET", "/request?filter=pending", "", 200)
	if !strings.Contains(body, `"tmdbId":693134`) {
		t.Fatalf("request missing from list: %s", body)
	}
	_, counts := check("GET", "/request/count", "", 200)
	if !strings.Contains(counts, `"pending":1`) || !strings.Contains(counts, `"movie":1`) {
		t.Fatalf("request count: %s", counts)
	}
	_, mine := check("GET", fmt.Sprintf("/user/%d/requests", user.ID), "", 200)
	if !strings.Contains(mine, `"tmdbId":693134`) {
		t.Fatalf("user requests: %s", mine)
	}
	check("GET", fmt.Sprintf("/user/%d/requests", user.ID+1000), "", 403)
	if code, out := f.session("GET", api+fmt.Sprintf("/user/%d/requests", user.ID), ""); code != 200 || !strings.Contains(out, `"tmdbId":693134`) {
		t.Fatalf("staff can view user requests: %d %s", code, out)
	}

	if code, out := f.session("POST", api+fmt.Sprintf("/request/%d/approve", result.ID), ""); code != 200 || !strings.Contains(out, `"status":2`) {
		t.Fatalf("staff approval: %d %s", code, out)
	}
	approvedPath := fmt.Sprintf("/request/%d", result.ID)
	check("DELETE", approvedPath, "", 401, "XSRF-TOKEN", csrf)
	if code, out := f.session("POST", api+approvedPath+"/retry", ""); code != 409 {
		t.Fatalf("healthy request must not retry: %d %s", code, out)
	}
	var movieID int64
	if err := f.s.Read().QueryRow("SELECT title_id FROM asks WHERE id = ?", result.ID).Scan(&movieID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE asks SET title_id = NULL, decided_at = ? WHERE id = ?", database.FormatTime(time.Now().Add(-time.Hour)), result.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, failed := check("GET", "/request?filter=failed", "", 200)
	if !strings.Contains(failed, `"status":4`) || !strings.Contains(failed, `"totalResults":1`) {
		t.Fatalf("failed request list: %s", failed)
	}
	_, counts = check("GET", "/request/count", "", 200)
	if !strings.Contains(counts, `"failed":1`) || !strings.Contains(counts, `"processing":0`) {
		t.Fatalf("failed request count: %s", counts)
	}
	check("POST", approvedPath+"/retry", "", 403, "XSRF-TOKEN", csrf)
	if code, out := f.session("POST", api+approvedPath+"/retry", ""); code != 200 || !strings.Contains(out, `"status":2`) {
		t.Fatalf("staff retry: %d %s", code, out)
	}
	var recoveredID int64
	if err := f.s.Read().QueryRow("SELECT title_id FROM asks WHERE id = ?", result.ID).Scan(&recoveredID); err != nil || recoveredID != movieID {
		t.Fatalf("retry must re-associate the existing film: %d want %d (%v)", recoveredID, movieID, err)
	}
	_, failed = check("GET", "/request?filter=failed", "", 200)
	if !strings.Contains(failed, `"totalResults":0`) {
		t.Fatalf("recovered request still failed: %s", failed)
	}
	_, body = check("POST", "/request", `{"mediaType":"tv","mediaId":100,"seasons":[1]}`, 200, "XSRF-TOKEN", csrf)
	if !strings.Contains(body, `"seasonNumber":1`) || !strings.Contains(body, `"type":"tv"`) {
		t.Fatalf("series request: %s", body)
	}
	var pending struct{ ID int64 }
	if err := json.Unmarshal([]byte(body), &pending); err != nil || pending.ID <= 0 {
		t.Fatalf("pending series request: %s (%v)", body, err)
	}
	pendingPath := fmt.Sprintf("/request/%d", pending.ID)
	_, filtered := check("GET", fmt.Sprintf("/request?requestedBy=%d&mediaType=tv&filter=unavailable", user.ID), "", 200)
	if !strings.Contains(filtered, `"tmdbId":100`) || strings.Contains(filtered, `"tmdbId":693134`) {
		t.Fatalf("Seerr request filtering: %s", filtered)
	}
	check("GET", fmt.Sprintf("/request?requestedBy=%d", user.ID+1000), "", 403)
	for direction, first := range map[string]int64{"asc": result.ID, "desc": pending.ID} {
		_, sorted := check("GET", "/request?sort=added&sortDirection="+direction+"&take=1", "", 200)
		var page struct {
			TotalResults int
			Results      []struct{ ID int64 }
		}
		if err := json.Unmarshal([]byte(sorted), &page); err != nil || page.TotalResults != 2 || len(page.Results) != 1 || page.Results[0].ID != first {
			t.Fatalf("Seerr request ordering (%s): %s (%v)", direction, sorted, err)
		}
	}
	check("DELETE", pendingPath, "", 403)
	check("DELETE", pendingPath, "", 204, "XSRF-TOKEN", csrf)
	check("GET", pendingPath, "", 404)
	_, quick := check("POST", "/auth/jellyfin/quickconnect/initiate", "", 200)
	if !strings.Contains(quick, `"secret":"example-secret"`) {
		t.Fatalf("Quick Connect challenge: %s", quick)
	}
	const quickCheck = api + "/auth/jellyfin/quickconnect/check"
	if code, _, _ := f.call(http.DefaultClient, "", "GET", quickCheck, ""); code != 400 {
		t.Fatalf("Quick Connect status accepted a missing secret: %d", code)
	}
	if code, _, _ := f.call(http.DefaultClient, "", "GET", quickCheck+"?secret=expired", ""); code != 404 {
		t.Fatalf("Quick Connect status for expired secret: %d", code)
	}
	for _, authorized := range []bool{false, true} {
		quickAuthorized.Store(authorized)
		code, headers, body := f.call(http.DefaultClient, "", "GET", quickCheck+"?secret=example-secret", "")
		if code != 200 || headers.Get("Cache-Control") != "no-store" || strings.TrimSpace(body) != fmt.Sprintf(`{"authenticated":%t}`, authorized) {
			t.Fatalf("Quick Connect status: %d %v %s", code, headers, body)
		}
	}
	check("POST", "/auth/jellyfin/quickconnect/authenticate", `{"secret":"invalid"}`, 401)
	_, quick = check("POST", "/auth/jellyfin/quickconnect/authenticate", `{"secret":"example-secret"}`, 200)
	var quickUser struct{ ID int64 }
	if err := json.Unmarshal([]byte(quick), &quickUser); err != nil || quickUser.ID != user.ID {
		t.Fatalf("Quick Connect returned the wrong identity: %s (%v)", quick, err)
	}
	check("GET", "/user/jellyfin/c5e76e37abb540e091bd6bdfdf642aa1", "", 200)
	check("GET", "/user/jellyfin/7af60f37abbad21091bd6bdfdf642aa1", "", 404)
	const ownerJellyfin = "7af60f37abbad21091bd6bdfdf642aa1"
	if err := f.s.WriteCore(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO user_links(user_id, provider, external_id, external_name, created_at)
			VALUES (1, 'jellyfin', ?, 'owner', '2026-01-01T00:00:00Z')`, ownerJellyfin)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	code, keyBody := f.session("POST", "/api/v1/auth/keys", `{"label":"Seerr read test","scopes":["read"]}`)
	if code != 201 {
		t.Fatalf("read-only key: %d %s", code, keyBody)
	}
	key := aiField(keyBody, "key")
	check("GET", "/user/jellyfin/"+ownerJellyfin, "", 200, "X-Api-Key", key)
	check("GET", "/user/jellyfin/c5e76e37abb540e091bd6bdfdf642aa1", "", 404, "X-Api-Key", key)
	check("POST", "/request", request, 403, "X-Api-Key", key)
	check("DELETE", approvedPath, "", 403, "X-Api-Key", key)
	if code, out := f.session("DELETE", api+approvedPath, ""); code != 204 {
		t.Fatalf("staff request removal: %d %s", code, out)
	}
	check("GET", approvedPath, "", 404)
	var movieStillInLibrary bool
	if err := f.s.Read().QueryRow("SELECT EXISTS(SELECT 1 FROM titles WHERE kind = 'movie' AND state != 'removed' AND json_extract(source_ids, '$.tmdb') = '693134')").Scan(&movieStillInLibrary); err != nil || !movieStillInLibrary {
		t.Fatalf("removing the request affected the movie: %v, %v", movieStillInLibrary, err)
	}
}

func TestSeerrAuthenticationCompatibility(t *testing.T) {
	f := newOldAppFix(t, "/holyarrs")
	const api = "/seer/api/v1"
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/Users/AuthenticateByName":
			var body struct{ Username, Pw string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Username != "emby-viewer" || body.Pw != "emby passphrase" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = fmt.Fprint(w, `{"User":{"Id":"emby-account-id","Name":"emby-viewer"},"AccessToken":"emby-session"}`)
		case "/Sessions/Logout":
			if r.Header.Get("X-Emby-Token") != "emby-session" {
				t.Error("sign-in must close its temporary Emby session")
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer emby.Close()
	settings := fmt.Sprintf(`{"emby":{"on":true,"url":%q,"join":"list","allow":"emby-viewer"}}`, emby.URL)
	if status, body := f.session("PUT", "/api/v1/auth/settings", settings); status != 200 {
		t.Fatalf("configure Emby: %d %s", status, body)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	check := func(method, path, body string, want int, headers ...string) (http.Header, string) {
		t.Helper()
		status, h, out := f.call(client, "", method, api+path, body, headers...)
		if status != want {
			t.Fatalf("%s %s: %d want %d: %s", method, path, status, want, out)
		}
		return h, out
	}
	_, out := check("GET", "/settings/public", "", 200)
	if !strings.Contains(out, `"mediaServerType":3`) || !strings.Contains(out, `"localLogin":true`) {
		t.Fatalf("sign-in settings: %s", out)
	}
	const embyLogin = `{"username":"emby-viewer","password":"emby passphrase","serverType":3,"hostname":"example.invalid"}`
	check("POST", "/auth/jellyfin", embyLogin, 403, "Origin", "https://example.invalid")
	check("POST", "/auth/jellyfin", `{"serverType":2,"username":"emby-viewer","password":"emby passphrase"}`, 404)
	check("POST", "/auth/jellyfin", `{"serverType":1,"username":"emby-viewer","password":"emby passphrase"}`, 400)
	for _, tt := range []struct {
		path, body string
		userType   int
	}{
		{"/auth/jellyfin", embyLogin, 4},
		{"/auth/jellyfin", `{"username":"emby-viewer","password":"emby passphrase"}`, 4},
		{"/auth/local", `{"email":"luis","password":"a long test passphrase"}`, 2},
	} {
		h, out := check("POST", tt.path, tt.body, 200)
		var user struct {
			ID       int64
			UserType int
		}
		if err := json.Unmarshal([]byte(out), &user); err != nil || user.ID <= 0 || user.UserType != tt.userType {
			t.Fatalf("signed-in identity: %s (%v)", out, err)
		}
		csrf := ""
		for _, cookie := range (&http.Response{Header: h}).Cookies() {
			if cookie.Name == "XSRF-TOKEN" && cookie.Path == "/holyarrs/" {
				csrf = cookie.Value
			}
		}
		if csrf == "" {
			t.Fatal("Seerr sign-in did not issue a CSRF cookie")
		}
		_, out = check("GET", "/auth/me", "", 200)
		if !strings.Contains(out, fmt.Sprintf(`"userType":%d`, tt.userType)) || !strings.Contains(out, fmt.Sprintf(`"id":%d`, user.ID)) {
			t.Fatalf("current identity: %s", out)
		}
		check("POST", "/auth/logout", "", 403)
		_, out = check("POST", "/auth/logout", "", 200, "XSRF-TOKEN", csrf)
		if !strings.Contains(out, `"status":"ok"`) {
			t.Fatalf("sign-out: %s", out)
		}
		check("GET", "/auth/me", "", 401)
	}
	check("POST", "/auth/local", `{"email":"luis","password":"incorrect"}`, 403)
}

func TestSeerrPlexAuthenticationCompatibility(t *testing.T) {
	plex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Plex-Token") != "test-plex-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v2/user":
			_, _ = fmt.Fprint(w, `{"id":42,"username":"plex-viewer","email":"viewer@example.test"}`)
		case "/api/v2/resources":
			_, _ = fmt.Fprint(w, `[{"clientIdentifier":"shared-plex","owned":false}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer plex.Close()
	t.Setenv(accounts.EnvPlexURL, plex.URL)
	f := newOldAppFix(t)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	path := "/seer/api/v1/auth/plex"
	const token = `{"authToken":"test-plex-token"}`
	check := func(body string, want int) string {
		t.Helper()
		status, _, out := f.call(client, "", "POST", path, body)
		if status != want {
			t.Fatalf("Plex sign-in: %d want %d: %s", status, want, out)
		}
		return out
	}
	check(token, 404)
	configure := func(server string) {
		t.Helper()
		settings := fmt.Sprintf(`{"plex":{"on":true,"server_id":%q,"join":"list","allow":"plex-viewer"}}`, server)
		if status, out := f.session("PUT", "/api/v1/auth/settings", settings); status != 200 {
			t.Fatalf("configure Plex: %d %s", status, out)
		}
	}
	configure("other-plex")
	check(token, 403)
	configure("shared-plex")
	check(`{"authToken":"wrong"}`, 401)
	if status, _, out := f.call(client, "", "GET", "/seer/api/v1/settings/public", ""); status != 200 || !strings.Contains(out, `"mediaServerType":1`) {
		t.Fatalf("Plex sign-in settings: %d %s", status, out)
	}
	out := check(token, 200)
	if !strings.Contains(out, `"userType":1`) || !strings.Contains(out, `"username":"plex-viewer"`) {
		t.Fatalf("Plex sign-in identity: %s", out)
	}
	var persistedToken sql.NullInt64
	if err := f.s.Read().QueryRow("SELECT token_secret_id FROM user_links WHERE provider = 'plex' AND external_id = '42'").Scan(&persistedToken); err != nil || persistedToken.Valid {
		t.Fatalf("Plex token should be used only for the sign-in: %v, %v", persistedToken.Valid, err)
	}
}
