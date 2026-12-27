# Raspberry Pi and Handlet

The agent for Linux ARM64 is one program without dependencies. It needs a 64-bit system such as Raspberry Pi OS Lite, no
desktop, and about 20 MB of memory for itself. It has been built for ARM64 but **not yet tried on a real Raspberry Pi**.

## What a small computer is good for

| Role | Configuration | Notes |
|---|---|---|
| Light worker, preparing documents | [pi4-worker.yaml](../deployment/raspberry-pi/pi4-worker.yaml) | Text extraction, chunks for retrieval, combining results. No model needed |
| Small local model | [pi5-4gb-inference.yaml](../deployment/raspberry-pi/pi5-4gb-inference.yaml) | Raspberry Pi 5 with 4 GB and a model of 1–2 GB. Slow compared with a workstation: measure before you plan on it |
| Processing where the data is | either, with `labels` and `maxClassification` | Jobs that ask for `labels: {site: warehouse}` stay on the computers there |
| Monitoring | [monitor.yaml](../deployment/raspberry-pi/monitor.yaml) | Reports temperature, load, memory and disk, takes no tasks |
| Coordinator | `systemd/daf-controller.service` with PostgreSQL 18 | Enough for a handful of nodes; use an SSD, because a memory card wears out under a database |
| Battery-powered Handlet | [handlet.yaml](../deployment/raspberry-pi/handlet.yaml) | Below |

`mode: lightweight` runs one task at a time.

## Install

Follow [Agent on Linux](installation.md#agent-on-linux), but copy one of the files above instead of `daf-agent init`:

```bash
install -d /etc/daf-agent
install -m 0644 raspberry-pi/pi4-worker.yaml /etc/daf-agent/agent.yaml
```

- **Heat:** the processor slows itself down at 80 °C. The examples stop taking tasks a little earlier.
- **Memory:** the controller cannot see the memory limit of a task if the kernel's memory control group is off. On
  Raspberry Pi OS add `cgroup_enable=memory` to `/boot/firmware/cmdline.txt` for `MemoryMax=` in the service to work. The
  agent's own limit works without it.
- **Model on a Pi 5 with 4 GB:** install [Ollama](https://ollama.com/download/linux), get a small model, and keep its
  file clearly under the free memory; swapping to a memory card is very slow. Then
  `dafctl bench --single <name of the node> --kind model` tells what this computer really does.
- **Accelerators:** Hailo and Coral devices are shown in the console, but no built-in runtime uses them.

## Handlet

[Handlet](https://github.com/JSP-IT/handlet-computer) is a battery-powered Raspberry Pi 4B. Its battery is not visible to
the system, so a small service writes the readings of the Handlet tools' own `battery_monitor.py` to a file that the agent
reads. The two projects stay independent: the only thing between them is that file.

```bash
git clone https://github.com/JSP-IT/handlet-computer.git ~/Handlet      # as the user pi
sudo install -m 0644 raspberry-pi/daf-handlet-battery.service /etc/systemd/system/
sudo systemctl enable --now daf-handlet-battery
cat /run/daf-handlet/battery.json      # {"backend": "max17048", "percent": 81.5, …}
sudo install -m 0644 raspberry-pi/handlet.yaml /etc/daf-agent/agent.yaml
```

- New tasks stop under `minBatteryPercent` (40 in the example), well before the Handlet's own battery guard shuts it down.
- A reading older than five minutes counts as none, and then the agent takes no tasks.
- A gauge that does not tell whether the battery charges (MAX17048) counts as "on battery" always.
- `power-save.sh` of the Handlet tools can turn Wi-Fi off. The tasks of that node then go to others when the lease ends.
