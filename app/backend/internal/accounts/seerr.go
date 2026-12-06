package accounts

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/webserver"
)

const (
	SeerrLoginPath        = "/seer/api/v1/auth/jellyfin"
	SeerrQuickStartPath   = SeerrLoginPath + "/quickconnect/initiate"
	SeerrQuickFinishPath  = SeerrLoginPath + "/quickconnect/authenticate"
	SeerrImagePrefix      = "/seer/imageproxy/tmdb/t/p/"
	SeerrImagePath        = SeerrImagePrefix + "{size}/{file}"
	SeerrJellyfinUserPath = "/seer/api/v1/user/jellyfin/{jellyfinID}"
)

func seerrSignIn(path string) bool { return path == SeerrLoginPath || path == SeerrQuickFinishPath }

func seerrPath(path string) bool { return strings.HasPrefix(path, "/seer/api/v1/") }

func requestCSRF(r *http.Request) string {
	if v := r.Header.Get(CSRFHeader); v != "" || !seerrPath(r.URL.Path) {
		return v
	}
	return r.Header.Get("XSRF-TOKEN")
}

// SeerrLogin uses the configured Jellyfin sign-in provider and the same
// membership rules, attempt limits and session lifecycle as the web app.
func (a *Auth) SeerrLogin(w http.ResponseWriter, r *http.Request) {
	r.SetPathValue("kind", ProviderJellyfin)
	a.mediaServerLogin(w, r)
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
	return map[string]any{"id": who.UserID, "username": who.Name, "displayName": who.Name,
		"permissions": permissions, "userType": 3, "avatar": "", "requestCount": 0}
}

func (a *Auth) seerrSignedIn(w http.ResponseWriter, r *http.Request, id int64, name, csrf string) {
	role, _, perms, _, _, err := userForEdit(r.Context(), a.s.Read(), id)
	if err != nil {
		serverError(w, "seerr sign-in", err)
		return
	}
	who := webserver.Caller{UserID: id, Name: name, Role: role}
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
