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
