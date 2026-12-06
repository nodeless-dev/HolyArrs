package arrapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
	"github.com/HolyArrs/holyarrs/app/backend/internal/mediafiles"
	"github.com/HolyArrs/holyarrs/app/backend/internal/metadata"
)

type lidarrArtistEdit struct {
	ID                looseID   `json:"id"`
	Monitored         *bool     `json:"monitored"`
	MonitorNewItems   *string   `json:"monitorNewItems"`
	QualityProfileID  *looseID  `json:"qualityProfileId"`
	MetadataProfileID *looseID  `json:"metadataProfileId"`
	RootFolderPath    string    `json:"rootFolderPath"`
	Path              string    `json:"path"`
	Tags              []looseID `json:"tags"`
}

func (h *handler) lidarrPutArtist(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in lidarrArtistEdit
	if !decode(w, r, &in) {
		return
	}
	if in.ID != 0 && int64(in.ID) != id {
		refuse(w, failure{PropertyName: "Id", ErrorMessage: "artist id must match the address", AttemptedValue: in.ID})
		return
	}
	ctx := r.Context()
	t, err := h.title(ctx, id, "artist")
	if err != nil {
		internalError(w, err)
		return
	}
	if in.MetadataProfileID != nil && *in.MetadataProfileID != 0 && *in.MetadataProfileID != lidarrDefaultMetadataProfileID {
		refuse(w, failure{PropertyName: "MetadataProfileId", ErrorMessage: "no metadata profile has this id", AttemptedValue: *in.MetadataProfileID})
		return
	}
	if h.Library == nil {
		message(w, http.StatusServiceUnavailable, "music library unavailable")
		return
	}
	change := library.TitleChange{}
	if in.Monitored != nil && *in.Monitored != t.KeepUpToDate {
		change.KeepUpToDate = in.Monitored
	}
	if in.MonitorNewItems != nil {
		mode := strings.ToLower(strings.TrimSpace(*in.MonitorNewItems))
		if mode != library.NewAlbumsOf(t.NewPartsPolicy) {
			change.NewAlbums = &mode
		}
	}
	versions, err := h.mainVersions(ctx, []int64{id})
	if err != nil {
		internalError(w, err)
		return
	}
	version := versions[id]
	profile := int64(0)
	if in.QualityProfileID != nil {
		profile = int64(*in.QualityProfileID)
		if profile <= 0 || version.ID == 0 {
			refuse(w, failure{PropertyName: "QualityProfileId", ErrorMessage: "select a music quality profile for the artist", AttemptedValue: profile})
			return
		}
		if profile != version.PickRulesID {
			change.PickRulesID = &profile
		}
	}
	folder, problem, err := h.lidarrArtistFolder(ctx, version, in)
	if err != nil {
		internalError(w, err)
		return
	}
	if problem != nil {
		refuse(w, *problem)
		return
	}
	moveFiles := folder != 0 && queryBool(r, "moveFiles")
	if folder != 0 {
		plans, err := library.PlanMove(ctx, h.Store.Read(), h.Store.Read(), id, folder)
		if err != nil {
			h.lidarrArtistEditError(w, err, profile, in.RootFolderPath)
			return
		}
		for _, plan := range plans {
			if plan.Blocked != "" {
				message(w, http.StatusConflict, "the artist folder cannot be moved safely")
				return
			}
			if !moveFiles && len(plan.Steps) != 0 {
				h.lidarrArtistEditError(w, library.ErrMoveNeedsFiles, profile, in.RootFolderPath)
				return
			}
		}
		if !moveFiles {
			change.LibraryFolderID, change.OnlyEmptyFolderChange = &folder, true
		} else if h.Library.Queue == nil {
			message(w, http.StatusServiceUnavailable, "library jobs unavailable")
			return
		}
	}

	var saveTags []func(*sql.Tx) error
	if in.Tags != nil {
		saveTags = append(saveTags, func(tx *sql.Tx) error {
			return applyTagsTx(tx, []int64{id}, tagIDs(in.Tags), "replace")
		})
	}
	if change != (library.TitleChange{}) || len(saveTags) != 0 {
		if _, err := h.Library.Edit(ctx, id, change, false, actor(r), saveTags...); err != nil {
			h.lidarrArtistEditError(w, err, profile, in.RootFolderPath)
			return
		}
	}
	if moveFiles {
		if _, err := h.Library.Move(ctx, id, folder, true, actor(r)); err != nil {
			h.lidarrArtistEditError(w, err, profile, in.RootFolderPath)
			return
		}
	}
	out, err := h.loadLidarrArtists(ctx, "id = ?", id)
	if err != nil || len(out) == 0 {
		writeLidarrList(w, out, true, err)
		return
	}
	w.Header().Set("Location", "/lidarr/api/v1/artist/"+itoa(id))
	writeJSON(w, http.StatusAccepted, out[0])
}

func (h *handler) lidarrArtistFolder(ctx context.Context, version mediafiles.Version, in lidarrArtistEdit) (int64, *failure, error) {
	root, path := strings.TrimSpace(in.RootFolderPath), strings.TrimSpace(in.Path)
	if root == "" && path == "" {
		return 0, nil, nil
	}
	folders, err := h.folders(ctx)
	if err != nil {
		return 0, nil, err
	}
	var current string
	if folder := folders[version.LibraryFolderID]; folder.Path != "" {
		current = filepath.Join(folder.Path, version.FolderName)
	}
	for _, folder := range folders {
		if folder.Kind != "music" || root != "" && filepath.Clean(root) != filepath.Clean(folder.Path) {
			continue
		}
		if path != "" && filepath.Clean(path) != filepath.Join(folder.Path, version.FolderName) && !(root != "" && filepath.Clean(path) == current) {
			continue
		}
		if folder.ID == version.LibraryFolderID {
			return 0, nil, nil
		}
		if version.FolderName != "" && filepath.IsLocal(version.FolderName) {
			return folder.ID, nil, nil
		}
		break
	}
	field, value := "Path", path
	if root != "" {
		field, value = "RootFolderPath", root
	}
	return 0, &failure{PropertyName: field, AttemptedValue: value, ErrorMessage: "select a configured music folder and keep the artist folder name"}, nil
}

func (h *handler) lidarrArtistEditError(w http.ResponseWriter, err error, profile int64, folder string) {
	switch {
	case errors.Is(err, library.ErrBadNewAlbums):
		refuse(w, failure{PropertyName: "MonitorNewItems", ErrorMessage: err.Error()})
	case errors.Is(err, library.ErrNotMusicRules):
		refuse(w, failure{PropertyName: "QualityProfileId", ErrorMessage: err.Error(), AttemptedValue: profile})
	case errors.Is(err, library.ErrMoveNeedsFiles), errors.Is(err, mediafiles.ErrLookOnly):
		message(w, http.StatusConflict, err.Error())
	case errors.Is(err, library.ErrMoveBlocked):
		message(w, http.StatusConflict, "the artist folder cannot be moved safely")
	default:
		if f, ok := addFailure(err, profile, folder); ok {
			refuse(w, f)
		} else {
			internalError(w, err)
		}
	}
}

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
	if in.MetadataProfileID != 0 && in.MetadataProfileID != lidarrDefaultMetadataProfileID {
		refuse(w, failure{PropertyName: "MetadataProfileId", ErrorMessage: "no metadata profile has this id", AttemptedValue: in.MetadataProfileID})
		return
	}
	if len(in.AddOptions.AlbumsToMonitor) != 0 {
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
