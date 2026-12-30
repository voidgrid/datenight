# datenight

A multiplayer, turn-based date night game for adults. Host a session, share
a 5-character code with your partner(s), and take turns being assigned an
action — with an optional photo/video prompt — that escalates through four
levels as the group completes more of them.

## Requirements

- Docker + Docker Compose (recommended), **or**
- Go 1.27 for building it yourself

## Running with Docker

```sh
cp config.yaml.example config.yaml   # then fill in real values, see below
mkdir -p data && sudo chown -R 1000:1000 data
docker compose up --build
```

Or, to run the published image instead of building locally:

```sh
cp config.yaml.example config.yaml
mkdir -p data && sudo chown -R 1000:1000 data
docker compose pull
docker compose up
```

The app listens on the port set in `config.yaml` (`server.port`, default
`9150`, mapped to the same host port in `docker-compose.yaml`). Game state
is persisted to SQLite under `./data` (bind-mounted into the container),
so it survives restarts.

The container runs as user 1000, not root. That user must be able to write to `data/` and read `config.yaml` and
`static/images/`. Up to v0.7 it ran as root, so an existing `data/` folder needs the `chown` above once.

## Running locally without Docker

```sh
cp config.yaml.example config.yaml
go run ./cmd/datenight
```

It reads `config.yaml`, `data/` and `static/images/` from the folder it is started in.

## Configuration

All configuration lives in `config.yaml` (gitignored — copy it from
`config.yaml.example` and fill in real values; it holds secrets and is
never committed):

- `server` — host/port to listen on, and `secure_cookies`. Leave
  `secure_cookies: true` unless you're testing locally over plain HTTP
  (secure cookies won't be sent over HTTP, so sessions won't persist).
  `public_url` is optional, see below.
- `app_secret_key` — signs the session cookies. Generate one with
  `openssl rand -hex 32`.
- `oidc` — optional. If `enabled: true`, hosting a game requires login via
  an OIDC provider (tested against [PocketID](https://github.com/pocket-id/pocket-id)).
  Joining a game never requires auth.
- `progression` — thresholds for advancing between the four action levels.
- `actions` — the action catalog: each key must match a directory under
  `static/images/<action>/`.

### Login behind a proxy

Register `https://<your address>/oidc/callback` with the OIDC provider. The app builds that address from the request, so
the proxy has to pass on the host name and send `X-Forwarded-Proto: https`. If it does not, set `server.public_url`.

## Action media

Images/videos live under `static/images/<action>/<level>/`, e.g.
`static/images/kiss/1/some-file.webp`. Level directories are plain
integers (`1`, `2`, `3`, ...) matching the game's progression levels in
`config.yaml`. When picking media for a turn, the app pools every image
from level 1 up through the group's *current* level and picks one at
random — so higher-level directories add spicier options as the game
progresses, but nothing already unlocked disappears. A directory with no
level subfolders, or empty ones, just falls back to a plain dark-grey
background — no image is required for an action to work.

No media ships with datenight: you supply your own. The directory is gitignored and bind-mounted into the container
(`./static/images:/app/static/images` in `docker-compose.yaml`) rather than baked into the image, so you can add,
remove or rearrange media without rebuilding.

## Images

Each `v*` tag publishes `ghcr.io/voidgrid/datenight` through GitHub Actions.

## Development

Everything runs in Docker, so no Go install is needed: `scripts/test.sh`, `scripts/lint.sh`, `scripts/fmt.sh`,
`scripts/vuln.sh` and `scripts/build.sh`. `pre-commit install` sets up the hooks.

## Notes

- Game state lives in memory for speed and is mirrored to SQLite
  (`./data/games.db`) on every change, so active games survive restarts.
  Games untouched for 24h are pruned on startup.

## License

MIT. See [LICENSE](LICENSE).
