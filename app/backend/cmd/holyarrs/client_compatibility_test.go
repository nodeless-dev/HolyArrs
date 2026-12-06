package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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

type seerrTestMetadata struct{ *metadata.Static }

func (s seerrTestMetadata) Discover(_ context.Context, _, kind, _, _ string) ([]metadata.DiscoverItem, error) {
	if kind == "movie" {
		return []metadata.DiscoverItem{{TMDBID: "693134", Kind: "movie", Name: "Dune: Part Two", Poster: metadata.ImageBase + "/w342/dune.jpg"}}, nil
	}
	return nil, nil
}

func (s seerrTestMetadata) Details(_ context.Context, kind, id string) (metadata.Details, error) {
	if kind == "movie" && id == "693134" {
		return metadata.Details{
			DiscoverItem: metadata.DiscoverItem{TMDBID: id, Kind: kind, Name: "Dune: Part Two",
				Poster: metadata.ImageBase + "/w500/dune.jpg", Backdrop: metadata.ImageBase + "/w1280/dune-wide.jpg"},
			Keywords: []string{"desert"}, KeywordIDs: map[string]int64{"desert": 18035},
			OriginalLanguage: "en",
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
	for _, size := range []string{"w342", "w1280"} {
		image := library.ArtworkName(metadata.ImageBase + "/" + size + "/dune.jpg")
		if err := os.WriteFile(filepath.Join(f.art.Dir, image), []byte("poster"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, size := range []string{"w300_and_h450_face", "w1000_and_h450_multi_faces"} {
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
		len(details.SpokenLanguages) != 1 || details.SpokenLanguages[0].ISO != "en" {
		t.Fatalf("Streamyfin movie details: %s (%v)", movie, err)
	}
	_, series := check("GET", "/tv/100", "", 200)
	if !strings.Contains(series, `"keywords":[]`) || !strings.Contains(series, `"spokenLanguages":[]`) {
		t.Fatalf("Streamyfin needs arrays even with no metadata: %s", series)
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
	if code, out := f.session("POST", api+fmt.Sprintf("/request/%d/approve", result.ID), ""); code != 200 || !strings.Contains(out, `"status":2`) {
		t.Fatalf("staff approval: %d %s", code, out)
	}
	_, body = check("POST", "/request", `{"mediaType":"tv","mediaId":100,"seasons":[1]}`, 200, "XSRF-TOKEN", csrf)
	if !strings.Contains(body, `"seasonNumber":1`) || !strings.Contains(body, `"type":"tv"`) {
		t.Fatalf("series request: %s", body)
	}
	_, quick := check("POST", "/auth/jellyfin/quickconnect/initiate", "", 200)
	if !strings.Contains(quick, `"secret":"example-secret"`) {
		t.Fatalf("Quick Connect challenge: %s", quick)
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
}
