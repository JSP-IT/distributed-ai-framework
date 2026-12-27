# Jobs and pipelines

A **job** has **items** (documents, texts, prompts). A **batch** runs one workload over all of them. A **pipeline** has
several **stages**. Each item in each stage is a **task**, and each try of a task on a node is an **attempt**.

Ready files are in [examples/jobs](../examples/jobs/). Submit them with `dafctl submit --wait <file>`, or paste them into
the console under **New job → Stages (JSON)** when they have stages.

## Workloads

| Name | Input | Parameters | Result | Model |
|---|---|---|---|---|
| `text.summarize` | `text` | `maxSentences`, `language`, `focus` | `summary` | text |
| `text.translate` | `text` | **`targetLanguage`**, `sourceLanguage` | `text` | text |
| `document.classify` | `text` | **`labels`**: a list of `name` and `description` | `label` | text |
| `information.extract` | `text` | **`fields`**: `name`, `description`, `type`, `required` | `fields`, `missing` | text |
| `structured.generate` | `prompt` | **`schema`** (JSON Schema), `system` | `data`, checked against the schema | text |
| `inference.batch` | `prompt` or `variables` | `template` with `{{names}}`, `system`, `maxTokens`, `temperature` | `text` | text |
| `embedding.generate` | `texts` | `batchSize` | `vectors`, `dimensions` | embeddings |
| `rag.prepare` | `text`, `source` | `chunkSize`, `overlap`, `embed` | `chunks`, with vectors when asked | embeddings, if `embed` |
| `document.process` | `content`, `contentType`, `name`, `encoding` | `maxCharacters` | `text`, headings and statistics | none |
| `results.combine` | `items` | `requiredFields`, `groupBy` | one report with the valid items and the groups | none |

Bold ones are required. The console shows the exact schema and an example of each under **Workloads**.
`document.process` reads text, Markdown, HTML, CSV and JSON. PDF and office files must be turned into text first.

A long text is summarized and translated in parts. A model that answers in a wrong form gets one more chance with the
error; after that the attempt fails.

## A batch

```json
{
  "name": "Summaries",
  "workload": "text.summarize",
  "params": { "maxSentences": 2 },
  "items": [{ "id": "note-1", "input": { "text": "The office moves in March…" } }]
}
```

| Field | Default | |
|---|---|---|
| `priority` | 5 | 0–9, the highest first |
| `classification` | `internal` | `public`, `internal`, `confidential`, `restricted`: only nodes, providers and people that may see it |
| `requirements` | | `model` (exact name), `needsGpu`, `memoryMb`, `labels`, `nodeIds` |
| `allowExternalProviders` | `false` | Lets a provider outside see the data, if the node's owner allows it too |
| `discardInputs` | `false` | Removes the inputs when the job ends |
| `timeoutSeconds`, `maxAttempts` | from the workload | |

## A pipeline

```json
{
  "name": "Incoming documents",
  "mode": "pipeline",
  "items": [{ "id": "a.md", "input": { "content": "# Invoice…", "contentType": "text/markdown" } }],
  "stages": [
    { "name": "extract", "workload": "document.process" },
    { "name": "classify", "workload": "document.classify", "dependsOn": ["extract"],
      "input": { "text": "$stages.extract.text" }, "params": { "labels": [{ "name": "invoice" }, { "name": "other" }] } },
    { "name": "summarize", "workload": "text.summarize", "dependsOn": ["extract"],
      "input": { "text": "$stages.extract.text" } },
    { "name": "combine", "workload": "results.combine", "scope": "job", "dependsOn": ["classify", "summarize"],
      "input": { "items": { "$each": { "id": "$itemId", "label": "$stages.classify.label", "summary": "$stages.summarize.summary" } } },
      "params": { "requiredFields": ["label", "summary"], "groupBy": "label" } }
  ]
}
```

```mermaid
flowchart LR
  subgraph item[For every document]
    extract --> classify
    extract --> summarize
  end
  classify --> combine[combine<br>once]
  summarize --> combine
```

`classify` and `summarize` of the same document can run at the same time on different computers. Use
`requirements.labels` or `requirements.model` in a stage to send it to a certain kind of node.

### References in `input`

| | |
|---|---|
| `"$item"`, `"$item.text"` | The item's input, or a field of it. A stage without `input` gets the whole item |
| `"$itemId"` | Its id |
| `"$stages.extract.text"` | A field of an earlier result. The stage must be in `dependsOn` |
| `{"$each": …}` | A list with the template filled for each item. Only in a stage with `"scope": "job"` |
| `"$$5"` | The text `$5` |

Only a whole string can be a reference. Nothing is put inside another text, so a document cannot bring in references of
its own.

### When a part fails

A failed task skips what depends on it, and the job ends as *partial*. With `"allowFailedDependencies": true` a stage runs
anyway, and the missing results are `null`; `results.combine` lists them as not valid. **Run the failed ones again** in
the console, or `POST /api/v1/jobs/{id}/retry`, keeps everything that succeeded.

## States

`queued` → `running` → `succeeded`, `partial` (some tasks did not succeed), `failed` (none did) or `cancelled`.

## Your own workloads

An administrator can make a version of a built-in workload with a name, fixed parameters and limits of its own, for
example `company.brief@1.0.0` that always gives two sentences in Finnish. It is a draft until an administrator approves
it; the controller then signs it. It is still data for an existing handler. A new **handler** is Go code in
`workloads/handlers`, comes with a new version of the agent, and is described in [CONTRIBUTING](../CONTRIBUTING.md).
