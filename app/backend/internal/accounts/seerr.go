package accounts

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/webserver"
)

const (
	SeerrLoginPath        = "/seer/api/v1/auth/jellyfin"
	SeerrPlexLoginPath    = "/seer/api/v1/auth/plex"
	SeerrLocalLoginPath   = "/seer/api/v1/auth/local"
	SeerrLogoutPath       = "/seer/api/v1/auth/logout"
	SeerrQuickStartPath   = SeerrLoginPath + "/quickconnect/initiate"
	SeerrQuickCheckPath   = SeerrLoginPath + "/quickconnect/check"
	SeerrQuickFinishPath  = SeerrLoginPath + "/quickconnect/authenticate"
	SeerrImagePrefix      = "/seer/imageproxy/tmdb/t/p/"
	SeerrImagePath        = SeerrImagePrefix + "{size}/{file}"
	SeerrJellyfinUserPath = "/seer/api/v1/user/jellyfin/{jellyfinID}"
)

func seerrSignIn(path string) bool {
	return path == SeerrLoginPath || path == SeerrQuickFinishPath || path == SeerrLocalLoginPath || path == SeerrPlexLoginPath
}

func seerrPath(path string) bool { return strings.HasPrefix(path, "/seer/api/v1/") }

func requestCSRF(r *http.Request) string {
	if v := r.Header.Get(CSRFHeader); v != "" || !seerrPath(r.URL.Path) {
		return v
	}
	return r.Header.Get("XSRF-TOKEN")
}

// SeerrLogin uses a configured media server provider and the same
// membership rules, attempt limits and session lifecycle as the web app.
func (a *Auth) SeerrLogin(w http.ResponseWriter, r *http.Request) {
	c, ok := readCreds(w, r)
	if !ok {
		return
	}
	kind := ProviderJellyfin
	switch string(c.ServerType) {
	case "", "null":
		if !a.way(r.Context(), ProviderJellyfin).On && a.way(r.Context(), ProviderEmby).On {
			kind = ProviderEmby
		}
	case "2", `"Jellyfin"`:
	case "3", `"Emby"`:
		kind = ProviderEmby
	default:
		fail(w, http.StatusBadRequest, "serverType must be Jellyfin (2) or Emby (3)")
		return
	}
	v, ok := a.mediaWay(w, r, kind)
	if !ok {
		return
	}
	got, pl, ok := a.checkMediaServerCredentials(w, r, kind, v, c)
	a.finishMediaServerLogin(w, r, kind, v, got, pl, ok)
}

func (a *Auth) SeerrLocalLogin(w http.ResponseWriter, r *http.Request) {
	a.login(w, r)
}

func (a *Auth) SeerrMediaServerType(ctx context.Context) int {
	switch {
	case a.way(ctx, ProviderJellyfin).On:
		return 2
	case a.way(ctx, ProviderEmby).On:
		return 3
	case a.way(ctx, ProviderPlex).On:
		return 1
	default:
		return 2
	}
}

func (a *Auth) SeerrPlexLogin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := a.way(ctx, ProviderPlex)
	if !v.On {
		fail(w, http.StatusNotFound, "sign-in with Plex is off")
		return
	}
	var body struct{ AuthToken string }
	if !webserver.Decode(w, r, &body, "send a Plex authToken") {
		return
	}
	if len(body.AuthToken) == 0 || len(body.AuthToken) > 1024 || strings.ContainsAny(body.AuthToken, " \t\r\n") {
		fail(w, http.StatusBadRequest, "invalid Plex authToken")
		return
	}
	ip, alt, sure := a.signInKeys(r)
	a.mu.Lock()
	wait := max(a.signInWait(ip, "", sure), a.altWait(alt))
	var marks []failMark
	if wait == 0 {
		marks = a.markFails(ip, alt)
		a.noteFail(ip, alt, "")
	}
	a.mu.Unlock()
	if wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		fail(w, http.StatusTooManyRequests, "too many failed sign-ins; wait a little and try again")
		return
	}
	hdr := a.plexHeaders(ctx)
	hdr["X-Plex-Token"] = body.AuthToken
	var user plexMe
	status, err := a.serverFetch(ctx, http.MethodGet, a.plexURL+"/api/v2/user", hdr, nil, &user)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		fail(w, http.StatusUnauthorized, "Plex did not accept the credentials")
	case err != nil || status != http.StatusOK || user.ID <= 0:
		fail(w, http.StatusBadGateway, "Plex could not verify the account")
	default:
		a.undoFail(marks)
		a.finishPlexSignIn(w, r, v, user, hdr, "", place{ip, "", sure})
	}
}

func (a *Auth) SeerrLogout(w http.ResponseWriter, r *http.Request) {
	who, _ := webserver.From(r.Context())
	if who.Via != "session" {
		fail(w, http.StatusUnauthorized, "sign in first")
		return
	}
	if err := a.endSession(w, r); err != nil {
		serverError(w, "seerr sign-out", err)
		return
	}
	a.setSeerrCSRF(w, r, "", -1)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func seerrUser(who webserver.Caller) map[string]any {
	permissions := 0
	for _, pair := range []struct {
		perm webserver.Perm
		bit  int
	}{
		{webserver.PermAsk, 32}, {webserver.PermApprove, 16},
		{webserver.PermAskFourK, 1024}, {webserver.PermAutoApprove, 128},
		{webserver.PermAutoApproveFourK, 32768},
	} {
		if who.Has(pair.perm) {
			permissions |= pair.bit
		}
	}
	userType := 3
	switch who.AuthMethod {
	case AuthMethodLocalPassword, AuthMethodLocalSetup:
		userType = 2
	case ProviderEmby:
		userType = 4
	case ProviderPlex:
		userType = 1
	}
	return map[string]any{"id": who.UserID, "username": who.Name, "displayName": who.Name,
		"permissions": permissions, "userType": userType, "avatar": "", "requestCount": 0}
}

func (a *Auth) seerrSignedIn(w http.ResponseWriter, r *http.Request, id int64, name, csrf, method string) {
	role, _, perms, _, _, err := userForEdit(r.Context(), a.s.Read(), id)
	if err != nil {
		serverError(w, "seerr sign-in", err)
		return
	}
	who := webserver.Caller{UserID: id, Name: name, Role: role, AuthMethod: method}
	a.fill(&who, perms)
	a.setSeerrCSRF(w, r, csrf, int(AbsoluteTimeout.Seconds()))
	writeJSON(w, http.StatusOK, seerrUser(who))
}

func (a *Auth) setSeerrCSRF(w http.ResponseWriter, r *http.Request, csrf string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: "XSRF-TOKEN", Value: csrf, Path: "/",
		SameSite: http.SameSiteLaxMode, Secure: a.behindHTTPS(r), MaxAge: maxAge})
}

func (a *Auth) SeerrMe(w http.ResponseWriter, r *http.Request) {
	who, _ := webserver.From(r.Context())
	writeJSON(w, http.StatusOK, seerrUser(who))
}

func (a *Auth) SeerrQuickStart(w http.ResponseWriter, r *http.Request) {
	a.seerrQuick(w, r, "/QuickConnect/Initiate", nil)
}

func (a *Auth) SeerrQuickCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	secret := r.URL.Query().Get("secret")
	if len(secret) == 0 || len(secret) > 256 {
		fail(w, http.StatusBadRequest, "invalid Quick Connect secret")
		return
	}
	v, ok := a.mediaWay(w, r, ProviderJellyfin)
	if !ok {
		return
	}
	ctx := r.Context()
	ip, alt, sure := a.signInKeys(r)
	ip = "quick-check:" + ip
	if alt != "" {
		alt = "quick-check:" + alt
	}
	a.mu.Lock()
	wait := max(a.signInWait(ip, "", sure), a.altWait(alt))
	var marks []failMark
	if wait == 0 {
		marks = a.markFails(ip, alt)
		a.noteFail(ip, alt, "")
	}
	a.mu.Unlock()
	if wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		fail(w, http.StatusTooManyRequests, "too many Quick Connect attempts")
		return
	}
	select {
	case a.checks <- struct{}{}:
		defer func() { <-a.checks }()
	case <-ctx.Done():
		return
	}
	authz := fmt.Sprintf(`MediaBrowser Client="%s", Device="%s", DeviceId="%s", Version="1"`, product, product, a.clientID(ctx))
	address := v.URL + "/QuickConnect/Connect?" + url.Values{"secret": {secret}}.Encode()
	var got struct{ Authenticated *bool }
	status, err := a.serverFetch(ctx, http.MethodGet, address, map[string]string{"Authorization": authz}, nil, &got)
	switch {
	case status == http.StatusNotFound || status == http.StatusUnauthorized:
		fail(w, http.StatusNotFound, "Quick Connect session not found or expired")
	case err != nil || status != http.StatusOK || got.Authenticated == nil:
		if ctx.Err() == nil {
			a.undoFail(marks)
		}
		fail(w, http.StatusBadGateway, "Jellyfin did not provide the Quick Connect status")
	default:
		a.undoFail(marks)
		writeJSON(w, http.StatusOK, map[string]bool{"authenticated": *got.Authenticated})
	}
}

func (a *Auth) SeerrQuickFinish(w http.ResponseWriter, r *http.Request) {
	var body struct{ Secret string }
	if !webserver.Decode(w, r, &body, "send a Quick Connect secret") {
		return
	}
	if len(body.Secret) == 0 || len(body.Secret) > 256 {
		fail(w, http.StatusBadRequest, "invalid Quick Connect secret")
		return
	}
	a.seerrQuick(w, r, "/Users/AuthenticateWithQuickConnect", map[string]string{"Secret": body.Secret})
}

func (a *Auth) seerrQuick(w http.ResponseWriter, r *http.Request, endpoint string, body any) {
	v, ok := a.mediaWay(w, r, ProviderJellyfin)
	if !ok {
		return
	}
	ctx := r.Context()
	ip, alt, sure := a.signInKeys(r)
	if body == nil {
		ip = "quick-init:" + ip
		if alt != "" {
			alt = "quick-init:" + alt
		}
	}
	a.mu.Lock()
	wait := max(a.signInWait(ip, "", sure), a.altWait(alt))
	var marks []failMark
	if wait == 0 {
		marks = a.markFails(ip, alt)
		a.noteFail(ip, alt, "")
	}
	a.mu.Unlock()
	if wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		fail(w, http.StatusTooManyRequests, "too many Quick Connect attempts")
		return
	}
	authz := fmt.Sprintf(`MediaBrowser Client="%s", Device="%s", DeviceId="%s", Version="1"`, product, product, a.clientID(ctx))
	hdr := map[string]string{"Authorization": authz}
	if body == nil {
		var got struct{ Code, Secret string }
		status, err := a.serverFetch(ctx, http.MethodPost, v.URL+endpoint, hdr, nil, &got)
		if status == http.StatusUnauthorized || status == http.StatusNotFound {
			fail(w, http.StatusNotFound, "Quick Connect is disabled in Jellyfin")
			return
		}
		if err != nil || status != http.StatusOK || got.Code == "" || got.Secret == "" {
			fail(w, http.StatusBadGateway, "Jellyfin did not issue a Quick Connect code")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"code": got.Code, "secret": got.Secret})
		return
	}
	var got mediaAuthentication
	status, err := a.serverFetch(ctx, http.MethodPost, v.URL+endpoint, hdr, body, &got)
	if status >= 400 && status < 500 {
		fail(w, http.StatusUnauthorized, "Quick Connect code is invalid, expired or unapproved")
		return
	}
	id, valid := normalJellyfinID(got.User.ID)
	if err != nil || status != http.StatusOK || !valid || got.User.Name == "" || got.AccessToken == "" {
		fail(w, http.StatusBadGateway, "Jellyfin did not authenticate this Quick Connect code")
		return
	}
	hdr["Authorization"] = fmt.Sprintf("%s, Token=%q", authz, got.AccessToken)
	_, _ = a.serverFetch(ctx, http.MethodPost, v.URL+"/Sessions/Logout", hdr, nil, nil)
	if got.User.Policy.IsDisabled {
		fail(w, http.StatusForbidden, mediaOffLine(ProviderJellyfin))
		return
	}
	a.undoFail(marks)
	userID, name, err := a.linkedUser(ctx, ProviderJellyfin, id, got.User.Name, allowed(v, got.User.Name), got.User.Policy.MaxParentalRating != nil, nil)
	a.outsideDone(w, r, ProviderJellyfin, userID, name, err, place{ip, "name:jellyfin:" + strings.ToLower(got.User.Name), sure})
}

// SeerrJellyfinUser resolves the identity of the current credential only.
func (a *Auth) SeerrJellyfinUser(w http.ResponseWriter, r *http.Request) {
	who, signed := webserver.From(r.Context())
	if !signed || (who.Via != "session" && who.Via != "api_key") {
		fail(w, http.StatusUnauthorized, "sign in first")
		return
	}
	id, ok := normalJellyfinID(r.PathValue("jellyfinID"))
	if !ok {
		fail(w, http.StatusNotFound, "no linked Jellyfin user")
		return
	}
	linked, _, state, err := linkedUserRow(r.Context(), a.s.Read(), ProviderJellyfin, id)
	if err != nil || linked != who.UserID || state != "active" {
		fail(w, http.StatusNotFound, "no linked Jellyfin user")
		return
	}
	writeJSON(w, http.StatusOK, seerrUser(who))
}
