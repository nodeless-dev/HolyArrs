package arrapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/database"
	domain "github.com/HolyArrs/holyarrs/app/backend/internal/core/model"
	"github.com/HolyArrs/holyarrs/app/backend/internal/importer"
	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
)

var errManualAmbiguous = errors.New("this download needs file and episode matching in HolyArrs")

// reviewDownload exposes the same unambiguous single-file import as Review.
// A download ID may be reused by different download clients.
func (h *handler) reviewDownload(ctx context.Context, externalID string) (domain.Download, library.SlotItem, error) {
	var zero domain.Download
	var slot library.SlotItem
	if externalID == "" || len(externalID) > 256 {
		return zero, slot, database.ErrNotFound
	}
	ds, err := database.Select[domain.Download](ctx, h.Store.Read(), "downloads",
		"external_id = ? AND state IN ('finished', 'seeding')", externalID)
	if err != nil {
		return zero, slot, err
	}
	kind := h.sideKind()
	if kind == "show" {
		kind = "episode"
	}
	var found domain.Download
	for _, d := range ds {
		if len(d.SlotIDs) == 0 {
			continue
		}
		items, err := library.SlotItems(ctx, h.Store.Read(), d.SlotIDs)
		if err != nil {
			return zero, slot, err
		}
		for _, x := range items {
			if x.ItemKind != kind {
				continue
			}
			if found.ID != 0 || len(d.SlotIDs) != 1 {
				return zero, slot, errManualAmbiguous
			}
			found, slot = d, x
		}
	}
	if found.ID == 0 {
		return zero, slot, database.ErrNotFound
	}
	return found, slot, nil
}

func (h *handler) reviewImporter() *importer.Importer {
	if h.ReviewImporter != nil {
		return h.ReviewImporter()
	}
	return &importer.Importer{Store: h.Store}
}

func (h *handler) manualImportFiles(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d, slot, err := h.reviewDownload(ctx, query(r, "downloadId"))
	if errors.Is(err, errManualAmbiguous) {
		message(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	src := h.reviewImporter().ReviewFile(ctx, d.ID)
	if src == "" {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	fi, err := os.Stat(src)
	if err != nil {
		internalError(w, err)
		return
	}
	name := filepath.Base(src)
	row := map[string]any{"id": d.ID, "name": name, "path": src, "relativePath": name,
		"size": fi.Size(), "downloadId": d.ExternalID, "quality": qualityOfRelease(h.side, name),
		"languages": []any{}, "rejections": []any{}}
	if h.side == "radarr" {
		ms, err := h.loadMovies(ctx, false, "id = ?", slot.TitleID)
		if err != nil {
			internalError(w, err)
			return
		}
		if len(ms) != 1 {
			notFound(w)
			return
		}
		row["movie"] = ms[0]
	} else {
		ss, err := h.seriesByID(ctx, []int64{slot.TitleID})
		if err != nil {
			internalError(w, err)
			return
		}
		eps, err := h.episodesWhere(ctx, "id = ?", slot.ItemID)
		if err != nil {
			internalError(w, err)
			return
		}
		if _, ok := ss[slot.TitleID]; !ok || len(eps) != 1 {
			notFound(w)
			return
		}
		row["series"], row["episodes"], row["releaseType"] = ss[slot.TitleID], eps, "singleEpisode"
	}
	writeJSON(w, http.StatusOK, []any{row})
}

func (h *handler) manualImport(w http.ResponseWriter, r *http.Request, raw []byte) {
	var in struct {
		Files []struct {
			Path       string
			DownloadID string
			MovieID    int64
			SeriesID   int64
			EpisodeIDs []int64
		}
	}
	if err := json.Unmarshal(raw, &in); err != nil || len(in.Files) != 1 {
		message(w, http.StatusBadRequest, "send the one file offered for this download")
		return
	}
	ctx := r.Context()
	f := in.Files[0]
	d, slot, err := h.reviewDownload(ctx, f.DownloadID)
	if errors.Is(err, errManualAmbiguous) {
		message(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if (h.side == "radarr" && f.MovieID != slot.TitleID) ||
		(h.side == "sonarr" && (f.SeriesID != slot.TitleID || len(f.EpisodeIDs) != 1 || f.EpisodeIDs[0] != slot.ItemID)) {
		message(w, http.StatusBadRequest, "the selected title or episode does not match this download")
		return
	}
	result, err := h.reviewImporter().ImportPickedReviewFile(ctx, slot.SlotID, d.ID, f.Path, actor(r))
	if err != nil {
		internalError(w, err)
		return
	}
	if result.Outcome != "placed" {
		message(w, http.StatusConflict, result.Error)
		return
	}
	rec := h.commandRecord(ctx, nil, "ManualImport", map[string]any{"name": "ManualImport"})
	w.Header().Set("Location", "/"+h.side+"/api/v3/command/"+itoa(rec.ID))
	writeJSON(w, http.StatusCreated, rec)
}
