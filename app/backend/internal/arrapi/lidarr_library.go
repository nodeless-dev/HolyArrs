package arrapi

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/database"
	domain "github.com/HolyArrs/holyarrs/app/backend/internal/core/model"
	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
	"github.com/HolyArrs/holyarrs/app/backend/internal/mediafiles"
	"github.com/HolyArrs/holyarrs/app/backend/internal/metadata"
)

type musicStatistics struct {
	AlbumCount     *int    `json:"albumCount,omitempty"`
	TrackCount     int     `json:"trackCount"`
	TotalTracks    int     `json:"totalTrackCount"`
	TrackFileCount int     `json:"trackFileCount"`
	SizeOnDisk     int64   `json:"sizeOnDisk"`
	Percent        float64 `json:"percentOfTracks"`
}

func (s musicStatistics) withPercent() musicStatistics {
	if s.TrackCount != 0 {
		s.Percent = 100 * float64(s.TrackFileCount) / float64(s.TrackCount)
	}
	return s
}

func (h *handler) lidarrRelated(ctx context.Context, artistIDs, albumIDs []int64) (artists, albums map[int64]map[string]any, err error) {
	if len(artistIDs) != 0 {
		slices.Sort(artistIDs)
		artists, err = lidarrRowsByID(h.loadLidarrArtists(ctx, "id IN "+idList(slices.Compact(artistIDs))))
		if err != nil {
			return nil, nil, err
		}
	}
	if len(albumIDs) != 0 {
		slices.Sort(albumIDs)
		albums, err = lidarrRowsByID(h.loadLidarrAlbums(ctx, false, "id IN "+idList(slices.Compact(albumIDs))))
	}
	return artists, albums, err
}

func lidarrRowsByID(rows []map[string]any, err error) (map[int64]map[string]any, error) {
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]map[string]any, len(rows))
	for _, row := range rows {
		byID[row["id"].(int64)] = row
	}
	return byID, nil
}

func (h *handler) lidarrArtists(w http.ResponseWriter, r *http.Request) {
	where, args := "1 = 1", []any{}
	single := r.PathValue("id") != ""
	switch {
	case single:
		n, ok := pathID(w, r)
		if !ok {
			return
		}
		where, args = "id = ?", []any{n}
	case query(r, "mbId") != "":
		mbid := strings.ToLower(query(r, "mbId"))
		if !metadata.ValidMBID(mbid) {
			message(w, http.StatusBadRequest, "invalid mbId")
			return
		}
		where, args = "lower(json_extract(source_ids, '$.musicbrainz')) = ?", []any{mbid}
	}
	artists, err := h.loadLidarrArtists(r.Context(), where, args...)
	writeLidarrList(w, artists, single, err)
}

func (h *handler) loadLidarrArtists(ctx context.Context, where string, args ...any) ([]map[string]any, error) {
	db := h.Store.Read()
	titles, err := database.Select[mediafiles.Title](ctx, db, "titles", "kind = 'artist' AND state != 'removed' AND "+where+" ORDER BY sort_name, id", args...)
	out := make([]map[string]any, 0, len(titles))
	if err != nil || len(titles) == 0 {
		return out, err
	}
	ids := make([]int64, 0, len(titles))
	for _, t := range titles {
		ids = append(ids, t.ID)
	}
	versions, err := h.mainVersions(ctx, ids)
	if err != nil {
		return nil, err
	}
	folders, err := h.folders(ctx)
	if err != nil {
		return nil, err
	}
	tags, err := tagsOf(ctx, db, ids)
	if err != nil {
		return nil, err
	}
	encoded, _ := json.Marshal(ids)
	albums, err := database.Select[mediafiles.Part](ctx, db, "parts", "kind = 'album' AND user_removed = 0 AND title_id IN (SELECT value FROM json_each(?)) ORDER BY release_date, id", string(encoded))
	if err != nil {
		return nil, err
	}
	stats, err := h.lidarrAlbumStats(ctx, albums)
	if err != nil {
		return nil, err
	}
	totals := make(map[int64]musicStatistics, len(titles))
	counts := make(map[int64]int, len(titles))
	next, last := map[int64]mediafiles.Part{}, map[int64]mediafiles.Part{}
	now := h.now()
	for _, a := range albums {
		s, total := stats[a.ID], totals[a.TitleID]
		counts[a.TitleID]++
		total.TrackCount += s.TrackCount
		total.TotalTracks += s.TotalTracks
		total.TrackFileCount += s.TrackFileCount
		total.SizeOnDisk += s.SizeOnDisk
		totals[a.TitleID] = total
		if a.ReleaseDate == nil {
			continue
		}
		if a.ReleaseDate.After(now) {
			if _, found := next[a.TitleID]; !found {
				next[a.TitleID] = a
			}
		} else {
			last[a.TitleID] = a
		}
	}
	for _, t := range titles {
		version := versions[t.ID]
		root := folders[version.LibraryFolderID].Path
		artistPath := ""
		if root != "" && version.FolderName != "" {
			artistPath = filepath.Join(root, version.FolderName)
		}
		status := "continuing"
		if t.Status == "ended" {
			status = "ended"
		}
		artistStats := totals[t.ID].withPercent()
		artistStats.AlbumCount = ptr(counts[t.ID])
		mbid := t.SourceIDs["musicbrainz"]
		artistTags := tags[t.ID]
		if artistTags == nil {
			artistTags = []int64{}
		}
		artist := map[string]any{
			"id": t.ID, "artistName": t.Name, "foreignArtistId": mbid, "mbId": mbid,
			"status": status, "ended": status == "ended", "overview": stringValue(t.Overview),
			"artistType": stringValue(t.ArtistType), "disambiguation": stringValue(t.Disambiguation),
			"sortName": t.SortName, "cleanName": cleanTitle(t.Name), "added": utc(t.CreatedAt),
			"monitored": t.KeepUpToDate, "monitorNewItems": library.NewAlbumsOf(t.NewPartsPolicy), "qualityProfileId": version.PickRulesID,
			"metadataProfileId": lidarrDefaultMetadataProfileID,
			"rootFolderPath":    root, "folder": version.FolderName, "path": artistPath,
			"genres": nonNil(t.Genres), "tags": artistTags, "images": h.libraryImages(ctx, t),
			"remotePoster": t.PosterURL, "links": []any{}, "members": []any{}, "statistics": artistStats,
		}
		if a, found := next[t.ID]; found {
			artist["nextAlbum"] = lidarrAlbumShape(a, stats[a.ID], nil)
		}
		if a, found := last[t.ID]; found {
			artist["lastAlbum"] = lidarrAlbumShape(a, stats[a.ID], nil)
		}
		out = append(out, artist)
	}
	return out, nil
}

func (h *handler) lidarrAlbums(w http.ResponseWriter, r *http.Request) {
	where, args := "1 = 1", []any{}
	single := r.PathValue("id") != ""
	switch {
	case single:
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		where, args = "id = ?", []any{id}
	case query(r, "artistId") != "":
		id, err := strconv.ParseInt(query(r, "artistId"), 10, 64)
		if err != nil {
			message(w, http.StatusBadRequest, "invalid artistId")
			return
		}
		where, args = "title_id = ?", []any{id}
	case strings.TrimSpace(query(r, "foreignAlbumId")) != "":
		mbid := strings.ToLower(query(r, "foreignAlbumId"))
		where, args = "lower(json_extract(source_ids, '$.musicbrainz')) = ?", []any{mbid}
		if queryBool(r, "includeAllArtistAlbums") {
			where = "title_id IN (SELECT title_id FROM parts WHERE kind = 'album' AND " + where + ")"
		}
	default:
		filters, err := lidarrQueryIDs(r, "albumIds")
		if err != nil {
			message(w, http.StatusBadRequest, err.Error())
			return
		}
		if ids := filters["albumIds"]; len(ids) != 0 {
			where = "id IN " + idList(ids)
		}
	}
	albums, err := h.loadLidarrAlbums(r.Context(), single, where, args...)
	writeLidarrList(w, albums, single, err)
}

func (h *handler) loadLidarrAlbums(ctx context.Context, includeArtist bool, where string, args ...any) ([]map[string]any, error) {
	db := h.Store.Read()
	albums, err := database.Select[mediafiles.Part](ctx, db, "parts", "kind = 'album' AND user_removed = 0 AND title_id IN (SELECT id FROM titles WHERE kind = 'artist' AND state != 'removed') AND "+where+" ORDER BY id", args...)
	if err != nil || len(albums) == 0 {
		return []map[string]any{}, err
	}
	stats, err := h.lidarrAlbumStats(ctx, albums)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(albums))
	for _, album := range albums {
		ids = append(ids, album.ID)
	}
	encoded, _ := json.Marshal(ids)
	pressings, err := database.Select[domain.AlbumPressing](ctx, db, "pressings", "part_id IN (SELECT value FROM json_each(?)) AND dropped_at IS NULL ORDER BY id", string(encoded))
	if err != nil {
		return nil, err
	}
	byAlbum := make(map[int64][]domain.AlbumPressing)
	for _, p := range pressings {
		byAlbum[p.PartID] = append(byAlbum[p.PartID], p)
	}
	out := make([]map[string]any, 0, len(albums))
	for _, album := range albums {
		out = append(out, lidarrAlbumShape(album, stats[album.ID], byAlbum[album.ID]))
	}
	if includeArtist {
		artistIDs := make([]int64, 0, len(albums))
		for _, album := range albums {
			artistIDs = append(artistIDs, album.TitleID)
		}
		slices.Sort(artistIDs)
		artists, err := h.loadLidarrArtists(ctx, "id IN "+idList(slices.Compact(artistIDs)))
		if err != nil {
			return nil, err
		}
		byID := make(map[int64]map[string]any, len(artists))
		for _, artist := range artists {
			byID[artist["id"].(int64)] = artist
		}
		for i, album := range albums {
			if artist := byID[album.TitleID]; artist != nil {
				out[i]["artist"] = artist
			}
		}
	}
	return out, nil
}

func (h *handler) lidarrCalendar(w http.ResponseWriter, r *http.Request) {
	now := h.now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from, ok := queryTime(r, "start")
	if !ok {
		from = today
	}
	to, ok := queryTime(r, "end")
	if !ok {
		to = today.AddDate(0, 0, 2)
	}
	where := "dropped_at IS NULL AND included = 1 AND release_date >= ? AND release_date <= ?"
	args := []any{database.FormatTime(from), database.FormatTime(to)}
	if !queryBool(r, "unmonitored") {
		where += " AND keep_up_to_date = 1 AND title_id IN (SELECT id FROM titles WHERE keep_up_to_date = 1)"
	}
	if labels := strings.TrimSpace(query(r, "tags")); labels != "" {
		encoded, _ := json.Marshal(strings.Split(labels, ","))
		where += ` AND title_id IN (
			SELECT l.title_id FROM compat_title_tags l JOIN compat_tags t ON t.id = l.tag_id
			JOIN json_each(?) j ON t.label = lower(trim(j.value))
				OR (trim(j.value) NOT GLOB '*[^0-9]*' AND t.id = CAST(j.value AS INTEGER))
		)`
		args = append(args, string(encoded))
	}
	albums, err := h.loadLidarrAlbums(r.Context(), queryBool(r, "includeArtist"), where, args...)
	if err != nil {
		internalError(w, err)
		return
	}
	slices.SortStableFunc(albums, func(a, b map[string]any) int {
		return compareDates(a["releaseDate"].(*utc), b["releaseDate"].(*utc))
	})
	writeJSON(w, http.StatusOK, albums)
}

func (h *handler) lidarrAlbumStats(ctx context.Context, albums []mediafiles.Part) (map[int64]musicStatistics, error) {
	stats := make(map[int64]musicStatistics, len(albums))
	if len(albums) == 0 {
		return stats, nil
	}
	ids := make([]int64, 0, len(albums))
	for _, a := range albums {
		ids = append(ids, a.ID)
	}
	encoded, _ := json.Marshal(ids)
	rows, err := h.Store.Read().QueryContext(ctx, `
		WITH tracks AS (
			SELECT i.part_id, p.release_date, p.keep_up_to_date, f.id AS file_id, f.size
			FROM items i JOIN parts p ON p.id = i.part_id
			LEFT JOIN slots s ON s.item_id = i.id AND s.version_id = (
				SELECT id FROM versions WHERE title_id = i.title_id ORDER BY is_main DESC, id LIMIT 1
			)
			LEFT JOIN files f ON f.id = s.file_id AND f.role = 'main' AND f.state = 'present'
			WHERE i.kind = 'track' AND i.dropped_at IS NULL AND p.id IN (SELECT value FROM json_each(?))
		), sizes AS (
			SELECT part_id, sum(size) AS bytes FROM (
				SELECT DISTINCT part_id, file_id, size FROM tracks WHERE file_id IS NOT NULL
			) GROUP BY part_id
		)
		SELECT t.part_id, count(*), count(t.file_id),
			sum(CASE WHEN t.file_id IS NOT NULL OR (t.keep_up_to_date AND t.release_date <= ?) THEN 1 ELSE 0 END),
			coalesce(sizes.bytes, 0)
		FROM tracks t LEFT JOIN sizes ON sizes.part_id = t.part_id GROUP BY t.part_id`,
		string(encoded), database.FormatTime(h.now()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var s musicStatistics
		if err := rows.Scan(&id, &s.TotalTracks, &s.TrackFileCount, &s.TrackCount, &s.SizeOnDisk); err != nil {
			return nil, err
		}
		stats[id] = s
	}
	return stats, rows.Err()
}

func lidarrAlbumShape(a mediafiles.Part, stats musicStatistics, pressings []domain.AlbumPressing) map[string]any {
	releases := make([]map[string]any, 0, len(pressings))
	media := []map[string]any{}
	duration := 0
	for _, p := range pressings {
		discs := make([]map[string]any, 0, len(p.Formats))
		for i, format := range p.Formats {
			discs = append(discs, map[string]any{"mediumNumber": i + 1, "mediumFormat": format})
		}
		length := 0
		for _, t := range p.Tracks {
			length += t.LengthMS
		}
		country := []string{}
		if p.Country != "" {
			country = append(country, p.Country)
		}
		releases = append(releases, map[string]any{
			"id": p.ID, "albumId": p.PartID, "foreignReleaseId": p.MBID, "title": p.Name, "status": p.Status,
			"monitored": p.Chosen, "trackCount": p.TrackCount, "duration": length, "country": country,
			"disambiguation": p.Disambiguation, "format": strings.Join(p.Formats, ", "), "mediumCount": len(discs), "media": discs, "label": []string{},
		})
		if p.Chosen {
			media, duration = discs, length
		}
	}
	return map[string]any{
		"id": a.ID, "artistId": a.TitleID, "title": a.Name, "foreignAlbumId": a.SourceIDs["musicbrainz"],
		"albumType": stringValue(a.ReleaseType), "secondaryTypes": nonNil(a.SecondaryTypes), "disambiguation": stringValue(a.Disambiguation),
		"releaseDate": utcPtr(a.ReleaseDate), "monitored": a.KeepUpToDate, "releases": releases, "duration": duration,
		"mediumCount": len(media), "media": media, "images": []image{}, "genres": []string{}, "links": []any{},
		"statistics": stats.withPercent(),
	}
}

func (h *handler) lidarrRootFolders(w http.ResponseWriter, r *http.Request) {
	ctx, db := r.Context(), h.Store.Read()
	single := r.PathValue("id") != ""
	where, args := "kind = 'music' AND stand_in = 0", []any{}
	if single {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		where, args = where+" AND id = ?", []any{id}
	}
	folders, err := database.Select[mediafiles.LibraryFolder](ctx, db, "library_folders", where+" ORDER BY id", args...)
	if err != nil {
		internalError(w, err)
		return
	}
	defaults, err := library.ReadMusicDefaults(ctx, db)
	if err != nil {
		internalError(w, err)
		return
	}
	musicRules, err := lidarrMusicRules(ctx, db)
	if err != nil {
		internalError(w, err)
		return
	}
	profileIDs := make(map[int64]bool, len(musicRules))
	var musicDefaultID int64
	for _, rules := range musicRules {
		profileIDs[rules.ID] = true
		if rules.Name == mediafiles.MusicDefaultName {
			musicDefaultID = rules.ID
		}
	}
	out := make([]map[string]any, 0, len(folders))
	for _, f := range folders {
		name := f.Label
		if name == "" {
			name = filepath.Base(f.Path)
		}
		profileID := musicDefaultID
		if f.DefaultPickRules != nil && profileIDs[*f.DefaultPickRules] {
			profileID = *f.DefaultPickRules
		}
		out = append(out, map[string]any{"id": f.ID, "name": name, "path": f.Path, "accessible": f.Health == "ok",
			"freeSpace": f.FreeSpace, "defaultQualityProfileId": profileID, "defaultMetadataProfileId": lidarrDefaultMetadataProfileID,
			"defaultMonitorOption": defaults.AlbumChoice, "defaultNewItemMonitorOption": defaults.NewAlbums})
	}
	writeLidarrList(w, out, single, nil)
}

func writeLidarrList(w http.ResponseWriter, rows []map[string]any, single bool, err error) {
	switch {
	case err != nil:
		internalError(w, err)
	case !single:
		writeJSON(w, http.StatusOK, rows)
	case len(rows) == 0:
		notFound(w)
	default:
		writeJSON(w, http.StatusOK, rows[0])
	}
}

func stringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
