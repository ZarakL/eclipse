# Eclipse — Distributed Checkout Automation Platform

A production checkout-automation system built in **Go**, pairing a desktop client (Go + [Wails](https://wails.io) + React) with an always-on serverside monitor that pushes real-time stock alerts and coordinated updates to every connected client over WebSocket. Reverse-engineered a major retailer's **Shape Security / F5** and **PerimeterX** bot-defense to achieve reliable automated checkout at scale.

> **Sanitized portfolio snapshot.** All API keys, license tokens, proxy credentials, captured sessions, account data, and compiled binaries are excluded (see `.gitignore`); secrets read `YOUR_*` and PII is replaced with `example.com`. Not runnable as-is — published to show architecture and engineering.

## System

```
        SERVERSIDE (always-on)                         CLIENTS (N machines)
 ┌───────────────────────────────┐              ┌──────────────────────────────┐
 │ stock monitor → Redis pub/sub  │   WebSocket  │  Eclipse desktop (Wails/Go)   │
 │ eclipse-server (Go)            │◀────wss──────▶│   • task workers (checkout)   │
 │  • Whop license validation     │   <20ms      │   • TLS/JA3 fingerprint pool  │
 │  • Redis→WS broadcast          │   alerts     │   • Shape / PX token harvest  │
 │  • /api/version                │              │   • local Redis fallback      │
 │  • /admin/broadcast-update ────┼──push updates┼──▶ auto-update all clients     │
 └───────────────────────────────┘              └──────────────────────────────┘
          server/                                          client/
```

## Repo layout

| Path | What it is |
|------|------------|
| `client/` | Go + Wails desktop app: task-worker pool, login/OTP, anti-bot token layer, TLS client pool, React frontend (`frontend/`) |
| `client/internal/shape`, `client/shape3_harvester/` | Shape Security challenge handling (Go + Python harvester) |
| `client/internal/worker`, `controller/` | Concurrent checkout workers and the task/session manager |
| `client/internal/login` | Account login + OTP, device-fingerprint generation |
| `server/eclipse-server/` | Go WebSocket server: license validation, Redis subscriber → broadcast, version + update-push endpoints |
| `server/eclipse-railway/` | Railway deployment config for the serverside monitor |

## 🔍 Where the Shape / anti-bot work lives

The two browser-harvesters that defeat the retailer's bot-defense are the core of this project:

| Harvester | GUI entry point | Worker source | Orchestration |
|-----------|-----------------|---------------|---------------|
| **Login harvester** (account OTP login via anti-detect browser) | Accounts tab → *Camoufox OTP Login* (`client/frontend/src/pages/Accounts.jsx`) | **`client/shape3_harvester/login_harvest_worker.py`** (+ `harvest.py`, `harvest_session.py`, `patch_corebundle.py`) | `app.go` `RequestOTPLogin` → `controller/manager.go` `findLoginWorker()` |
| **Shape 3 harvester** (ATC cookie generation) | Harvesters tab → *Shape 3 (ATC — Firefox)* (`client/frontend/src/pages/Harvesters.jsx`) | **`client/shape3_harvester/shape3_worker.py`** (911 lines — Camoufox/Playwright) | `controller/manager.go` `StartShape3HarvesterConfig()` |

The networking side — switching the TLS client to a **Firefox_135 JA4 fingerprint** when a `shape3-atc` cookie is applied — is in **`client/internal/worker/checkout_worker.go`**.

**On the binaries:** the production build compiles these Python workers into `.exe` via PyInstaller/CI (see the `//go:build embed_shape3` embeds in `client/internal/embedded/`); in development the Go launcher runs the `.py` source directly. The compiled `.exe` are intentionally excluded from this sanitized snapshot — the real logic is the Python source above. `client/internal/harvester` and `client/internal/cookiefarmer` are the **legacy Shape 1/2** path, superseded by Shape 3.

## Engineering highlights

- **Sub-20ms alert distribution** from a central monitor to all clients via Redis pub/sub → WebSocket fan-out, with automatic fallback to local Redis if the server is unreachable (zero breaking changes to the client).
- **Coordinated fleet updates**: an `/admin/broadcast-update` endpoint pushes a versioned update notification to every connected client at once — the whole fleet moves together on a push.
- **Anti-bot layer**: reverse-engineered Shape/F5 and PerimeterX, with a supervised TLS-client pool keeping JA3/JA4 fingerprints consistent per session.
- **License-gated**: Whop license validation on connect.
- **Go + Wails** desktop delivery with a React UI, so the automation ships as a native app rather than a script.

## Stack

Go · Wails · React/Vite · WebSocket · Redis (pub/sub) · `tls-client` · Railway

---

*Sanitized portfolio snapshot — architecture reference only.*
