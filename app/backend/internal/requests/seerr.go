package requests

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"

	domain "github.com/HolyArrs/holyarrs/app/backend/internal/core/model"
	"github.com/HolyArrs/holyarrs/app/backend/internal/core/webserver"
)

func (h *AskHandlers) SeerrRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /request", h.seerrRequests)
	api.HandleFunc("GET /request/count", h.seerrRequestCount)
	api.HandleFunc("GET /user/{id}/requests", h.seerrUserRequests)
	api.HandleFunc("GET /request/{id}", h.seerrRequest)
	api.HandleFunc("DELETE /request/{id}", h.seerrDeleteRequest)
	api.HandleFunc("POST /request", h.seerrMakeRequest)
	api.HandleFunc("POST /request/{id}/retry", h.seerrRetryRequest)
	api.HandleFunc("POST /request/{id}/{decision}", h.seerrDecide)
	api.HandleFunc("GET /user/{id}/quota", h.seerrQuota)
}

// SeerrPage is the envelope used by Seerr's paginated lists.
func SeerrPage(w http.ResponseWriter, r *http.Request, results []map[string]any, size int) {
	skip, _ := strconv.Atoi(r.URL.Query().Get("skip"))
	take, _ := strconv.Atoi(r.URL.Query().Get("take"))
	if take > 0 {
		size = min(take, 100)
	}
	skip = max(0, skip)
	if page, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && page > 1 {
		skip = min(page-1, len(results)) * size
	}
	start := min(skip, len(results))
	webserver.WriteJSON(w, http.StatusOK, map[string]any{
		"results": results[start:min(start+size, len(results))],
		"page":    skip/size + 1, "totalPages": (len(results) + size - 1) / size, "totalResults": len(results),
		"pageInfo": map[string]int{"pages": (len(results) + size - 1) / size, "pageSize": size, "results": len(results), "page": skip/size + 1},
	})
}

func seerrRequestShape(v View) map[string]any {
	kind := v.Kind
	if kind == "show" {
		kind = "tv"
	}
	status := map[string]int{domain.AskAsked: 1, domain.AskApproved: 2, domain.AskAvailable: 5, domain.AskTurnedDown: 3}[v.State]
	mediaStatus := map[string]int{domain.AskAsked: 2, domain.AskApproved: 3, domain.AskAvailable: 5, domain.AskTurnedDown: 1}[v.State]
	if v.Failed() {
		status, mediaStatus = 4, 1
	}
	tmdbID, _ := strconv.ParseInt(v.TMDBID, 10, 64)
	mediaID := v.ID
	if v.TitleID != nil {
		mediaID = *v.TitleID
	}
	seasons := make([]map[string]int, 0, len(v.Seasons))
	for _, n := range v.Seasons {
		seasons = append(seasons, map[string]int{"seasonNumber": n, "status": status})
	}
	return map[string]any{
		"id": v.ID, "type": kind, "status": status, "is4k": v.FourK, "seasons": seasons,
		"createdAt": v.AskedAt, "updatedAt": v.updatedAt,
		"media":       map[string]any{"id": mediaID, "tmdbId": tmdbID, "mediaType": kind, "status": mediaStatus},
		"requestedBy": map[string]any{"id": v.AskedBy.ID, "username": v.AskedBy.Name, "displayName": v.AskedBy.Name},
	}
}

const seerrRequestWhere = "a.kind IN ('movie', 'show') AND a.tmdb_id != ''"

func (h *AskHandlers) seerrRequests(w http.ResponseWriter, r *http.Request) {
	where := seerrRequestWhere
	var args []any
	if val := r.URL.Query().Get("requestedBy"); val != "" {
		id, err := strconv.ParseInt(val, 10, 64)
		if err != nil || id <= 0 {
			webserver.Fail(w, http.StatusBadRequest, "requestedBy must be a user id")
			return
		}
		if !mayApprove(r) && id != h.Person(r).UserID {
			webserver.Fail(w, http.StatusForbidden, "your account may not view this user's requests")
			return
		}
		where += " AND a.asked_by = ?"
		args = append(args, id)
	}
	if !mayApprove(r) {
		where += " AND " + askMineSQL
		args = append(args, h.Person(r).UserID)
	}
	h.seerrRequestList(w, r, 10, where, args...)
}

func (h *AskHandlers) seerrUserRequests(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		webserver.Fail(w, http.StatusNotFound, "no such user")
		return
	}
	if id != h.Person(r).UserID {
		if !mayApprove(r) {
			webserver.Fail(w, http.StatusForbidden, "your account may not view this user's requests")
			return
		}
		var exists bool
		err := h.Store.Read().QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM users WHERE id = ? AND removed_at = '')", id).Scan(&exists)
		if err != nil {
			webserver.Internal(w, "seerr user requests", err)
			return
		}
		if !exists {
			webserver.Fail(w, http.StatusNotFound, "no such user")
			return
		}
	}
	h.seerrRequestList(w, r, 20, seerrRequestWhere+" AND "+askMineSQL, id)
}

func (h *AskHandlers) seerrRequestList(w http.ResponseWriter, r *http.Request, pageSize int, where string, args ...any) {
	query := r.URL.Query()
	switch query.Get("mediaType") {
	case "movie":
		where += " AND a.kind = 'movie'"
	case "tv":
		where += " AND a.kind = 'show'"
	}
	switch query.Get("filter") {
	case "pending":
		where += " AND a.state = 'asked'"
	case "approved", "processing":
		where += " AND a.state = 'approved' AND NOT (" + failedAskSQL + ")"
		args = append(args, h.Svc.failedAskDeadline())
	case "failed":
		where += " AND (" + failedAskSQL + ")"
		args = append(args, h.Svc.failedAskDeadline())
	case "available", "completed":
		where += " AND a.state = 'available'"
	case "unavailable":
		where += " AND a.state IN ('asked', 'approved') AND NOT (" + failedAskSQL + ")"
		args = append(args, h.Svc.failedAskDeadline())
	case "declined":
		where += " AND a.state = 'turned_down'"
	}
	vs, err := h.askViews(r, where, args...)
	if err != nil {
		webserver.Internal(w, "seerr requests", err)
		return
	}
	order, asc := query.Get("sort"), query.Get("sortDirection") == "asc"
	slices.SortFunc(vs, func(a, b View) int {
		c := 0
		switch order {
		case "added":
			c = a.AskedAt.Compare(b.AskedAt)
		case "modified":
			c = a.updatedAt.Compare(b.updatedAt)
		}
		if c == 0 {
			c = cmp.Compare(a.ID, b.ID)
		}
		if !asc {
			return -c
		}
		return c
	})
	out := make([]map[string]any, 0, len(vs))
	for _, v := range vs {
		out = append(out, seerrRequestShape(v))
	}
	SeerrPage(w, r, out, pageSize)
}

func (h *AskHandlers) seerrRequestCount(w http.ResponseWriter, r *http.Request) {
	where := seerrRequestWhere
	args := []any{h.Svc.failedAskDeadline()}
	if !mayApprove(r) {
		where += " AND " + askMineSQL
		args = append(args, h.Person(r).UserID)
	}
	rows, err := h.Store.Read().QueryContext(r.Context(), "SELECT a.kind, CASE WHEN "+failedAskSQL+
		" THEN 'failed' ELSE a.state END AS request_state, count(*) FROM asks a WHERE "+where+" GROUP BY a.kind, request_state", args...)
	if err != nil {
		webserver.Internal(w, "seerr request count", err)
		return
	}
	defer rows.Close()
	out := map[string]int{"total": 0, "movie": 0, "tv": 0, "pending": 0, "approved": 0, "declined": 0, "processing": 0, "available": 0, "completed": 0, "failed": 0}
	for rows.Next() {
		var kind, state string
		var n int
		if err := rows.Scan(&kind, &state, &n); err != nil {
			webserver.Internal(w, "seerr request count", err)
			return
		}
		if kind == "show" {
			kind = "tv"
		}
		out[kind] += n
		out["total"] += n
		switch state {
		case domain.AskAsked:
			out["pending"] += n
		case domain.AskApproved:
			out["approved"] += n
			out["processing"] += n
		case domain.AskTurnedDown:
			out["declined"] += n
		case "failed":
			out["failed"] += n
		case domain.AskAvailable:
			out["available"] += n
			out["completed"] += n
		}
	}
	if err := rows.Err(); err != nil {
		webserver.Internal(w, "seerr request count", err)
		return
	}
	webserver.WriteJSON(w, http.StatusOK, out)
}

func (h *AskHandlers) seerrRequestByID(w http.ResponseWriter, r *http.Request) (View, bool) {
	v, ok := h.askByID(w, r)
	if ok && (v.Kind == "artist" || v.TMDBID == "") {
		webserver.Fail(w, http.StatusNotFound, "no such request")
		return View{}, false
	}
	return v, ok
}

func (h *AskHandlers) seerrRequest(w http.ResponseWriter, r *http.Request) {
	if v, ok := h.seerrRequestByID(w, r); ok {
		webserver.WriteJSON(w, http.StatusOK, seerrRequestShape(v))
	}
}

func (h *AskHandlers) seerrDeleteRequest(w http.ResponseWriter, r *http.Request) {
	v, ok := h.seerrRequestByID(w, r)
	if !ok {
		return
	}
	p := h.Person(r)
	var err error
	if mayApprove(r) {
		err = h.Svc.Remove(r.Context(), v.ID, p)
	} else {
		if !v.Mine || v.State != domain.AskAsked {
			webserver.Fail(w, http.StatusUnauthorized, "your account may not delete this request")
			return
		}
		// In HolyArrs, a pending request can be shared. Withdraw only
		// the caller from it when other users still want the same media.
		err = h.Svc.Withdraw(r.Context(), v.ID, p, false)
	}
	if err != nil {
		h.askError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *AskHandlers) seerrMakeRequest(w http.ResponseWriter, r *http.Request) {
	who, _ := webserver.From(r.Context())
	if !who.Has(webserver.PermAsk) {
		webserver.Fail(w, http.StatusForbidden, "your account may not request media")
		return
	}
	var in struct {
		Type      string          `json:"mediaType"`
		ID        int64           `json:"mediaId"`
		FourK     bool            `json:"is4k"`
		Seasons   json.RawMessage `json:"seasons"`
		UserID    int64           `json:"userId"`
		ServerID  *int64          `json:"serverId"`
		ProfileID *int64          `json:"profileId"`
		Root      string          `json:"rootFolder"`
	}
	if !webserver.Decode(w, r, &in, "send a mediaType and mediaId") {
		return
	}
	if in.ID <= 0 || in.ID >= 1e12 || (in.Type != "movie" && in.Type != "tv") {
		webserver.Fail(w, http.StatusBadRequest, "send mediaType movie or tv and a TMDB mediaId")
		return
	}
	if (in.UserID != 0 && in.UserID != who.UserID) || in.ServerID != nil || in.ProfileID != nil || in.Root != "" {
		webserver.Fail(w, http.StatusBadRequest, "request for your own account using the default server and profile")
		return
	}
	kind := in.Type
	var seasons []int
	if kind == "tv" {
		kind = "show"
		if len(in.Seasons) != 0 && string(in.Seasons) != `"all"` {
			if err := json.Unmarshal(in.Seasons, &seasons); err != nil || len(seasons) == 0 || len(seasons) > 200 {
				webserver.Fail(w, http.StatusBadRequest, "send a season list or all")
				return
			}
		}
	}
	if h.PartOff != nil && h.PartOff(w, kind) {
		return
	}
	p := h.Person(r)
	ctx := r.Context()
	id := strconv.FormatInt(in.ID, 10)
	quality := ""
	if in.FourK {
		quality = QualityFourK
	}
	var res Result
	var err error
	if kind == "show" {
		res, err = h.Svc.AskShowQuality(ctx, p, "tmdb:"+id, seasons, nil, false, quality)
	} else {
		res, err = h.Svc.AskQuality(ctx, p, id, quality)
	}
	if err != nil {
		h.askError(w, err)
		return
	}
	r.SetPathValue("id", strconv.FormatInt(res.Ask.ID, 10))
	h.seerrRequest(w, r)
}

func (h *AskHandlers) seerrDecide(w http.ResponseWriter, r *http.Request) {
	if !mayApprove(r) {
		webserver.Fail(w, http.StatusForbidden, "your account may not approve or decline requests")
		return
	}
	v, ok := h.seerrRequestByID(w, r)
	if !ok {
		return
	}
	var err error
	switch r.PathValue("decision") {
	case "approve":
		if h.PartOff != nil && h.PartOff(w, v.Kind) {
			return
		}
		_, _, err = h.Svc.ApproveSaying(r.Context(), v.ID, h.Person(r), ApproveOptions{})
	case "decline":
		_, err = h.Svc.TurnDown(r.Context(), v.ID, h.Person(r), "")
	default:
		webserver.Fail(w, http.StatusNotFound, "no such decision")
		return
	}
	if err != nil {
		h.askError(w, err)
		return
	}
	h.seerrRequest(w, r)
}

func (h *AskHandlers) seerrRetryRequest(w http.ResponseWriter, r *http.Request) {
	if !mayApprove(r) {
		webserver.Fail(w, http.StatusForbidden, "your account may not retry requests")
		return
	}
	v, ok := h.seerrRequestByID(w, r)
	if !ok || (h.PartOff != nil && h.PartOff(w, v.Kind)) {
		return
	}
	err := h.Svc.RetryFailed(r.Context(), v.ID, h.Person(r))
	switch {
	case errors.Is(err, ErrNotOpen):
		webserver.Fail(w, http.StatusConflict, "only failed requests can be retried")
	case err != nil:
		h.askError(w, err)
	default:
		h.seerrRequest(w, r)
	}
}

func (h *AskHandlers) seerrQuota(w http.ResponseWriter, r *http.Request) {
	p := h.Person(r)
	if r.PathValue("id") != strconv.FormatInt(p.UserID, 10) {
		webserver.Fail(w, http.StatusNotFound, "no such user")
		return
	}
	l, err := h.Svc.LimitOf(r.Context(), p)
	if err != nil {
		webserver.Internal(w, "seerr quota", err)
		return
	}
	quota := func(k KindLimit) map[string]any {
		return map[string]any{"days": 7, "limit": k.PerWeek, "used": k.Used, "remaining": k.Left, "restricted": !l.NoLimit && !k.NoLimit}
	}
	webserver.WriteJSON(w, http.StatusOK, map[string]any{"movie": quota(l.Movies), "tv": quota(l.Shows)})
}
