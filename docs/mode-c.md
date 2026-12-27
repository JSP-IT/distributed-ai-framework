# One model on several computers (mode C, experimental)

**This does not work yet, on purpose.** The framework has an interface for it and a calculation of what it would need, in
[experimental/modelsharding](../experimental/modelsharding/modelsharding.go). There is no runtime behind the interface, and
the controller, the agent and the console do not use it.

For work with many documents you do not need it: [batches and pipelines](jobs.md) give every computer whole tasks, need
little network and survive the loss of a computer.

## What it would mean

A model that is too large for one computer is cut into parts by layers. Each new token passes through every part in turn,
over the network:

```mermaid
flowchart LR
  a["Computer A<br>layers 1–20"] -->|activations| b["Computer B<br>layers 21–40"]
  b -->|chosen token| a
```

So it is a way to run a model that otherwise would not fit, **not a way to make it faster**. The computers do not become
one graphics processor, and their memory is not one memory: each holds its own part and waits for the others.

## Requirements

| | |
|---|---|
| **Memory** | Each computer needs room for its layers, its share of the attention cache (which grows with the context), and the runtime itself, on one device. Main memory and graphics memory do not add up |
| **Latency** | Every token crosses every connection. The delays add up, and one answer cannot be faster than they allow. Below 1 ms between computers is reasonable; Wi-Fi and the internet are not |
| **Bandwidth** | Little for each token (a few to tens of kilobytes), but a long prompt moves that much for every one of its tokens at once. A gigabit network or better |
| **Runtime** | The same version, the same model file and matching settings on every computer; a runtime that can divide models |
| **Failure** | If one computer stops, the whole session ends. All of them must be free at the same time, which is hard with computers that people use |
| **Security** | Runtimes that divide models usually have no authentication of their own, and the activations tell about the text. The connections would need their own encryption, and every member must be allowed to see the data |

The calculation gives the least possible time in the network and the highest possible speed. For example, with 0.3 ms
round trips and activations of 10 kB on a gigabit network, two computers spend at least 0.38 ms of network time on each
token. What the computers calculate comes on top, and is usually much more. It is a calculation, not a measurement.

```go
estimate, err := modelsharding.Calculate(model, members) // layers for each member, network time, warnings
```

## Before it can be enabled

1. A connector to an existing runtime that implements `modelsharding.Runtime`. A candidate is the RPC backend of
   llama.cpp, which its authors call experimental and unsafe for open networks.
2. Connections with the same mutual TLS as the rest, directly between the members, with the owners' permission. Today the
   agents only connect to the controller and have no open ports.
3. A reservation of several nodes at once in the scheduler, and a clear end when one of them leaves.
4. **Measurements** on at least two real computers: time to the first token, tokens per second, memory of each member and
   traffic, compared with (a) the same model on one computer if it fits, (b) a smaller model on one computer, and (c)
   separate tasks in mode A. The results of `Measured` go next to the estimate.
5. A test in which a member disappears in the middle.

Until all of these exist, the console and the API say nothing about it, and neither should anybody else.
