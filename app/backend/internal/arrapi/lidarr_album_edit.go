package arrapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/database"
	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
	"github.com/HolyArrs/holyarrs/app/backend/internal/mediafiles"
	"github.com/HolyArrs/holyarrs/app/backend/internal/metadata"
)

func (h *handler) lidarrPutAlbum(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		ID           int64
		Monitored    *bool
		AnyReleaseOK bool
		Releases     []struct {
			ID        int64
			Monitored bool
		}
	}
	if !decode(w, r, &in) {
		return
	}
	if in.ID != 0 && in.ID != id {
		message(w, http.StatusBadRequest, "album id does not match the URL")
		return
	}
	var release int64
	for _, item := range in.Releases {
		if !item.Monitored {
			continue
		}
		if release != 0 || item.ID <= 0 {
			message(w, http.StatusUnprocessableEntity, "select one release with a valid id")
			return
		}
		release = item.ID
	}
	if in.AnyReleaseOK || (len(in.Releases) != 0 && release == 0) {
		message(w, http.StatusUnprocessableEntity, "select one release to monitor")
		return
	}
	if h.Library == nil {
		message(w, http.StatusServiceUnavailable, "music library unavailable")
		return
	}
	ctx := r.Context()
	if _, err := h.Library.SetAlbumKeepingFiles(ctx, id, in.Monitored, release, actor(r)); err != nil {
		lidarrAlbumError(w, err)
		return
	}
	out, err := h.loadLidarrAlbums(ctx, true, "id = ?", id)
	if err != nil || len(out) == 0 {
		writeLidarrList(w, out, true, err)
		return
	}
	w.Header().Set("Location", "/lidarr/api/v1/album/"+itoa(id))
	writeJSON(w, http.StatusAccepted, out[0])
}

func (h *handler) lidarrMonitorAlbums(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AlbumIDs  []int64
		Monitored *bool
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.AlbumIDs) == 0 || in.Monitored == nil {
		message(w, http.StatusBadRequest, "send albumIds and monitored")
		return
	}
	if h.Library == nil {
		message(w, http.StatusServiceUnavailable, "music library unavailable")
		return
	}
	ctx := r.Context()
	if err := h.Library.SetAlbumsMonitored(ctx, in.AlbumIDs, *in.Monitored, actor(r)); err != nil {
		lidarrAlbumError(w, err)
		return
	}
	out, err := h.loadLidarrAlbums(ctx, false, "id IN "+idList(in.AlbumIDs))
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}

// lidarrAddAlbum includes a known release group from the catalog of an
// artist already in the Library. HolyArrs refreshes the tracks as usual.
func (h *handler) lidarrAddAlbum(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ArtistID       int64
		ForeignAlbumID string
		Monitored      *bool
		Artist         struct{ ID int64 }
		AddOptions     struct{ SearchForNewAlbum bool }
	}
	if !decode(w, r, &in) {
		return
	}
	artistID := in.ArtistID
	if artistID == 0 {
		artistID = in.Artist.ID
	}
	mbid := strings.ToLower(strings.TrimSpace(in.ForeignAlbumID))
	if artistID <= 0 || !metadata.ValidMBID(mbid) {
		message(w, http.StatusBadRequest, "send an existing artist id and the album's MusicBrainz release group id")
		return
	}
	if h.Library == nil || h.Library.Queue == nil {
		message(w, http.StatusServiceUnavailable, "music library unavailable")
		return
	}
	ctx := r.Context()
	if _, err := h.title(ctx, artistID, "artist"); err != nil {
		internalError(w, err)
		return
	}
	parts, err := database.Select[mediafiles.Part](ctx, h.Store.Read(), "parts",
		"kind = 'album' AND title_id = ? AND json_extract(source_ids, '$.musicbrainz') = ? AND coalesce(json_extract(source_ids, '$.edition'), '') = '' AND dropped_at IS NULL", artistID, mbid)
	if err != nil {
		internalError(w, err)
		return
	}
	if len(parts) == 0 {
		notFound(w)
		return
	}
	album := parts[0]
	if album.Included && !album.UserRemoved {
		refuse(w, failure{PropertyName: "ForeignAlbumId", ErrorMessage: "this album is already included", AttemptedValue: mbid})
		return
	}
	monitor := in.Monitored == nil || *in.Monitored
	if err := h.Library.IncludeAlbumsWithMonitoring(ctx, artistID, []int64{album.ID}, monitor, in.AddOptions.SearchForNewAlbum, actor(r)); err != nil {
		lidarrAlbumError(w, err)
		return
	}
	out, err := h.loadLidarrAlbums(ctx, true, "id = ?", album.ID)
	if err != nil || len(out) == 0 {
		writeLidarrList(w, out, true, err)
		return
	}
	w.Header().Set("Location", "/lidarr/api/v1/album/"+itoa(album.ID))
	writeJSON(w, http.StatusCreated, out[0])
}

func (h *handler) lidarrDeleteAlbum(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if h.Library == nil {
		message(w, http.StatusServiceUnavailable, "music library unavailable")
		return
	}
	ctx := r.Context()
	var p mediafiles.Part
	if err := database.Get(ctx, h.Store.Read(), "parts", id, &p); err != nil {
		internalError(w, err)
		return
	}
	if p.Kind != "album" || p.UserRemoved {
		notFound(w)
		return
	}
	// The native removed-album flag also keeps future refreshes from
	// automatically including this album under the artist's album rules.
	deleteFiles := queryBool(r, "deleteFiles") && h.DeleteFiles != nil && h.DeleteFiles(ctx)
	_, err := h.Library.RemoveEpisodes(ctx, p.TitleID, library.RemoveScope{AlbumID: &id}, library.RemoveChoice{DeleteFiles: deleteFiles}, true, actor(r))
	switch {
	case errors.Is(err, library.ErrProtectedCopy):
		message(w, http.StatusConflict, removeReason(err))
	case err != nil:
		lidarrAlbumError(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{})
	}
}

func lidarrAlbumError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, library.ErrNotAlbum), errors.Is(err, library.ErrNotArtist), errors.Is(err, library.ErrNoSuchPressing), errors.Is(err, library.ErrAlreadyRemoved), errors.Is(err, library.ErrNoSuchAlbumHere):
		notFound(w)
	case errors.Is(err, library.ErrAlbumNotIncluded), errors.Is(err, library.ErrEditionPinned), errors.Is(err, library.ErrEditionKept):
		message(w, http.StatusConflict, err.Error())
	default:
		internalError(w, err)
	}
}
