package arrapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/releasename"
	"github.com/HolyArrs/holyarrs/app/backend/internal/importer"
)

func lidarrQueryIDs(r *http.Request, names ...string) (map[string][]int64, error) {
	out := make(map[string][]int64, len(names))
	for name, values := range r.URL.Query() {
		for _, expected := range names {
			if !strings.EqualFold(name, expected) {
				continue
			}
			for _, value := range values {
				id, err := strconv.ParseInt(value, 10, 64)
				if err != nil {
					return nil, errors.New("invalid " + expected)
				}
				out[expected] = append(out[expected], id)
			}
			break
		}
	}
	return out, nil
}

func (h *handler) lidarrTracks(w http.ResponseWriter, r *http.Request) {
	single := r.PathValue("id") != ""
	ctx := r.Context()
	var where string
	if single {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		where = "id = " + itoa(id)
	} else {
		ids, err := lidarrQueryIDs(r, "artistId", "albumId", "albumReleaseId", "trackIds")
		if err != nil {
			message(w, http.StatusBadRequest, err.Error())
			return
		}
		artist, album, release := ids["artistId"], ids["albumId"], ids["albumReleaseId"]
		switch {
		case len(artist) != 0 && len(album) == 0:
			where = "artist_id = " + itoa(artist[0])
		case len(release) != 0:
			var albumID int64
			var chosen bool
			err := h.Store.Read().QueryRowContext(ctx, "SELECT part_id, chosen FROM pressings WHERE id = ? AND dropped_at IS NULL", release[0]).Scan(&albumID, &chosen)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				writeLidarrList(w, []map[string]any{}, false, nil)
				return
			case err != nil:
				internalError(w, err)
				return
			case !chosen:
				message(w, http.StatusNotImplemented, "tracks are available for the selected release of the album")
				return
			}
			where = "album_id = " + itoa(albumID)
		case len(album) != 0:
			where = "album_id = " + itoa(album[0])
		case len(ids["trackIds"]) != 0:
			where = "id IN " + idList(ids["trackIds"])
		default:
			message(w, http.StatusBadRequest, "one of artistId, albumId, albumReleaseId or trackIds must be provided")
			return
		}
	}
	out, err := h.loadLidarrTracks(ctx, where)
	if err != nil {
		internalError(w, err)
		return
	}
	if single && len(out) != 0 {
		track := out[0]
		artists, err := h.loadLidarrArtists(ctx, "id = ?", track["artistId"])
		if err != nil {
			internalError(w, err)
			return
		}
		if len(artists) != 0 {
			track["artist"] = artists[0]
		}
		if fileID := track["trackFileId"].(int64); fileID > 0 {
			files, err := h.loadLidarrTrackFiles(ctx, "id = "+itoa(fileID))
			if err != nil {
				internalError(w, err)
				return
			}
			if len(files) != 0 {
				track["trackFile"] = files[0]
			}
		}
	}
	writeLidarrList(w, out, single, nil)
}

func (h *handler) loadLidarrTracks(ctx context.Context, where string) ([]map[string]any, error) {
	rows, err := h.Store.Read().QueryContext(ctx, `
		WITH selected AS (
			SELECT id, album_id FROM (
				SELECT id, title_id AS artist_id, part_id AS album_id
				FROM items WHERE kind = 'track' AND dropped_at IS NULL
			) WHERE `+where+`
		), tracks AS (
			SELECT i.id, i.title_id AS artist_id, i.part_id AS album_id, coalesce(i.name, '') AS title,
				coalesce(json_extract(i.source_ids, '$.musicbrainz'), '') AS mbid, coalesce(i.recording_id, '') AS recording,
				coalesce(i.length_ms, 0) AS duration, coalesce(f.id, 0) AS file_id,
				coalesce(json_extract(i.numbers, '$.disc'), 0) AS disc,
				coalesce(json_extract(i.numbers, '$.track'), 0) AS number
			FROM items i
			JOIN titles t ON t.id = i.title_id AND t.kind = 'artist' AND t.state != 'removed'
			JOIN parts p ON p.id = i.part_id AND p.kind = 'album' AND p.user_removed = 0
			LEFT JOIN slots s ON s.item_id = i.id AND s.version_id = (
				SELECT id FROM versions WHERE title_id = i.title_id ORDER BY is_main DESC, id LIMIT 1
			)
			LEFT JOIN files f ON f.id = s.file_id AND f.role = 'main' AND f.state = 'present'
			WHERE i.kind = 'track' AND i.dropped_at IS NULL AND i.part_id IN (SELECT album_id FROM selected)
		), numbered AS (
			SELECT *, row_number() OVER (PARTITION BY album_id ORDER BY disc, number, id) AS position FROM tracks
		)
		SELECT id, artist_id, album_id, title, mbid, recording, duration, file_id, disc, number, position
		FROM numbered WHERE id IN (SELECT id FROM selected) ORDER BY album_id, position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, artistID, albumID, fileID, disc, number, position, duration int64
		var title, mbid, recording string
		if err := rows.Scan(&id, &artistID, &albumID, &title, &mbid, &recording, &duration, &fileID, &disc, &number, &position); err != nil {
			return nil, err
		}
		trackNumber := ""
		if number > 0 {
			trackNumber = itoa(number)
		}
		out = append(out, map[string]any{
			"id": id, "artistId": artistID, "albumId": albumID, "title": title, "foreignTrackId": mbid, "foreignRecordingId": recording,
			"duration": duration, "trackFileId": fileID, "hasFile": fileID > 0, "mediumNumber": disc, "trackNumber": trackNumber, "absoluteTrackNumber": position,
		})
	}
	return out, rows.Err()
}

func (h *handler) lidarrTrackFiles(w http.ResponseWriter, r *http.Request) {
	single := r.PathValue("id") != ""
	var where string
	if single {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		where = "id = " + itoa(id)
	} else {
		ids, err := lidarrQueryIDs(r, "artistId", "albumId", "trackFileIds")
		if err != nil {
			message(w, http.StatusBadRequest, err.Error())
			return
		}
		unmapped, hasUnmapped := false, false
		for name := range r.URL.Query() {
			if strings.EqualFold(name, "unmapped") {
				hasUnmapped = true
				break
			}
		}
		if hasUnmapped {
			unmapped, err = strconv.ParseBool(query(r, "unmapped"))
			if err != nil {
				message(w, http.StatusBadRequest, "invalid unmapped")
				return
			}
		}
		switch {
		case unmapped:
			where = "album_id = 0"
		case len(ids["albumId"]) != 0:
			where = "album_id IN " + idList(ids["albumId"])
		case len(ids["artistId"]) != 0:
			where = "artist_id = " + itoa(ids["artistId"][0])
		case len(ids["trackFileIds"]) != 0:
			where = "id IN " + idList(ids["trackFileIds"])
		case hasUnmapped:
			writeLidarrList(w, []map[string]any{}, false, nil)
			return
		default:
			message(w, http.StatusBadRequest, "one of artistId, albumId, trackFileIds or unmapped must be provided")
			return
		}
	}
	files, err := h.loadLidarrTrackFiles(r.Context(), where)
	if single && err == nil && len(files) != 0 {
		file := files[0]
		if tags, err := importer.ReadFileTags(file["path"].(string)); err == nil && !tags.Empty() {
			file["audioTags"] = map[string]any{"title": tags.Title, "artistTitle": tags.Artist, "albumTitle": tags.Album, "artistMBId": tags.ArtistID,
				"albumMBId": tags.ReleaseGroupID, "releaseMBId": tags.ReleaseID, "recordingMBId": tags.RecordingID,
				"discNumber": tags.Disc, "trackNumbers": []int{tags.Track}}
		}
	}
	writeLidarrList(w, files, single, err)
}

func (h *handler) loadLidarrTrackFiles(ctx context.Context, where string) ([]map[string]any, error) {
	rows, err := h.Store.Read().QueryContext(ctx, `
		WITH music_files AS (
			SELECT f.id, v.title_id AS artist_id, lf.path AS root, f.relative_path, f.size,
				f.added_at, coalesce(f.release_name, '') AS release_name, coalesce(f.release_group, '') AS release_group,
				f.media_info, coalesce((
					SELECT min(i.part_id) FROM slots s JOIN items i ON i.id = s.item_id AND i.kind = 'track'
					JOIN parts p ON p.id = i.part_id AND p.kind = 'album' AND p.user_removed = 0
					WHERE s.file_id = f.id AND i.title_id = v.title_id AND i.dropped_at IS NULL
				), 0) AS album_id
			FROM files f
			JOIN versions v ON v.id = f.version_id
			JOIN titles t ON t.id = v.title_id AND t.kind = 'artist' AND t.state != 'removed'
			JOIN library_folders lf ON lf.id = v.library_folder_id AND lf.kind = 'music' AND lf.stand_in = 0
			WHERE f.role = 'main' AND f.state = 'present'
		)
		SELECT id, artist_id, album_id, root, relative_path, size, added_at, release_name, release_group, media_info
		FROM music_files WHERE `+where+` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, artistID, albumID, size int64
		var root, rel, addedAt, release, group, rawInfo string
		if err := rows.Scan(&id, &artistID, &albumID, &root, &rel, &size, &addedAt, &release, &group, &rawInfo); err != nil {
			return nil, err
		}
		path := filepath.Join(root, filepath.FromSlash(rel))
		if relative, err := filepath.Rel(root, path); err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			continue
		}
		var info map[string]any
		_ = json.Unmarshal([]byte(rawInfo), &info)
		music := releasename.Parse(release, releasename.Hints{Music: true}).Music
		if music == nil || music.Format == "" {
			music = releasename.Parse(filepath.Base(rel), releasename.Hints{Music: true}).Music
		}
		quality := lidarrFileQuality(music)
		file := map[string]any{
			"id": id, "artistId": artistID, "albumId": albumID, "path": path, "size": size,
			"sceneName": release, "releaseGroup": group, "customFormats": []any{}, "customFormatScore": 0, "indexerFlags": 0,
			"quality": lidarrQualityModel(quality),
		}
		if t := parseTime(&addedAt); t != nil {
			file["dateAdded"] = utc(*t)
		}
		if codec, ok := info["audio_codec"].(string); ok && codec != "" {
			file["mediaInfo"] = map[string]any{"audioCodec": codec}
		}
		out = append(out, file)
	}
	return out, rows.Err()
}

func lidarrQualityModel(quality lidarrQuality) map[string]any {
	return map[string]any{"quality": quality, "revision": map[string]any{"version": 1, "real": 0, "isRepack": false}}
}

func lidarrFileQuality(m *releasename.MusicInfo) lidarrQuality {
	unknown := lidarrQuality{0, "Unknown"}
	if m == nil {
		return unknown
	}
	name := strings.ToUpper(m.Format)
	switch m.Format {
	case "flac", "alac":
		if m.BitDepth >= 24 {
			name += " 24bit"
		}
	case "wavpack":
		name = "WavPack"
	case "mp3", "aac":
		switch {
		case m.Format == "mp3" && (m.VBR == "V0" || m.VBR == "V2"):
			name += "-VBR-" + m.VBR
		case m.Format == "aac" && m.VBR != "":
			name += "-VBR"
		case m.Bitrate > 0:
			name += "-" + strconv.Itoa(m.Bitrate)
		}
	}
	for _, group := range lidarrAudioQualities {
		for _, quality := range group {
			if quality.Name == name {
				return quality
			}
		}
	}
	return unknown
}
