# AI runtimes

The agent uses only the runtimes that the owner lists under `providers` in `agent.yaml`. It does not look for others and
does not install or download anything. The console shows each runtime, its models and whether it answers.

```yaml
providers:
  - id: ollama
    type: ollama
    url: http://127.0.0.1:11434
```

| `type` | For | Address |
|---|---|---|
| `ollama` | [Ollama](https://ollama.com) | `http://127.0.0.1:11434` |
| `llamacpp` | `llama-server` of [llama.cpp](https://github.com/ggml-org/llama.cpp) | `http://127.0.0.1:8080/v1` |
| `openai` | Any server with `/models`, `/chat/completions` and `/embeddings` as in the OpenAI API: vLLM, LM Studio, a gateway, a cloud service | `http://…/v1` |
| `mock` | Demos and tests. Follows simple rules, is not a model, and its results are marked | – |

| Setting | |
|---|---|
| `models` | A list of `name` and `capabilities` (`generate`, `embed`), when the name of a model does not tell what it does. If the list is there, only these models are used |
| `external: true` | The provider is outside your network. Needs https, and every job must allow it separately |
| `maxClassification` | The most sensitive data for this provider. `public` by default when it is external |
| `apiKeyFile`, `apiKeyEnv` | A key in a file or an environment variable. It stays on the computer; tasks and the controller never see it |

A provider without `external` can only be at a loopback, private or link-local address. The agent checks the address when
it connects, after the name has been resolved.

**Speed:** `dafctl bench --model gemma3:4b` measures how fast a model answers on your computers, and compares models and
computers with each other ([benchmarks](../benchmarks/README.md)). It does not tell how good the answers are.

**Embeddings** of different models cannot be compared. Give the model's name in the job, so that every node uses the same.

**Graphics:** with `allowGpu: false` the agent asks Ollama to use the processor only. Other runtimes decide when they
start; start them the way you want them to work.

**Outside services** may cost money and see your data. Four things must all allow it: `external: true` and
`maxClassification` in the agent, and `allowExternalProviders` and the classification of the job.

## Your own model in Python

[examples/python-adapter/adapter.py](../examples/python-adapter/adapter.py) is a small server with Python's own library
only. Its example model makes vectors from words with ordinary arithmetic. Replace that class with one that calls your
model:

```python
class MyModel:
    name = "my-model"

    def __init__(self):
        self.model = load_it_somehow()

    def generate(self, messages, options):      # and / or: embed(self, texts)
        return self.model.answer(messages[-1]["content"])

MODELS = [MyModel()]
```

Run it as a service of its own on the node and add it to `agent.yaml`:

```yaml
  - id: python
    type: openai
    url: http://127.0.0.1:8090/v1
    models:
      - { name: my-model, capabilities: [generate] }
```

It listens on that computer only and has no login, so do not open it to the network.
