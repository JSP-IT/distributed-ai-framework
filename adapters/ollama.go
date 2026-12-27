package adapters

import (
	"context"
	"encoding/json"
	"math"
	"slices"
)

// ollama talks to Ollama's own API: https://docs.ollama.com/api
type ollama struct {
	*client
	declared []Model
}

func (o *ollama) Probe(ctx context.Context) (Status, error) {
	var v struct {
		Version string `json:"version"`
	}
	if err := o.call(ctx, "GET", "/api/version", nil, &v); err != nil {
		return Status{}, err
	}
	var tags struct {
		Models []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		} `json:"models"`
	}
	if err := o.call(ctx, "GET", "/api/tags", nil, &tags); err != nil {
		return Status{}, err
	}
	var found []Model
	for _, m := range tags.Models {
		model := Model{Name: m.Name, SizeMB: uint32(min(max(0, m.Size>>20), math.MaxUint32))}
		var show struct {
			Capabilities []string `json:"capabilities"`
		}
		if err := o.call(ctx, "POST", "/api/show", map[string]any{"model": m.Name}, &show); err == nil {
			if slices.Contains(show.Capabilities, "completion") {
				model.Capabilities = append(model.Capabilities, Generate)
			}
			if slices.Contains(show.Capabilities, "embedding") {
				model.Capabilities = append(model.Capabilities, Embed)
			}
		}
		if len(model.Capabilities) == 0 {
			model.Capabilities = guess(m.Name)
		}
		found = append(found, model)
	}
	return Status{Version: v.Version, Models: offered(found, o.declared)}, nil
}

func (o *ollama) Generate(ctx context.Context, r GenerateRequest) (GenerateResponse, error) {
	options := map[string]any{"temperature": r.Temperature}
	if r.MaxTokens > 0 {
		options["num_predict"] = r.MaxTokens
	}
	if r.NoGPU {
		options["num_gpu"] = 0
	}
	in := map[string]any{"model": r.Model, "stream": false, "options": options, "messages": messages(r)}
	if len(r.Schema) > 0 {
		in["format"] = json.RawMessage(r.Schema)
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		PromptEvalCount int `json:"prompt_eval_count"`
		EvalCount       int `json:"eval_count"`
	}
	if err := o.call(ctx, "POST", "/api/chat", in, &out); err != nil {
		return GenerateResponse{}, err
	}
	return GenerateResponse{out.Message.Content, out.PromptEvalCount, out.EvalCount}, nil
}

func (o *ollama) Embed(ctx context.Context, r EmbedRequest) (EmbedResponse, error) {
	var out struct {
		Embeddings      [][]float32 `json:"embeddings"`
		PromptEvalCount int         `json:"prompt_eval_count"`
	}
	in := map[string]any{"model": r.Model, "input": r.Texts}
	if r.NoGPU {
		in["options"] = map[string]any{"num_gpu": 0}
	}
	if err := o.call(ctx, "POST", "/api/embed", in, &out); err != nil {
		return EmbedResponse{}, err
	}
	if len(out.Embeddings) != len(r.Texts) {
		return EmbedResponse{}, errf(true, "the provider gave %d vectors for %d texts", len(out.Embeddings), len(r.Texts))
	}
	return EmbedResponse{out.Embeddings, out.PromptEvalCount}, nil
}

func messages(r GenerateRequest) []map[string]string {
	var m []map[string]string
	if r.System != "" {
		m = append(m, map[string]string{"role": "system", "content": r.System})
	}
	return append(m, map[string]string{"role": "user", "content": r.Prompt})
}
