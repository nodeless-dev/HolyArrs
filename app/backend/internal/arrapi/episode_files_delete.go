package arrapi

import (
	"net/http"
	"slices"

	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
)

func (h *handler) deleteEpisodeFile(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r); ok {
		h.deleteEpisodeFiles(w, r, []int64{id})
	}
}

func (h *handler) deleteEpisodeFilesBulk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"episodeFileIds"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.IDs) == 0 || len(in.IDs) > bulkMax {
		message(w, http.StatusBadRequest, "send between 1 and 500 episodeFileIds")
		return
	}
	slices.Sort(in.IDs)
	h.deleteEpisodeFiles(w, r, slices.Compact(in.IDs))
}

func (h *handler) deleteEpisodeFiles(w http.ResponseWriter, r *http.Request, ids []int64) {
	ctx := r.Context()
	if h.DeleteFiles == nil || !h.DeleteFiles(ctx) {
		message(w, http.StatusForbidden, "file deletion through the old-app API is off")
		return
	}
	eps, err := h.episodesForFiles(ctx, ids)
	if err != nil {
		internalError(w, err)
		return
	}
	titles := make(map[int64]int64, len(ids))
	for _, ep := range eps {
		titles[ep.EpisodeFileID] = ep.SeriesID
	}
	selected := make([]library.EpisodeFileRemoval, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || titles[id] == 0 {
			notFound(w)
			return
		}
		selected = append(selected, library.EpisodeFileRemoval{TitleID: titles[id], FileID: id})
	}
	fileDeleteResult(w, h.Library.RemoveEpisodeFiles(ctx, selected, actor(r)))
}
