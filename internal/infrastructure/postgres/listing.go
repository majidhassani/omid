package postgres

import (
	"strings"
)

// resolveSort turns a client "column:direction" string into a safe ORDER BY
// clause.
//
// Only the columns a listing declares are reachable, and the direction is one
// of two literals, so nothing a client sends can reach the query as SQL. An
// unknown value falls back to the listing's default rather than failing the
// request: sorting is a presentation choice, not a correctness one.
func resolveSort(raw string, allowed map[string]string, fallback string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return fallback
	}
	name, direction, _ := strings.Cut(value, ":")
	column, permitted := allowed[strings.TrimSpace(name)]
	if !permitted {
		return fallback
	}
	if strings.TrimSpace(direction) == "desc" {
		return column + " DESC"
	}
	return column + " ASC"
}

// searchPattern turns a free-text query into a case-insensitive LIKE pattern,
// escaping the wildcards so a literal % or _ matches itself.
func searchPattern(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	replacer := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)
	return "%" + replacer.Replace(value) + "%"
}
