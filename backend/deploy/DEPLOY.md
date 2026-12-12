# Deploying exitd

One binary on one small box (an EC2 `t2.micro` is enough), behind Caddy for
TLS, run by systemd. No container, no cluster, no queue.

## 1. Build (on your machine)

SQLite is pure Go (`modernc.org/sqlite`), so cross-compiling needs no cgo:

```sh
cd backend
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X github.com/Swastik221/Exit/backend/internal/httpapi.Version=$(git rev-parse --short HEAD)" \
  -o bin/exitd-linux ./cmd/exitd
```

## 2. Box setup (once)

```sh
sudo useradd --system --home /opt/exit --shell /usr/sbin/nologin exit
sudo mkdir -p /opt/exit/data && sudo chown -R exit:exit /opt/exit
# Caddy: https://caddyserver.com/docs/install (Debian/Ubuntu package)
```

Open ports 80 and 443 in the security group (80 is needed for the ACME challenge).
Point your domain's A record at the box.

## 3. Install

```sh
scp bin/exitd-linux box:/tmp/exitd
scp deploy/exitd.service deploy/Caddyfile box:/tmp/
ssh box
sudo install -o exit -g exit -m 755 /tmp/exitd /opt/exit/exitd
sudo install -m 644 /tmp/exitd.service /etc/systemd/system/exitd.service
sudo install -m 644 /tmp/Caddyfile /etc/caddy/Caddyfile   # edit the hostname first
```

Secrets go in `/opt/exit/.env` (copy `backend/.env.example`, fill it in), and
the Firebase service-account JSON next to it. Both readable by `exit` only:

```sh
sudo install -o exit -g exit -m 600 .env /opt/exit/.env
sudo install -o exit -g exit -m 600 firebase-sa.json /opt/exit/firebase-sa.json
```

Production values in `/opt/exit/.env` (the server refuses to start if a required one is missing):

| Key | Value |
|---|---|
| `EXIT_ENV` | `production` |
| `COINGECKO_API_KEY` | the Analyst key (required in production) |
| `SOLANA_RPC_URL` | a Helius or QuickNode URL; the public endpoint rate-limits |
| `FCM_CREDENTIALS_FILE` | `/opt/exit/firebase-sa.json` |
| `EXIT_AUTH_DOMAIN` / `EXIT_AUTH_URI` | your domain / `https://your.domain`; the app's `EXPO_PUBLIC_AUTH_DOMAIN` / `EXPO_PUBLIC_AUTH_URI` must match |
| `EXIT_DEMO_ENABLED` | `true`: demo mode is a shipped feature (it is off by default in production) |
| `EXIT_TRUST_PROXY_HEADERS` | `true` (Caddy is the only client) |

## 4. Run

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now exitd
sudo systemctl reload caddy
curl https://api.example.com/healthz     # {"status":"ok","push":"fcm","market":"coingecko_pro",...}
journalctl -u exitd -f                   # JSON logs; secrets are never logged
```

The app's `EXPO_PUBLIC_EXIT_API_URL` is then `https://api.example.com`.

## Upgrading

Copy the new binary over `/opt/exit/exitd` and `sudo systemctl restart exitd`.
Migrations run at start-up and are additive.
