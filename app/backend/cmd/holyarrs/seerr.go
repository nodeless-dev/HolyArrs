package main

import (
	"net/http"
	"regexp"

	"github.com/HolyArrs/holyarrs/app/backend/internal/accounts"
	"github.com/HolyArrs/holyarrs/app/backend/internal/core/webserver"
	"github.com/HolyArrs/holyarrs/app/backend/internal/metadata"
)

const seerrAPI = "/seer/api/v1"

var seerrGenreImageSize = regexp.MustCompile(`^w780_filter\(duotone,[0-9A-Fa-f]{6},[0-9A-Fa-f]{6}\)$`)

func (a *handlers) seerrRoutes(rt *webserver.Router) {
	if a.s.Auth == nil {
		return
	}
	rt.Get(seerrAPI+"/status", webserver.NeedPublic, func(w http.ResponseWriter, _ *http.Request) {
		webserver.WriteJSON(w, http.StatusOK, map[string]string{"version": "2.0.0", "commitTag": "holyarrs"})
	})
	rt.Get(seerrAPI+"/settings/public", webserver.NeedPublic, func(w http.ResponseWriter, r *http.Request) {
		webserver.WriteJSON(w, http.StatusOK, map[string]any{"initialized": true, "applicationTitle": "HolyArrs",
			"mediaServerType": a.s.Auth.SeerrMediaServerType(r.Context()), "localLogin": true, "cacheImages": true, "partialRequestsEnabled": true})
	})
	rt.Get(accounts.SeerrImagePath, webserver.NeedPublic, func(w http.ResponseWriter, r *http.Request) {
		// Normalize the portrait crops used by the Seerr client to the
		// existing TMDB cache sizes. Only that cache can construct a URL.
		size := r.PathValue("size")
		switch size {
		case "w300_and_h450_face":
			r.SetPathValue("size", "w342")
		case "w600_and_h900_bestv2", "w600_and_h600_bestv2":
			r.SetPathValue("size", "w500")
		case "w710_and_h400_multi_faces":
			r.SetPathValue("size", "w780")
		case "w1000_and_h450_multi_faces", "w1920_and_h800_multi_faces":
			r.SetPathValue("size", "w1280")
		default:
			if seerrGenreImageSize.MatchString(size) {
				r.SetPathValue("size", "w780")
			}
		}
		a.tmdbArtwork(w, r)
	})
	rt.Post(accounts.SeerrLoginPath, webserver.NeedPublic, a.s.Auth.SeerrLogin)
	rt.Post(accounts.SeerrLocalLoginPath, webserver.NeedPublic, a.s.Auth.SeerrLocalLogin)
	rt.Post(accounts.SeerrPlexLoginPath, webserver.NeedPublic, a.s.Auth.SeerrPlexLogin)
	rt.Post(accounts.SeerrLogoutPath, webserver.NeedSignedIn, a.s.Auth.SeerrLogout)
	rt.Post(accounts.SeerrQuickStartPath, webserver.NeedPublic, a.s.Auth.SeerrQuickStart)
	rt.Get(accounts.SeerrQuickCheckPath, webserver.NeedPublic, a.s.Auth.SeerrQuickCheck)
	rt.Post(accounts.SeerrQuickFinishPath, webserver.NeedPublic, a.s.Auth.SeerrQuickFinish)

	api := http.NewServeMux()
	api.HandleFunc("GET /auth/me", a.s.Auth.SeerrMe)
	rt.Get(accounts.SeerrJellyfinUserPath, webserver.NeedSignedIn, a.s.Auth.SeerrJellyfinUser)
	api.HandleFunc("GET /settings/discover", func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{
			{"id": 1, "type": 4, "enabled": true, "order": 0},
			{"id": 2, "type": 2, "enabled": true, "order": 1},
		}
		_, paged := metadata.ExplorePagerFor(r.Context(), a.s.Metadata)
		_, genres := metadata.ExploreGenreCatalogFor(r.Context(), a.s.Metadata)
		slide := func(kind int) {
			out = append(out, map[string]any{"id": len(out) + 1, "type": kind, "enabled": true, "order": len(out)})
		}
		for _, k := range a.disc.KindsOn("") {
			kind := 5
			if k == "show" {
				kind = 9
			}
			slide(kind)
			if paged && genres {
				slide(kind + 1)
			}
			if paged {
				slide(kind + 2)
			}
		}
		webserver.WriteJSON(w, http.StatusOK, out)
	})
	a.disc.SeerrRoutes(api)
	a.askHandlers().SeerrRoutes(api)
	inner := http.StripPrefix(seerrAPI, api)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, ok := webserver.From(r.Context())
		if !ok || (who.Via != "session" && who.Via != "api_key") {
			webserver.Fail(w, http.StatusUnauthorized, "sign in first")
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		inner.ServeHTTP(w, r)
	})
	rt.Get(seerrAPI+"/", webserver.NeedSignedIn, handler)
	rt.Post(seerrAPI+"/", webserver.NeedSignedIn, handler)
	rt.Delete(seerrAPI+"/request/{id}", webserver.NeedSignedIn, handler)
}
