<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/banner-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/banner-light.svg">
    <img alt="Hoshiki — Single-Binary Go and SQLite Personal Publishing Engine" src="docs/assets/banner-light.svg" width="100%">
  </picture>

  <p>
    <strong>English</strong> ·
    <a href="README.zh-TW.md">繁體中文</a> ·
    <a href="README.zh-CN.md">简体中文</a> ·
    <a href="README.ja.md">日本語</a>
  </p>

  <p>
    <a href="https://github.com/hoshimoe/Hoshiki/actions/workflows/check.yml"><img src="https://img.shields.io/github/actions/workflow/status/hoshimoe/Hoshiki/check.yml?branch=main&label=CI&style=flat-square&color=4c5cb2" alt="CI Status"></a>
    <img src="https://img.shields.io/badge/Go-Pure--Go%20SQLite-b03f34?style=flat-square" alt="Go and Pure-Go SQLite">
    <img src="https://img.shields.io/badge/Deploy-Single%20Static%20Binary-a87a34?style=flat-square" alt="Single Static Binary">
    <img src="https://img.shields.io/badge/Themes-4%20Built--In%20%2B%20Custom-3b4996?style=flat-square" alt="4 Built-in Themes">
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-525766?style=flat-square" alt="MIT License"></a>
  </p>

  <p>
    <strong>A quiet, self-hosted personal blog and publishing engine written in Go, pure-Go SQLite, and server-rendered HTML.</strong><br>
    One static executable with embedded assets, four literary themes, browser-side compressed search, immersive translation, OIDC login, and lossless Typecho migration.
  </p>
</div>

---

## Visual Preview

Every screenshot below is rendered directly by Hoshiki's embedded Go templates, stylesheets, and web fonts — no external build step or frontend framework required at runtime.

<table>
  <tr>
    <td width="50%">
      <img src="docs/screenshots/home-celestia-day.png" alt="Hoshiki Celestia Day theme homepage">
      <p align="center"><sub><strong>Celestia · Day</strong> — Warm washi parchment, astrolabe hairline, vermilion seal, and pinned notices</sub></p>
    </td>
    <td width="50%">
      <img src="docs/screenshots/home-celestia-night.png" alt="Hoshiki Celestia Night theme homepage">
      <p align="center"><sub><strong>Celestia · Night</strong> — Deep observatory sky, subtle starfield, champagne accents, automatic or manual toggle</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="docs/screenshots/article-reader.png" alt="Hoshiki article reader with reading outline and Chroma code highlighting">
      <p align="center"><sub><strong>Editorial Reader</strong> — Collapsible Reading Outline, Chroma server-side syntax highlighting, and Immersive Translation</sub></p>
    </td>
    <td width="50%">
      <img src="docs/screenshots/admin-console.png" alt="Hoshiki standalone admin console">
      <p align="center"><sub><strong>Admin Console</strong> — Independent management UI for posts, pages, drafts, revisions, media, comments, modules, and roles</sub></p>
    </td>
  </tr>
</table>

---

## Why Hoshiki?

Most self-hosted blogs break down under runtime sprawl — databases to tune, Node runtimes to patch, plugins that silently corrupt content. **Hoshiki** treats personal publishing as long-lived craft:

| Area | Design |
|---|---|
| **Single Static Binary** | Compiled with `CGO_ENABLED=0` and `embed.FS` for templates, CSS, vanilla JS, and subset fonts. Production requires **no Node.js** and no external runtime dependencies. |
| **Pure-Go SQLite Reliability** | Same pure-Go SQLite driver (`modernc.org/sqlite`) on Windows development and Linux deployment, with `WAL`, `FULL` sync, foreign keys, exclusive process lock, and revision-checked optimistic updates. PostgreSQL & MySQL repository contracts are also tested in CI. |
| **Paper, Ink & Four Themes** | Ships with **Celestia**, **Lumen**, **Paper**, and **Midnight** sharing one semantic component layer, with Light / Dark / System modes and an external Go `html/template` [theme engine](docs/themes.md). |
| **Zero-SQL Client-Side Search** | Public search downloads a compressed index on demand and runs CJK, short-term, and literal substring matching inside a browser Web Worker — zero full-text SQL load on the server ([docs/search.md](docs/search.md)). |
| **Immersive Reading Craft** | Markdown or HTML editing, server-rendered **Chroma** syntax highlighting, collapsible **Reading Outline**, `#` heading permalinks, **Immersive Translation** (built-in OpenCC Simplified/Traditional + browser Translator API), and keyboard-navigable image lightbox. |
| **Revisions, Drafts & Pages** | Working drafts and published snapshots stay strictly separated. Browse paginated revision history (20 per page) and restore any earlier version into a new draft before publishing. Supports custom page templates (`default`, `wide`, `landing`, archive, friends, category boards). |
| **Passwordless OIDC & RBAC** | No local passwords stored. Authenticates owners and readers via OIDC (Authorization Code + S256 PKCE + RS256 JWKS + introspection), encrypted backend tokens with key rotation, CSRF protection, and role-based permissions ([docs/identity.md](docs/identity.md)). |
| **Modular Runtime** | Built-in `friends` and `notices` modules plus public [module registration](docs/modules.md), [transactional commands & events](docs/module-runtime.md), and [admin UI extensions](docs/admin-extensions.md). |
| **Lossless Typecho Migration** | Four-stage offline migration (`inspect`, `plan`, `apply`, `verify`) preserving slugs, URL redirects, comment threads, attachment hashes, and Typecho G theme emotes. |

---

## Quick Start

### 1. Build from Source

Recommended with [hoshi-build](https://github.com/Hoshivel/hoshi-build) using `.hoshi-build.yaml`:

```sh
hoshi test
hoshi build
```

Or using standard Go and npm toolchains:

```sh
go test ./...
go vet ./...
go build -o hoshiki ./cmd/hoshiki
npm ci && npm test
```

Static Linux release binary:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags="-X main.version=$(git rev-parse HEAD)" \
  -o hoshiki ./cmd/hoshiki
```

### 2. Configure & Run

Copy `config.example.yaml` and `secrets.example.yaml` outside the repository (keep secrets mode `0600`), update `public_url` and data paths, then validate, initialize, and start:

```sh
hoshiki check-config --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki init         --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki serve        --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
```

- **Public site**: configured via `listen` (default `127.0.0.1:26820`)
- **Sign-in & Admin**: `/login` and `/admin` (unauthenticated requests to `/admin` redirect to `/login?return=/admin`)
- **Offline Theme Switch** (when OIDC is not yet configured):

```sh
hoshiki theme --mode list --config /etc/hoshiki/config.yaml
hoshiki theme --mode set --theme celestia --config /etc/hoshiki/config.yaml
```

- **Offline entries** (local or SSH shell). Stop the standalone SQLite service first so maintenance can acquire its lock.

```sh
entry() { hoshiki entry --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml "$@"; }
entry --kind post --status draft
entry --mode get --slug welcome
entry --mode upsert --input - <<'JSON'
{"kind":"post","slug":"welcome","language":"zh-Hant","title":"歡迎","body":"你好","visibility":"public","allow_comments":true,"allow_feed":true,"translations":[{"lang":"en","title":"Welcome","body":"Hello"}]}
JSON
entry --mode publish --slug welcome --revision 1
entry --mode withdraw --slug welcome
```

`upsert` accepts one JSON object (file or stdin, up to 8 MiB). It selects by ID or by kind and slug, including drafts. Without an ID, `kind` defaults to `post`. Updates preserve omitted `kind`, `slug`, `author_name`, `visibility` and `published_at`. **All other input fields are replaced**, so include the full body, translations, taxonomies and settings. Supply a positive `revision` for optimistic locking. If the target is missing, the update fails.

Use `--id` or `--slug` for `get`, `publish`, `withdraw`, `trash` and `restore`. Specify `--kind` if a slug matches both a post and a page. Writes are audited as `operator` unless you specify `--actor`.

For safe retries, repeat the same input, actor, options and `--idempotency-key` (8–160 bytes, up to 152 with `upsert --publish`).

- With an explicit key, `upsert` without an ID or positive revision **only creates**. External providers require a slug for new posts.
- For keyed updates, supply `--id` or a matching slug and a positive `--revision` (also accepted in JSON). Keyed state changes also require a positive `--revision`.
- With `--publish` or `"publish":true`, saving and publishing are separate operations. If publication fails, the saved revision remains available. After repairing missing media, retry the same keyed command.

---

## Core Features in Detail

### Themes & Visual Vocabulary

All four built-in themes share `internal/web/templates/page.gohtml` and `internal/web/assets/base.css`, differing only in palette tokens and celestial ornaments ([docs/visual.md](docs/visual.md)):

- **Celestia (星穹)** — Warm washi paper with indigo twilight, champagne gold blooms, astrolabe hairline ornament, and starry night sky.
- **Lumen (流光)** — Twilight lilac glow over warm paper with soft night stars.
- **Paper (紙頁)** — Pure paper and blue-black ink, typography-first with zero background blooms.
- **Midnight (夜讀)** — Cool dawn paper by day, deep blue starlit observatory by night.

### Comments, Media & Reader Preferences

- **Threaded Comments**: Paginated root threads with chronological nested replies, draft recovery, moderation, withdrawal, optional email reply notifications ([docs/notifications.md](docs/notifications.md)), and privacy-preserving proxied Gravatar avatars (`/avatars/`).
- **Responsive Media Pipeline**: Automatic `320` / `640` / `960` / `1600` px thumbnails, EXIF auto-orientation, metadata stripping on newly uploaded images, animated GIF preservation, and attachment validation for PDF, UTF-8 text, and ZIP.
- **Custom Emotes & Stickers**: System defaults, kaomoji, Hoshiki stickers, theme emotes, and admin-managed site/member sticker packs.
- **Reader Settings (`/settings`)**: Cookie consent, light/dark/system appearance, external link behavior, comment sort order, and friend-list sorting.

### Typecho 1.3.0 Migration

Export from MariaDB with `tools/export-typecho.py` (Python 3.11+ & PyMySQL) without copying passwords, emails, IPs, or login credentials:

```sh
umask 077
mkdir -p /private/source/usr
python3 tools/export-typecho.py \
  --root /var/www/blog.example.com \
  --database typecho \
  --prefix typecho_ \
  --socket /run/mysqld/mysqld.sock \
  --source-url https://blog.example.com > /private/typecho.json
cp -a /var/www/blog.example.com/usr/uploads /private/source/usr/

hoshiki migrate-typecho --mode inspect --source /private/typecho.json
hoshiki migrate-typecho --mode plan    --source /private/typecho.json
hoshiki migrate-typecho --mode apply   --source /private/typecho.json --config /etc/hoshiki/config.yaml
hoshiki migrate-typecho --mode verify  --source /private/typecho.json --config /etc/hoshiki/config.yaml
```

Typecho **G theme** comment stickers are supported via `tools/export-typecho-g-emotes.py` and `hoshiki migrate-typecho-emotes`.

### Portable Export, Backup & Deployment

```sh
# Portable JSON + media + per-file SHA-256 manifest
hoshiki export  --scope public  --output /private/public-export  --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki export  --scope private --output /private/private-export --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml

# Consistent SQLite snapshot + immutable media backup & verified restore
hoshiki backup  --output /private/backup-2026-12-01 --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki restore --source /private/backup-2026-12-01 --output /private/restored-site
```

- **Production templates**: `deploy/hoshiki.service` (dedicated `hoshiki` user, loopback listener, read-only binary dir) and `deploy/nginx.conf.example`.
- **Health probes**: `/healthz` (process liveness) and `/readyz` (storage & schema readiness).
- **Strict CSP**: Inline scripts are disallowed across all responses. Optional `public_csp.script_src` and `public_csp.connect_src` allow explicit HTTPS origins only on public HTML pages — never on login, account, admin, or API routes.

### Reproducible Multi-Platform Releases

GitHub Releases trigger `Release` after a full `Check` pass, producing deterministic `CGO_ENABLED=0` archives across **25 targets** (Linux `amd64`/`386`/`arm64`/`armv6`/`armv7`/`loong64`/`ppc64le`/`riscv64`/`s390x`, Windows `amd64`/`386`/`arm64`, macOS `amd64`/`arm64`, FreeBSD, NetBSD, OpenBSD, illumos) with `SHA256SUMS` and GitHub artifact attestations:

```sh
sha256sum -c --ignore-missing SHA256SUMS
gh attestation verify hoshiki_1.2.3_linux_amd64.tar.gz -R hoshimoe/Hoshiki
```

---

## Documentation Index

| Document | Topic |
|---|---|
| [docs/themes.md](docs/themes.md) | Built-in themes, external theme packages, page templates, color modes, translation |
| [docs/visual.md](docs/visual.md) | Shared paper/ink/seal visual vocabulary and typography |
| [docs/search.md](docs/search.md) | Client-side compressed search index and Web Worker matcher |
| [docs/identity.md](docs/identity.md) | OIDC authentication, `auth.Service` interface, roles & permissions |
| [docs/storage-modules.md](docs/storage-modules.md) | Application composition, SQL backends, and revision history API |
| [docs/modules.md](docs/modules.md) | Public module registration and isolated `moduledata` namespaces |
| [docs/module-runtime.md](docs/module-runtime.md) | Queries, commands, durable events, and lifecycle hooks |
| [docs/admin-extensions.md](docs/admin-extensions.md) | Extending the admin console navigation, views, and assets |
| [docs/plugins.md](docs/plugins.md) | Deployment-managed content shortcode plugins |
| [docs/notifications.md](docs/notifications.md) | SMTP & external reply email notification workflow |
| [docs/backup-restore.md](docs/backup-restore.md) | Snapshots, portable exports, and disaster recovery |
| [SECURITY.md](SECURITY.md) | Vulnerability disclosure and security boundaries |

---

## License

Hoshiki is released under the [MIT License](LICENSE). Bundled third-party assets retain their original licenses:

- **Cormorant Garamond** & **Noto Serif TC** subsets — SIL Open Font License 1.1 (`internal/web/assets/fonts/`)
- **OpenCC.js 1.4.2** — MIT License; derived OpenCC dictionaries — Apache License 2.0 (`internal/web/assets/lib/opencc/1.4.2/`)
