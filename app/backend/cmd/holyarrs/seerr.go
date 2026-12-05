package main

import (
	"net/http"

	"github.com/HolyArrs/holyarrs/app/backend/internal/accounts"
	"github.com/HolyArrs/holyarrs/app/backend/internal/core/webserver"
)

const seerrAPI = "/seer/api/v1"

func (a *handlers) seerrRoutes(rt *webserver.Router) {
	if a.s.Auth == nil {
		return
	}
	rt.Get(seerrAPI+"/status", webserver.NeedPublic, func(w http.ResponseWriter, _ *http.Request) {
		webserver.WriteJSON(w, http.StatusOK, map[string]string{"version": "2.0.0", "commitTag": "holyarrs"})
	})
	rt.Get(seerrAPI+"/settings/public", webserver.NeedPublic, func(w http.ResponseWriter, _ *http.Request) {
		webserver.WriteJSON(w, http.StatusOK, map[string]any{"initialized": true, "applicationTitle": "HolyArrs",
			"mediaServerType": 2, "cacheImages": false, "partialRequestsEnabled": true})
	})
	rt.Post(accounts.SeerrLoginPath, webserver.NeedPublic, a.s.Auth.SeerrLogin)
	rt.Post(accounts.SeerrQuickStartPath, webserver.NeedPublic, a.s.Auth.SeerrQuickStart)
	rt.Post(accounts.SeerrQuickFinishPath, webserver.NeedPublic, a.s.Auth.SeerrQuickFinish)

	api := http.NewServeMux()
	api.HandleFunc("GET /auth/me", a.s.Auth.SeerrMe)
	rt.Get(accounts.SeerrJellyfinUserPath, webserver.NeedSignedIn, a.s.Auth.SeerrJellyfinUser)
	api.HandleFunc("GET /settings/discover", func(w http.ResponseWriter, _ *http.Request) {
		out := []map[string]any{
			{"id": 1, "type": 4, "enabled": true, "order": 0},
			{"id": 2, "type": 2, "enabled": true, "order": 1},
		}
		for _, k := range a.disc.KindsOn("") {
			kind := 5
			if k == "show" {
				kind = 9
			}
			out = append(out, map[string]any{"id": len(out) + 1, "type": kind, "enabled": true, "order": len(out)})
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
}
