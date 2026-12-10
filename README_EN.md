<div align="center">

[![简体中文](https://img.shields.io/badge/简体中文-switch-555555)](./README.md)
[![English](https://img.shields.io/badge/English-current-2ea44f)](./README_EN.md)

# Cairn

**Turn a crowd of edge microservices into a product you can carry.**

Install, start, upgrade, and read logs in one console.<br/>
Open a browser and begin. Ship a single binary.

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](./LICENSE)

**Cairn Platform · edge microservices, ready to ship**

</div>

---

## Run it first

Three steps, and the console is on your machine.

```bash
git clone https://github.com/jiwei-cairn/cairn-platform.git
cd cairn-platform
go run .
```

Open **[http://127.0.0.1:1995](http://127.0.0.1:1995)**.

The five pages on the left are the whole workspace: Overview, Manage, Market, Logs, and Settings. Install a service from Manage, watch it start, read its logs, and see it boot in priority order. Connect a Hub when you are ready to publish that combination to another site.

The commands above are enough to try it on Windows. Deliver to the field with the Linux amd64 or arm64 binary.

---

## The problem it takes on

An IoT site is rarely one process. Collection, the bus, rules, storage, and uplink are each their own program, and every customer wants a different mix and a different set of versions. Copying files by hand, lining up startup order, and hunting through scattered logs is how a delivery stalls on site.

Cairn puts that work on one console on the edge device:

- **Services are blocks.** Your own programs and ready-made ones such as NATS, an MQTT broker, or Redis are installed, supervised, and upgraded the same way.
- **A suite is the product.** Pick a set of services at exact versions and publish a `.cairnproduct`. The next delivery installs that list from the market.
- **The site stays yours.** How services talk to each other, and what the product’s own pages do, is up to the product. The platform installs them, starts them in order, and shows you when something goes wrong.

> Small stones, stacked into a mark. Each microservice is a stone you can carry to the next delivery.

---

## What you can do once it is open

| | What you see |
|---|---|
| **Overview** | How many services are running on this device, and whether the host looks healthy |
| **Manage** | Install, start and stop, edit config, set priority and boot-on-start, and publish a group as a suite |
| **Market** | Take services and suites from the Hub and install the listed versions on this machine |
| **Logs** | Program output scrolling live; starts, stops, alerts, upgrades, and publishes kept as supervision events |
| **Settings** | Connect the Hub account and content public key, and adjust the listen port, log quota, and collect interval |

After a service is installed, the platform supervises it as a child process. A crash can restart it according to policy, and the next boot service waits until a TCP or HTTP port is ready. When the platform itself restarts, it adopts processes that are still running, so the site is not started twice.

A bad config edit has a way back. If the package declares a validation command, it runs before the file is saved. A failure leaves the file and the process untouched, and the command output stays in the editor. The last version that passed startup is kept as a restorable last-known-good config.

---

## From blocks to a product you can deliver

```mermaid
flowchart LR
    A[Reusable services] --> B[Install and supervise]
    B --> C[Pin versions]
    C --> D[Publish a product suite]
    D --> E[Another site installs from the market]
    E --> B
```

A product in Cairn is a versioned list, such as `nats-server@2.10.0` and `collector@1.4.0`. Publishing a suite to the Hub carries that list only. The binaries stay in their own service packages. Another device opens the market and installs those same versions, one by one.

The bus is a member of that list. NATS, MQTT, Redis, or a bus you wrote is installed as an ordinary service. You choose the protocol. Cairn adds no configuration runtime of its own.

Boot order is the priority set on each machine: a smaller number starts first, and the next service starts after the previous one is ready, has failed, or the wait times out. Priority and boot-on-start stay on the site and are left out of the suite, so the same product can boot differently at each location.

Remote packages are checked against the content signature before install, and the download index is verified too. The signing public key is imported on the Settings page, separate from the download channel, so a replaced server does not silently replace trust. Until that key is imported, the market and remote upgrades stay unavailable.

---

## Why it is worth trying on one device

- **One file, a whole console.** A single Go binary with the web UI and SQLite embedded, no CGO. Cross-compile to arm64 and take it to the site.
- **Ready when you open it.** The console has no login page. It listens only on `127.0.0.1:1995` by default, so the first try can stay on the device.
- **Upgrades have a source.** The market and OTA follow the Hub index. Local packages cover the first install, reinstall, and downgrade. If this file swap fails, the platform tries to undo that swap.
- **Logs in one place.** Follow, filter, and export standard output in the console. Supervision events are kept for 30 days, with warnings and errors shown first.
- **MIT license.** Put it in your own delivery, and keep changing it for the site in front of you.

---

## Build and deploy

Linux is the delivery target. Windows is for development and bring-up: process supervision, metrics, install, and upgrade all run there.

```bash
make linux          # linux amd64 and arm64 under dist/
make windows        # windows amd64, for development only
make vet            # vet, both-platform build, and unit tests
```

Cross-compilation applies to that command only and leaves the local Go environment unchanged. On Windows you can also:

```powershell
go build -o cairn.exe .
```

On a device, home is the directory next to the binary:

```text
/opt/cairn/
├── cairn
├── data/                 config database and process adoption records
├── services/linux/…      one directory per service
└── logs/
```

The data root is chosen in this order: `--root`, `CAIRN_ROOT`, the directory of the executable, then the current working directory. `go run .` writes into the current directory, which is right for a trial. A packaged run writes beside the binary and stays out of system directories.

Override the listen address with `-addr`. Open it to the LAN only when you mean to, and close it with a firewall or a reverse proxy. The Hub password is stored in the local database so upgrades and publishing can reuse it. Point the Hub URL at HTTPS.

---

## Read on

The guides below are written in Chinese.

| Topic | Guide |
|---|---|
| How the console is assembled, and which APIs it exposes | [Backend architecture](./docs/architecture/backend-architecture.md) |
| Page and interaction conventions | [Web design guide](./docs/architecture/web-design-guide.md) |
| How a `.cairnpkg` is built and verified | [Package format](./docs/upgrade/package-format.md) |
| How the Hub catalog, market, and upgrades work | [OTA and Hub](./docs/upgrade/ota-server.md) |
| Choices that are already settled | [Upgrade decisions](./docs/upgrade/decisions.md) |

---

## Ready today

- [x] Install-and-fork supervision, Linux delivery, Windows trial
- [x] Market, Hub publishing, remote upgrade, and local packages
- [x] Product suites, and boot in priority order
- [ ] The first official open-source release

A service wrapper that keeps the platform itself resident, and an upgrade of the platform binary, are not included yet. To start with the operating system, point the systemd unit or scheduled task you already use at this one binary.

---

## Take it to a site

Questions about install, upgrade, or on-site startup order are welcome as an [Issue](https://github.com/jiwei-cairn/cairn-platform/issues). The better next step is to run it and turn the services on one device into the first product suite.

[MIT License](./LICENSE) · Copyright © 2026 Cairn
