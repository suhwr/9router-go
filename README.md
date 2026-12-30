<div align="center">

![9router-go](docs/logo.svg)

# 9router-go

### Self-Hosted AI Router, Token Saver & Hardened LLM Gateway (Single Go Binary)

**Satu binari Go tanpa Node.js:** routing OpenAI ↔ Claude ↔ Gemini ↔ Ollama lintas 150+ provider & 1000+ model, hemat 20–40% token dengan RTK, auto-fallback Subscription → Cheap → Free, dan arsitektur keamanan berlapis (vault terenkripsi, raw key non-ekstraktable, 2FA, dan default loopback-only).

[![CI](https://github.com/suhwr/9router-go/actions/workflows/ci.yml/badge.svg)](https://github.com/suhwr/9router-go/actions/workflows/ci.yml)
[![Release](https://github.com/suhwr/9router-go/actions/workflows/release.yml/badge.svg)](https://github.com/suhwr/9router-go/actions/workflows/release.yml)
[![GitHub release](https://img.shields.io/github/v/release/suhwr/9router-go)](https://github.com/suhwr/9router-go/releases/latest)
[![License](https://img.shields.io/github/license/suhwr/9router-go)](https://github.com/suhwr/9router-go/blob/main/LICENSE)

[Mulai Cepat](#-mulai-cepat) • [Fitur & Keamanan](#-fitur-utama--keamanan-bawaan) • [Referensi Konfigurasi](#-referensi-konfigurasi-wajib--disarankan--opsional) • [Panduan Deployment](#-panduan-deployment-per-skenario) • [Checklist Pra-Live](#-checklist-verifikasi-pra-live) • [Security Policy](SECURITY.md)

</div>

> [!NOTE]
> **Edisi Independen & Atribusi:** Repositori ini (`suhwr/9router-go`) adalah edisi independen berfokus keamanan (*Hardened Edition*) yang awalnya berakar dari [`luqman-v1/9router-go`](https://github.com/luqman-v1/9router-go) dan [9Router](https://github.com/decolua/9router). Kedua proyek tersebut tetap dirujuk secara selektif sebagai referensi perubahan provider & protokol, sementara arsitektur keamanan, vault, autentikasi, dan kebijakan rilis dikelola secara mandiri.

---

## Arsitektur Singkat

```text
  CLI / App (Claude Code, Cursor, Codex, Shiroine Bot, dll.)
                       │
                       ▼  http://127.0.0.1:20130/v1 (atau https:// via Cloudflare + Caddy)
  ┌────────────────────────────────────────────────────────────┐
  │                   9router-go (Single Binary)               │
  │  • RTK Token Saver (hemat 20–40% token tool_result)        │
  │  • Translator OpenAI ↔ Claude ↔ Gemini ↔ Ollama            │
  │  • Combo Routing (fallback, round-robin, sticky, fusion)   │
  │  • Per-Model Circuit Breaker & Per-Key Budget/Rate Limit   │
  │  • Encrypted Vault (raw provider key tidak diekspos ke UI) │
  └───────────────┬──────────────┬──────────────┬──────────────┘
                  ▼              ▼              ▼
          [Tier 1: Sub]   [Tier 2: Cheap]  [Tier 3: Free]
        Claude / Codex      GLM / MiniMax   Kiro / OpenCode
```

---

## Fitur Utama & Keamanan Bawaan

### Routing & Produktivitas
- **Single Binary + Svelte 5 Dashboard:** Tidak butuh runtime Node.js; dashboard sudah di-embed di dalam binari Go.
- **RTK Token Saver:** Kompresi otomatis `tool_result` (diff, grep, log) untuk menghemat 20–40% token.
- **Multi-Protocol & Multi-Account:** OpenAI Chat/Responses, Claude Messages, Gemini `v1beta`, Ollama `/api/chat`, Embeddings, Audio, Image/Video, dengan rotasi akun & auto-refresh OAuth.
- **Combo & Circuit Breaker:** Strategi failover, round-robin, sticky, least-busy, fusion, dan per-model breaker agar satu akun bermasalah tidak mematikan seluruh provider.
- **Kontrol Biaya & Kuota:** Limit budget USD/token per API key, rate ceiling (RPM/TPM/RPH/RPD/concurrency), serta tampilan biaya multi-mata uang (USD, IDR, EUR, dll.).
- **Kompatibel 100% dengan Database 9Router:** Membaca langsung `~/.9router/db/data.sqlite` tanpa migrasi destruktif (lihat [`DATABASE.md`](DATABASE.md)).

### Keamanan Bawaan (*Secure-by-Default*)
Dirancang agar pengguna pemula sekalipun mendapat postur keamanan tinggi sejak instalasi pertama:
- **Loopback-Only by Default:** Server hanya listen di `127.0.0.1` (tidak terekspos ke internet/LAN kecuali Anda secara sadar mengubah `HOST` atau memasang reverse proxy).
- **Anti-Default Password di Server Remote:** Password kompatibilitas lokal ditolak untuk akses non-localhost; instalasi remote wajib `INITIAL_PASSWORD` kuat (≥12 karakter) atau `9router-go reset-password`.
- **Proteksi Raw Provider Key:** API key provider disimpan terenkripsi menggunakan `ROUTER_MASTER_KEY` dan tidak pernah dikembalikan dalam bentuk mentah ke browser/UI — bahkan jika sesi dashboard terkompromi.
- **Proteksi Aksi Sensitif (Password + 2FA TOTP):** Mendukung autentikasi 2FA TOTP dan verifikasi ulang bertingkat untuk aksi sensitif, dilengkapi **Security Audit Log** untuk seluruh endpoint backend.
- **SSRF & TLS Guard:** Verifikasi TLS aktif secara bawaan (`STRICT_SSL=true`) dan alamat jaringan privat/metadata cloud diblokir secara bawaan (`ALLOW_PRIVATE_NETWORKING=false`).
- **Update Aman:** Auto-update tanpa pengawasan mati secara bawaan (`AUTO_UPDATE=false`) dan verifikasi tanda tangan diperlukan bila diaktifkan.

---

## Mulai Cepat

### 1. Instalasi (1 Baris)

```bash
# Linux / macOS
curl -fsSL https://raw.githubusercontent.com/suhwr/9router-go/main/install.sh | bash

# Linux x86_64 tanpa AVX (Celeron / Pentium N-series / VM lama)
curl -fsSL https://raw.githubusercontent.com/suhwr/9router-go/main/install-noavx.sh | bash
```

```powershell
# Windows (PowerShell, tanpa admin)
irm https://raw.githubusercontent.com/suhwr/9router-go/main/install.ps1 | iex
```

Atau build dari source (butuh **Go 1.27+** dan **Bun 1.x**):

```bash
git clone https://github.com/suhwr/9router-go.git && cd 9router-go
make web-build   # bun install --frozen-lockfile && bun run build
make build       # menghasilkan ./9router-go
```

### 2. Jalankan Pertama Kali (Lokal)

```bash
9router-go start
9router-go status
# Buka http://127.0.0.1:20130 → atur password kuat → aktifkan 2FA di Settings
```

Perintah harian CLI:

```bash
9router-go start | stop | restart | status | doctor | logs -n 100
9router-go reset-password          # reset password dashboard secara aman dari CLI
9router-go service install         # pasang autostart (systemd user / launchd / Windows)
```

### 3. Hubungkan Client (Claude Code / Cursor / Codex / Cline)

```text
Base URL (OpenAI):    http://127.0.0.1:20130/v1
Base URL (Anthropic): http://127.0.0.1:20130/v1
API Key:              buat di Dashboard → Settings → API Keys
```

---

## Referensi Konfigurasi (Wajib / Disarankan / Opsional)

Salin [`.env.example`](.env.example) lalu kunci izinnya (`chmod 600 .env`). Seluruh nilai bawaan di kode sudah aman; Anda cukup mengisi bagian sesuai tingkat kebutuhan berikut:

### A. Wajib (Minimal untuk Produksi / VPS)

| Variabel | Contoh / Nilai Terbaik | Fungsi & Alasan Keamanan |
| :--- | :--- | :--- |
| `ROUTER_MASTER_KEY` | `openssl rand -base64 32` | Mengenkripsi seluruh kredensial provider & backup. **Simpan di luar `DATA_DIR`** (mis. `~/.config/9router/vault.env` izin `0600`) dan simpan salinannya secara offline. |
| `INITIAL_PASSWORD` | Password acak ≥ 16 karakter | Password awal dashboard di server remote (atau gunakan `9router-go reset-password`). Segera aktifkan **2FA TOTP** setelah login. |
| `DATA_DIR` | `/home/<user>/.9router` atau `/var/lib/9router` | Lokasi database SQLite, state, dan backup (izin direktori `0700`). |
| `HOST` | `127.0.0.1` *(bawaan)* | **Jangan ubah ke `0.0.0.0`** di VPS publik; selalu taruh di belakang reverse proxy HTTPS (Caddy) atau SSH tunnel. |
| `PORT` | `20128` (ekosistem Shiroine) atau `20130` | Port HTTP lokal. |

### B. Sangat Disarankan (Produksi di Belakang Cloudflare + Caddy)

| Variabel | Nilai Terbaik | Fungsi |
| :--- | :--- | :--- |
| `TRUSTED_PROXIES` | `127.0.0.1/32,::1/128` | Hanya percaya header `X-Forwarded-For` dari Caddy lokal (mencegah spoofing IP untuk bypass rate-limit login). |
| `TRUST_CLOUDFLARE` | `true` | Membaca IP klien asli dari `CF-Connecting-IP` hanya bila hop pengirim benar-benar rentang IP resmi Cloudflare. |
| `AUTH_COOKIE_SECURE` | `true` *(bawaan non-localhost)* | Memastikan cookie sesi hanya dikirim melalui HTTPS. |
| `STRICT_SSL` | `true` *(bawaan)* | Menolak sertifikat TLS tidak valid pada koneksi upstream. |
| `ALLOW_PRIVATE_NETWORKING` | `false` *(bawaan)* | Mencegah SSRF ke layanan lokal/LAN/metadata cloud. Untuk Ollama lokal, izinkan hanya per koneksi (`allowPrivateNetworking: true`). |
| `PPROF_ENABLED` | `false` *(bawaan)* | Pastikan selalu mati di produksi agar endpoint profiling tidak terbuka. |
| `AGY_ACP_ALLOW_TOOLS` | `false` *(bawaan)* | Pastikan mati agar request API tidak dapat menjalankan perintah di host. |

### C. Opsional (Sesuai Beban Kerja)

| Variabel | Default | Kapan Perlu Diubah |
| :--- | :--- | :--- |
| `DATABASE_URL` | *(kosong → SQLite)* | Isi `postgres://...` bila ingin menggunakan PostgreSQL (multi-writer / beban tulis tinggi). |
| `JWT_SECRET` | *(auto-generated di `DATA_DIR`)* | Isi `openssl rand -hex 32` hanya bila berbagi sesi di beberapa instance. |
| `MAX_JSON_BODY_SIZE_MB` | `10` | Naikkan ke `32`–`64` bila sesi Claude Code/Codex sering mengirim gambar atau tool output besar. |
| `FETCH_CONNECT_TIMEOUT_MS` | `120000` (2 menit) | Naikkan hingga `600000` untuk prompt reasoning sangat panjang. |
| `RTK_ENABLED` | `true` | Kompresi otomatis `tool_result` (hemat 20–40% token). |
| `HTTP_PROXY` / `HTTPS_PROXY` | *(kosong)* | Egress proxy keluar bila server terkena blokir wilayah. |
| `GEMINI_WEB_ROTATION` | `on` | Set `off` bila cookie Gemini Web masih dipakai di browser aktif. |

---

## Panduan Deployment per Skenario

> **Bingung pilih cara deploy?** Cocokkan dengan kebutuhan Anda di bawah ini.

### Skenario 1 — Komputer Pribadi / Development (Paling Mudah)
- Jalankan `9router-go start` tanpa konfigurasi tambahan.
- Tetap bind `127.0.0.1:20130`, data tersimpan di `~/.9router`.
- Cocok untuk pemakaian pribadi satu mesin.

### Skenario 2 — Single VPS + Cloudflare + Caddy *(Best Practice Produksi)*

> [!IMPORTANT]
> **Pelajaran dari Insiden Keamanan Dashboard Publik:**
> Dashboard menyimpan kendali atas seluruh akun AI Anda. **Pola paling aman adalah hanya mengekspos `/v1/*` ke internet**, sementara dashboard dibuka lewat SSH tunnel (`ssh -L 20128:127.0.0.1:20128 user@vps`) atau domain terpisah di balik **Cloudflare Access (Zero Trust)**. Jika Anda tetap ingin membuka dashboard lewat domain HTTPS, **wajib** gunakan konfigurasi Caddy ketat di bawah + **Password Kuat + 2FA TOTP**.

#### 1. Simpan Vault Key Terpisah (`0600`)

```bash
mkdir -p ~/.config/9router && chmod 700 ~/.config/9router
printf 'ROUTER_MASTER_KEY=%s\n' "$(openssl rand -base64 32)" > ~/.config/9router/vault.env
chmod 600 ~/.config/9router/vault.env
# BACKUP FILE INI KE PASSWORD MANAGER / OFFLINE SEKARANG!
```

#### 2. Unit `systemd` User dengan Sandboxing Ketat (`~/.config/systemd/user/9router.service`)

```ini
[Unit]
Description=9Router Go AI Gateway
After=network-online.target

[Service]
Type=simple
WorkingDirectory=%h
Environment=PORT=20128
Environment=HOST=127.0.0.1
Environment=DATA_DIR=%h/.9router
Environment=TRUSTED_PROXIES=127.0.0.1/32,::1/128
Environment=TRUST_CLOUDFLARE=true
Environment=PPROF_ENABLED=false
Environment=ALLOW_PRIVATE_NETWORKING=false
EnvironmentFile=%h/.config/9router/vault.env
ExecStart=%h/bin/9router-go
Restart=always
RestartSec=3

# Sandboxing: isolasi direktori home, blokir eskalasi privilege & file world-writable
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=tmpfs
BindPaths=%h/.9router
BindReadOnlyPaths=%h/bin
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictSUIDSGID=yes
LockPersonality=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
UMask=0077

[Install]
WantedBy=default.target
```

```bash
loginctl enable-linger "$USER"
systemctl --user daemon-reload
systemctl --user enable --now 9router.service
```

#### 3. Reverse Proxy `/etc/caddy/Caddyfile` (Cloudflare-Only + Anti-Scanner + HSTS)

```caddyfile
(cloudflare_only) {
	@not_cloudflare {
		not remote_ip 127.0.0.1 ::1 173.245.48.0/20 103.21.244.0/22 103.22.200.0/22 103.31.4.0/22 141.101.64.0/18 108.162.192.0/18 190.93.240.0/20 188.114.96.0/20 197.234.240.0/22 198.41.128.0/17 162.158.0.0/15 104.16.0.0/13 104.24.0.0/14 172.64.0.0/13 131.0.72.0/22 2400:cb00::/32 2606:4700::/32 2803:f800::/32 2405:b500::/32 2405:8100::/32 2a06:98c0::/29 2c0f:f248::/32
	}
	respond @not_cloudflare 403

	@known_scanner header_regexp User-Agent (?i)(keyscan|zgrab|masscan|nuclei|nikto|sqlmap)
	respond @known_scanner 403

	@scanner_junk path_regexp (?i)^/(\.env($|\.)|\.git|wp-login\.php|wp-admin|xmlrpc\.php|phpmyadmin|actuator|.*\.php$)
	respond @scanner_junk 404
}

(security_headers) {
	header {
		Strict-Transport-Security "max-age=31536000; includeSubDomains"
		X-Content-Type-Options "nosniff"
		X-Frame-Options "DENY"
		Referrer-Policy "strict-origin-when-cross-origin"
		Permissions-Policy "geolocation=(), microphone=(), camera=()"
		-Server
	}
}

ai-gateway.example.com {
	import cloudflare_only
	import security_headers

	@tor_exit header CF-IPCountry T1
	respond @tor_exit 403

	# OPSI PALING AMAN (API-Only): uncomment blok di bawah bila dashboard hanya dibuka via SSH tunnel
	# @not_api not path /v1/* /health
	# respond @not_api 404

	reverse_proxy 127.0.0.1:20128 {
		lb_try_duration 5s
		lb_try_interval 100ms
		transport http {
			dial_timeout 3s
			keepalive 90s
			keepalive_idle_conns 128
		}
	}
}
```

### Skenario 3 — Docker Compose + PostgreSQL (`deploy/`)

Cocok bila ingin isolasi container penuh (`cap_drop: ALL`, `read_only: true`, `no-new-privileges: true`, bind `127.0.0.1:20130`):

```bash
cd deploy
cp .env.example .env && chmod 600 .env
# Isi POSTGRES_PASSWORD dan ROUTER_MASTER_KEY di deploy/.env
GO_VERSION=1.27.5 docker compose up -d --build
docker compose exec router 9router-go reset-password
```

---

## Checklist Verifikasi Pra-Live

Jalankan checklist ini setiap kali selesai instalasi baru di VPS:

- [ ] **Port hanya loopback:** `ss -tulpn | grep 20128` menampilkan `127.0.0.1:20128` (bukan `0.0.0.0` / `*`).
- [ ] **Bypass IP Origin ditolak:** `curl -skI --resolve ai-gateway.example.com:443:<IP_VPS> https://ai-gateway.example.com` mengembalikan `403`.
- [ ] **Password kuat + 2FA TOTP aktif** di Dashboard → Settings → Security.
- [ ] **Vault Key aman & ter-backup:** `~/.config/9router/vault.env` berizin `0600` dan salinan offline tersimpan.
- [ ] **Izin file ketat:** `chmod 700 ~/.9router && chmod 600 ~/.config/9router/vault.env` dan tidak ada file world-writable (`find ~/.9router -perm -0002` kosong).
- [ ] **Firewall aktif (`ufw`):** Hanya port SSH dan rentang IP Cloudflare ke port `80,443` yang dibuka.

---

## Berbagi Database dengan 9Router (Next.js)

`9router-go` membaca langsung file `~/.9router/db/data.sqlite` milik upstream [9Router](https://github.com/decolua/9router) tanpa langkah import/migrasi destruktif. Pastikan hanya **satu** proses yang menulis aktif pada satu waktu. Detail lengkap di [`DATABASE.md`](DATABASE.md) dan [`ARCHITECTURE.md`](ARCHITECTURE.md).

---

## Dokumentasi Lanjutan

| Dokumen | Isi |
| :--- | :--- |
| [`SECURITY.md`](SECURITY.md) | Kebijakan keamanan & pelaporan kerentanan |
| [`docs/SECURITY_HARDENING.md`](docs/SECURITY_HARDENING.md) | Model ancaman, enkripsi vault, pemulihan akun, signed updates |
| [`DATABASE.md`](DATABASE.md) | Skema SQLite/PostgreSQL & kontrak operator |
| [`ARCHITECTURE.md`](ARCHITECTURE.md) | Alur routing, provider isolation, layout runtime |
| [`deploy/README.md`](deploy/README.md) | Panduan Docker Compose + migrasi SQLite → PostgreSQL |
| [`AGENTS.md`](AGENTS.md) | Panduan kontribusi & standar kode |

## Credits & Lisensi

- [luqman-v1/9router-go](https://github.com/luqman-v1/9router-go) — Basis implementasi Go & Svelte awal oleh Luqman (referensi perubahan)
- [decolua/9router](https://github.com/decolua/9router) — Gateway & dashboard Next.js original
- [giienew/9router-pro](https://github.com/giienew/9router-pro) — Sumber referensi per-model circuit breaker ([detail](wiki/advanced-features.html))
- [arewedaks/9router-go](https://github.com/arewedaks/9router-go) · [mydisha/keirouter](https://github.com/mydisha/keirouter) — Referensi fitur lanjutan

MIT License — lihat [`LICENSE`](LICENSE).
