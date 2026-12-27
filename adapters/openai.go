package adapters

import (
	"context"
	"encoding/json"
)

// openAI talks to servers with OpenAI-compatible paths below the configured address (…/v1): llama.cpp's llama-server,
// vLLM, LM Studio, the example Python adapter and, when configured as external, cloud services.
type openAI struct {
	*client
	declared []Model
	llamacpp bool
}

func (o *openAI) Probe(ctx context.Context) (Status, error) {
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := o.call(ctx, "GET", "/models", nil, &list); err != nil {
		return Status{}, err
	}
	var found []Model
	for _, m := range list.Data {
		found = append(found, Model{Name: m.ID, Capabilities: guess(m.ID)})
	}
	return Status{Models: offered(found, o.declared)}, nil
}

func (o *openAI) Generate(ctx context.Context, r GenerateRequest) (GenerateResponse, error) {
	in := map[string]any{"model": r.Model, "stream": false, "temperature": r.Temperature, "messages": messages(r)}
	if r.MaxTokens > 0 {
		if o.llamacpp {
			in["max_tokens"] = r.MaxTokens
		} else {
			in["max_completion_tokens"] = r.MaxTokens
		}
	}
	if len(r.Schema) > 0 {
		in["response_format"] = map[string]any{"type": "json_schema",
			"json_schema": map[string]any{"name": "result", "schema": json.RawMessage(r.Schema)}}
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := o.call(ctx, "POST", "/chat/completions", in, &out); err != nil {
		return GenerateResponse{}, err
	}
	if len(out.Choices) == 0 {
		return GenerateResponse{}, errf(true, "the provider gave no answer")
	}
	return GenerateResponse{out.Choices[0].Message.Content, out.Usage.PromptTokens, out.Usage.CompletionTokens}, nil
}

func (o *openAI) Embed(ctx context.Context, r EmbedRequest) (EmbedResponse, error) {
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
		} `json:"usage"`
	}
	if err := o.call(ctx, "POST", "/embeddings", map[string]any{"model": r.Model, "input": r.Texts}, &out); err != nil {
		return EmbedResponse{}, err
	}
	vectors := make([][]float32, len(r.Texts))
	for _, d := range out.Data {
		if d.Index >= 0 && d.Index < len(vectors) {
			vectors[d.Index] = d.Embedding
		}
	}
	for _, v := range vectors {
		if len(v) == 0 {
			return EmbedResponse{}, errf(true, "the provider gave %d vectors for %d texts", len(out.Data), len(r.Texts))
		}
	}
	return EmbedResponse{vectors, out.Usage.PromptTokens}, nil
}
