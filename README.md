# Webhook Receiver

This project gives you two Go servers running inside one Go app container:

- `receiver`: a public webhook endpoint on port `7000`
- `ui`: a Discord-authenticated dashboard on port `7001`

They ship together in one Docker container and route cleanly through Cloudflare Tunnel. In the combined app, both servers share the same in-memory event store directly.

## GitHub Actions and GHCR

This repo includes a GitHub Actions workflow that builds and publishes the container to GitHub Container Registry on:

- pushes to `main`
- version tags like `v1.0.0`
- manual workflow runs

By default, the published image name is:

- `ghcr.io/<owner>/<repo>:latest`

The compose file reads that from `WEBHOOK_APP_IMAGE`, so if your published package uses a different path or tag, update that env var in `.env`.

## What gets logged

Each webhook event includes:

- method, scheme, host, path, raw query string, and parsed query params
- all request headers
- remote address, forwarded headers, and Cloudflare metadata when present
- content length, transfer encoding, user agent
- request body as both a UTF-8 preview and full base64
- SHA-256 hash of the request body
- UTC receive timestamp and generated event ID

## Ports

- `7000`: webhook receiver
- `7001`: authenticated UI

Set `PUBLIC_WEBHOOK_URL` to the public webhook hostname you want shown in the dashboard, such as your Cloudflare Tunnel URL.

## Live-only logging

The receiver only keeps events while at least one authenticated UI session has an open live stream.

- If nobody is viewing the dashboard, incoming webhooks still get a success response but are not retained.
- If the dashboard is open, events are streamed straight into the UI and held in a short in-memory buffer for that live session.

## Quick start

1. Copy `.env.example` to `.env` and fill in your Discord OAuth + secret values.
2. Pull and run:

```powershell
docker compose up -d
```

3. Send a test webhook:

```powershell
curl -X POST http://localhost:7000/test/webhook?source=local `
  -H "Content-Type: application/json" `
  -d '{"hello":"world"}'
```

4. Open `http://localhost:7001`.

For local image testing without GHCR, you can still build manually:

```powershell
docker build -t webhook-reciver:local .
```

## Discord OAuth setup

Create a Discord application and configure:

- redirect URL: `https://your-ui-host/auth/discord/callback`
- scopes used by the app: `identify guilds`

You can lock access down with either:

- `DISCORD_ALLOWED_USER_IDS`: comma-separated list of Discord user IDs
- `DISCORD_ALLOWED_GUILD_IDS`: comma-separated list of Discord server IDs

If both are empty, any Discord account that completes OAuth can sign in.

## Cloudflare Tunnel

You have two common options:

- Use the `cloudflared` service in `docker-compose.yml` with `CLOUDFLARE_TUNNEL_TOKEN`.
- Run your existing Cloudflare Tunnel separately and point it at:
  - `app:7000` for the public webhook hostname
  - `app:7001` for the dashboard hostname

An example ingress file is in [cloudflared/config.example.yml](/f:/GitHub/webhook%20reciver/cloudflared/config.example.yml).

## Storage

Webhook events are kept in memory only while at least one live UI viewer is connected.
