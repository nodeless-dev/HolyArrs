package arrapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/database"
	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
	"github.com/HolyArrs/holyarrs/app/backend/internal/mediafiles"
)

func (h *handler) movieExtraFiles(w http.ResponseWriter, r *http.Request) {
	id := atoi64(query(r, "movieId"))
	if id <= 0 {
		message(w, http.StatusBadRequest, "send movieId")
		return
	}
	ctx := r.Context()
	t, err := h.title(ctx, id, "movie")
	if err != nil {
		internalError(w, err)
		return
	}
	db := h.Store.Read()
	versions, err := database.Select[mediafiles.Version](ctx, db, "versions", "title_id = ? AND is_main = 1", t.ID)
	if err != nil {
		internalError(w, err)
		return
	}
	if len(versions) == 0 {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	v := versions[0]
	files, err := database.Select[mediafiles.File](ctx, db, "files",
		"version_id = ? AND state = 'present' AND role != 'main' ORDER BY id", v.ID)
	if err != nil {
		internalError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(files))
	for _, f := range files {
		kind := "other"
		switch f.Role {
		case "subtitle":
			kind = "subtitle"
		case "info":
			kind = "metadata"
		}
		out = append(out, map[string]any{"id": f.ID, "movieId": id, "relativePath": strings.TrimPrefix(f.RelativePath, v.FolderName+"/"), "type": kind})
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) deleteMovieFile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if h.DeleteFiles == nil || !h.DeleteFiles(ctx) {
		message(w, http.StatusForbidden, "file deletion through the old-app API is off")
		return
	}
	ids, err := mediafiles.MoviesOfFiles(ctx, h.Store.Read(), []int64{id})
	if err != nil {
		internalError(w, err)
		return
	}
	files, err := h.movieFilesOf(r, ids, []int64{id})
	if err != nil {
		internalError(w, err)
		return
	}
	if len(files) == 0 {
		notFound(w)
		return
	}
	_, err = h.Library.RemoveFileOf(ctx, ids[0], id, library.RemoveChoice{DeleteFiles: true}, true, actor(r))
	fileDeleteResult(w, err)
}

func fileDeleteResult(w http.ResponseWriter, err error) {
	var kept library.ErrFileKept
	switch {
	case errors.Is(err, library.ErrProtectedFile), errors.As(err, &kept):
		message(w, http.StatusConflict, err.Error())
	case errors.Is(err, library.ErrNoSuchFile), errors.Is(err, library.ErrAlreadyRemoved), errors.Is(err, library.ErrNotEpisodeFile):
		notFound(w)
	case err != nil:
		internalError(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{})
	}
}
