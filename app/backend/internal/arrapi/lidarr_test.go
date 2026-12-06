package arrapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/database"
	"github.com/HolyArrs/holyarrs/app/backend/internal/core/jobs"
	domain "github.com/HolyArrs/holyarrs/app/backend/internal/core/model"
	"github.com/HolyArrs/holyarrs/app/backend/internal/core/secrets"
	"github.com/HolyArrs/holyarrs/app/backend/internal/core/webserver"
	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
	"github.com/HolyArrs/holyarrs/app/backend/internal/mediafiles"
	"github.com/HolyArrs/holyarrs/app/backend/internal/metadata"
)

// Prowlarr links music indexers as a Lidarr app. The Lidarr side
// answers its status and indexer calls under /api/v1, and what Prowlarr
// writes there becomes a music Source.
func TestLidarrSide_ProwlarrMakesMusicSource(t *testing.T) {
	st := settingsStore(t)
	v, err := secrets.Open(context.Background(), st, make([]byte, secrets.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	var saved []domain.Source
	srv := Lidarr(Deps{Store: st, Secrets: v, SourceSaved: func(s domain.Source) { saved = append(saved, s) }})
	ctx := webserver.ContextWith(context.Background(), webserver.Caller{UserID: 1, Via: "api_key", Role: webserver.RoleOwner,
		Perms: webserver.DefaultPerms(webserver.RoleOwner), Scopes: []string{webserver.ScopeCompat}})
	send := func(method, path string, body any) *httptest.ResponseRecorder {
		var b []byte
		if body != nil {
			b, _ = json.Marshal(body)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader(b)).WithContext(ctx))
		return rec
	}

	rec := send("GET", "/lidarr/api/v1/system/status", nil)
	var status struct {
		AppName string `json:"appName"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || rec.Code != 200 || status.AppName != "Lidarr" {
		t.Fatalf("status: %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("X-Application-Version") != LidarrVersion || status.Version != LidarrVersion {
		t.Fatalf("version header %q body %q", rec.Header().Get("X-Application-Version"), status.Version)
	}

	if rec = send("GET", "/lidarr/api/v1/indexer/schema", nil); rec.Code != 200 {
		t.Fatalf("schema: %d %s", rec.Code, rec.Body)
	}
	h := &handler{side: "lidarr"}
	body := prowlarrBody(h, "torznab", map[string]any{"categories": []any{3000.0, 3010.0}})
	if rec = send("POST", "/lidarr/api/v1/indexer?forceSave=true", body); rec.Code != 201 || len(saved) != 1 {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	src := saved[0]
	if !slices.Equal(src.Kinds, []string{"music"}) || !slices.Equal(src.Categories["music"], []int{3000, 3010}) {
		t.Fatalf("source kinds %v categories %v", src.Kinds, src.Categories)
	}
	if rec = send("GET", "/lidarr/api/v1/indexer", nil); rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte(`"Lab Tracker (Prowlarr)"`)) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}

	// Lidarr only serves music resources under its v1 API.
	for _, p := range []string{"/lidarr/api/v1/movie", "/lidarr/api/v1/series"} {
		if rec = send("GET", p, nil); rec.Code != 404 {
			t.Fatalf("%s: %d, want 404", p, rec.Code)
		}
	}
	if rec = send("GET", "/lidarr/api/v3/system/status", nil); rec.Code != 404 {
		t.Fatalf("v3: %d, want 404", rec.Code)
	}
}

// The settings key routes take the Lidarr side too, so a key can be made
// for a Lidarr app added in Prowlarr by hand, and removed again.
func TestLidarrSide_KeyRouteAcceptsSide(t *testing.T) {
	if got := sideAllowed("lidarr"); !got {
		t.Fatal("lidarr refused")
	}
	if sideAllowed("readarr") || sideAllowed("") {
		t.Fatal("unknown side allowed")
	}
}

func TestLidarrLibraryReadsExistingMusic(t *testing.T) {
	st := settingsStore(t)
	ctx := context.Background()
	const artistMBID = "9c936e0c-6e9a-4246-85f5-39fd60ba729d"
	const albumMBID = "99a52cf5-b64e-4f66-9c5e-e2f92a823ae3"
	root := t.TempDir()
	now := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	release := now.AddDate(-1, 0, 0)
	var artist, album, folder, pressing, alternate, rules, file, loose, tagID int64
	var tracks, slots []int64
	var download int64
	const releaseName = "Example Artist - Existing Album (2025) [FLAC]"
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		add := func(table string, row any) int64 {
			t.Helper()
			id, err := database.Insert(tx, table, row, domain.System)
			if err != nil {
				t.Fatalf("seed %s: %v", table, err)
			}
			return id
		}
		if err := tx.QueryRow("SELECT id FROM pick_rules WHERE name = ?", mediafiles.MusicDefaultName).Scan(&rules); err != nil {
			return err
		}
		folder = add("library_folders", &mediafiles.LibraryFolder{Kind: "music", Path: root, Label: "Music", Health: "ok", DefaultPickRules: &rules})
		add("library_folders", &mediafiles.LibraryFolder{Kind: "movie", Path: t.TempDir(), Label: "Films", Health: "ok"})
		artist = add("titles", &mediafiles.Title{
			Kind: "artist", State: "active", Status: "running", MetadataSource: "musicbrainz", WhyAdded: "by_hand", ReleaseGate: "released", NewPartsPolicy: "future_only", GateDriver: "none",
			Name: "Example Artist", SortName: "Example Artist", SourceIDs: map[string]string{"musicbrainz": artistMBID},
		})
		var err error
		tagID, err = insertTag(tx, "example", now)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO compat_title_tags(title_id, tag_id) VALUES (?, ?)", artist, tagID); err != nil {
			return err
		}
		version := add("versions", &mediafiles.Version{TitleID: artist, Label: "Main", FolderName: "Example Artist", LibraryFolderID: folder, PickRulesID: rules, IsMain: true})
		album = add("parts", &mediafiles.Part{TitleID: artist, Kind: "album", Name: "Existing Album", SourceIDs: map[string]string{"musicbrainz": albumMBID},
			ReleaseType: ptr("album"), ReleaseDate: &release, Included: true, KeepUpToDate: true})
		pressing = add("pressings", &domain.AlbumPressing{PartID: album, MBID: "f22ff950-bb63-487c-bf4f-021c4c6cf92d", Name: "Existing Album",
			Status: "official", Country: "XW", Chosen: true, ChosenBy: "auto", Formats: []string{"CD"}, TrackCount: 2,
			Tracks: []domain.PressingTrack{{LengthMS: 42000}, {LengthMS: 57000}}})
		alternate = add("pressings", &domain.AlbumPressing{PartID: album, MBID: "398a67fa-7960-415a-a26c-695809a46f66", Name: "Existing Album (digital)",
			Status: "official", Country: "XW", ChosenBy: "auto", Formats: []string{"Digital Media"}, TrackCount: 1,
			Tracks: []domain.PressingTrack{{Disc: 1, Number: 1, Name: "Track A", LengthMS: 42000}}})
		file = add("files", &mediafiles.File{VersionID: version, Role: "main", Origin: "adopted", State: "present", PlacedBy: "none", RelativePath: "Example Artist/tracks.flac", Size: 128, AddedAt: now, MediaInfo: map[string]any{"audio_codec": "flac"}})
		loose = add("files", &mediafiles.File{VersionID: version, Role: "main", Origin: "found", State: "present", PlacedBy: "none", RelativePath: "Example Artist/unmapped.flac", Size: 64, AddedAt: now})
		for i, name := range []string{"Track A", "Track B"} {
			item := add("items", &mediafiles.Item{TitleID: artist, PartID: &album, Kind: "track", Name: &name, KeepUpToDate: true, Numbers: mediafiles.Numbers{Disc: ptr(1), Track: ptr(i + 1)}, LengthMS: ptr(42000)})
			tracks = append(tracks, item)
			slot := add("slots", &mediafiles.Slot{ItemID: item, VersionID: version, State: mediafiles.SlotInLibrary, FileID: &file})
			slots = append(slots, slot)
		}
		source := add("sources", &domain.Source{Name: "Music Indexer", URL: "http://example.test", Protocol: "torrent", Format: "torznab", State: "enabled"})
		found := add("releases", &domain.Release{SourceID: source, Name: releaseName, LinkRef: "identifier", Protocol: "torrent", Size: 128, FoundBy: "feed", State: "chosen"})
		downloader := add("downloaders", &domain.Downloader{Name: "Client", Adapter: "qbittorrent", Protocol: "torrent", URL: "http://example.test", State: "ok", AfterImport: "leave"})
		download = add("downloads", &domain.Download{DownloaderID: downloader, ReleaseID: &found, SlotIDs: slots, ExternalID: "music-download", State: "downloading",
			Progress: 0.5, StartedBy: domain.System})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	jobQueue := jobs.New(st, jobs.Options{})
	service := &library.Service{Store: st, Queue: jobQueue, Now: func() time.Time { return now }}
	srv := Lidarr(Deps{Store: st, Library: service, Now: func() time.Time { return now }})
	get := func(path string, code int, out any) {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("GET", "/lidarr/api/v1"+path, nil))
		if rec.Code != code {
			t.Fatalf("%s: %d want %d, %s", path, rec.Code, code, rec.Body)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
		}
	}

	var artists []struct {
		ID              int64
		ArtistName      string
		ForeignArtistID string
		MonitorNewItems string
		RootFolderPath  string
		Path            string
		Statistics      musicStatistics
	}
	get("/artist?mbId="+strings.ToUpper(artistMBID), 200, &artists)
	if len(artists) != 1 || artists[0].ID != artist || artists[0].ForeignArtistID != artistMBID || artists[0].MonitorNewItems != "new" ||
		artists[0].RootFolderPath != root || artists[0].Path != filepath.Join(root, "Example Artist") ||
		artists[0].Statistics.AlbumCount == nil || *artists[0].Statistics.AlbumCount != 1 || artists[0].Statistics.SizeOnDisk != 128 {
		t.Fatalf("artists: %+v", artists)
	}
	get("/artist?mbId=bad", 400, nil)
	get("/artist/999999", 404, nil)

	type metadataProfile struct {
		ID                int
		PrimaryAlbumTypes []struct {
			AlbumType struct {
				ID   int
				Name string
			}
			Allowed bool
		}
	}
	var metadataProfiles []metadataProfile
	get("/metadataprofile", 200, &metadataProfiles)
	if len(metadataProfiles) != 1 || metadataProfiles[0].ID != lidarrDefaultMetadataProfileID ||
		len(metadataProfiles[0].PrimaryAlbumTypes) != 5 || !metadataProfiles[0].PrimaryAlbumTypes[4].Allowed {
		t.Fatalf("metadata profiles: %+v", metadataProfiles)
	}
	var currentMetadataProfile metadataProfile
	get("/metadataprofile/"+itoa(lidarrDefaultMetadataProfileID), 200, &currentMetadataProfile)
	if currentMetadataProfile.ID != lidarrDefaultMetadataProfileID {
		t.Fatalf("metadata profile: %+v", currentMetadataProfile)
	}
	get("/metadataprofile/schema", 200, &currentMetadataProfile)
	if currentMetadataProfile.ID != 0 || currentMetadataProfile.PrimaryAlbumTypes[4].Allowed || currentMetadataProfile.PrimaryAlbumTypes[4].AlbumType.Name != "Album" {
		t.Fatalf("metadata schema: %+v", currentMetadataProfile)
	}
	get("/metadataprofile/999999", 404, nil)
	var tagDetail struct{ ArtistIDs []int64 }
	get("/tag/detail/"+itoa(tagID), 200, &tagDetail)
	if !slices.Equal(tagDetail.ArtistIDs, []int64{artist}) {
		t.Fatalf("artist tag: %+v", tagDetail)
	}
	get("/tag/detail/999999", 404, nil)

	type musicQueueRow struct {
		ID, ArtistID, AlbumID, Sizeleft int64
		TrackFileCount                  *int
		Artist, Album                   map[string]any
	}
	var queue struct {
		TotalRecords  int
		SortDirection string
		Records       []musicQueueRow
	}
	get("/queue?artistIds="+itoa(artist)+"&protocol=torrent&quality=6&includeArtist=true&includeAlbum=true", 200, &queue)
	if queue.TotalRecords != 1 || queue.SortDirection != "ascending" || len(queue.Records) != 1 {
		t.Fatalf("music queue: %+v", queue)
	}
	queued := queue.Records[0]
	if queueDownload(queued.ID) != download || queued.ArtistID != artist || queued.AlbumID != album || queued.Sizeleft != 64 ||
		queued.TrackFileCount == nil || *queued.TrackFileCount != 2 || queued.Artist["id"] != float64(artist) || queued.Album["id"] != float64(album) {
		t.Fatalf("music queue row: %+v", queued)
	}
	get("/queue?quality=1", 200, &queue)
	if len(queue.Records) != 0 {
		t.Fatalf("queue ignored quality: %+v", queue)
	}
	var queueDetails []musicQueueRow
	get("/queue/details?albumIds="+itoa(album), 200, &queueDetails)
	if len(queueDetails) != 1 || queueDetails[0].ID != queued.ID {
		t.Fatalf("queue details: %+v", queueDetails)
	}
	var queueStatus struct{ Count int }
	get("/queue/status", 200, &queueStatus)
	if queueStatus.Count != 1 {
		t.Fatalf("queue status: %+v", queueStatus)
	}
	for _, trial := range []struct {
		handler http.Handler
		path    string
		status  int
	}{
		{srv, "/lidarr/api/v1/queue/" + itoa(queued.ID), 503}, // matched, but no downloader manager in this test
		{srv, "/lidarr/api/v1/queue/" + itoa(queued.ID) + "?changeCategory=true", 422},
		{Radarr(Deps{Store: st}), "/radarr/api/v3/queue/" + itoa(queued.ID), 404},
	} {
		rec := httptest.NewRecorder()
		trial.handler.ServeHTTP(rec, httptest.NewRequest("DELETE", trial.path, nil))
		if rec.Code != trial.status {
			t.Fatalf("DELETE %s: %d want %d, %s", trial.path, rec.Code, trial.status, rec.Body)
		}
	}

	for _, event := range []*domain.Event{
		{Kind: "download_sent", At: now.Add(-time.Hour), TitleID: &artist, SlotID: &slots[0], DownloadID: &download, Data: map[string]any{"release": releaseName}},
		{Kind: "import_done", At: now, TitleID: &artist, SlotID: &slots[1], Data: map[string]any{"release": releaseName}},
	} {
		if err := st.AddEvent(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	type musicHistoryRow struct {
		EventType, DownloadID string
		Artist, Album, Track  map[string]any
	}
	var history struct {
		TotalRecords int
		Records      []musicHistoryRow
	}
	get("/history?eventType=1&artistIds="+itoa(artist)+"&albumId="+itoa(album)+"&downloadId=music-download&quality=6&includeArtist=true&includeAlbum=true", 200, &history)
	if history.TotalRecords != 1 || len(history.Records) != 1 {
		t.Fatalf("music history: %+v", history)
	}
	grab := history.Records[0]
	if grab.EventType != "grabbed" || grab.DownloadID != "MUSIC-DOWNLOAD" || grab.Album["id"] != float64(album) || grab.Artist["id"] != float64(artist) {
		t.Fatalf("grab history: %+v", grab)
	}
	var imported []musicHistoryRow
	get("/history/artist?artistId="+itoa(artist)+"&eventType=3&includeTrack=true", 200, &imported)
	if len(imported) != 1 || imported[0].EventType != "trackFileImported" || imported[0].Track["id"] != float64(tracks[1]) {
		t.Fatalf("import history: %+v", imported)
	}
	get("/history/since?date="+now.Format(time.RFC3339), 200, &imported)
	if len(imported) != 1 || imported[0].EventType != "trackFileImported" {
		t.Fatalf("recent music history: %+v", imported)
	}
	get("/history/artist?artistId=999999", 404, nil)

	type albumResponse struct {
		ID             int64
		Title          string
		ArtistID       int64
		ForeignAlbumID string
		Duration       int
		Releases       []struct {
			ID        int64
			Monitored bool
		}
		Statistics musicStatistics
	}
	for _, query := range []string{"?artistId=" + itoa(artist), "?foreignAlbumId=" + albumMBID, "?albumIds=" + itoa(album) + "&albumIds=999999"} {
		var albums []albumResponse
		get("/album"+query, 200, &albums)
		if len(albums) != 1 || albums[0].ID != album || albums[0].ArtistID != artist || albums[0].ForeignAlbumID != albumMBID ||
			len(albums[0].Releases) != 2 || albums[0].Releases[0].ID != pressing || !albums[0].Releases[0].Monitored ||
			albums[0].Statistics.TrackFileCount != 2 || albums[0].Statistics.SizeOnDisk != 128 || albums[0].Statistics.Percent != 100 ||
			albums[0].Duration != 99000 {
			t.Fatalf("albums %s: %+v", query, albums)
		}
	}
	var detail struct {
		albumResponse
		Artist struct{ ID int64 }
	}
	get("/album/"+itoa(album), 200, &detail)
	if detail.ID != album || detail.Artist.ID != artist {
		t.Fatalf("album detail: %+v", detail)
	}
	get("/calendar/"+itoa(album), 200, &detail)
	calendar := "/calendar?start=" + release.Format(time.DateOnly) + "&end=" + release.Format(time.DateOnly)
	var upcoming []struct {
		albumResponse
		Artist struct{ ID int64 }
	}
	get(calendar, 200, &upcoming)
	if len(upcoming) != 0 {
		t.Fatalf("calendar included an unmonitored artist: %+v", upcoming)
	}
	for _, tags := range []string{"example", itoa(tagID)} {
		get(calendar+"&unmonitored=true&includeArtist=true&tags="+tags, 200, &upcoming)
		if len(upcoming) != 1 || upcoming[0].ID != album || upcoming[0].Artist.ID != artist {
			t.Fatalf("calendar with tag %s: %+v", tags, upcoming)
		}
	}
	get(calendar+"&unmonitored=true&tags=unrelated", 200, &upcoming)
	if len(upcoming) != 0 {
		t.Fatalf("calendar included an unrelated tag: %+v", upcoming)
	}

	type trackResponse struct {
		ID, ArtistID, AlbumID, TrackFileID int64
		Title, TrackNumber                 string
		AbsoluteTrackNumber, Duration      int
		HasFile                            bool
	}
	type fileResponse struct {
		ID, ArtistID, AlbumID, Size int64
		Path                        string
		Quality                     struct{ Quality lidarrQuality }
	}
	for _, query := range []string{"artistId=" + itoa(artist), "albumId=" + itoa(album), "albumReleaseId=" + itoa(pressing)} {
		var got []trackResponse
		get("/track?"+query, 200, &got)
		if len(got) != 2 || got[0].ID != tracks[0] || got[0].TrackFileID != file || !got[0].HasFile || got[1].AbsoluteTrackNumber != 2 {
			t.Fatalf("tracks %s: %+v", query, got)
		}
	}
	var track struct {
		trackResponse
		Artist    struct{ ID int64 }
		TrackFile fileResponse
	}
	get("/track/"+itoa(tracks[1]), 200, &track)
	if track.ID != tracks[1] || track.TrackNumber != "2" || track.AbsoluteTrackNumber != 2 || track.Duration != 42000 || track.Artist.ID != artist ||
		track.TrackFile.ID != file || track.TrackFile.Path != filepath.Join(root, "Example Artist", "tracks.flac") || track.TrackFile.Quality.Quality.ID != 6 {
		t.Fatalf("track: %+v", track)
	}
	for _, query := range []string{"albumId=" + itoa(album), "trackFileIds=" + itoa(file)} {
		var files []fileResponse
		get("/trackfile?"+query, 200, &files)
		if len(files) != 1 || files[0].ID != file || files[0].ArtistID != artist || files[0].AlbumID != album || files[0].Size != 128 {
			t.Fatalf("track files %s: %+v", query, files)
		}
	}
	var unmapped []fileResponse
	get("/trackfile?unmapped=true", 200, &unmapped)
	if len(unmapped) != 1 || unmapped[0].ID != loose || unmapped[0].AlbumID != 0 {
		t.Fatalf("unmapped: %+v", unmapped)
	}
	get("/trackfile/"+itoa(file), 200, nil)
	get("/track/999999", 404, nil)
	get("/track", 400, nil)
	get("/track?trackIds=bad", 400, nil)
	get("/trackfile", 400, nil)
	get("/trackfile/999999", 404, nil)

	type taskResponse struct {
		ID       int64
		TaskName string
	}
	var tasks []taskResponse
	get("/system/task", 200, &tasks)
	if len(tasks) != 0 {
		var task taskResponse
		get("/system/task/"+itoa(tasks[0].ID), 200, &task)
		if task.ID != tasks[0].ID || task.TaskName != tasks[0].TaskName {
			t.Fatalf("Lidarr task: %+v", task)
		}
	}
	get("/system/task/999999", 404, nil)
	get("/health", 200, nil)
	var disks []struct {
		Path       string
		TotalSpace int64
	}
	get("/diskspace", 200, &disks)
	switch runtime.GOOS {
	case "linux", "windows":
		if len(disks) != 1 || disks[0].Path != root || disks[0].TotalSpace <= 0 {
			t.Fatalf("music disks: %+v", disks)
		}
	default:
		if len(disks) != 0 {
			t.Fatalf("music disks on %s: %+v", runtime.GOOS, disks)
		}
	}

	var folders []struct {
		ID                      int64
		Path                    string
		DefaultQualityProfileID int64
	}
	get("/rootfolder", 200, &folders)
	if len(folders) != 1 || folders[0].Path != root || folders[0].ID != folder || folders[0].DefaultQualityProfileID != rules {
		t.Fatalf("music folders: %+v", folders)
	}
	get("/rootfolder/"+itoa(folder), 200, nil)
	get("/rootfolder/999999", 404, nil)

	var profiles []struct {
		ID   int64
		Name string
	}
	get("/qualityprofile", 200, &profiles)
	if len(profiles) != 3 {
		t.Fatalf("music profiles: %+v", profiles)
	}
	found := false
	for _, p := range profiles {
		found = found || (p.ID == rules && p.Name == mediafiles.MusicDefaultName)
	}
	if !found {
		t.Fatalf("root folder profile missing: %+v", profiles)
	}
	var profile struct {
		Cutoff int
		Items  []lidarrQualityItem
	}
	get("/qualityprofile/"+itoa(rules), 200, &profile)
	found = false
	for _, group := range profile.Items {
		if group.ID == profile.Cutoff && group.Allowed {
			for _, q := range group.Items {
				found = found || (q.Quality != nil && q.Quality.ID == 6 && q.Allowed)
			}
		}
	}
	if !found {
		t.Fatalf("lossless cutoff: %+v", profile)
	}
	get("/qualityprofile/999999", 404, nil)
	put := func(path string, body any, code int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("PUT", "/lidarr/api/v1"+path, bytes.NewReader(raw)))
		if rec.Code != code {
			t.Fatalf("PUT %s: %d want %d, %s", path, rec.Code, code, rec.Body)
		}
		return rec
	}
	checkMonitored := func(want bool) {
		t.Helper()
		var albumKept bool
		var trackCount int
		if err := st.Read().QueryRow("SELECT keep_up_to_date FROM parts WHERE id = ?", album).Scan(&albumKept); err != nil {
			t.Fatal(err)
		}
		if err := st.Read().QueryRow("SELECT count(*) FROM items WHERE part_id = ? AND keep_up_to_date = ?", album, want).Scan(&trackCount); err != nil {
			t.Fatal(err)
		}
		if albumKept != want || trackCount != len(tracks) {
			t.Fatalf("album monitoring=%v, %d tracks with monitoring=%v", albumKept, trackCount, want)
		}
	}
	// A batch with a missing id must leave the preceding album untouched.
	put("/album/monitor", map[string]any{"albumIds": []int64{album, 999999}, "monitored": false}, 404)
	checkMonitored(true)
	put("/album/monitor", map[string]any{"albumIds": []int64{album}, "monitored": false}, 202)
	checkMonitored(false)

	path := "/album/" + itoa(album)
	put(path, map[string]any{"monitored": true, "releases": []map[string]any{{"id": 999999, "monitored": true}}}, 404)
	checkMonitored(false)
	rec := put(path, map[string]any{"monitored": true, "releases": []map[string]any{{"id": alternate, "monitored": true}}}, 202)
	var changed albumResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &changed); err != nil || len(changed.Releases) != 2 ||
		changed.Releases[0].Monitored || !changed.Releases[1].Monitored || changed.Releases[1].ID != alternate ||
		rec.Header().Get("Location") != "/lidarr/api/v1"+path {
		t.Fatalf("updated album: %s (%v)", rec.Body, err)
	}
	checkMonitored(true)
	get("/track?albumReleaseId="+itoa(pressing), 501, nil)
	var selected []trackResponse
	get("/track?albumReleaseId="+itoa(alternate), 200, &selected)
	if len(selected) != 1 || selected[0].ID != tracks[0] {
		t.Fatalf("selected tracks: %+v", selected)
	}
	get("/trackfile/"+itoa(file), 200, nil)

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("DELETE", "/lidarr/api/v1"+path+"?deleteFiles=true", nil))
	if rec.Code != 200 {
		t.Fatalf("delete album: %d %s", rec.Code, rec.Body)
	}
	get(path, 404, nil)
	get("/track/"+itoa(tracks[0]), 404, nil)
	get("/trackfile/"+itoa(file), 200, nil)
	raw, err := json.Marshal(map[string]any{"artistId": artist, "foreignAlbumId": albumMBID, "monitored": false})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/lidarr/api/v1/album", bytes.NewReader(raw)))
	if rec.Code != 201 || rec.Header().Get("Location") != "/lidarr/api/v1"+path {
		t.Fatalf("include album: %d %s", rec.Code, rec.Body)
	}
	checkMonitored(false)
	get(path, 200, nil)

	artistPath := "/artist/" + itoa(artist)
	profileUpdate, err := library.CreatePickRules(ctx, st, library.PickRulesInput{Name: "Compatible audio", Kinds: []string{"music"}, Body: mediafiles.LosslessFirst()}, domain.System)
	if err != nil {
		t.Fatal(err)
	}
	put(artistPath, map[string]any{"id": artist + 1}, 400)
	put(artistPath, map[string]any{"monitored": true, "monitorNewItems": "bad", "tags": []int64{}}, 400)
	put(artistPath, map[string]any{"monitored": true, "qualityProfileId": 999999, "tags": []int64{}}, 400)
	var edited struct {
		Monitored        bool
		MonitorNewItems  string
		QualityProfileID int64
		Tags             []int64
	}
	get(artistPath, 200, &edited)
	if edited.Monitored || edited.MonitorNewItems != "new" || !slices.Equal(edited.Tags, []int64{tagID}) {
		t.Fatalf("rejected artist edit changed state: %+v", edited)
	}
	rec = put(artistPath, map[string]any{"monitored": true, "monitorNewItems": "none", "qualityProfileId": profileUpdate.ID,
		"metadataProfileId": lidarrDefaultMetadataProfileID, "rootFolderPath": root, "path": filepath.Join(root, "Example Artist"), "tags": []int64{}}, 202)
	if err := json.Unmarshal(rec.Body.Bytes(), &edited); err != nil || !edited.Monitored || edited.MonitorNewItems != "none" ||
		edited.QualityProfileID != profileUpdate.ID || len(edited.Tags) != 0 {
		t.Fatalf("artist edit: %s (%v)", rec.Body, err)
	}
	checkMonitored(false)

	newRoot := t.TempDir()
	if _, err := library.AddFolder(ctx, st, library.FolderInput{Path: newRoot, Kind: "music"}, nil, domain.System); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "Example Artist"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tracks.flac", "unmapped.flac"} {
		if err := os.WriteFile(filepath.Join(root, "Example Artist", name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(artistPath, map[string]any{"rootFolderPath": newRoot, "path": filepath.Join(newRoot, "Example Artist")}, 409)
	put(artistPath+"?moveFiles=true", map[string]any{"rootFolderPath": newRoot, "path": filepath.Join(newRoot, "different")}, 400)
	put(artistPath+"?moveFiles=true", map[string]any{"path": filepath.Join(newRoot, "Example Artist")}, 202)
	service.Register(jobQueue)
	if err := jobQueue.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(jobQueue.Stop)
	deadline := time.Now().Add(5 * time.Second)
	for {
		var state string
		err := st.Read().QueryRow("SELECT state FROM jobs WHERE kind = ? ORDER BY id DESC LIMIT 1", library.KindMoveTitle).Scan(&state)
		if err != nil {
			t.Fatal(err)
		}
		if state == "done" {
			break
		}
		if state == "failed" || time.Now().After(deadline) {
			t.Fatalf("artist move job state: %s", state)
		}
		time.Sleep(25 * time.Millisecond)
	}
	for _, name := range []string{"tracks.flac", "unmapped.flac"} {
		data, err := os.ReadFile(filepath.Join(newRoot, "Example Artist", name))
		if err != nil || string(data) != name {
			t.Fatalf("artist file after move: %q, %v", data, err)
		}
	}
	var moved struct{ RootFolderPath string }
	get(artistPath, 200, &moved)
	if moved.RootFolderPath != newRoot {
		t.Fatalf("artist root after move: %q want %q", moved.RootFolderPath, newRoot)
	}
}

type lidarrArtistSource struct {
	artist metadata.Artist
}

func (s lidarrArtistSource) SearchArtists(context.Context, string) ([]metadata.Artist, error) {
	return []metadata.Artist{s.artist}, nil
}

func (s lidarrArtistSource) Artist(_ context.Context, mbid string) (metadata.Artist, error) {
	if mbid != s.artist.MBID {
		return metadata.Artist{}, metadata.ErrArtistNotFound
	}
	return s.artist, nil
}

func (s lidarrArtistSource) Pressings(context.Context, string) ([]metadata.Pressing, error) {
	return nil, nil
}

func TestLidarrLookupAndAddArtist(t *testing.T) {
	st := settingsStore(t)
	ctx := context.Background()
	root := t.TempDir()
	if err := st.Write(ctx, func(tx *sql.Tx) error {
		_, err := database.Insert(tx, "library_folders", &mediafiles.LibraryFolder{Kind: "music", Path: root, Health: "ok"}, domain.System)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const mbid = "f82bcf78-5b69-4622-a5ef-73800768d9ac"
	src := lidarrArtistSource{metadata.Artist{MBID: mbid, Name: "Compatibility Band", Type: "group"}}
	q := jobs.New(st, jobs.Options{})
	svc := &library.Service{Store: st, Queue: q, Artists: src}
	srv := Lidarr(Deps{Store: st, Library: svc, Queue: q})
	send := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(method, "/lidarr/api/v1"+path, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s %s: %d want %d, %s", method, path, w.Code, status, w.Body)
		}
		return w
	}
	var matches []struct {
		ForeignArtistID string
		Folder          string
	}
	w := send("GET", "/artist/lookup?term=mbid:"+mbid, "", 200)
	if err := json.Unmarshal(w.Body.Bytes(), &matches); err != nil || len(matches) != 1 || matches[0].ForeignArtistID != mbid || matches[0].Folder != src.artist.Name {
		t.Fatalf("lookup: %s (%v)", w.Body, err)
	}
	body, err := json.Marshal(map[string]any{"foreignArtistId": mbid, "rootFolderPath": root, "monitored": false, "monitorNewItems": "new",
		"metadataProfileId": lidarrDefaultMetadataProfileID, "addOptions": map[string]any{"monitor": "none"}})
	if err != nil {
		t.Fatal(err)
	}
	w = send("POST", "/artist", string(body), 201)
	var added struct {
		ID                int64
		ForeignArtistID   string
		Monitored         bool
		MonitorNewItems   string
		RootFolderPath    string
		MetadataProfileID int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &added); err != nil || added.ID <= 0 || added.ForeignArtistID != mbid || added.Monitored ||
		added.MonitorNewItems != "new" || added.RootFolderPath != root || added.MetadataProfileID != lidarrDefaultMetadataProfileID ||
		w.Header().Get("Location") != "/lidarr/api/v1/artist/"+itoa(added.ID) {
		t.Fatalf("add artist: %s (%v)", w.Body, err)
	}
	send("GET", "/artist/"+itoa(added.ID), "", 200)
	send("POST", "/artist", string(body), 400)
	send("DELETE", "/artist/"+itoa(added.ID)+"?addImportListExclusion=true", "", 200)
	send("GET", "/artist/"+itoa(added.ID), "", 404)
	send("POST", "/artist", string(body), 400)
}
