package docs

import (
	"encoding/json"
	"strconv"
	"strings"
)

// parseMetadata reads a bundle's metadata.json. Crawlers name things
// differently, so it accepts the usual spellings, and Confluence's own
// shapes as its REST API returns them: version {number, when}, space
// {key}, labels {results: [{name}]}, history.lastUpdated.when.
func parseMetadata(b []byte) *metadata {
	m := &metadata{}
	var raw map[string]any
	if json.Unmarshal(b, &raw) != nil {
		return m
	}
	m.ID = scalar(raw["id"])
	m.Title = scalar(first(raw, "title", "name"))
	m.URL = scalar(first(raw, "url", "link", "web_url", "webUrl"))

	version := first(raw, "version")
	if v, ok := version.(map[string]any); ok {
		m.Version = intOf(v["number"])
		m.Updated = scalar(first(v, "when", "updated", "date"))
	} else {
		m.Version = intOf(version)
	}
	if u := scalar(first(raw, "updated", "when", "version_when", "versionWhen", "last_modified", "lastModified",
		"modified", "updated_at", "updatedAt", "last_updated", "lastUpdated")); u != "" {
		m.Updated = u
	}
	if m.Updated == "" {
		if h, ok := raw["history"].(map[string]any); ok {
			if lu, ok := h["lastUpdated"].(map[string]any); ok {
				m.Updated = scalar(lu["when"])
			}
		}
	}

	switch sp := first(raw, "space", "space_key", "spaceKey").(type) {
	case map[string]any:
		m.Space = scalar(first(sp, "key", "name"))
	default:
		m.Space = scalar(sp)
	}

	labels := first(raw, "labels", "tags")
	if labels == nil {
		if md, ok := raw["metadata"].(map[string]any); ok {
			labels = md["labels"]
		}
	}
	m.Labels = names(labels)

	for _, c := range list(raw["breadcrumbs"]) {
		if s := scalar(c); s != "" {
			m.Breadcrumbs = append(m.Breadcrumbs, s)
		} else if obj, ok := c.(map[string]any); ok {
			if t := scalar(obj["title"]); t != "" {
				m.Breadcrumbs = append(m.Breadcrumbs, t)
			}
		}
	}

	for _, item := range list(raw["attachments"]) {
		obj, ok := item.(map[string]any)
		if !ok {
			if s := scalar(item); s != "" {
				m.Attachments = append(m.Attachments, Attachment{Title: s, File: s})
			}
			continue
		}
		ext, _ := obj["extensions"].(map[string]any)
		a := Attachment{
			Title:     scalar(first(obj, "title", "name", "filename", "fileName", "file_name")),
			File:      scalar(first(obj, "file", "saved_as", "savedAs", "saved_name", "savedName", "local_file", "localFile", "local_path", "localPath", "path", "filename", "fileName", "file_name", "name")),
			MediaType: scalar(first(obj, "mediaType", "media_type", "contentType", "content_type")),
			FileSize:  int64(intOf(first(obj, "fileSize", "file_size", "size"))),
		}
		if ext != nil {
			if a.MediaType == "" {
				a.MediaType = scalar(ext["mediaType"])
			}
			if a.FileSize == 0 {
				a.FileSize = int64(intOf(ext["fileSize"]))
			}
		}
		if a.Title == "" {
			a.Title = a.File
		}
		if a.Title != "" {
			m.Attachments = append(m.Attachments, a)
		}
	}
	return m
}

func first(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil && v != "" {
			return v
		}
	}
	return nil
}

func scalar(v any) string {
	switch v := v.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

func intOf(v any) int {
	switch v := v.(type) {
	case float64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	case map[string]any:
		return intOf(v["number"])
	}
	return 0
}

func list(v any) []any {
	switch v := v.(type) {
	case []any:
		return v
	case map[string]any:
		// Confluence pages its lists: {"results": [...]}.
		if r, ok := v["results"].([]any); ok {
			return r
		}
	}
	return nil
}

// names returns label names from strings or {name} objects.
func names(v any) []string {
	var out []string
	for _, item := range list(v) {
		if s := scalar(item); s != "" {
			out = append(out, s)
		} else if obj, ok := item.(map[string]any); ok {
			if n := scalar(first(obj, "name", "label", "prefix")); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}
