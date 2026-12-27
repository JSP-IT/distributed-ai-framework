# Benchmarks

One question: how much faster is the same batch on three workers than on one, when every task goes through the whole
path? That is the queue in PostgreSQL, the scheduler, mutual TLS, a new process on the node, the check of the result and
the database again.

## Results

Measured on 27 December 2026 with version 0.1.0 before its release, by `deployment/demo/demo.sh bench`.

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

## Read them with these in mind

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

## Measure your own

The demo:

```bash
deployment/demo/demo.sh
deployment/demo/demo.sh bench
```

Your own cluster, with the name of one node to compare with. A token of an operator is enough:

```bash
export DAF_URL=https://ai.example.com DAF_TOKEN=daf_…
dafctl bench --single office-pc --kind model --items 60 --rounds 3
```

`--kind model` uses the models that your nodes have, so a mix of fast and slow computers shows. Run it when the cluster
is otherwise idle, and use enough items to keep every node busy for a while.
