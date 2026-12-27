package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/JSP-IT/distributed-ai-framework/adapters"
)

type documentInput struct {
	Content     string `json:"content"`
	ContentType string `json:"contentType"`
	Encoding    string `json:"encoding"`
	Name        string `json:"name"`
}

type documentParams struct {
	MaxCharacters int `json:"maxCharacters"`
}

type section struct {
	Heading string `json:"heading"`
	Level   int    `json:"level"`
	Text    string `json:"text"`
}

func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func processDocument(_ context.Context, _ Runtime, in documentInput, p documentParams) (any, error) {
	raw := []byte(in.Content)
	if in.Encoding == "base64" {
		var err error
		if raw, err = base64.StdEncoding.DecodeString(in.Content); err != nil {
			return nil, &Error{CodeInvalidInput, "the content is not valid base64", false}
		}
	}
	if !utf8.Valid(raw) {
		return nil, &Error{CodeInvalidInput, "the document is not UTF-8 text", false}
	}
	content := strings.ReplaceAll(strings.TrimPrefix(string(raw), "\ufeff"), "\r\n", "\n")
	var text, title string
	var sections []section
	var err error
	switch in.ContentType {
	case "text/html":
		text, title, sections, err = fromHTML(content)
	case "text/markdown":
		text, sections = content, fromMarkdown(content)
	case "text/csv":
		text, err = fromCSV(content)
	case "application/json":
		var b bytes.Buffer
		if err = json.Indent(&b, []byte(content), "", "  "); err == nil {
			text = b.String()
		}
	default:
		text = content
	}
	if err != nil {
		return nil, &Error{CodeInvalidInput, "the document cannot be read: " + err.Error(), false}
	}
	text = strings.TrimSpace(text)
	if title == "" && len(sections) > 0 {
		title = sections[0].Heading
	}
	truncated := false
	if utf8.RuneCountInString(text) > p.MaxCharacters {
		text, truncated = text[:byteIndex(text, p.MaxCharacters)], true
	}
	out := map[string]any{
		"text": text, "characters": utf8.RuneCountInString(text), "words": len(strings.Fields(text)),
		"lines": strings.Count(text, "\n") + 1, "truncated": truncated, "sha256": sha(raw),
	}
	if title != "" {
		out["title"] = title
	}
	if in.Name != "" {
		out["name"] = in.Name
	}
	if len(sections) > 0 {
		out["sections"] = sections
	}
	return out, nil
}

func fromMarkdown(content string) []section {
	var out []section
	fenced := false
	for line := range strings.SplitSeq(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		level := len(line) - len(strings.TrimLeft(line, "#"))
		if !fenced && level >= 1 && level <= 6 && len(line) > level && line[level] == ' ' {
			out = append(out, section{Heading: strings.TrimSpace(strings.TrimRight(line[level:], "# ")), Level: level})
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].Text += line + "\n"
		}
	}
	for i := range out {
		out[i].Text = strings.TrimSpace(out[i].Text)
	}
	return out
}

func fromCSV(content string) (string, error) {
	r := csv.NewReader(strings.NewReader(content))
	if first, _, _ := strings.Cut(content, "\n"); strings.Count(first, ";") > strings.Count(first, ",") {
		r.Comma = ';'
	}
	r.FieldsPerRecord = -1
	head, err := r.Read()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			return b.String(), nil
		}
		if err != nil {
			return "", err
		}
		for i, v := range row {
			name := fmt.Sprintf("column %d", i+1)
			if i < len(head) {
				name = head[i]
			}
			if i > 0 {
				b.WriteString("; ")
			}
			b.WriteString(name + ": " + v)
		}
		b.WriteByte('\n')
	}
}

func fromHTML(content string) (text, title string, sections []section, err error) {
	root, err := html.Parse(strings.NewReader(content))
	if err != nil {
		return "", "", nil, err
	}
	var b strings.Builder
	newline := func() {
		if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") {
			b.WriteByte('\n')
		}
	}
	var walk func(n *html.Node)
	start := 0 // where the text of the last section starts
	closeSection := func() {
		if len(sections) > 0 {
			sections[len(sections)-1].Text = strings.TrimSpace(b.String()[start:])
		}
	}
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			if s := strings.Join(strings.Fields(n.Data), " "); s != "" {
				if t := b.String(); t != "" && !strings.HasSuffix(t, "\n") && !strings.HasSuffix(t, " ") {
					b.WriteByte(' ')
				}
				b.WriteString(s)
			}
			return
		}
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.Script, atom.Style, atom.Noscript, atom.Template, atom.Svg, atom.Iframe:
				return
			case atom.Title:
				if title == "" && n.FirstChild != nil {
					title = strings.TrimSpace(n.FirstChild.Data)
				}
				return
			case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
				newline()
				closeSection()
				from := b.Len()
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c)
				}
				sections = append(sections, section{Heading: strings.TrimSpace(b.String()[from:]), Level: int(n.Data[1] - '0')})
				newline()
				start = b.Len()
				return
			case atom.P, atom.Div, atom.Li, atom.Tr, atom.Br, atom.Section, atom.Article, atom.Table, atom.Ul, atom.Ol, atom.Pre, atom.Blockquote:
				newline()
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	closeSection()
	return b.String(), title, sections, nil
}

type embedInput struct {
	Texts []string `json:"texts"`
}

type embedParams struct {
	BatchSize int `json:"batchSize"`
}

func vectors(ctx context.Context, rt Runtime, texts []string, batch int) (string, [][]float32, error) {
	var out [][]float32
	model := ""
	for i := 0; i < len(texts); i += batch {
		res, err := rt.Embed(ctx, adapters.EmbedRequest{Texts: texts[i:min(i+batch, len(texts))]})
		if err != nil {
			return "", nil, err
		}
		model = res.Model
		out = append(out, res.Vectors...)
	}
	for _, v := range out {
		if len(v) == 0 || len(v) != len(out[0]) {
			return "", nil, &Error{CodeInvalidOutput, "the model gave vectors of different lengths", true}
		}
	}
	return model, out, nil
}

func embed(ctx context.Context, rt Runtime, in embedInput, p embedParams) (any, error) {
	_, v, err := vectors(ctx, rt, in.Texts, max(1, p.BatchSize))
	if err != nil {
		return nil, err
	}
	return map[string]any{"vectors": v, "dimensions": len(v[0])}, nil
}

type ragInput struct {
	Text   string `json:"text"`
	Source string `json:"source"`
}

type ragParams struct {
	ChunkSize int  `json:"chunkSize"`
	Overlap   int  `json:"overlap"`
	Embed     bool `json:"embed"`
}

type chunk struct {
	Index  int       `json:"index"`
	Start  int       `json:"start"` // characters from the beginning of the text
	End    int       `json:"end"`
	Text   string    `json:"text"`
	SHA256 string    `json:"sha256"`
	Vector []float32 `json:"vector,omitempty"`
}

func prepareRAG(ctx context.Context, rt Runtime, in ragInput, p ragParams) (any, error) {
	if p.Overlap*2 > p.ChunkSize {
		return nil, &Error{CodeInvalidInput, "overlap can be at most half of chunkSize", false}
	}
	chunks := chunkText(in.Text, p.ChunkSize, p.Overlap)
	out := map[string]any{"chunks": chunks}
	if in.Source != "" {
		out["source"] = in.Source
	}
	if p.Embed && len(chunks) > 0 {
		texts := make([]string, len(chunks))
		for i, c := range chunks {
			texts[i] = c.Text
		}
		model, v, err := vectors(ctx, rt, texts, 32)
		if err != nil {
			return nil, err
		}
		for i := range chunks {
			chunks[i].Vector = v[i]
		}
		out["embeddingModel"] = model
	}
	return out, nil
}

// chunkText cuts at a paragraph, sentence or word when there is one in the second half of a chunk.
func chunkText(text string, size, overlap int) []chunk {
	r := []rune(text)
	out := []chunk{}
	for start := 0; start < len(r); {
		end := min(start+size, len(r))
		if end < len(r) {
			window := string(r[start:end])
			for _, sep := range []string{"\n\n", ". ", "\n", " "} {
				if i := strings.LastIndex(window, sep); i > 0 {
					if at := utf8.RuneCountInString(window[:i+len(sep)]); at > size/2 {
						end = start + at
						break
					}
				}
			}
		}
		if t := string(r[start:end]); strings.TrimSpace(t) != "" {
			out = append(out, chunk{Index: len(out), Start: start, End: end, Text: t, SHA256: sha([]byte(t))})
		}
		if end == len(r) {
			break
		}
		start = max(start+1, end-overlap)
	}
	return out
}

type combineInput struct {
	Items []map[string]any `json:"items"`
}

type combineParams struct {
	RequiredFields []string `json:"requiredFields"`
	GroupBy        string   `json:"groupBy"`
}

func combine(_ context.Context, _ Runtime, in combineInput, p combineParams) (any, error) {
	type bad struct {
		Index   int      `json:"index"`
		Missing []string `json:"missing"`
	}
	invalid := []bad{}
	groups := map[string]int{}
	items := in.Items
	if items == nil {
		items = []map[string]any{}
	}
	for i, it := range items {
		var missing []string
		for _, f := range p.RequiredFields {
			if v := at(it, f); v == nil || v == "" {
				missing = append(missing, f)
			}
		}
		if missing != nil {
			invalid = append(invalid, bad{i, missing})
		}
		if p.GroupBy != "" {
			key := "-"
			if v := at(it, p.GroupBy); v != nil {
				key = fmt.Sprint(v)
			}
			groups[key]++
		}
	}
	out := map[string]any{"total": len(items), "valid": len(items) - len(invalid), "invalid": invalid, "items": items}
	if p.GroupBy != "" {
		out["groups"] = groups
	}
	return out, nil
}

func at(v any, path string) any {
	for part := range strings.SplitSeq(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[part]
	}
	return v
}
