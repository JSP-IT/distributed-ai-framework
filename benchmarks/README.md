# Benchmarks

`dafctl bench` answers two questions with your own computers:

- **How fast do our computers and our models answer?** The same fixed work for each computer and each model.
- **How much faster are all computers together than one?**

It does not tell how good the answers are. [How to look at both](#speed-and-quality-side-by-side) is below.

## Measure your own

Make an API token with the role `operator`; the classification `public` is enough, because the prompts are made up. Then:

```bash
export DAF_URL=https://ai.example.com DAF_TOKEN=daf_…

# One or more models on every computer that has them
dafctl bench --model gemma3:4b --model qwen3:4b

# One computer against all of them, in turns
dafctl bench --model gemma3:4b --single office-pc

# Only these computers, each alone: which one should do the work?
dafctl bench --model gemma3:4b --only office-pc --only workshop-pc

# Long answers in Finnish, and files to keep
dafctl bench --model gemma3:4b --prompts long-fi --json gemma.json --markdown gemma.md
```

| Option | Default | |
|---|---|---|
| `--model` | the only one that there is | The exact name of a model. Many are measured one after another. Without it and with many models to choose from, the command lists them and stops |
| `--single` | | The name of one computer, which is compared with all that have the model |
| `--only` | | The name of a computer that is measured alone. Can be given many times |
| `--prompts` | `short-en` | `short-en`, `short-fi`: questions with an answer of a sentence, at most 128 tokens. `long-en`, `long-fi`: instructions and reports, at most 512 tokens |
| `--items` | `12` | Tasks in a round. Use enough to keep every computer busy: at least a few times the number of tasks that they do at once |
| `--rounds` | `3` | |
| `--json`, `--markdown` | | A file for the results. `-` prints them instead, and the text for people goes to the error output |
| `--names` | | Use the names of the computers. Without it the results say *computer 1*, and only the progress on your screen tells which one that is |
| `--kind cpu` | `model` | Turns HTML pages of 1 MB into text without a model. `--items` is then 60 by default |

Only models in your own network are used: a provider that is marked `external` takes no part, so a benchmark costs
nothing and sends nothing out.

What it does with each model:

1. **Warm-up:** one task for each computer, so that the runtime loads the model. It is not in the results.
2. **Rounds:** a batch of tasks that go through the prompts of the set in order, with temperature 0. When `--single` or
   many `--only` are given, the computers take turns in every round, so that a change in the load meets all of them.

A failed task does not stop the run. It is counted, and so are the new tries of tasks that failed or whose computer was
lost. If a model does not start on any computer, the next model is measured. Ctrl+C cancels the job that is running.

## What the numbers are

An example with the **mock model**, which waits 1.5 seconds and is no model at all. Three agents ran on one computer, each
with one processor core, and other programs kept the computer busy at the same time:

```text
Computers (reported by their agents)
COMPUTER    PROCESSOR                                                          MEMORY  GRAPHICS AND ITS MEMORY  TASKS AT ONCE  RUNTIME
computer 1  Intel(R) Core(TM) i5-6300HQ CPU @ 2.30GHz, 2 threads, linux amd64  0.4 GB  none found               2              mock
computer 2  Intel(R) Core(TM) i5-6300HQ CPU @ 2.30GHz, 2 threads, linux amd64  0.4 GB  none found               2              mock
computer 3  Intel(R) Core(TM) i5-6300HQ CPU @ 2.30GHz, 2 threads, linux amd64  0.4 GB  none found               2              mock

Results
MODEL             COMPUTERS   MEDIAN  FASTEST  SLOWEST  TASKS/S  OUTPUT TOKENS/S  WAIT    FAILED  REPEATED
mock-text (MOCK)  computer 1  9.43 s  9.34 s   9.64 s   1.27     24.6             3.95 s  0       0
mock-text (MOCK)  all 3       3.26 s  3.17 s   3.39 s   3.68     71.2             0.82 s  0       0

mock-text (MOCK): all computers were 2.89 times as fast as one.
MOCK: this is not a real model. It follows simple rules, waits for a set time and counts words as tokens. Its numbers tell only what the framework costs.
```

The command has been tried also with real models: `smollm2:135m` and `qwen2.5:0.5b` with Ollama 0.40.26 on one Linux x64
computer without a graphics processor. It has not been tried with a graphics processor, or with a real model on many
computers.

| Number | |
|---|---|
| Median, fastest, slowest | Measured. The time of a round from the start of its first task to the end of the last one, by the controller's clock |
| Tasks/s | Calculated from measured values: succeeded tasks / time |
| Output tokens/s | Calculated from measured values, **end to end**: output tokens of all tasks / time. It includes the handling of the prompts, the start of a process for each task and the waiting between them. The number that Ollama or another runtime itself shows is only for the writing of the answer, and higher. The runtime counts the tokens; `-` means that it does not tell them. Different models divide the same text into tokens in different ways |
| Wait | Measured. From the submission until a computer got the task, the median. The tasks of a round wait for each other, so more tasks mean a longer wait |
| Failed, repeated | Counted |
| Time of a task | Measured by the computer that did it |
| Processor, memory, graphics and its memory | What the agent of the computer reports |

Nothing is an estimate, and two things are missing on purpose:

- **The memory that a model uses.** The framework measures only the small process of each task. The model is in the
  memory of its runtime, which the agent does not see. Ask the runtime, for example with `ollama ps`.
- **Electricity.** The agents do not measure it.

Before you trust a result:

- Run it when the cluster is otherwise idle and nobody uses the computers. The results tell if the framework had other work
  when the measurement began, but not what other programs did. In our own trial the same work took four times as long on
  the same computer when other programs kept it busy.
- More graphics memory or cores on paper does not show here; the time does. Look also at *tasks at once* and whether the
  owner allows graphics, because the limits of the computers are in force as always.
- A runtime can remember prompts that it has just seen, and can drop a model from memory when it has not been used for a
  while. Ollama does so after five minutes by default. If the rounds are long, keep the model loaded there.
- Temperature 0 makes the answers nearly the same every time, not always exactly the same.

## Compare two results

```bash
dafctl bench --model gemma3:4b --only office-pc   --json before.json
dafctl bench --model gemma3:4b --only workshop-pc --json after.json
dafctl bench compare before.json after.json
```

It compares the same models, and refuses when the work was not the same: another set of prompts, another number of tasks
or another limit of tokens. The sets have a version and a check sum (SHA-256) in the file, and a set never changes
without a new version. Another number of rounds is fine.

The file is JSON with `"format": "daf-benchmark"` and `"formatVersion": 1`. It has the versions of the controller and the
agents, the models, the set, the settings, the hardware and every round, and `meaning` tells what each number is. It has
no addresses, no names of computers without `--names`, and no prompts or answers. Error codes are there, error messages
are not.

## Speed and quality side by side

This benchmark does not read the answers. A small model can be fast and wrong.
[RAG Quality Studio](https://github.com/JSP-IT/rag-quality-studio) measures the quality of a system that answers from your
documents. It does not talk to this framework, so join the two by name:

1. Measure the speed here: `dafctl bench --model gemma3:4b …`. The result has the name `gemma3:4b`.
2. Let the system that you evaluate use the same model. In the studio, under **Runs → New run**, write exactly the same
   name in the **label**, for example `gemma3:4b`.
3. Do the same with the next model, compare the runs in the studio, and read its figures beside the ones from here.

Use the whole name with its tag: `gemma3:4b` and `gemma3:12b` are different models.

## What the framework itself costs

One question: how much faster is the same batch on three workers than on one, when every task goes through the whole
path? That is the queue in PostgreSQL, the scheduler, mutual TLS, a new process on the node, the check of the result and
the database again.

### Results

Measured on 27 December 2026 with version 0.1.0 before its release, by `deployment/demo/demo.sh bench`. The benchmark with
a model then summarized texts; now it sends the prompts `short-en`, so the numbers of today are not comparable with these.

| Batch | Nodes | Median | Fastest | Slowest | Tasks/s | Compared with one |
|---|---|---|---|---|---|---|
| `model`, 12 tasks | one | 9.21 s | 9.21 s | 9.28 s | 1.3 | |
| | three | 3.14 s | 3.12 s | 3.16 s | 3.8 | **2.94 times as fast** |
| `cpu`, 24 tasks | one | 7.33 s | 7.22 s | 7.51 s | 3.3 | |
| | three | 3.71 s | 3.64 s | 4.91 s | 6.5 | **1.98 times as fast** |

- `model` summarizes short texts with the mock model, which waits 1.5 seconds and hardly uses the processor. It stands
  for a node whose time goes to waiting for its own model.
- `cpu` turns HTML documents of 1 MB into text, without a model.
- Each batch ran three times on one node and three times on all, in turns. The time is from the start of the
  first task to the end of the job, by the controller's clock.

### Read them with these in mind

- **All three workers, the controller and the database ran on one computer** with four processor cores, in Docker. Every
  worker may use one core and run two tasks at a time.
- In `cpu`, one worker can use one core and three can use three. That is where the gain comes from. It stays at two and
  not three, since the controller, the database and other programs need the same four cores. Workers that already use the
  whole computer would gain nothing from a second worker on it.
- Other builds were running on the computer at the same time: its load average was 11.7 before the measurement and 5.3
  after it. The `cpu` numbers suffer from that most.
- The model is simulated. Nothing here tells how fast a real model is, or how well the framework does with graphics
  processors, a slow network or dozens of nodes. None of those has been measured.

An ideal `model` batch would take 9.0 seconds on one node (six rounds of 1.5 s) and 3.0 on three. The rest, 0.1–0.2
seconds for a batch, is the cost of the framework.

### The same on your computer

```bash
deployment/demo/demo.sh
deployment/demo/demo.sh bench
```
