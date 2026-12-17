package views

// Allowed reports whether the capability probe of an upstream-map.v2 entry (such as
// "downloads.pause") answered "allowed". Unknown and denied are both false (pairing.v2).
type Allowed func(entry string) bool

// downloadActionOrder is downloads.v2 "Action order per stage": every candidate, destructive last.
var downloadActionOrder = map[string][]string{
	"downloading": {"pause", "search", "go", "cancel"},
	"stalled":     {"pause", "search", "go", "cancel"},
	"queued":      {"pause", "go", "cancel"},
	"paused":      {"resume", "go", "cancel"},
	"checking":    {"go"},
	"importing":   {"go"},
	"failed":      {"search", "go", "remove"},
	"decide":      {"choose", "keep", "search", "go", "remove"},
	"done":        {"go", "remove"},
	"seeding":     {"go", "remove"},
}

// downloadActions is a row's ordered actions: its stage's candidates that pass downloads.v2
// "Conditions". Review search and keep wait on G-04, so neither is listed. go is navigation: it is
// listed exactly when the row has a to (hasTo), with no capability probe (G-05).
// choose needs exactly one slot id (only show rows carry slot ids in the view) and the pick probe;
// releases.read is a GET with no probe.
func downloadActions(row DownloadRow, allowed Allowed, hasTo bool) []string {
	out := []string{}
	stage := row.Item.Stage
	control := row.CanAct && !row.ClientLocked && !row.DownloaderGone
	for _, a := range downloadActionOrder[stage] {
		ok := false
		switch a {
		case "pause":
			ok = control && allowed("downloads.pause")
		case "resume":
			ok = control && allowed("downloads.resume")
		case "search":
			ok = stage != "decide" && row.CanAct && allowed("downloads.search.active_or_failed")
		case "go":
			ok = hasTo
		case "choose":
			ok = len(row.Slots) == 1 && allowed("releases.pick")
		case "cancel":
			ok = row.CanAct && !row.ClientLocked && allowed("downloads.cancel")
		case "remove":
			ok = row.CanAct && allowed("downloads.remove")
		}
		if ok {
			out = append(out, a)
		}
	}
	return out
}
