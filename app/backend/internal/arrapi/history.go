package arrapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/database"
	"github.com/HolyArrs/holyarrs/app/backend/internal/core/releasename"
	"github.com/HolyArrs/holyarrs/app/backend/internal/downloads"
	"github.com/HolyArrs/holyarrs/app/backend/internal/importer"
	"github.com/HolyArrs/holyarrs/app/backend/internal/mediafiles"
	"github.com/HolyArrs/holyarrs/app/backend/internal/sources"
)

// The calls below are the ones phone apps such as Helmarr make for their
// History, disk and episode-file screens.

// historyKinds maps the Events a History row is made from to the old apps'
// event types. Other Events have no row there.
var historyKinds = map[string]string{
	"download_sent":      "grabbed",
	"import_done":        "downloadFolderImported",
	"import_partly_done": "downloadFolderImported",
	"download_failed":    "downloadFailed",
	"import_failed":      "downloadFailed",
	"renamed":            "fileRenamed", // side-specific name set in historyType
}

func historyType(side, kind string) string {
	if side == "lidarr" {
		switch kind {
		case "renamed":
			return "trackFileRenamed"
		case "import_done":
			return "downloadImported"
		case "import_partly_done":
			return "albumImportIncomplete"
		}
	}
	t := historyKinds[kind]
	if t == "fileRenamed" {
		if side == "sonarr" {
			return "episodeFileRenamed"
		}
		return "movieFileRenamed"
	}
	return t
}

// historyRow is one History row as the old apps answer it.
type historyRow struct {
	ID                  int64          `json:"id"`
	EpisodeID           int64          `json:"episodeId,omitempty"`
	SeriesID            int64          `json:"seriesId,omitempty"`
	MovieID             int64          `json:"movieId,omitempty"`
	SourceTitle         string         `json:"sourceTitle"`
	Languages           []language     `json:"languages"`
	Quality             map[string]any `json:"quality"`
	CustomFormats       []any          `json:"customFormats"`
	CustomFormatScore   int            `json:"customFormatScore"`
	QualityCutoffNotMet bool           `json:"qualityCutoffNotMet"`
	Date                utc            `json:"date"`
	DownloadID          string         `json:"downloadId,omitempty"`
	EventType           string         `json:"eventType"`
	Data                map[string]any `json:"data"`
	Episode             *episode       `json:"episode,omitempty"`
	Series              *series        `json:"series,omitempty"`
	Movie               *movie         `json:"movie,omitempty"`
	ArtistID            int64          `json:"artistId,omitempty"`
	AlbumID             *int64         `json:"albumId,omitempty"`
	TrackID             *int64         `json:"trackId,omitempty"`
	Artist              map[string]any `json:"artist,omitempty"`
	Album               map[string]any `json:"album,omitempty"`
	Track               map[string]any `json:"track,omitempty"`
}

// historyMax caps how many Events one History answer reads. The old apps
// page through history, and phone apps ask for at most a few hundred rows.
const historyMax = 5000

// history pages this side's download and import Events, newest first.
func (h *handler) history(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := pagingOf(r)
	if query(r, "pageSize") == "" {
		p.size = 10
	}
	if query(r, "sortDirection") == "" {
		p.asc, p.word = false, "descending"
	}
	rows, err := h.historyRows(ctx)
	if err != nil {
		internalError(w, err)
		return
	}
	if p.asc {
		slices.Reverse(rows)
	}
	if h.side == "lidarr" {
		h.lidarrHistory(w, r, rows, p)
		return
	}
	if v := query(r, "eventType"); v != "" {
		rows = slices.DeleteFunc(rows, func(x historyRow) bool {
			return !strings.EqualFold(x.EventType, v) && v != historyNumber(h.side, x.EventType)
		})
	}
	if ids := idsParam(r, "episodeId"); len(ids) > 0 {
		rows = slices.DeleteFunc(rows, func(x historyRow) bool { return !slices.Contains(ids, x.EpisodeID) })
	}
	if ids := idsParam(r, "movieIds"); len(ids) > 0 {
		rows = slices.DeleteFunc(rows, func(x historyRow) bool { return !slices.Contains(ids, x.MovieID) })
	}
	from := min((p.page-1)*p.size, len(rows))
	to := min(from+p.size, len(rows))
	page := rows[from:to]
	if err := h.historyInclude(ctx, r, page); err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": p.page, "pageSize": p.size, "sortKey": "date", "sortDirection": p.word,
		"totalRecords": len(rows), "records": page})
}

// historyNumber is the number the old apps also accept for an event type.
func historyNumber(side, t string) string {
	n := map[string]int{"grabbed": 1, "downloadFolderImported": 3, "downloadFailed": 4}[t]
	switch t {
	case "episodeFileRenamed", "movieFileRenamed", "trackFileRenamed":
		n = 6
	case "trackFileImported":
		n = 3
	case "albumImportIncomplete":
		n = 7
	case "downloadImported":
		n = 8
	}
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// historyRows reads this side's rows, newest first.
func (h *handler) historyRows(ctx context.Context) ([]historyRow, error) {
	kind := map[string]string{"sonarr": "show", "radarr": "movie", "lidarr": "artist"}[h.side]
	db := h.Store.Read()
	kinds, err := mediafiles.TitleKinds(ctx, db)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(historyKinds))
	for k := range historyKinds {
		keys = append(keys, k)
	}
	var titleIDs []int64
	for id, titleKind := range kinds {
		if titleKind == kind {
			titleIDs = append(titleIDs, id)
		}
	}
	evs, err := h.Store.TitleEventsOfKinds(ctx, titleIDs, keys, historyMax)
	if err != nil {
		return nil, err
	}
	// Episodes come from the Event's Slot.
	var slots []int64
	for _, e := range evs {
		if e.SlotID != nil {
			slots = append(slots, *e.SlotID)
		}
		if kind == "artist" {
			slots = append(slots, int64sOf(e.Data["placed_slot_ids"])...)
			slots = append(slots, int64sOf(e.Data["slot_ids"])...)
		}
	}
	items, err := mediafiles.SlotItems(ctx, db, slots)
	if err != nil {
		return nil, err
	}
	var tracks map[int64]mediafiles.Item
	if kind == "artist" && len(items) != 0 {
		ids := make([]int64, 0, len(items))
		for _, id := range items {
			ids = append(ids, id)
		}
		list, err := database.Select[mediafiles.Item](ctx, db, "items", "kind = 'track' AND id IN "+idList(ids))
		if err != nil {
			return nil, err
		}
		tracks = make(map[int64]mediafiles.Item, len(list))
		for _, item := range list {
			tracks[item.ID] = item
		}
	}
	var dls []int64
	for _, e := range evs {
		if e.DownloadID != nil {
			dls = append(dls, *e.DownloadID)
		}
	}
	// What was read before a failure still shows; the rest goes without.
	downloadIDs, _ := downloads.ExternalIDs(ctx, db, dls)
	// The release each send came from, for the details Sonarr keeps.
	var relIDs []int64
	for _, e := range evs {
		if id := int64Of(e.Data["release_id"]); id > 0 {
			relIDs = append(relIDs, id)
		}
	}
	facts, _ := sources.ReleaseFactsOf(ctx, db, relIDs)
	rels := map[int64]historyRelease{}
	for id, f := range facts {
		rels[id] = historyRelease{size: strconv.FormatInt(f.Size, 10), protocol: arrProtocol(f.Protocol), published: f.PublishedAt, hash: f.InfoHash,
			indexer: f.SourceName, info: f.InfoURL}
	}
	out := []historyRow{}
	for _, e := range evs {
		row := historyRow{ID: e.ID, Date: utc(e.At), EventType: historyType(h.side, e.Kind), Languages: []language{}, CustomFormats: []any{},
			Data: map[string]any{}}
		switch kind {
		case "show":
			row.SeriesID = *e.TitleID
			if e.SlotID != nil {
				row.EpisodeID = items[*e.SlotID]
			}
		case "artist":
			row.ArtistID = *e.TitleID
			row.AlbumID, row.TrackID = ptr(int64(0)), ptr(int64(0))
			album := int64Of(e.Data["album_id"])
			if album == 0 {
				album = int64Of(e.Data["part_id"])
			}
			// A direct slot can identify a track. A download or grouped
			// import can identify an album without naming a single track.
			var candidates []int64
			if e.SlotID != nil {
				candidates = append(candidates, *e.SlotID)
			}
			candidates = append(candidates, int64sOf(e.Data["placed_slot_ids"])...)
			candidates = append(candidates, int64sOf(e.Data["slot_ids"])...)
			for _, slot := range candidates {
				track, found := tracks[items[slot]]
				if !found || track.TitleID != row.ArtistID || track.PartID == nil {
					continue
				}
				if album == 0 {
					album = *track.PartID
				}
				if e.SlotID != nil && e.DownloadID == nil && *e.SlotID == slot && album == *track.PartID {
					row.TrackID = ptr(track.ID)
					if e.Kind == "import_done" {
						row.EventType = "trackFileImported"
					}
				}
				break
			}
			row.AlbumID = ptr(album)
		default:
			row.MovieID = *e.TitleID
		}
		name, _ := e.Data["release"].(string)
		if name == "" {
			name = e.Summary
		}
		row.SourceTitle = name
		row.Quality = qualityOfRelease(h.side, name)
		if e.DownloadID != nil {
			row.DownloadID = strings.ToUpper(downloadIDs[*e.DownloadID])
		}
		historyData(row.Data, e, name, rels[int64Of(e.Data["release_id"])])
		out = append(out, row)
	}
	return out, nil
}

func (h *handler) lidarrHistory(w http.ResponseWriter, r *http.Request, rows []historyRow, p paging) {
	filters, err := lidarrQueryIDs(r, "artistId", "artistIds", "albumId", "quality")
	if err != nil {
		message(w, http.StatusBadRequest, err.Error())
		return
	}
	artist := r.URL.Path == "/history/artist"
	since := r.URL.Path == "/history/since"
	date, hasDate := queryTime(r, "date")
	if artist && len(filters["artistId"]) != 1 {
		message(w, http.StatusBadRequest, "send an artistId")
		return
	}
	if since && !hasDate {
		message(w, http.StatusBadRequest, "send a valid date")
		return
	}
	artistIDs := filters["artistIds"]
	if artist {
		id := filters["artistId"][0]
		if _, err := h.title(r.Context(), id, "artist"); err != nil {
			if errors.Is(err, database.ErrNotFound) {
				notFound(w)
			} else {
				internalError(w, err)
			}
			return
		}
		artistIDs = []int64{id}
	}
	albums, qualities := filters["albumId"], filters["quality"]
	downloadID := query(r, "downloadId")
	var eventTypes []string
	for name, values := range r.URL.Query() {
		if strings.EqualFold(name, "eventType") {
			eventTypes = append(eventTypes, values...)
		}
	}
	rows = slices.DeleteFunc(rows, func(row historyRow) bool {
		if len(eventTypes) != 0 && !slices.ContainsFunc(eventTypes, func(eventType string) bool {
			return strings.EqualFold(row.EventType, eventType) || historyNumber(h.side, row.EventType) == eventType
		}) {
			return true
		}
		quality := row.Quality["quality"].(lidarrQuality)
		return len(artistIDs) != 0 && !slices.Contains(artistIDs, row.ArtistID) ||
			len(albums) != 0 && !slices.Contains(albums, *row.AlbumID) ||
			len(qualities) != 0 && !slices.Contains(qualities, int64(quality.ID)) ||
			downloadID != "" && !strings.EqualFold(row.DownloadID, downloadID) ||
			since && time.Time(row.Date).Before(date)
	})
	total := len(rows)
	if !artist && !since {
		from := int(min(int64(p.page-1)*int64(p.size), int64(total)))
		rows = rows[from:min(from+p.size, total)]
	}
	if err := h.lidarrHistoryInclude(r, rows); err != nil {
		internalError(w, err)
		return
	}
	if artist || since {
		writeJSON(w, http.StatusOK, rows)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"page": p.page, "pageSize": p.size, "sortKey": "date", "sortDirection": p.word,
		"totalRecords": total, "records": rows})
}

func (h *handler) lidarrHistoryInclude(r *http.Request, rows []historyRow) error {
	includeArtist, includeAlbum, includeTrack := queryBool(r, "includeArtist"), queryBool(r, "includeAlbum"), queryBool(r, "includeTrack")
	var artistIDs, albumIDs, trackIDs []int64
	for _, row := range rows {
		if includeArtist {
			artistIDs = append(artistIDs, row.ArtistID)
		}
		if includeAlbum && *row.AlbumID != 0 {
			albumIDs = append(albumIDs, *row.AlbumID)
		}
		if includeTrack && *row.TrackID != 0 {
			trackIDs = append(trackIDs, *row.TrackID)
		}
	}
	ctx := r.Context()
	artists, albums, err := h.lidarrRelated(ctx, artistIDs, albumIDs)
	if err != nil {
		return err
	}
	var tracks map[int64]map[string]any
	if len(trackIDs) != 0 {
		slices.Sort(trackIDs)
		tracks, err = lidarrRowsByID(h.loadLidarrTracks(ctx, "id IN "+idList(slices.Compact(trackIDs))))
		if err != nil {
			return err
		}
	}
	for i := range rows {
		row := &rows[i]
		row.Artist, row.Album, row.Track = artists[row.ArtistID], albums[*row.AlbumID], tracks[*row.TrackID]
	}
	return nil
}

// historyRelease is what History tells of the release a send came from.
type historyRelease struct{ size, protocol, published, hash, indexer, info string }

// historyData fills a row's data the way the old apps do: every value is
// text, and only what HolyArrs knows is there.
func historyData(d map[string]any, e database.Event, release string, r historyRelease) {
	set := func(k, v string) {
		if v != "" {
			d[k] = v
		}
	}
	str := func(k string) string { s, _ := e.Data[k].(string); return s }
	set("downloadClient", str("downloader"))
	set("downloadClientName", str("downloader"))
	set("reason", str("reason"))
	set("releaseGroup", releasename.Parse(release, releasename.Hints{}).Group.Value)
	set("size", r.size)
	set("protocol", r.protocol)
	set("publishedDate", r.published)
	set("torrentInfoHash", r.hash)
	set("indexer", r.indexer)
	set("nzbInfoUrl", r.info)
	switch e.Kind {
	case "import_done", "import_partly_done":
		set("droppedPath", str("from"))
		if ps, ok := e.Data["paths"].([]any); ok && len(ps) > 0 {
			p, _ := ps[0].(string)
			set("importedPath", p)
		}
	case "download_failed", "import_failed":
		set("message", e.Summary)
	}
}

// qualityOfRelease names a release's quality the way mediaFileOf names a
// file's, from what the release name says.
func qualityOfRelease(side, name string) map[string]any {
	if side == "lidarr" {
		music := releasename.Parse(name, releasename.Hints{Music: true}).Music
		return lidarrQualityModel(lidarrFileQuality(music))
	}
	p := releasename.Parse(name, releasename.Hints{})
	return fullQuality(side, qualityName(p.Source.Value, p.Resolution.Value), p.Resolution.Value)
}

// historyInclude fills the episode, series or movie of each row when the
// caller asks for them.
func (h *handler) historyInclude(ctx context.Context, r *http.Request, rows []historyRow) error {
	if h.side == "radarr" {
		if !queryBool(r, "includeMovie") {
			return nil
		}
		cache := map[int64]*movie{}
		for i := range rows {
			id := rows[i].MovieID
			if _, ok := cache[id]; !ok {
				m, found, err := h.oneMovie(ctx, id, false)
				if err != nil {
					return err
				}
				if found {
					cache[id] = &m
				} else {
					cache[id] = nil
				}
			}
			rows[i].Movie = cache[id]
		}
		return nil
	}
	if queryBool(r, "includeSeries") {
		var ids []int64
		for _, x := range rows {
			ids = append(ids, x.SeriesID)
		}
		by, err := h.seriesByID(ctx, ids)
		if err != nil {
			return err
		}
		for i := range rows {
			if s, ok := by[rows[i].SeriesID]; ok {
				rows[i].Series = &s
			}
		}
	}
	if queryBool(r, "includeEpisode") {
		var ids []int64
		for _, x := range rows {
			if x.EpisodeID > 0 {
				ids = append(ids, x.EpisodeID)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		eps, err := h.episodesWhere(ctx, "id IN "+idList(ids))
		if err != nil {
			return err
		}
		by := map[int64]episode{}
		for _, e := range eps {
			by[e.ID] = e
		}
		for i := range rows {
			if e, ok := by[rows[i].EpisodeID]; ok {
				rows[i].Episode = &e
			}
		}
	}
	return nil
}

// eachRow runs a query and hands each row to f.
func eachRow(ctx context.Context, db *sql.DB, q string, f func(*sql.Rows) error, args ...any) error {
	rs, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		if err := f(rs); err != nil {
			return err
		}
	}
	return rs.Err()
}

// diskSpace lists the disks under this side's Library folders, once each.
func (h *handler) diskSpace(w http.ResponseWriter, r *http.Request) {
	fs, err := database.Select[mediafiles.LibraryFolder](r.Context(), h.Store.Read(), "library_folders", "kind = ? ORDER BY id", h.folderKind())
	if err != nil {
		internalError(w, err)
		return
	}
	out := []map[string]any{}
	seen := map[[2]int64]bool{}
	for _, f := range fs {
		free, total := importer.FreeSpace(f.Path), importer.DiskSize(f.Path)
		if free < 0 || total < 0 {
			continue
		}
		key := [2]int64{free, total}
		if seen[key] { // the same disk under another folder
			continue
		}
		seen[key] = true
		out = append(out, map[string]any{"id": len(out) + 1, "path": f.Path, "label": f.Path, "freeSpace": free, "totalSpace": total})
	}
	writeJSON(w, http.StatusOK, out)
}

// customFilters answers that no saved filters exist; HolyArrs keeps its
// own in the page address.
func (h *handler) customFilters(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, []any{})
}

// episodeFiles lists files of a show's main Version, or files by id.
func (h *handler) episodeFiles(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ids := idsParam(r, "episodeFileIds")
	var eps []episode
	var err error
	switch {
	case query(r, "seriesId") != "":
		var t mediafiles.Title
		t, err = h.title(ctx, atoi64(query(r, "seriesId")), "show")
		if err == nil {
			eps, err = h.episodesWhere(ctx, "title_id = ?", t.ID)
		}
	case len(ids) > 0:
		eps, err = h.episodesForFiles(ctx, ids)
	default:
		message(w, http.StatusBadRequest, "send seriesId or episodeFileIds")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	out, err := h.episodeFilesOf(ctx, eps, ids)
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) episodeFile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	ids := []int64{id}
	eps, err := h.episodesForFiles(ctx, ids)
	if err != nil {
		internalError(w, err)
		return
	}
	out, err := h.episodeFilesOf(ctx, eps, ids)
	switch {
	case err != nil:
		internalError(w, err)
	case len(out) == 0:
		notFound(w)
	default:
		writeJSON(w, http.StatusOK, out[0])
	}
}

func (h *handler) episodesForFiles(ctx context.Context, ids []int64) ([]episode, error) {
	return h.episodesWhere(ctx, "id IN (SELECT item_id FROM slots WHERE file_id IN "+idList(ids)+")")
}

func (h *handler) episodeFilesOf(ctx context.Context, eps []episode, ids []int64) ([]mediaFile, error) {
	if len(ids) > 0 {
		eps = slices.DeleteFunc(eps, func(e episode) bool { return !slices.Contains(ids, e.EpisodeFileID) })
	}
	if err := h.withFiles(ctx, eps); err != nil {
		return nil, err
	}
	out := []mediaFile{}
	seen := map[int64]bool{}
	for _, e := range eps {
		if e.EpisodeFile == nil || seen[e.EpisodeFile.ID] {
			continue
		}
		seen[e.EpisodeFile.ID] = true
		out = append(out, *e.EpisodeFile)
	}
	return out, nil
}
