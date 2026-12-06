package arrapi

import (
	"fmt"
	"net/http"
)

// Each row follows the corresponding API's default quality weight order.
// Qualities with the same weight are grouped under successive IDs from 1000.
var radarrProfileOrder = [][]int64{
	{0}, {24}, {25}, {26}, {27}, {29}, {28}, {1}, {2}, {23}, {8, 12}, {20}, {21},
	{4}, {5, 14}, {6}, {9}, {3, 15}, {7}, {30}, {16}, {18, 17}, {19}, {31}, {22}, {10},
}

type sonarrProfileWeight struct {
	qualities []int64
	min, max  float64 // zero max is unbounded
}

var sonarrProfileOrder = []sonarrProfileWeight{
	{[]int64{0}, 1, 199.9},
	{[]int64{1}, 2, 100},
	{[]int64{12, 8}, 2, 100},
	{[]int64{2}, 2, 100},
	{[]int64{13}, 2, 100},
	{[]int64{22}, 2, 100},
	{[]int64{4}, 3, 125},
	{[]int64{9}, 4, 125},
	{[]int64{10}, 4, 0},
	{[]int64{14, 5}, 3, 130},
	{[]int64{6}, 4, 130},
	{[]int64{15, 3}, 4, 130},
	{[]int64{7}, 4, 155},
	{[]int64{20}, 35, 0},
	{[]int64{16}, 35, 199.9},
	{[]int64{17, 18}, 35, 0},
	{[]int64{19}, 35, 0},
	{[]int64{21}, 35, 0},
}

func (h *handler) qualityProfileSchema(w http.ResponseWriter, r *http.Request) {
	formats, err := listFormatRows(r.Context(), h.Store.Read(), h.side)
	if err != nil {
		internalError(w, err)
		return
	}
	qualities := make(map[int64]wireQuality, len(sideQualities[h.side]))
	for _, q := range sideQualities[h.side] {
		qualities[q.ID] = q
	}
	groupID := 1000
	items := []obj{}
	appendWeight := func(ids []int64, bounds *sonarrProfileWeight) {
		entries := make([]obj, 0, len(ids))
		for _, id := range ids {
			quality := qualities[id]
			item := obj{"id": 0, "name": nil, "quality": quality, "allowed": false, "items": []obj{}}
			if bounds != nil {
				item["minSize"], item["maxSize"], item["preferredSize"] = bounds.min, nil, 95
				if bounds.max != 0 {
					item["maxSize"] = bounds.max
				}
			}
			entries = append(entries, item)
		}
		if len(entries) == 1 {
			items = append(items, entries[0])
			return
		}
		group := obj{"id": groupID, "name": fmt.Sprintf("WEB %dp", qualities[ids[0]].Resolution), "quality": nil, "allowed": false, "items": entries}
		if bounds != nil {
			group["minSize"], group["maxSize"], group["preferredSize"] = nil, nil, nil
		}
		groupID++
		items = append(items, group)
	}
	out := obj{"id": 0, "name": "", "upgradeAllowed": false, "cutoff": 0, "minFormatScore": 0, "cutoffFormatScore": 0,
		"minUpgradeFormatScore": 1, "formatItems": formatItems(formats, func(pushedFormat) int { return 0 })}
	if h.side == "sonarr" {
		for _, weight := range sonarrProfileOrder {
			appendWeight(weight.qualities, &weight)
		}
	} else {
		for _, ids := range radarrProfileOrder {
			appendWeight(ids, nil)
		}
		out["language"] = obj{"id": -2, "name": "Original"}
	}
	out["items"] = items
	writeJSON(w, http.StatusOK, out)
}
