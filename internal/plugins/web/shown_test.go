package web

import "testing"

// the events nina-live's pages act on reach them (her setup's narration said by the browser; the photos'
// picker QR and an album's photos; her context lines; her yes-or-no card and her which-one card; the People card's
// finds and reads; the Agenda card's Tasks and Keep panels): an event not in shown never leaves the panel (Pascal, 2026-12-13: the which-one card logged every
// second, never drawn: "choices" did not leave the panel, nor "confirm")
func TestNinaEventsShown(t *testing.T) {
	for _, k := range []string{"setup_say", "photos_pick", "album_photos", "view", "stage", "settings", "confirm", "choices", "contacts", "contact", "tasks", "notes"} {
		if !shown[k] {
			t.Errorf("%s: not sent to her pages", k)
		}
	}
}
