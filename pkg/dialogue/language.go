package dialogue

import (
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/nina-ai-dev/fsttm-live/internal/config"
)

// languages: the person's languages, what her transcriber is held to (a short word over her voice was written in
// another language: the Pixel, 2026-12-19, "Stop" as Hindi "yes"): prefs.language, else dialog.languages, else the
// device's own; none known, none (the transcriber detects).
func languages(p config.Prefs, cfg *config.Config) []string {
	if l := bcp47(p.Language); l != "" {
		return []string{l}
	}
	var out []string
	for _, l := range cfg.Dialog.Languages {
		if l = bcp47(l); l != "" {
			out = append(out, l)
		}
	}
	if len(out) > 0 {
		return out
	}
	if l := deviceLanguage(); l != "" {
		return []string{l}
	}
	return nil
}

// deviceLanguage: the device's locale as BCP-47 (Android's system property; elsewhere the environment's), "" unknown.
func deviceLanguage() string {
	if runtime.GOOS == "android" {
		for _, prop := range []string{"persist.sys.locale", "ro.product.locale"} {
			if b, err := exec.Command("getprop", prop).Output(); err == nil {
				if l := bcp47(string(b)); l != "" {
					return l
				}
			}
		}
		return ""
	}
	for _, v := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if l := bcp47(os.Getenv(v)); l != "" {
			return l
		}
	}
	return ""
}

// bcp47: a locale ("en_US.UTF-8", "en-US", "ro") as BCP-47 ("en-US", "ro"); "" for none, C or POSIX.
func bcp47(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, ".@"); i >= 0 {
		s = s[:i]
	}
	s = strings.ReplaceAll(s, "_", "-")
	if s == "" || s == "C" || s == "POSIX" {
		return ""
	}
	parts := strings.Split(s, "-")
	if len(parts[0]) < 2 || len(parts[0]) > 3 {
		return ""
	}
	parts[0] = strings.ToLower(parts[0])
	if len(parts) > 1 && len(parts[1]) == 2 {
		parts[1] = strings.ToUpper(parts[1])
	}
	return strings.Join(parts, "-")
}
