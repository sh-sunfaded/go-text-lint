# go-text-lint

日本語テキストの文言破損（簡体字・繁体字・ハングル・キリル文字の混入、全角英数、不可視文字、和文中のラテン文字）を検出し、修正案を返す Go 製ツールです。HTTP API・MCP サーバー・CLI の3通りで使えます。

A Go tool that detects corrupted characters in Japanese text — stray simplified/traditional Chinese, Hangul, Cyrillic, full-width alphanumerics, invisible characters, Latin words wedged into Japanese — and suggests fixes. Use it as an HTTP API, an MCP server or a CLI.

```console
$ curl -s localhost:8080/inspect -d '{"text":"この文字は选です"}'
{"issues":[{"type":"simplified_chinese","original":"选","suggested":"選","position":5,"length":1,"line":1,"column":6,"confidence":1,"action":"replace","source":"dictionary","message":"辞書: 选→選"}],"corrected":"この文字は選です"}
```

- **ルールベースが主役 / Rules first**: 辞書・Unicode 範囲・文字集合で判定するので、AI なしでも決定的かつ高速（約 0.8 ms / 3,600 字）。Deterministic and fast without any AI.
- **AI は差し替え可能な補助 / Pluggable AI**: `AI_PROVIDER=ollama|openai|none`。AI が落ちてもルールの結果は必ず返ります。If the AI fails, the rule-based result still comes back.
- **同じコードでローカルと Cloud Run / One codebase, two deployments**: 12-factor（環境変数で設定）、distroless イメージ 約 28 MB。
- **MCP 対応 / MCP server**: Streamable HTTP（`/mcp`）と stdio。

---

## 目次 / Contents

1. [検出項目 / What it detects](#検出項目--what-it-detects)
2. [クイックスタート / Quick start](#クイックスタート--quick-start)
3. [API](#api)
4. [設定 / Configuration](#設定--configuration)
5. [AI プロバイダー / AI providers](#ai-プロバイダー--ai-providers)
6. [MCP](#mcp)
7. [デプロイ / Deployment](#デプロイ--deployment)
8. [設計 / Design](#設計--design)
9. [SPEC.md との差分 / Deviations from SPEC.md](#specmd-との差分--deviations-from-specmd)
10. [開発 / Development](#開発--development)

---

## 検出項目 / What it detects

| type | 内容 / Meaning | 例 / Example | 既定の動作 / Default action |
|------|---------------|-------------|-----------------------------|
| `simplified_chinese` | 簡体字混入 / simplified Chinese | `选` → `選` | 辞書にあれば置換、なければ要確認 |
| `traditional_chinese` | 繁体字混入 / traditional Chinese | `說` → `説` | 同上（人名に残る旧字体は要確認のみ） |
| `korean` | ハングル混入 / Hangul | `안녕하세요` | 要確認（AI が訳語を提案） |
| `cyrillic` | キリル文字混入 / Cyrillic | `Привет` | 要確認 |
| `full_width_alnum` | 全角英数 / full-width alnum | `ＡＢＣ１２３` → `ABC123` | 置換 |
| `invisible` | 不可視文字・U+FFFD・制御文字・不正 UTF-8 | `\u200B`, `\uFEFF`, `\uFFFD` | 削除（U+FFFD と不正バイトは要確認） |
| `kana_mix` | 和文中のラテン文字 / Latin inside Japanese | `これはtestです` | 要確認（確信度 0.4） |

各 issue の `action` が修正後テキストへの反映方法を表します / Each issue's `action` says what the corrected text does:

- `replace` — `original` を `suggested` に置換 / replaced by `suggested`
- `delete` — 削除 / removed
- `review` — テキストは変えず、人か AI が判断 / left as is for a person or the AI

---

## クイックスタート / Quick start

### Go

```bash
go build -o go-text-lint ./server
./go-text-lint --port 8080                       # ルールのみ / rules only
AI_PROVIDER=ollama ./go-text-lint --port 8080    # ローカル Ollama で修正提案
./go-text-lint --enable-mcp --mcp-port 8081      # MCP も起動 / with MCP
```

Go 1.26 以上が必要です（Gin・golang.org/x/text の要件）。 Requires Go 1.26+.

### Docker Compose

```bash
mkdir -p data                                     # /inspect-file で読めるディレクトリ
docker compose up -d                              # http://127.0.0.1:8080, MCP: :8081/mcp
AI_PROVIDER=ollama docker compose up -d           # ホストの Ollama を使う / Ollama on the host
AI_PROVIDER=ollama OLLAMA_ENDPOINT=http://ollama:11434 \
  docker compose --profile ollama up -d           # Ollama もコンテナで / Ollama in a container
```

ポートは `127.0.0.1` にのみ公開します。 Ports are published on localhost only.

### CLI（CI のゲートに / as a CI gate）

```console
$ ./go-text-lint --check docs/*.md
docs/intro.md:12:8: simplified_chinese "选" → "選" (confidence 1.00) 辞書: 选→選
go-text-lint: 1 issue(s) found
$ echo $?
1
```

`--min-confidence`（既定 0.7）未満の issue は無視します。 Issues below `--min-confidence` (default 0.7) are ignored.

---

## API

| エンドポイント / Endpoint | メソッド | 機能 / Purpose | 認証 / Auth |
|------|------|------|------|
| `/inspect` | POST | テキスト検査 / inspect text | 不要 / none |
| `/inspect-file` | POST | ファイル検査（`FILE_ROOT` 配下のみ） / inspect a file under `FILE_ROOT` | 不要 / none |
| `/dict` | GET | 辞書取得 / get dictionary | 不要 / none |
| `/dict` | POST | 辞書追加 / add a term | `Authorization: Bearer $ADMIN_TOKEN` |
| `/health` | GET | ヘルスチェック / health | 不要 / none |
| `/mcp` | POST | MCP（`--enable-mcp` 時） | `MCP_TOKEN` 設定時のみ / only if `MCP_TOKEN` is set |

### POST /inspect

```json
{
  "text": "この文字は选です",
  "min_confidence": 0.5,
  "types": ["simplified_chinese", "invisible"],
  "ai": false
}
```

`text` 以外は省略可。`min_confidence` 未満・`types` 以外の issue は返さず、修正にも反映しません。`"ai": false` でそのリクエストだけ AI を使いません。
Only `text` is required. Filtered-out issues are neither returned nor applied. `"ai": false` skips the AI for that request.

レスポンス / Response:

```json
{
  "issues": [
    {
      "type": "simplified_chinese",
      "original": "选",
      "suggested": "選",
      "position": 5,
      "length": 1,
      "line": 1,
      "column": 6,
      "confidence": 0.95,
      "action": "replace",
      "source": "dictionary",
      "message": "辞書: 选→選",
      "ai_suggestion": "選",
      "ai_confidence": 0.9
    }
  ],
  "corrected": "この文字は選です",
  "warnings": []
}
```

- `position`: 先頭からの **0 始まりのコードポイント（rune）数**。`line` / `column` は 1 始まり。 0-based offset in Unicode code points; `line`/`column` are 1-based.
- `ai_suggestion` / `ai_confidence`: AI 有効時のみ。 Only with an AI provider.
- `warnings`: AI 呼び出しの失敗など。結果自体は有効です。 e.g. failed AI calls; the result is still valid.

エラーは `{"error": "..."}` と HTTP ステータス（400 / 401 / 403 / 404 / 413 / 503）で返します。

### POST /inspect-file

```json
{"path": "docs/readme.md"}
```

`FILE_ROOT` からの相対パス、または `FILE_ROOT` 内の絶対パス。`FILE_ROOT` 未設定なら 403（無効）。`..` やシンボリックリンクでの脱出は 403。ファイルは変更せず、`corrected_content` に修正後の内容を返します。
A path relative to `FILE_ROOT` (or absolute inside it). Disabled (403) when `FILE_ROOT` is unset; escaping the root, symlinks included, is refused. The file is never modified.

```json
{"path": "docs/readme.md", "issues": [...], "corrected_content": "..."}
```

### GET /dict

```json
{
  "simp_table": ["选→選", "这→這", "..."],
  "trad_table": ["說→説", "..."],
  "user_terms": [{"term": "ｸﾞﾙｰﾌﾟ", "correct": "グループ", "type": "full_width_alnum", "confidence": 1, "builtin": false}],
  "total": 742,
  "script_ranges": {"korean": "U+1100-U+11FF, U+3130-U+318F, ...", "cyrillic": "U+0400-U+04FF, U+0500-U+052F", "...": "..."}
}
```

### POST /dict

```bash
curl -X POST localhost:8080/dict \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"term":"选","type":"simplified_chinese","correct":"選"}'
```

`type` の既定は `simplified_chinese`。`correct` を省くと「要確認の語」として検出のみ行います。`ADMIN_TOKEN` 未設定時は 503（無効）。`USER_DICT_PATH` を設定すると追記保存され、再起動後も残ります。
`type` defaults to `simplified_chinese`; without `correct` the term is only flagged. Returns 503 when `ADMIN_TOKEN` is unset. With `USER_DICT_PATH` the term is appended to that file and survives restarts.

### GET /health

```json
{"status": "ok", "version": "0.1.0", "ai_provider": "ollama", "dict_entries": 741}
```

---

## 設定 / Configuration

環境変数で設定し、コマンドラインフラグで上書きできます。 Environment variables, overridable by flags.

| 変数 / Variable | フラグ / Flag | 既定 / Default | 説明 / Description |
|------|------|------|------|
| `PORT` | `--port` | `8080` | HTTP ポート |
| `AI_PROVIDER` | | `none` | `ollama` / `openai` / `none` |
| `OLLAMA_ENDPOINT` | | `http://localhost:11434` | Ollama の URL |
| `OLLAMA_MODEL` | | `llama3.2:3b` | Ollama のモデル |
| `OPENAI_API_KEY` | | | `openai` で必須 / required for `openai` |
| `OPENAI_MODEL` | | `gpt-4` | OpenAI のモデル |
| `OPENAI_BASE_URL` | | `https://api.openai.com/v1` | OpenAI 互換 API の URL / any compatible API |
| `AI_TIMEOUT` | | `20s` | AI 1 回あたりの上限 / per call |
| `AI_MAX_ISSUES` | | `20` | 1 リクエストで AI に送る issue 数の上限 |
| `AI_APPLY_THRESHOLD` | | `0.8` | AI の提案を修正に採用する確信度 |
| `ENABLE_MCP` | `--enable-mcp` | `false` | `/mcp` を有効化 |
| `MCP_PORT` | `--mcp-port` | `8081` | MCP 用の追加ポート。`0` ならメインポートの `/mcp` のみ |
| `MCP_TOKEN` | | | 設定すると MCP に Bearer 認証を要求 |
| `MCP_READ_ONLY` | | `false` | `add_dict_term` を無効化 |
| `MCP_ALLOWED_ORIGINS` | | | localhost 以外に許可するブラウザ Origin（カンマ区切り） |
| `ADMIN_TOKEN` | | | `POST /dict` のトークン。未設定なら無効 |
| `FILE_ROOT` | `--file-root` | | `/inspect-file` が読めるディレクトリ。未設定なら無効 |
| `MAX_FILE_BYTES` | | `1048576` | 検査するファイルの上限 |
| `MAX_BODY_BYTES` | | `1048576` | リクエストボディ・テキストの上限 |
| `SIMP_TABLE_PATH` | | | 追加の対応表ファイル（組み込み表に追加） |
| `USER_DICT_PATH` | | | 実行時に追加した語の保存先 |
| `LOG_FORMAT` | | `text` | `json` で JSON ログ（Cloud Run では自動） |

---

## AI プロバイダー / AI providers

| `AI_PROVIDER` | 動作 / Behaviour |
|---|---|
| `none` | ルールのみ。外部通信なし / rules only, no outbound calls |
| `ollama` | ローカル Ollama（`/api/generate`）。オフライン・プライバシー重視 / local and offline |
| `openai` | OpenAI Chat Completions（`OPENAI_BASE_URL` で互換 API も可） |

AI には、問題箇所を `⟦ ⟧` で囲んだ前後 20 文字の文脈だけを送ります。不可視文字と全角英数はルールで確定するため送りません。
Only the issue plus 20 characters of context on each side is sent, the issue wrapped in `⟦ ⟧`. Invisible characters and full-width alphanumerics are never sent.

結果の統合ルール / How AI answers are merged:

| 状況 / Case | 結果 / Result |
|---|---|
| ルールの修正案と AI が一致 / AI agrees | `confidence` = 両者の平均。要確認だった issue は AI の確信度が `AI_APPLY_THRESHOLD` 以上なら置換に昇格 |
| ルールに修正案なし / rule had none | AI の確信度が閾値以上なら AI の案で置換（`source` に `+ai`） |
| AI が別案 / AI disagrees | ルールの結果を維持し、`message` に AI の案を記録 |
| AI が修正不要と判断 / AI says fine | ルールの結果を維持し、`message` に記録 |
| AI の失敗・タイムアウト / AI fails | ルールの結果をそのまま返し、`warnings` に記録 |

---

## MCP

`--enable-mcp`（または `ENABLE_MCP=true`）で起動します。

| ツール / Tool | 入力 / Input | 出力 / Output |
|---|---|---|
| `inspect_text` | `text`, `min_confidence?`, `types?` | `{issues, corrected}` |
| `inspect_file` | `path`, `min_confidence?`, `types?` | `{path, issues, corrected_content}` |
| `add_dict_term` | `term`, `type?`, `correct?` | `{success, entry}` |
| `get_dict` | — | `{terms, script_ranges}` |

リソース / Resources: `go-text-lint://dict`, `go-text-lint://script-ranges`, `go-text-lint://issue-types`

ツールの結果は `structuredContent` と JSON テキストの両方で返します。対応プロトコル: `2025-11-25`, `2025-06-18`, `2025-03-26`, `2024-11-05`。
Results come as `structuredContent` and as JSON text.

### Streamable HTTP（Vibe Work など / e.g. Vibe Work）

- ローカル / local: `http://localhost:8081/mcp`（`--mcp-port`）または `http://localhost:8080/mcp`
- Cloud Run: `https://<service-url>/mcp`
- 認証 / auth: `MCP_TOKEN` を設定すると `Authorization: Bearer <MCP_TOKEN>` が必須

ステートレス実装で、POST に JSON で応答します（SSE ストリームとセッションは不要）。ブラウザからの `Origin` は localhost と `MCP_ALLOWED_ORIGINS` のみ許可します（DNS リバインディング対策）。
Stateless: every POST gets a JSON reply. Browser `Origin`s other than localhost and `MCP_ALLOWED_ORIGINS` are refused.

### stdio（Claude Desktop など / e.g. Claude Desktop）

```json
{
  "mcpServers": {
    "go-text-lint": {
      "command": "/path/to/go-text-lint",
      "args": ["--mcp-stdio"],
      "env": { "AI_PROVIDER": "none", "FILE_ROOT": "/path/to/docs" }
    }
  }
}
```

---

## デプロイ / Deployment

### パターン1: ローカルサーバー / Local server

[Docker Compose](#docker-compose) を参照。Ollama と組み合わせてもテキストはマシンの外に出ません。
See Docker Compose above. With Ollama, no text leaves the machine.

### パターン2: Cloud Run

[`cloudrun.yaml`](cloudrun.yaml) は `AI_PROVIDER=none`・MCP 読み取り専用・`/inspect-file` 無効で、トークンは Secret Manager から読みます。
`cloudrun.yaml` runs rules only, MCP read-only, file inspection off, tokens from Secret Manager.

```bash
PROJECT_ID=your-project
REGION=asia-northeast1
IMAGE=$REGION-docker.pkg.dev/$PROJECT_ID/go-text-lint/go-text-lint:latest

# 1. イメージ / image (Artifact Registry)
gcloud artifacts repositories create go-text-lint --repository-format=docker --location=$REGION
gcloud builds submit --tag "$IMAGE"

# 2. シークレット / secrets
openssl rand -hex 32 | tr -d '\n' | gcloud secrets create go-text-lint-admin-token --data-file=-
openssl rand -hex 32 | tr -d '\n' | gcloud secrets create go-text-lint-mcp-token --data-file=-
SA=$(gcloud projects describe $PROJECT_ID --format='value(projectNumber)')-compute@developer.gserviceaccount.com
for s in go-text-lint-admin-token go-text-lint-mcp-token; do
  gcloud secrets add-iam-policy-binding $s --member="serviceAccount:$SA" --role=roles/secretmanager.secretAccessor
done

# 3. デプロイ / deploy
sed -e "s/PROJECT_ID/$PROJECT_ID/" -e "s/REGION/$REGION/" cloudrun.yaml > /tmp/cloudrun.yaml
gcloud run services replace /tmp/cloudrun.yaml --region $REGION

# 4. 公開する場合 / make it public (otherwise call it with an IAM identity token)
gcloud run services add-iam-policy-binding go-text-lint --region $REGION \
  --member=allUsers --role=roles/run.invoker
```

Cloud Run ではログが Cloud Logging 形式の JSON（`severity` / `message`）になります。 Logs are Cloud Logging JSON on Cloud Run.

---

## 設計 / Design

```
go-text-lint/
├── lint/                 # コア検査エンジン（AI 不要）/ core engine, no AI
│   ├── detector.go       # script 検出（ハングル・キリル・全角英数・kana_mix・漢字判定）
│   ├── simulator.go      # SIMP 表（辞書）照合・実行時追加
│   ├── invisible.go      # 不可視文字・U+FFFD・不正 UTF-8
│   ├── charset.go        # 簡体字/繁体字/日本の漢字の判別（文字集合）
│   ├── issue.go          # Issue 型・重なり解消・連続の結合・修正の適用
│   └── linter.go         # 全チェックの統合
├── ai/                   # AI 連携（オプション）/ optional AI
│   ├── interface.go      # AIProvider・設定・切り替え
│   ├── ollama.go / openai.go
│   ├── prompt.go         # プロンプトと応答の解析
│   └── corrector.go      # ルール結果への統合・並列数/件数/タイムアウト制御
├── internal/service/     # HTTP と MCP が共有するユースケース層
├── server/               # HTTP API（Gin）・設定・ミドルウェア・CLI
├── mcp/                  # MCP サーバー（JSON-RPC・HTTP/stdio・ツール・リソース）
├── dictionaries/         # 組み込み辞書（go:embed）・script 範囲
├── Dockerfile / docker-compose.yml / cloudrun.yaml
```

### 簡体字と日本の漢字をどう見分けるか / Telling hanzi from kanji

`选` も `選` も同じ CJK 統合漢字ブロックにあるため、Unicode 範囲だけでは判別できません。次の順で判定します。
Both live in the same Unicode block, so ranges alone cannot tell them apart:

1. **辞書** — 簡体字表（約 530 字）・繁体字表（約 210 字）に載っていれば、その対応で置換。
2. **文字集合** — 辞書にない字は、Shift_JIS（JIS X 0208 + NEC/IBM 拡張、2010 年常用漢字追加分を含む）で表せれば日本語として扱い、表せない字のうち GB2312 だけにあれば簡体字、Big5 だけにあれば繁体字（いずれも要確認・確信度 0.7）。
3. **日本語でも使う字の扱い** — `个`・`國`・`邊` のように辞書の見出しが日本語の文字集合にもある字は確信度 0.6 の「要確認」。単独では直さず、明らかな簡体字と連続している（`这个问题`）ときだけ、連続全体の平均確信度で置換します。だから `渡邊さん` は人名として残り、`这个问题` は `這個問題` になります。

### 重なりと連続 / Overlaps and runs

- 同じ位置を複数のチェックが指摘したら、不可視文字 > 辞書 > script 判定の順で1つに絞ります。
- 隣接する同種の中国語 issue は1つの span にまとめ、AI への問い合わせも1回にします。

---

## SPEC.md との差分 / Deviations from SPEC.md

実装中に判断した点です。 Decisions made during implementation:

| 項目 | SPEC.md | 実装 / Implementation | 理由 / Why |
|---|---|---|---|
| `position` | 例では `7` | `5`（0 始まりの rune 数）＋ `length` / `line` / `column` | 「この文字は选です」の `选` は 0 始まりで 5 文字目。基準を明確化 |
| issue のフィールド | type, original, suggested, position, confidence, ai_suggestion | 加えて `action`, `source`, `message`, `ai_confidence`、レスポンスに `warnings` | 修正に反映されたかを機械的に判別できるように |
| 簡体字・繁体字の検出 | Unicode 範囲 | 辞書＋文字集合（上記） | `U+4E00-9FFF` はすべての漢字を含むため |
| AI 有効時の confidence | 例: 1.0 → 0.95 | ルールと AI が一致したら平均（例の値を再現） | |
| `/inspect-file` | 任意のパス | `FILE_ROOT` 配下のみ、未設定なら無効 | 任意ファイルの読み出しを防ぐ |
| `POST /dict` | `correct` 必須 | `correct` 省略可（要確認語）、201 を返す | 禁止語の登録にも使えるように |
| `GET /dict` | `simp_table`, `script_ranges` | 加えて `trad_table`, `user_terms`, `total` | |
| MCP `add_dict_term` | `term, type` | `correct` も受け付ける | 置換先を指定するため |
| MCP エンドポイント | `--mcp-port` | `--mcp-port` に加えメインポートの `/mcp`、`--mcp-stdio` | Cloud Run は1ポートのみ |
| `lint.Detector` | regexp の map | Unicode 範囲テーブル | 高速・単純 |
| 構成 | — | `internal/service/`, `lint/charset.go`, `ai/prompt.go`, `dictionaries/trad_table.txt` を追加 | HTTP と MCP の共通化など |
| コンテナレジストリ | `gcr.io` | Artifact Registry | Container Registry は廃止予定 |
| ライセンス | MIT | リポジトリの `LICENSE` は Apache-2.0 | 要確認（下記） |

---

## 開発 / Development

```bash
go build ./...
go vet ./...
go test -race ./...
go test ./lint -bench . -run xxx
```

テストは HTTP エンドポイント・MCP の全ツールとトランスポート・AI プロバイダー（httptest とモック）・ファイルアクセス制限を含みます。
Tests cover every HTTP endpoint, every MCP tool and transport, the AI providers (httptest servers and a mock) and the file access policy.

辞書の追加は `dictionaries/simp_table.txt` / `trad_table.txt` に `簡体字→日本の漢字` の形式で1行ずつ。`TestBuiltinTables` が、置換先が日本語の文字集合にあること・重複がないことを確認します。
Add entries to the table files as `TERM→CORRECT`; `TestBuiltinTables` checks every suggestion is a Japanese kanji and that no term is duplicated.

## ライセンス / License

リポジトリの [`LICENSE`](LICENSE) は Apache License 2.0 です（SPEC.md には MIT とあります）。
The repository's `LICENSE` file is the Apache License 2.0 (SPEC.md says MIT).
