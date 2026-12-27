package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JSP-IT/distributed-ai-framework/adapters"
	"github.com/JSP-IT/distributed-ai-framework/workloads"
)

type textInput struct {
	Text string `json:"text"`
}

type summarizeParams struct {
	MaxSentences int    `json:"maxSentences"`
	Language     string `json:"language"`
	Focus        string `json:"focus"`
}

func summarize(ctx context.Context, rt Runtime, in textInput, p summarizeParams) (any, error) {
	one := func(text string) (string, error) {
		system := fmt.Sprintf("You summarize texts. Use at most %d sentences and only facts from the text.", p.MaxSentences)
		if p.Language != "" {
			system += " Write in this language: " + p.Language + "."
		} else {
			system += " Write in the language of the text."
		}
		if p.Focus != "" {
			system += " Focus on: " + p.Focus + "."
		}
		res, err := rt.Generate(ctx, adapters.GenerateRequest{
			System: system + untrusted, Prompt: document(text), Temperature: 0.2,
			Hint: adapters.Hint{Purpose: "summarize", Text: text, Data: map[string]any{"maxSentences": p.MaxSentences}},
		})
		if err != nil {
			return "", err
		}
		s := strings.TrimSpace(res.Text)
		if s == "" {
			return "", &Error{CodeInvalidOutput, "the model gave an empty summary", true}
		}
		return s, nil
	}
	text := in.Text
	// Summarize the parts, then the summaries, until everything fits in one request.
	for range 5 {
		parts := split(text, partSize)
		if len(parts) == 1 {
			break
		}
		var done []string
		for _, part := range parts {
			s, err := one(part)
			if err != nil {
				return nil, err
			}
			done = append(done, s)
		}
		text = strings.Join(done, "\n\n")
	}
	s, err := one(split(text, partSize)[0])
	return map[string]any{"summary": s}, err
}

type label struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type classifyParams struct {
	Labels []label `json:"labels"`
}

func classify(ctx context.Context, rt Runtime, in textInput, p classifyParams) (any, error) {
	var names []string
	var list strings.Builder
	for _, l := range p.Labels {
		names = append(names, l.Name)
		fmt.Fprintf(&list, "- %s: %s\n", l.Name, l.Description)
	}
	schema, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"label"},
		"properties": map[string]any{"label": map[string]any{"enum": names}, "reason": map[string]any{"type": "string"}},
	})
	// The beginning of a document tells its kind.
	text := split(in.Text, partSize)[0]
	raw, err := generateJSON(ctx, rt, adapters.GenerateRequest{
		System: "You classify documents. Choose exactly one of these labels and give a short reason.\n" + list.String() + untrusted,
		Prompt: document(text) + "\n\nAnswer as JSON: {\"label\": \"…\", \"reason\": \"…\"}",
		Hint:   adapters.Hint{Purpose: "classify", Text: text, Data: map[string]any{"labels": p.Labels}},
	}, schema)
	return raw, err
}

type field struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

type extractParams struct {
	Fields []field `json:"fields"`
}

func extractInformation(ctx context.Context, rt Runtime, in textInput, p extractParams) (any, error) {
	props := map[string]any{}
	var list strings.Builder
	for _, f := range p.Fields {
		t := f.Type
		switch t {
		case "":
			t = "string"
		case "date":
			t = "string"
			f.Description += " (as YYYY-MM-DD)"
		}
		props[f.Name] = map[string]any{"type": []string{t, "null"}}
		fmt.Fprintf(&list, "- %s (%s): %s\n", f.Name, t, f.Description)
	}
	schema, _ := json.Marshal(map[string]any{"type": "object", "additionalProperties": false, "properties": props})
	found := map[string]any{}
	for _, part := range split(in.Text, partSize) {
		raw, err := generateJSON(ctx, rt, adapters.GenerateRequest{
			System: "You find information in texts. Give null for a field that the text does not tell; never guess.\n" + list.String() + untrusted,
			Prompt: document(part) + "\n\nAnswer as one JSON object with these fields.",
			Hint:   adapters.Hint{Purpose: "extract", Text: part, Data: map[string]any{"fields": p.Fields}},
		}, schema)
		if err != nil {
			return nil, err
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			return nil, err
		}
		for k, v := range got {
			if s, isText := v.(string); v != nil && (!isText || strings.TrimSpace(s) != "") && found[k] == nil {
				found[k] = v
			}
		}
	}
	missing := []string{}
	for _, f := range p.Fields {
		if s, ok := found[f.Name].(string); ok && f.Type == "date" {
			if _, err := time.Parse(time.DateOnly, s); err != nil {
				delete(found, f.Name) // a date that is not a date is worse than none
			}
		}
		if f.Required && found[f.Name] == nil {
			missing = append(missing, f.Name)
		}
	}
	return map[string]any{"fields": found, "missing": missing}, nil
}

type translateParams struct {
	TargetLanguage string `json:"targetLanguage"`
	SourceLanguage string `json:"sourceLanguage"`
}

func translate(ctx context.Context, rt Runtime, in textInput, p translateParams) (any, error) {
	system := "You are a translator. Translate the text to this language: " + p.TargetLanguage + "."
	if p.SourceLanguage != "" {
		system += " The original is in this language: " + p.SourceLanguage + "."
	}
	system += " Keep the paragraphs, numbers and names. Answer with the translation only."
	var out []string
	for _, part := range split(in.Text, partSize/2) {
		res, err := rt.Generate(ctx, adapters.GenerateRequest{
			System: system + untrusted, Prompt: document(part), Temperature: 0.1,
			Hint: adapters.Hint{Purpose: "translate", Text: part, Data: map[string]any{"targetLanguage": p.TargetLanguage}},
		})
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(res.Text) == "" {
			return nil, &Error{CodeInvalidOutput, "the model gave an empty translation", true}
		}
		out = append(out, strings.TrimSpace(res.Text))
	}
	return map[string]any{"text": strings.Join(out, "\n\n"), "targetLanguage": p.TargetLanguage}, nil
}

type inferInput struct {
	Prompt    string         `json:"prompt"`
	Variables map[string]any `json:"variables"`
}

type inferParams struct {
	Template    string  `json:"template"`
	System      string  `json:"system"`
	MaxTokens   int     `json:"maxTokens"`
	Temperature float64 `json:"temperature"`
}

var placeholder = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.-]+)\s*\}\}`)

func infer(ctx context.Context, rt Runtime, in inferInput, p inferParams) (any, error) {
	prompt := in.Prompt
	if p.Template != "" {
		var unknown []string
		// Values are put in once: a placeholder inside a value stays as it is.
		prompt = placeholder.ReplaceAllStringFunc(p.Template, func(m string) string {
			name := placeholder.FindStringSubmatch(m)[1]
			if v, ok := in.Variables[name]; ok {
				if f, isNumber := v.(float64); isNumber {
					return strconv.FormatFloat(f, 'f', -1, 64)
				}
				return fmt.Sprint(v)
			}
			if name == "prompt" && in.Prompt != "" {
				return in.Prompt
			}
			if !slices.Contains(unknown, name) {
				unknown = append(unknown, name)
			}
			return m
		})
		if len(unknown) > 0 {
			return nil, &Error{CodeInvalidInput, "the input has no value for: " + strings.Join(unknown, ", "), false}
		}
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, &Error{CodeInvalidInput, "give a prompt, or a template and its variables", false}
	}
	res, err := rt.Generate(ctx, adapters.GenerateRequest{System: p.System, Prompt: prompt, MaxTokens: p.MaxTokens, Temperature: p.Temperature})
	return map[string]any{"text": res.Text}, err
}

type structuredInput struct {
	Prompt string `json:"prompt"`
}

type structuredParams struct {
	Schema json.RawMessage `json:"schema"`
	System string          `json:"system"`
}

func structured(ctx context.Context, rt Runtime, in structuredInput, p structuredParams) (any, error) {
	if err := workloads.CheckSchema(p.Schema); err != nil {
		return nil, &Error{CodeInvalidInput, "schema: " + err.Error(), false}
	}
	raw, err := generateJSON(ctx, rt, adapters.GenerateRequest{
		System: strings.TrimSpace(p.System + "\nAnswer with JSON that follows this JSON Schema:\n" + string(p.Schema)),
		Prompt: in.Prompt, Hint: adapters.Hint{Purpose: "structured"},
	}, p.Schema)
	return map[string]any{"data": raw}, err
}
