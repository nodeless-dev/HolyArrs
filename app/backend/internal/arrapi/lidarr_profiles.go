package arrapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/HolyArrs/holyarrs/app/backend/internal/core/database"
	"github.com/HolyArrs/holyarrs/app/backend/internal/library"
	"github.com/HolyArrs/holyarrs/app/backend/internal/mediafiles"
)

const lidarrDefaultMetadataProfileID = 1

// For Lidarr clients, the profile points to HolyArrs' existing music
// defaults. Its ID is stable and requires no new stored settings.
func (h *handler) lidarrMetadataProfile(w http.ResponseWriter, r *http.Request) {
	single := r.PathValue("id") != ""
	if single {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		if id != lidarrDefaultMetadataProfileID {
			notFound(w)
			return
		}
	}
	defaults, err := library.ReadMusicDefaults(r.Context(), h.Store.Read())
	if err != nil {
		internalError(w, err)
		return
	}
	profile := lidarrMetadataProfileShape(defaults)
	profile["id"] = lidarrDefaultMetadataProfileID
	profile["name"] = "Default"
	writeLidarrList(w, []map[string]any{profile}, single, nil)
}

func (h *handler) lidarrMetadataSchema(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, lidarrMetadataProfileShape(library.MusicDefaults{}))
}

func lidarrMetadataProfileShape(defaults library.MusicDefaults) map[string]any {
	items := func(field string, names, allowed []string) []map[string]any {
		out := make([]map[string]any, 0, len(names))
		// Lidarr assigns zero-based type IDs in this order and returns
		// the schema in descending order.
		for i := len(names) - 1; i >= 0; i-- {
			name := names[i]
			out = append(out, map[string]any{
				"id": 0, field: map[string]any{"id": i, "name": name},
				"allowed": slices.Contains(allowed, strings.ToLower(name)),
			})
		}
		return out
	}
	return map[string]any{
		"id": 0, "name": nil,
		"primaryAlbumTypes":   items("albumType", []string{"Album", "EP", "Single", "Broadcast", "Other"}, defaults.AlbumTypes),
		"secondaryAlbumTypes": items("albumType", []string{"Studio", "Compilation", "Soundtrack", "Spokenword", "Interview", "Audiobook", "Live", "Remix", "DJ-mix", "Mixtape/Street", "Demo", "Audio drama"}, defaults.SecondaryTypes),
		"releaseStatuses":     items("releaseStatus", []string{"Official", "Promotion", "Bootleg", "Pseudo-Release"}, defaults.ReleaseStatuses),
	}
}

type lidarrQuality struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// These are Lidarr's quality ids. HolyArrs groups formats of comparable
// quality in a single music step, so each step is exposed as a Lidarr group.
var lidarrAudioQualities = map[string][]lidarrQuality{
	"lossy_low": {
		{32, "MP3-8"}, {31, "MP3-16"}, {30, "MP3-24"}, {29, "MP3-32"}, {28, "MP3-40"}, {27, "MP3-48"},
		{26, "MP3-56"}, {25, "MP3-64"}, {24, "MP3-80"}, {23, "MP3-96"}, {33, "MP3-112"}, {22, "MP3-128"}, {5, "MP3-160"},
	},
	"lossy_mid": {
		{1, "MP3-192"}, {8, "MP3-VBR-V2"}, {34, "MP3-224"}, {3, "MP3-256"}, {9, "AAC-192"}, {12, "AAC-VBR"},
		{19, "OGG Vorbis Q5"}, {18, "OGG Vorbis Q6"}, {17, "OGG Vorbis Q7"}, {20, "WMA"},
	},
	"lossy_high": {
		{2, "MP3-VBR-V0"}, {4, "MP3-320"}, {10, "AAC-256"}, {11, "AAC-320"},
		{16, "OGG Vorbis Q8"}, {15, "OGG Vorbis Q9"}, {14, "OGG Vorbis Q10"},
	},
	"lossless":       {{6, "FLAC"}, {7, "ALAC"}, {13, "WAV"}, {35, "APE"}, {36, "WavPack"}},
	"lossless_hires": {{21, "FLAC 24bit"}, {37, "ALAC 24bit"}},
}

type lidarrQualityItem struct {
	ID      int                 `json:"id"`
	Name    string              `json:"name,omitempty"`
	Quality *lidarrQuality      `json:"quality,omitempty"`
	Items   []lidarrQualityItem `json:"items"`
	Allowed bool                `json:"allowed"`
}

func lidarrMusicRules(ctx context.Context, db database.Lister) ([]mediafiles.PickRules, error) {
	rules, err := database.Select[mediafiles.PickRules](ctx, db, "pick_rules", "1 = 1 ORDER BY id")
	return slices.DeleteFunc(rules, func(p mediafiles.PickRules) bool { return !mediafiles.IsMusicRules(p.Body) }), err
}

func (h *handler) lidarrQualityProfiles(w http.ResponseWriter, r *http.Request) {
	single := r.PathValue("id") != ""
	var id int64
	if single {
		var ok bool
		id, ok = pathID(w, r)
		if !ok {
			return
		}
	}
	rules, err := lidarrMusicRules(r.Context(), h.Store.Read())
	if err != nil {
		internalError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(rules))
	for _, rule := range rules {
		if !single || rule.ID == id {
			out = append(out, lidarrQualityProfileShape(rule))
		}
	}
	writeLidarrList(w, out, single, nil)
}

func lidarrQualityProfileShape(rules mediafiles.PickRules) map[string]any {
	body := rules.Body
	items := []lidarrQualityItem{{Quality: &lidarrQuality{ID: 0, Name: "Unknown"}, Items: []lidarrQualityItem{}}}
	cutoff := 0
	for _, step := range body.Steps {
		groupIndex := slices.Index(mediafiles.MusicLadder, step.Quality)
		if groupIndex == -1 {
			continue
		}
		groupID := 1000 + groupIndex
		if body.GoodEnoughAt == step.Quality {
			cutoff = groupID
		}
		qualities := lidarrAudioQualities[step.Quality]
		children := make([]lidarrQualityItem, 0, len(qualities))
		for _, quality := range qualities {
			children = append(children, lidarrQualityItem{Quality: &quality, Allowed: step.Allowed, Items: []lidarrQualityItem{}})
		}
		items = append(items, lidarrQualityItem{ID: groupID, Name: mediafiles.StepWord(step.Quality), Items: children, Allowed: step.Allowed})
	}
	score := 0
	if body.GoodEnoughPoints != nil {
		score = *body.GoodEnoughPoints
	}
	return map[string]any{"id": rules.ID, "name": rules.Name, "upgradeAllowed": true, "cutoff": cutoff,
		"items": items, "minFormatScore": body.MinPoints, "cutoffFormatScore": score, "formatItems": []any{}}
}
