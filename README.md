# datenight

A multiplayer, turn-based date night game for adults. Host a session, share
a 5-character code with your partner(s), and take turns being assigned an
action — with an optional photo/video prompt — that escalates through four
levels as the group completes more of them.

## Install

You need Docker with the Compose plugin. To play over the internet you also need a reverse proxy with HTTPS in front.

1. Make a folder and fetch the two files:

   ```sh
   mkdir datenight && cd datenight
   curl -fsSLO https://raw.githubusercontent.com/voidgrid/datenight/main/docker-compose.yaml
   curl -fsSL -o config.yaml https://raw.githubusercontent.com/voidgrid/datenight/main/config.yaml.example
   ```

2. Make the folders for the saved games and your media. The container runs as user 1000, which must be able to write to
   `data/` and read `config.yaml` and `static/images/`:

   ```sh
   mkdir -p data static/images
   sudo chown -R 1000:1000 data
   ```

3. Edit `config.yaml`:
   - Set `app_secret_key` to the output of `openssl rand -hex 32`.
   - Set `server.public_url` to the address players will use, such as `https://datenight.example.com`.
   - For login, fill in `oidc` (see [Login](#login)). To let anyone host a game, set `oidc.enabled: false`.
   - To try it over plain HTTP, set `server.secure_cookies: false` and leave `public_url` out.

4. Start it:

   ```sh
   docker compose pull
   docker compose up -d
   ```

5. Open `http://<server>:9150`, or your own address once the proxy points at port 9150. If it does not start,
   `docker compose logs` says why.

Media is optional: see [Action media](#action-media).

## Updating

```sh
docker compose pull
docker compose up -d
```

Saved games are in `data/`; back that folder up first. Update when nobody is playing.

`:latest` is the newest stable release and `:beta` the newest of any kind, pre-releases included. To stay on one version,
put its tag in `docker-compose.yaml`, such as `:v0.7.0`.

**From v0.7 or older**, do this once:

- Change the callback at your OIDC provider from `/oidc-callback` to `/oidc/callback`.
- Run `sudo chown -R 1000:1000 data`, because the container no longer runs as root.

## Running without Docker

This needs Go 1.27 and a clone of the repo:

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
  `public_url` is the address players use; set it when running behind a
  proxy.
- `app_secret_key` — signs the session cookies. Generate one with
  `openssl rand -hex 32`.
- `oidc` — optional. If `enabled: true`, hosting a game requires login via
  an OIDC provider (tested against [PocketID](https://github.com/pocket-id/pocket-id)).
  Joining a game never requires auth.
- `progression` — thresholds for advancing between the four action levels.
- `actions` — the action catalog: each key must match a directory under
  `static/images/<action>/`.

### Login

1. Create a client at your OIDC provider with this callback URL, exactly:
   `https://<your address>/oidc/callback`
2. Put its client ID, client secret and the provider's address in the `oidc` section of `config.yaml`.
3. Set `server.public_url` to `https://<your address>`, without the callback path:

   ```yaml
   server:
     public_url: "https://datenight.example.com"
   ```

With `public_url` set, login works only through that address, not through an IP address or `localhost`. Without it, the
app builds the address from each request, so the proxy has to pass on the host name and send `X-Forwarded-Proto: https`.

If the provider rejects the callback URL, compare the one it registered with the `redirect_uri` in the browser's address
bar. They must match exactly, including `https://`. If it starts with `http://`, set `public_url`.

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

## Development

Everything runs in Docker, so no Go install is needed: `scripts/test.sh`, `scripts/lint.sh`, `scripts/fmt.sh`,
`scripts/vuln.sh` and `scripts/build.sh`. `pre-commit install` sets up the hooks.
Each `v*` tag publishes `ghcr.io/voidgrid/datenight` through GitHub Actions.

## Notes

- Game state lives in memory for speed and is mirrored to SQLite
  (`./data/games.db`) on every change, so active games survive restarts.
  Games untouched for 24h are pruned on startup.

## License

MIT. See [LICENSE](LICENSE).
