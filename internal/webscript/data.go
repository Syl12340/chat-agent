package webscript

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// data.* exists so a model can narrow, order and shape what it already fetched
// inside one call. That is the difference between "send me the page and I will think"
// and "give me these twelve rows": the filtering happens over the observation the
// host already holds, and it costs a step instead of a model turn.

func (c *runner) transform(index int, step Step) (*value, *Failure) {
	source, bad := c.alias(index, step)
	if bad != nil {
		return nil, bad
	}
	switch source.kind {
	case kindLinks, kindTables, kindRows, kindMatches, kindSearch, kindList, kindLocator:
	default:
		return nil, stepFailure(index, step, failure(StageScript, CodeInvalidStep,
			fmt.Sprintf("from holds a %s value; data steps read a list such as page.links, page.table, page.find, web.search or workspace.list", source.kind)))
	}
	items := source.items
	switch step.Op {
	case OpDataCount:
		return &value{kind: kindNumber, data: map[string]any{"count": len(items)}}, nil
	case OpDataFilter:
		needle := strings.ToLower(strings.TrimSpace(step.Filter))
		kept := make([]any, 0, len(items))
		for _, item := range items {
			haystack := strings.ToLower(itemField(item, step.Field))
			if strings.Contains(haystack, needle) {
				kept = append(kept, item)
			}
		}
		items = kept
	case OpDataSort:
		sorted := append([]any(nil), items...)
		sort.SliceStable(sorted, func(left, right int) bool {
			a, b := strings.ToLower(itemField(sorted[left], step.Field)), strings.ToLower(itemField(sorted[right], step.Field))
			if step.Desc {
				return a > b
			}
			return a < b
		})
		items = sorted
	case OpDataProject:
		projected := make([]any, 0, len(items))
		for _, item := range items {
			object, ok := item.(map[string]any)
			if !ok {
				return nil, stepFailure(index, step, failure(StageScript, CodeUnsupportedValue, "data.project needs items that are objects; a table row is a list, so project it by exporting it instead"))
			}
			selected := map[string]any{}
			for _, field := range step.Fields {
				if value, ok := object[field]; ok {
					selected[field] = value
				}
			}
			projected = append(projected, selected)
		}
		items = projected
	case OpDataTake:
		offset := max(step.Offset, 0)
		if offset >= len(items) {
			items = nil
		} else {
			items = items[offset:]
		}
		limit := step.Limit
		if limit <= 0 {
			limit = 100
		}
		limit = min(limit, c.limits.MaxLinks*4)
		if len(items) > limit {
			items = items[:limit]
		}
	}
	return &value{kind: kindList, data: map[string]any{"items": items, "count": len(items)}, items: items}, nil
}

// itemField projects one field of an item for filter, sort and project. A table row
// has no names, so a numeric field addresses its column.
func itemField(item any, field string) string {
	field = strings.TrimSpace(field)
	switch typed := item.(type) {
	case map[string]any:
		if field == "" {
			return locatorText(typed)
		}
		value, ok := typed[field]
		if !ok {
			return ""
		}
		if text, ok := value.(string); ok {
			return text
		}
		return fmt.Sprint(value)
	case []any:
		if field == "" {
			return locatorText(typed)
		}
		position, err := strconv.Atoi(field)
		if err != nil || position < 0 || position >= len(typed) {
			return ""
		}
		return fmt.Sprint(typed[position])
	case string:
		return typed
	}
	return fmt.Sprint(item)
}

// export publishes one value as a file in the approved workspace.
//
// The artifact descriptor is the deliverable: a relative path, the exact bytes and
// the digest. Delivering it to the user is workspace_share's job, so the model never
// has to paste a file into the transcript and no host path is ever exposed.
func (c *runner) export(index int, step Step) (*value, *Failure) {
	source, bad := c.alias(index, step)
	if bad != nil {
		return nil, bad
	}
	format, err := exportFormat(step.Name, step.Format)
	if err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	payload, rows, err := renderExport(source, format, c.limits.MaxExportBytes)
	if err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	name := withExtension(strings.TrimSpace(step.Name), format)
	digest, err := c.env.Files.Export(name, payload, step.ExpectedSHA256, c.limits.MaxExportBytes)
	if err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	artifact := Artifact{
		Name: filepath.Base(name), Path: name, Format: format,
		Bytes: len(payload), SHA256: digest, Rows: rows,
		Created: c.env.now().UTC().Format("2006-01-02T15:04:05Z"),
	}
	if len(c.artifacts) < maxArtifacts {
		c.artifacts = append(c.artifacts, artifact)
	}
	data := map[string]any{
		"path": name, "bytes": len(payload), "sha256": digest, "format": format, "rows": rows,
		"next": "offer it to the user with workspace_share(path=\"" + name + "\"); it is not attached to this reply",
	}
	return &value{kind: kindObject, data: data}, nil
}

// renderExport turns one step's value into bytes. The row count is what the artifact
// reports, so a caller can tell a header-only csv from a real one.
func renderExport(source *value, format string, maxBytes int) ([]byte, int, error) {
	var (
		payload []byte
		rows    int
		err     error
	)
	switch format {
	case "json":
		payload, err = encodeJSON(exportPayload(source))
		rows = payloadRows(source)
	case "csv":
		payload, rows, err = encodeCSV(source)
	case "md":
		payload, rows, err = encodeText(renderMarkdown(source))
	case "txt":
		payload, rows, err = encodeText(renderText(source))
	default:
		err = failure(StageScript, CodeInvalidStep, "format must be json, csv, md or txt")
	}
	if err != nil {
		return nil, 0, err
	}
	if len(payload) > maxBytes {
		return nil, 0, &Failure{
			Stage: StageWorkspace, Code: CodeExportTooLarge,
			Message: fmt.Sprintf("the %s export is %d bytes and the limit is %d; export fewer rows or split it into several files", format, len(payload), maxBytes),
		}
	}
	return payload, rows, nil
}

// exportPayload is the JSON shape of a value: a page becomes its text, a list becomes
// its items, anything else is its own projection.
func exportPayload(source *value) any {
	switch source.kind {
	case kindPage:
		if source.page == nil {
			return map[string]any{}
		}
		page := source.page.page
		return map[string]any{"url": page.URL, "title": page.Title, "kind": page.Kind, "text": page.Content}
	case kindText, kindObject, kindNumber:
		return source.data
	}
	if source.items != nil {
		return source.items
	}
	return source.data
}

func payloadRows(source *value) int {
	if source.kind == kindPage {
		return 0
	}
	return len(source.items)
}

func encodeJSON(payload any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		return nil, failure(StageWorkspace, CodeExportFailed, "the export could not be encoded as JSON")
	}
	return buffer.Bytes(), nil
}

func encodeCSV(source *value) ([]byte, int, error) {
	var table [][]string
	switch source.kind {
	case kindRows, kindList, kindLinks, kindMatches, kindSearch, kindTables, kindLocator:
		table = csvRows(source.items)
	case kindText, kindPage:
		text := textOf(source)
		table = [][]string{{"text"}, {text}}
	default:
		return nil, 0, failure(StageScript, CodeUnsupportedValue, "csv export needs rows or a list of objects; use format=json for this value")
	}
	if len(table) == 0 {
		return nil, 0, failure(StageScript, CodeUnsupportedValue, "there is nothing to export: the value is an empty list")
	}
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.WriteAll(table); err != nil {
		return nil, 0, failure(StageWorkspace, CodeExportFailed, "the export could not be encoded as csv")
	}
	return buffer.Bytes(), len(table), nil
}

// csvRows keeps a table's own header row and gives a list of objects the union of
// its keys, sorted so the same data always produces the same file.
func csvRows(items []any) [][]string {
	if len(items) == 0 {
		return nil
	}
	first := items[0]
	if rows, ok := first.([]any); ok {
		out := make([][]string, 0, len(items))
		header := make([]string, len(rows))
		for position := range header {
			header[position] = "column" + strconv.Itoa(position+1)
		}
		out = append(out, header)
		for _, item := range items {
			row, ok := item.([]any)
			if !ok {
				continue
			}
			record := make([]string, len(row))
			for position, cell := range row {
				record[position] = fmt.Sprint(cell)
			}
			out = append(out, record)
		}
		return out
	}
	keys := map[string]bool{}
	for _, item := range items {
		if object, ok := item.(map[string]any); ok {
			for key := range object {
				keys[key] = true
			}
		}
	}
	if len(keys) == 0 {
		out := make([][]string, 0, len(items)+1)
		out = append(out, []string{"value"})
		for _, item := range items {
			out = append(out, []string{fmt.Sprint(item)})
		}
		return out
	}
	columns := make([]string, 0, len(keys))
	for key := range keys {
		columns = append(columns, key)
	}
	sort.Strings(columns)
	out := make([][]string, 0, len(items)+1)
	out = append(out, columns)
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		record := make([]string, len(columns))
		for position, column := range columns {
			record[position] = itemField(object, column)
		}
		out = append(out, record)
	}
	return out
}

func encodeText(text string) ([]byte, int, error) {
	if strings.TrimSpace(text) == "" {
		return nil, 0, failure(StageScript, CodeUnsupportedValue, "there is nothing to export: the value has no text")
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return []byte(text), strings.Count(text, "\n"), nil
}

// textOf is the readable body of a page or text value.
func textOf(source *value) string {
	switch source.kind {
	case kindText:
		if object, ok := source.data.(map[string]any); ok {
			if text, ok := object["text"].(string); ok {
				return text
			}
		}
	case kindPage:
		if source.page != nil {
			return source.page.page.Content
		}
	}
	if object, ok := source.data.(map[string]any); ok {
		if text, ok := object["text"].(string); ok {
			return text
		}
	}
	return ""
}

func renderMarkdown(source *value) string {
	switch source.kind {
	case kindPage, kindText:
		return textOf(source)
	}
	if source.items == nil {
		encoded, _ := encodeJSON(source.data)
		return "```json\n" + strings.TrimSpace(string(encoded)) + "\n```"
	}
	if isPlainList(source.items) {
		var out strings.Builder
		for _, item := range source.items {
			out.WriteString("- " + fmt.Sprint(item) + "\n")
		}
		return out.String()
	}
	return markdownTable(csvRows(source.items))
}

func renderText(source *value) string {
	switch source.kind {
	case kindPage, kindText:
		return textOf(source)
	}
	var out strings.Builder
	for _, item := range source.items {
		out.WriteString(locatorText(item))
		out.WriteString("\n")
	}
	if out.Len() == 0 {
		encoded, _ := encodeJSON(source.data)
		return string(encoded)
	}
	return out.String()
}

func isPlainList(items []any) bool {
	for _, item := range items {
		switch item.(type) {
		case string:
		default:
			return false
		}
	}
	return len(items) > 0
}

// markdownTable renders rows as a GFM table, which is what a model reads as a table
// and what a person can paste into a document.
func markdownTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	width := 0
	for _, row := range rows {
		width = max(width, len(row))
	}
	if width == 0 {
		return ""
	}
	var out strings.Builder
	writeRow := func(row []string) {
		out.WriteByte('|')
		for position := 0; position < width; position++ {
			cell := ""
			if position < len(row) {
				cell = strings.ReplaceAll(row[position], "|", `\|`)
			}
			out.WriteString(" " + cell + " |")
		}
		out.WriteByte('\n')
	}
	writeRow(rows[0])
	out.WriteByte('|')
	for position := 0; position < width; position++ {
		out.WriteString(" --- |")
	}
	out.WriteByte('\n')
	for _, row := range rows[1:] {
		writeRow(row)
	}
	return out.String()
}
