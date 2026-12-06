package arrapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
	"github.com/HolyArrs/holyarrs/app/backend/internal/mediafiles"
	"github.com/HolyArrs/holyarrs/app/backend/internal/metadata"
)

func (h *handler) lidarrArtistLookup(w http.ResponseWriter, r *http.Request) {
	term := strings.TrimSpace(query(r, "term"))
	out := []map[string]any{}
	if term == "" {
		writeJSON(w, http.StatusOK, out)
		return
	}
	if h.Library == nil {
		message(w, http.StatusServiceUnavailable, "music library unavailable")
		return
	}
	ctx := r.Context()
	results, err := h.Library.LookupArtists(ctx, term)
	if err != nil {
		lidarrArtistError(w, err)
		return
	}
	naming, err := mediafiles.ReadNaming(ctx, h.Store.Read())
	if err != nil {
		internalError(w, err)
		return
	}
	for _, artist := range results {
		status := "continuing"
		if artist.Status == "ended" {
			status = "ended"
		}
		sortName := artist.SortName
		if sortName == "" {
			sortName = library.SortName(artist.Name)
		}
		out = append(out, map[string]any{
			"id": 0, "artistName": artist.Name, "foreignArtistId": artist.MBID, "mbId": artist.MBID,
			"status": status, "ended": status == "ended", "artistType": artist.Type, "disambiguation": artist.Disambiguation,
			"cleanName": cleanTitle(artist.Name), "sortName": sortName, "folder": mediafiles.ArtistFolder(naming, mediafiles.TrackFacts{Artist: artist.Name}),
			"images": []image{}, "genres": []string{}, "links": []any{}, "tags": []int64{},
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) lidarrAddArtist(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ForeignArtistID   string    `json:"foreignArtistId"`
		MBID              string    `json:"mbId"`
		RootFolderPath    string    `json:"rootFolderPath"`
		QualityProfileID  int64     `json:"qualityProfileId"`
		MetadataProfileID int64     `json:"metadataProfileId"`
		Monitored         *bool     `json:"monitored"`
		MonitorNewItems   string    `json:"monitorNewItems"`
		Tags              []looseID `json:"tags"`
		AddOptions        struct {
			Monitor                string
			Monitored              *bool
			SearchForMissingAlbums bool
			AlbumsToMonitor        []string
		} `json:"addOptions"`
	}
	if !decode(w, r, &in) {
		return
	}
	mbid := strings.ToLower(strings.TrimSpace(in.ForeignArtistID))
	if mbid == "" {
		mbid = strings.ToLower(strings.TrimSpace(in.MBID))
	}
	if !metadata.ValidMBID(mbid) {
		refuse(w, failure{PropertyName: "ForeignArtistId", ErrorMessage: "send the artist's MusicBrainz id", AttemptedValue: mbid})
		return
	}
	if in.MetadataProfileID != 0 || len(in.AddOptions.AlbumsToMonitor) != 0 {
		message(w, http.StatusUnprocessableEntity, "use the default metadata rules and an album monitoring mode")
		return
	}
	if h.Library == nil || h.Library.Queue == nil {
		message(w, http.StatusServiceUnavailable, "music library unavailable")
		return
	}
	ctx := r.Context()
	folder, ok := h.folderByPath(ctx, in.RootFolderPath)
	if !ok {
		refuse(w, failure{PropertyName: "RootFolderPath", ErrorMessage: "no music Library folder has this path", AttemptedValue: in.RootFolderPath})
		return
	}
	monitored := in.Monitored
	if monitored == nil {
		monitored = in.AddOptions.Monitored
	}
	opt := library.ArtistAddOptions{
		LibraryFolderID: folder, PickRulesID: in.QualityProfileID, KeepUpToDate: monitored,
		Albums: strings.ToLower(in.AddOptions.Monitor), NewAlbums: strings.ToLower(in.MonitorNewItems), SearchAfter: in.AddOptions.SearchForMissingAlbums,
	}
	id, _, err := h.Library.AddArtist(ctx, mbid, opt, actor(r))
	if err != nil {
		if f, ok := addFailure(err, in.QualityProfileID, in.RootFolderPath); ok {
			refuse(w, f)
		} else {
			lidarrArtistError(w, err)
		}
		return
	}
	if err := linkTags(ctx, h.Store, id, tagIDs(in.Tags)); err != nil {
		internalError(w, err)
		return
	}
	out, err := h.loadLidarrArtists(ctx, "id = ?", id)
	if err != nil {
		internalError(w, err)
		return
	}
	if len(out) == 0 {
		notFound(w)
		return
	}
	w.Header().Set("Location", "/lidarr/api/v1/artist/"+itoa(id))
	writeJSON(w, http.StatusCreated, out[0])
}

func lidarrArtistError(w http.ResponseWriter, err error) {
	var duplicate *library.ArtistAlreadyAddedError
	switch {
	case errors.As(err, &duplicate), errors.Is(err, library.ErrArtistNeverAdd):
		refuse(w, failure{PropertyName: "ForeignArtistId", ErrorMessage: err.Error()})
	case errors.Is(err, metadata.ErrArtistNotFound):
		notFound(w)
	case errors.Is(err, library.ErrSearchFilling), errors.Is(err, library.ErrNoMusicSource), errors.Is(err, metadata.ErrMusicBusy):
		message(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, metadata.ErrMusicUnavailable):
		message(w, http.StatusBadGateway, metadata.ErrMusicUnavailable.Error())
	case errors.Is(err, library.ErrBadAlbumChoice), errors.Is(err, library.ErrBadNewAlbums):
		refuse(w, failure{PropertyName: "AddOptions", ErrorMessage: err.Error()})
	case errors.Is(err, library.ErrNotMusicRules):
		refuse(w, failure{PropertyName: "QualityProfileId", ErrorMessage: err.Error()})
	case errors.Is(err, library.ErrNoMusicFolder), errors.Is(err, library.ErrNotMusicFolder):
		refuse(w, failure{PropertyName: "RootFolderPath", ErrorMessage: err.Error()})
	default:
		internalError(w, err)
	}
}
