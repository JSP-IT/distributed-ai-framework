# Hardware compatibility

Three different things, which are easy to mix up:

- **Built:** the program compiles for it, on every change in CI.
- **Tested here:** the maintainers have run the tests and the demo on it.
- **Tests on GitHub:** the workflow *Other systems* runs the agent's own tests on GitHub's computers. That is not the same
  as days of use on a real device.

| Computer | Agent | Controller | Built | Tested here | Tests on GitHub |
|---|---|---|---|---|---|
| Linux x64 | yes | yes | yes | **yes** | yes |
| Linux ARM64 | yes | yes | yes | no | set up |
| Raspberry Pi 4 and 5 (64-bit) | yes | yes | yes, as Linux ARM64 | no | no |
| Handlet (Raspberry Pi 4B) | yes | not advised | yes, as Linux ARM64 | no | no |
| macOS, Apple silicon | yes | builds | yes | no | set up |
| macOS, Intel | yes | builds | yes | no | set up |
| Windows x64 | yes | builds | yes | no | set up |
| Raspberry Pi OS 32-bit | no | no | no | no | no |

*Set up* means that the workflow exists; look at its latest run for the result. Tell us about your computer in an issue: a
report with the output of `daf-agent check` helps to change a *no* into a *yes*.

## What the agent can measure

What a system cannot tell is shown as unknown, not guessed.

| | Linux | macOS | Windows |
|---|---|---|---|
| Processor, memory, disk, network delay | yes | yes | yes |
| NVIDIA graphics: model, memory, use | with `nvidia-smi` | – | with `nvidia-smi` |
| AMD graphics: model, memory | with the `amdgpu` driver | – | no |
| Apple graphics | – | known, shares the main memory | – |
| Intel graphics | no | no | no |
| NPU and accelerators | Linux accel devices, Hailo, Coral | Apple Neural Engine, by the processor | no |
| Temperature | yes | no | no |
| Battery | yes | yes | yes |
| Whether somebody uses the computer | desktop session, terminals | yes | only outside the service |

Of these, only Linux x64 without a graphics processor has been tested here. The readers for NVIDIA, AMD, accelerators and
Raspberry Pi are tested with recorded or written samples.

An accelerator in the list is only information. Whether a model uses it is up to the AI runtime.

## How a task is closed in

| | Linux | macOS | Windows |
|---|---|---|---|
| Own process, no inherited secrets | yes | yes | yes |
| Time limit and memory limit | yes | yes | yes |
| Cannot write files or gain rights | yes | no | no |
| No network | where user namespaces are allowed | no | no |

`daf-agent status` and the console show `process+network-namespace` or `process`. The separate network was tested on Linux
x64 outside containers; it is not available in Docker's default settings.

## AI runtimes

| Runtime | State |
|---|---|
| Ollama | Tried with Ollama 0.40 and the real models `gemma3:4b` (`inference.batch`) and `embeddinggemma` (`embedding.generate`), with one node on Linux x64 without a graphics processor. Several computers and graphics processors have not been tried with real models |
| llama.cpp `llama-server` | Written against its documented API, tested with a simulated server |
| Other OpenAI-compatible servers | The same; the example Python adapter is tested for real |
| Cloud services with the same API | The same; off until the owner configures them |
| Mock | For demos and tests; not a model |

## Sizing

The agent needs about 10–25 MB of memory and each running task about 20–100 MB more, without the model. The model runs in
its runtime and needs room for its whole file and its working memory on that one computer.
