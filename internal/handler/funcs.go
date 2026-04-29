package handler

import (
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

var funcs = template.FuncMap{
	"timeAgo": func(t time.Time) string {
		if t.IsZero() {
			return "never"
		}
		d := time.Since(t)
		switch {
		case d < time.Second:
			return "just now"
		case d < time.Minute:
			return formatUnit(int(d.Seconds()), "second")
		case d < time.Hour:
			return formatUnit(int(d.Minutes()), "minute")
		case d < 24*time.Hour:
			return formatUnit(int(d.Hours()), "hour")
		default:
			return formatUnit(int(d.Hours()/24), "day")
		}
	},
	"formatTime": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Local().Format("2006-01-02 15:04:05")
	},
	"truncate": func(n int, s string) string {
		if len(s) <= n {
			return s
		}
		return s[:n] + "…"
	},
	"headerLines": func(h http.Header) []string {
		keys := make([]string, 0, len(h))
		for k := range h {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		lines := make([]string, 0, len(h))
		for _, k := range keys {
			lines = append(lines, k+": "+strings.Join(h[k], ", "))
		}
		return lines
	},
}

func formatUnit(n int, unit string) string {
	if n == 1 {
		return "1 " + unit + " ago"
	}
	return strconv.Itoa(n) + " " + unit + "s ago"
}
