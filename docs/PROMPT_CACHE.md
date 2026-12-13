# Memanfaatkan prompt cache lewat API 9router-go

Dokumen ini menjelaskan bagaimana 9router-go menjaga *prompt cache* milik
provider tetap "panas", apa yang perlu dilakukan klien agar cache HIT
setinggi mungkin, dan cara mengukurnya.

## 1. Ada tiga lapisan cache, dan yang penting hanya satu

| Lapisan | Di mana | Kapan berguna | Setting |
|---|---|---|---|
| **Prompt cache provider** (prefix cache) | Di sisi upstream (Anthropic, OpenAI, DeepSeek, …) | Hampir selalu. Prefix percakapan (system, tools, riwayat) yang sama dibaca dari cache: lebih murah dan TTFT lebih cepat. | Otomatis; dibantu afinitas (bagian 2) |
| Response cache exact-match | Di dalam 9router | Hanya request yang byte-identik (batch, eval, retry). Untuk agen/chat hampir tidak pernah HIT. | `promptCacheEnabled` |
| Semantic cache | Di dalam 9router | Pertanyaan berulang yang mirip (FAQ bot). Bisa menjawab pertanyaan yang tidak persis ditanyakan. | `semanticCacheEnabled`, `semanticCacheTTL`, `semanticCacheMaxEntries` |

Untuk lalu lintas agentic (Claude Code, Codex, OpenCode, dsb.) yang menentukan
adalah lapisan pertama. Prefix cache hanya HIT bila dua syarat terpenuhi:

1. **Tujuan stabil.** Turn berikutnya harus tiba di provider *dan akun* yang
   sama dengan turn sebelumnya, karena cache tidak dibagi antar akun.
2. **Prefix stabil.** Byte awal request (system prompt, definisi tools, pesan
   lama) tidak boleh berubah antar turn.

9router-go menangani syarat pertama (bagian 2–3) dan menjaga agar dirinya
sendiri tidak merusak syarat kedua (bagian 5). Sisanya ada di tangan klien
(bagian 4).

## 2. Afinitas percakapan (conversation affinity)

### Identitas percakapan

Setiap request diberi identitas percakapan dengan urutan prioritas berikut:

1. **Header session dari klien**, header pertama yang ada dari daftar ini:
   `x-claude-code-session-id`, `x-session-id`, `session-id`, `session_id`,
   `x-amp-thread-id`, `x-opencode-session`, `x-opencode-session-id`,
   `x-session-affinity`.
2. **Claude `metadata.user_id`** yang memuat session (format Claude Code).
3. **Turunan otomatis**: hash dari pesan *user* pertama di `messages`. Pesan
   pertama tidak pernah berubah sepanjang percakapan, jadi semua turn
   mendapat identitas yang sama tanpa klien mengirim apa pun.

Identitas turunan (poin 3) disimpan di slot konteks tersendiri, bukan di slot
session. Akibatnya ia tidak ikut menjadi cakupan rate-limit per model, sehingga
satu API key tidak bisa melipatgandakan kuotanya dengan membuka banyak
percakapan.

> Dua percakapan berbeda yang kebetulan dibuka dengan kalimat yang sama persis
> (mis. hanya `"hi"`) akan dianggap satu percakapan. Ini tidak berbahaya,
> hanya mengurangi penyebaran. Kirim header session bila ingin pemisahan yang
> tegas.

### Yang dilakukan dengan identitas itu

**Level combo.** Untuk combo dengan strategi yang merotasi (round-robin,
sticky, random, strict-random, least-used, lkgp, pace):

- Turn pertama percakapan mengikuti rotasi biasa, sehingga percakapan baru
  tetap tersebar ke semua member.
- Member yang **berhasil melayani** dicatat sebagai *pin* percakapan itu.
  Turn berikutnya menaruh member tersebut di depan urutan.
- Jika member pin gagal, combo jatuh ke member berikutnya seperti biasa, dan
  member yang akhirnya berhasil menjadi pin baru (*re-pin setelah failover*).
  Percakapan tidak "kembali" ke member mati.
- Pin disimpan di memori: maksimal 8192 percakapan, kedaluwarsa setelah 6 jam
  tanpa aktivitas, hilang saat restart.

Strategi **fallback** tidak perlu pin: urutannya sudah tetap, jadi member
pertama yang sehat selalu sama.

**Level akun.** Di dalam satu provider dengan beberapa akun, jika strategi
rotasi akun adalah `round-robin` atau `sticky`, percakapan diikat ke akun
yang pertama melayaninya. Dengan strategi akun *fill-first* (default),
urutannya sudah tetap.

### Mematikan

Dashboard: **Token Saver → Caching → Conversation affinity**. Lewat API:

```bash
curl -X PATCH http://127.0.0.1:20128/api/settings \
  -H 'Content-Type: application/json' -b cookie.txt \
  -d '{"conversationAffinity": false}'
```

Default-nya **aktif**. Bila dimatikan, round-robin kembali memutar member
setiap turn baru, yang berarti cache dibangun ulang hampir setiap turn.
Header session dari klien tetap dipakai untuk afinitas akun.

## 3. Fallback adaptif: member yang terus error tidak membuang waktu

Error 5xx/529 dari upstream mengunci model hanya **30 detik**. Member yang
benar-benar down akan dicoba lagi setiap setengah menit, dan tiap percobaan
bisa memakan timeout upstream yang lama (terukur ~11 detik per kegagalan).

Combo kini mencatat *streak* gangguan per member:

- Member yang semua percobaannya berakhir 500–504/529 dipindah **ke belakang**
  urutan selama 30 dtk, 1 mnt, 2 mnt, … hingga maksimal 10 mnt, berlipat
  setiap kali gagal lagi.
- Satu kali sukses langsung menghapus streak-nya.
- Member **dipindah, tidak dibuang**: kalau semua member lain gagal, ia
  tetap dicoba.
- Yang **tidak** dihitung: timeout respons (punya *grace* sendiri yang diatur
  operator), 4xx, rate limit 429, request yang dibatalkan klien, dan member
  yang dilewati tanpa percobaan.

Kaitannya dengan cache: percakapan tidak lagi tertahan belasan detik di
member mati sebelum sampai ke member yang memegang cache-nya.

## 4. Yang perlu dilakukan klien

1. **Kirim header session** bila klien Anda bisa (mis. `x-session-id:
   <uuid-per-percakapan>`). Claude Code dan OpenCode sudah melakukannya.
2. **Jaga system prompt tetap statis.** Jangan sisipkan jam, tanggal yang
   berubah tiap request, nonce, atau statistik di *awal* prompt. Taruh
   informasi dinamis di pesan terakhir.
3. **Urutan dan isi `tools` harus stabil.** Mengurutkan ulang atau mengubah
   deskripsi tool akan membatalkan seluruh cache sesudahnya.
4. **Jangan menyunting pesan lama.** Tambahkan saja (append-only). Meringkas
   atau memotong riwayat di tengah berarti cache dibangun ulang dari titik itu.
5. **Gunakan strategi combo Fallback atau Round Robin.** Hindari Random dan
   Strict Random untuk percakapan; keduanya kini disembunyikan dari pilihan
   baru di dashboard.
6. **Jangan kirim `prompt_cache_key` acak per request.** Kalau mengirim
   sendiri, pakai satu nilai per percakapan.

### Contoh

```bash
# Chat Completions (format OpenAI)
curl http://127.0.0.1:20128/v1/chat/completions \
  -H "Authorization: Bearer $NINEROUTER_KEY" \
  -H "x-session-id: 6f1c0c9e-percakapan-saya" \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "combo-saya",
    "messages": [
      {"role": "system", "content": "Kamu asisten coding. (statis, tanpa tanggal)"},
      {"role": "user", "content": "Jelaskan file main.go"}
    ]
  }'

# Messages (format Anthropic); metadata.user_id juga dikenali
curl http://127.0.0.1:20128/v1/messages \
  -H "x-api-key: $NINEROUTER_KEY" \
  -H "x-session-id: 6f1c0c9e-percakapan-saya" \
  -H 'Content-Type: application/json' \
  -d '{"model": "combo-saya", "max_tokens": 1024,
       "messages": [{"role": "user", "content": "Halo"}]}'
```

## 5. Per provider

| Provider | Yang dilakukan 9router-go |
|---|---|
| **Claude / Anthropic** | Menaruh *anchor* `cache_control` pada system dan tools di setiap request. TTL diatur lewat `claudeCacheTtl` (`"5m"` default, atau `"1h"`); lihat di bawah. |
| **OpenAI (resmi, provider `openai`)** | Bila klien tidak mengirim `prompt_cache_key`, 9router mengisinya dengan hash SHA-256 dari identitas percakapan (`9r-…`). Session id mentah tidak pernah dikirim. `prompt_cache_key` milik klien selalu menang. |
| **Codex** | Klien Codex sudah mengirim session/`prompt_cache_key` sendiri; diteruskan apa adanya. |
| **DeepSeek, Gemini, dan provider kompatibel-OpenAI lain** | Prefix cache otomatis di sisi upstream. Cukup afinitas dan prefix yang stabil. |

### Memilih `claudeCacheTtl`

- **`5m`** (cache write 1,25x): cocok untuk kerja beruntun, karena hampir
  semua turn tiba dalam 5 menit.
- **`1h`** (cache write 2x): hanya untung bila Anda rutin jeda 5–60 menit di
  tengah percakapan.

Atur di halaman provider Claude atau Quota, atau:

```bash
curl -X PATCH http://127.0.0.1:20128/api/settings -b cookie.txt \
  -H 'Content-Type: application/json' -d '{"claudeCacheTtl": "1h"}'
```

### Token saver dan stabilitas prefix

- **RTK** (kompresi output tool) bersifat deterministik dan tidak bergantung
  pada posisi. Pesan yang sudah ada dikompresi persis sama di setiap turn.
  Ini dikunci oleh test `TestRTKKeepsEarlierTurnsStable`, jadi RTK aman untuk
  cache.
- **Compaction by budget** (`compactEnabled`) hanya aktif saat konteks
  melewati anggaran. Saat aktif, ia meringkas pesan lama, sehingga prefix
  berubah dan cache dibangun ulang sekali. Itu harga yang wajar dibanding
  kehabisan konteks, tapi jangan pasang anggaran terlalu kecil.
- **System prompt prefix/suffix** dan **caveman** menyisipkan teks yang sama
  setiap request, jadi tidak merusak cache. Mengubah isinya di tengah jalan
  akan membatalkan cache semua percakapan yang sedang berjalan.

## 6. Mengukur

Dashboard: **Usage → Cache**. Kolom *rate* = request dengan cached tokens ÷
total request, per provider dan per model.

**"not reported"** berarti upstream tidak pernah mengirim field cache di usage
(cached = 0, write = 0). Artinya provider itu tidak punya prompt cache *atau*
tidak melaporkannya; bukan berarti selalu MISS. Angka 0,0% hanya muncul bila
ada aktivitas cache yang benar-benar terlaporkan (mis. ada *cache write* tapi
belum ada *read*).

Lewat API (butuh sesi dashboard):

```bash
curl -s 'http://127.0.0.1:20128/api/cache?period=7d' -b cookie.txt | jq '.promptCache | {
  totalRequests, totalInputTokens, totalCachedTokens, totalCacheCreationTokens,
  tokensSaved, estimatedCostSaved }'
```

| Parameter | Nilai |
|---|---|
| `period` | `24h` (default), `today`, `7d`, `30d`, `60d`, `month`, `all` |
| `trendHours` | jumlah jam untuk deret `trend` |

Field utama di respons:

- `promptCache.byProvider[*]` dan `promptCache.byModel[*]`:
  `totalRequests`, `cachedRequests`, `cachedTokens`, `cacheCreationTokens`.
- `trend[]`: `timestamp`, `requests`, `cachedRequests`, `cachedTokens`.
- `semanticCache`: statistik cache semantik.

Cara membaca perubahan setelah fitur ini aktif:

- `cachedTokens / inputTokens` per model naik untuk combo round-robin, karena
  turn ke-2 dan seterusnya kini mendarat di member yang sama.
- Jumlah percobaan gagal per request turun untuk combo yang punya member
  sering 5xx. Lihat kolom *attempts* di detail request.

## 7. Ringkasan setting

| Key | Default | Fungsi |
|---|---|---|
| `conversationAffinity` | `true` | Pin percakapan ke member combo dan akun yang memegang cache-nya |
| `claudeCacheTtl` | `"5m"` | TTL anchor cache Claude (`"5m"` / `"1h"`) |
| `promptCacheEnabled` | `false` | Response cache exact-match di 9router |
| `semanticCacheEnabled` | `false` | Semantic cache di 9router |
| `semanticCacheTTL`, `semanticCacheMaxEntries` | — | Batas semantic cache |
| `compactEnabled` | — | Compaction berbasis anggaran konteks (lihat bagian 5) |

Semua key diubah lewat `PATCH /api/settings` dengan body JSON parsial, atau
lewat dashboard.

## 8. Batasan

- Pin combo, streak gangguan member, dan afinitas akun disimpan di memori
  proses. Restart mengosongkannya; percakapan akan di-pin ulang pada turn
  berikutnya.
- Afinitas tidak bisa menolong bila provider sendiri tidak punya prompt cache
  atau cache-nya kedaluwarsa (Claude 5 menit/1 jam; OpenAI dan DeepSeek
  menentukan sendiri).
- Lane Responses (`/v1/responses`, Codex) memakai session dari header klien;
  identitas turunan dari isi body tidak dipakai di sana.
