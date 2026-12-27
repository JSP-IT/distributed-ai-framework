package adapters

import (
	"cmp"
	"context"
	"encoding/json"
	"hash/fnv"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Mock gives predictable answers without any model, for development, tests and the demo. Everything it does is marked
// as mock in the results: it follows simple rules and understands nothing.
type Mock struct {
	Latency time.Duration
}

// Names of the mock models.
const (
	MockText  = "mock-text"
	MockEmbed = "mock-embed"
)

const mockDimensions = 64

// Probe always succeeds.
func (m *Mock) Probe(context.Context) (Status, error) {
	return Status{Version: "mock", Models: []Model{
		{Name: MockText, Capabilities: []string{Generate}}, {Name: MockEmbed, Capabilities: []string{Embed}},
	}}, nil
}

func (m *Mock) wait(ctx context.Context) error {
	if m.Latency <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(m.Latency)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Generate answers by the purpose that the handler gives.
func (m *Mock) Generate(ctx context.Context, r GenerateRequest) (GenerateResponse, error) {
	if r.Model != MockText {
		return GenerateResponse{}, errf(false, "the mock provider has no model %q for text", r.Model)
	}
	if err := m.wait(ctx); err != nil {
		return GenerateResponse{}, err
	}
	var out string
	switch r.Hint.Purpose {
	case "summarize":
		n := 3
		if f, ok := r.Hint.Data["maxSentences"].(float64); ok {
			n = int(f)
		}
		out = strings.Join(firstN(sentences(r.Hint.Text), n), " ")
	case "classify":
		out = toJSON(map[string]any{"label": bestLabel(r.Hint), "reason": "mock: most shared words"})
	case "extract":
		out = toJSON(extract(r.Hint))
	case "translate":
		lang, _ := r.Hint.Data["targetLanguage"].(string)
		out = "[mock " + lang + "] " + r.Hint.Text
	case "structured":
		var schema map[string]any
		_ = json.Unmarshal(r.Schema, &schema)
		out = toJSON(sample(schema, 0))
	default:
		out = "[mock] " + strings.Join(firstN(sentences(r.Prompt), 2), " ")
	}
	return GenerateResponse{out, len(strings.Fields(r.System + " " + r.Prompt)), len(strings.Fields(out))}, nil
}

// Embed hashes the words into a small vector, so that texts with the same words are close to each other.
func (m *Mock) Embed(ctx context.Context, r EmbedRequest) (EmbedResponse, error) {
	if r.Model != MockEmbed {
		return EmbedResponse{}, errf(false, "the mock provider has no model %q for embeddings", r.Model)
	}
	if err := m.wait(ctx); err != nil {
		return EmbedResponse{}, err
	}
	var out EmbedResponse
	for _, t := range r.Texts {
		v := make([]float32, mockDimensions)
		ws := words(t)
		for _, w := range ws {
			h := fnv.New32a()
			_, _ = h.Write([]byte(w))
			s := h.Sum32()
			sign := float32(1)
			if s&(1<<31) != 0 {
				sign = -1
			}
			v[s%mockDimensions] += sign
		}
		var sum float64
		for _, x := range v {
			sum += float64(x * x)
		}
		if sum == 0 {
			v[0], sum = 1, 1
		}
		for i := range v {
			v[i] = float32(math.Round(float64(v[i])/math.Sqrt(sum)*1e5) / 1e5)
		}
		out.Vectors = append(out.Vectors, v)
		out.InputTokens += len(ws)
	}
	return out, nil
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func firstN(s []string, n int) []string { return s[:min(n, len(s))] }

var sentenceEnd = regexp.MustCompile(`([.!?])\s+`)

func sentences(t string) []string {
	t = strings.Join(strings.Fields(t), " ")
	return strings.Split(sentenceEnd.ReplaceAllString(t, "$1\n"), "\n")
}

func words(t string) []string {
	return strings.FieldsFunc(strings.ToLower(t), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func bestLabel(h Hint) string {
	labels, _ := h.Data["labels"].([]any)
	have := words(h.Text)
	best, bestScore := "", -1
	for _, l := range labels {
		m, _ := l.(map[string]any)
		name, _ := m["name"].(string)
		desc, _ := m["description"].(string)
		score := 0
		for _, w := range words(name + " " + desc) {
			for _, t := range have {
				if t == w {
					score++
				}
			}
		}
		if score > bestScore {
			best, bestScore = name, score
		}
	}
	return best
}

var number = regexp.MustCompile(`-?\d+(?:[.,]\d+)?`)

func extract(h Hint) map[string]any {
	out := map[string]any{}
	fields, _ := h.Data["fields"].([]any)
	for _, f := range fields {
		m, _ := f.(map[string]any)
		name, _ := m["name"].(string)
		label := cmp.Or(asString(m["description"]), strings.ReplaceAll(name, "_", " "))
		re, err := regexp.Compile(`(?im)(?:^|\b)` + regexp.QuoteMeta(label) + `\s*[:=]\s*(.+?)\s*$`)
		if err != nil {
			continue
		}
		found := re.FindStringSubmatch(h.Text)
		if found == nil {
			continue
		}
		switch m["type"] {
		case "number":
			if n, err := strconv.ParseFloat(strings.Replace(number.FindString(found[1]), ",", ".", 1), 64); err == nil {
				out[name] = n
			}
		case "boolean":
			out[name] = slices.Contains([]string{"yes", "true", "kyllä"}, strings.ToLower(found[1]))
		default:
			out[name] = found[1]
		}
	}
	return out
}

func asString(v any) string { s, _ := v.(string); return s }

// sample makes the smallest value that follows the common parts of a JSON Schema.
func sample(s map[string]any, depth int) any {
	if e, ok := s["enum"].([]any); ok && len(e) > 0 {
		return e[0]
	}
	if c, ok := s["const"]; ok {
		return c
	}
	switch s["type"] {
	case "object":
		out := map[string]any{}
		props, _ := s["properties"].(map[string]any)
		if depth < 8 {
			for k, v := range props {
				if p, ok := v.(map[string]any); ok {
					out[k] = sample(p, depth+1)
				}
			}
		}
		return out
	case "array":
		n := 1
		if f, ok := s["minItems"].(float64); ok {
			n = max(n, int(f))
		}
		out := []any{}
		item, _ := s["items"].(map[string]any)
		for range min(n, 100) {
			out = append(out, sample(item, depth+1))
		}
		return out
	case "integer", "number":
		if f, ok := s["minimum"].(float64); ok {
			return f
		}
		return 1
	case "boolean":
		return true
	case "null":
		return nil
	}
	return "mock"
}
