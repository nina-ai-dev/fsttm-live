package web

import "testing"

// the events nina-live's pages act on reach them (her setup's narration said by the browser; the photos'
// picker QR and an album's photos; her context lines): an event not in shown never leaves the panel
func TestNinaEventsShown(t *testing.T) {
	for _, k := range []string{"setup_say", "photos_pick", "album_photos", "view", "stage", "settings"} {
		if !shown[k] {
			t.Errorf("%s: not sent to her pages", k)
		}
	}
}
