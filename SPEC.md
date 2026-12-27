# go-text-lint仕様書

## 概要

go-text-lintは、日本語テキストの文言破損（簡体字混入・他script混入・全角英数・不可視文字）を検出・修正提案するGo製ツールです。

**主な特徴**:
- ルールベース検査（正規表現・SIMP表）による高速検出
- AIプロバイダー抽象化（ローカルOllama / クラウドOpenAI）
- 同一コードベースでローカルサーバーとCloud Runの両方にデプロイ可能
- MCP（Model Context Protocol）サーバー対応

---

## アーキテクチャ



go-text-lint/
├── lint/                      # コア検査エンジン（AI不要）
│   ├── detector.go            # script検出（簡体字・キリル・ハングル等）
│   ├── simulator.go           # SIMP表照合
│   └── invisible.go           # 不可視文字検出（U+FFFD等）
├── ai/                        # AI連携（オプション）
│   ├── interface.go           # AIプロバイダーインターフェース
│   ├── ollama.go              # ローカルOllama実装（メイン）
│   ├── openai.go              # クラウドOpenAI実装（オプション）
│   └── corrector.go           # 修正提案ロジック
├── server/                    # HTTP APIサーバー
│   ├── main.go                # エントリーポイント
│   ├── handlers.go            # APIハンドラ
│   ├── middleware.go          # ミドルウェア
│   └── config.go              # 設定管理（環境変数）
├── mcp/                       # MCPサーバー（オプション）
│   ├── server.go              # MCPサーバー本体
│   ├── tools.go               # MCPツール定義
│   └── resources.go           # MCPリソース定義
├── dictionaries/
│   ├── simp_table.txt         # 簡体字表
│   └── script_ranges.go       # script範囲定義
├── Dockerfile                 # コンテナイメージ（両方で共用）
├── docker-compose.yml         # ローカル/自前サーバー用
├── cloudrun.yaml              # Cloud Runデプロイ設定
├── LICENSE                    # MIT License
└── README.md                  # 日英バイリンガル

---

## API仕様

### エンドポイント一覧

| エンドポイント | メソッド | 機能 | 認証 |
|--------------|----------|------|------|
| `/inspect` | POST | テキスト検査 | 不要 |
| `/inspect-file` | POST | ファイル検査 | 不要 |
| `/dict` | GET | 辞書取得 | 不要 |
| `/dict` | POST | 辞書更新 | 必要（管理用） |
| `/health` | GET | ヘルスチェック | 不要 |
| `/mcp` | - | MCPエンドポイント | オプション |

### 1. POST /inspect

テキストを検査し、問題点と修正案を返す。

**リクエスト**:
```json
{
  "text": "この文字は选です"
}
```

**レスポンス（AI無効時）**:
```json
{
  "issues": [
    {
      "type": "simplified_chinese",
      "original": "选",
      "suggested": "選",
      "position": 7,
      "confidence": 1.0
    }
  ],
  "corrected": "この文字は選です"
}
```

**レスポンス（AI有効時）**:
```json
{
  "issues": [
    {
      "type": "simplified_chinese",
      "original": "选",
      "suggested": "選",
      "position": 7,
      "confidence": 0.95,
      "ai_suggestion": "選"
    }
  ],
  "corrected": "この文字は選です"
}
```

### 2. POST /inspect-file

ファイルを検査する。

**リクエスト**:
```json
{
  "path": "/path/to/file.txt"
}
```

**レスポンス**: `/inspect`と同様（`corrected_content`フィールドに修正後の内容）

### 3. GET /dict

現在の辞書を取得する。

**レスポンス**:
```json
{
  "simp_table": ["选→選", " Emerald→エメラルド", ...],
  "script_ranges": {
    "simplified_chinese": "\u4e00-\u9fff",
    "kana": "\u3040-\u309f",
    "cyrillic": "\u0400-\u04ff"
  }
}
```

### 4. POST /dict

辞書を更新する（管理用、認証必要）。

**リクエスト**:
```json
{
  "term": "选",
  "type": "simplified_chinese",
  "correct": "選"
}
```

### 5. GET /health

ヘルスチェック。

**レスポンス**:
```json
{
  "status": "ok",
  "version": "0.1.0",
  "ai_provider": "ollama"
}
```

---

## AIプロバイダー

### インターフェース

```go
type AIProvider interface {
    SuggestCorrection(ctx context.Context, segment, issueType string) (*Correction, error)
}
```

### 設定（環境変数）

| 変数名 | 説明 | デフォルト |
|--------|------|-----------|
| `AI_PROVIDER` | プロバイダー種別 (`ollama` / `openai` / `none`) | `none` |
| `OLLAMA_ENDPOINT` | Ollamaエンドポイント | `http://localhost:11434` |
| `OLLAMA_MODEL` | Ollamaモデル名 | `llama3.2:3b` |
| `OPENAI_API_KEY` | OpenAI APIキー | - |
| `OPENAI_MODEL` | OpenAIモデル名 | `gpt-4` |

### 動作モード

| AI_PROVIDER | 動作 |
|-------------|------|
| `none` | ルールベースのみ、AI修正提案なし |
| `ollama` | ローカルOllamaで修正提案 |
| `openai` | クラウドOpenAIで修正提案 |

---

## デプロイ

### パターン1: ローカルサーバー（メイン）

**用途**: Producerさん自身のローカルAI作業用

```bash
# Ollamaと連携して起動
AI_PROVIDER=ollama \
OLLAMA_ENDPOINT=http://localhost:11434 \
OLLAMA_MODEL=llama3.2:3b \
./go-text-lint --port 8080

# またはDocker Compose
AI_PROVIDER=ollama docker-compose up -d
```

**特徴**:
- プライバシー重視
- オフライン動作
- Ollamaで修正提案

### パターン2: Cloud Run（Vibe Work用）

**用途**: Vibe Work（MistralクラウドAI）から呼び出す

```bash
# ビルドとデプロイ
gcloud builds submit --tag gcr.io/PROJECT/go-text-lint
gcloud run deploy go-text-lint \
  --image gcr.io/PROJECT/go-text-lint \
  --platform managed \
  --set-env-vars AI_PROVIDER=none
```

**特徴**:
- Vibe WorkからHTTPで呼び出し可能
- オートスケール
- 24/7稼働

---

## MCP対応

`--enable-mcp`フラグでMCPサーバーモードを起動可能。

```bash
./go-text-lint --enable-mcp --mcp-port 8081
```

### MCPツール定義

| ツール名 | 機能 | 入力 | 出力 |
|----------|------|------|------|
| `inspect_text` | テキスト検査 | `text: string` | `{ issues: [...], corrected: string }` |
| `inspect_file` | ファイル検査 | `path: string` | `{ issues: [...], corrected_content: string }` |
| `add_dict_term` | 辞書追加 | `term: string, type: string` | `{ success: bool }` |
| `get_dict` | 辞書取得 | - | `{ terms: [...] }` |

### Vibe Workへの登録

MCPコネクタとして登録:
- エンドポイント: `http://localhost:8081/mcp`（ローカル）またはCloud RunのURL
- 認証: Bearer token（オプション）

---

## 検査項目

| タイプ | 説明 | 検出方法 |
|--------|------|----------|
| `simplified_chinese` | 簡体字混入 | SIMP表照合 + Unicode範囲 |
| `traditional_chinese` | 繁体字混入 | Unicode範囲 |
| `korean` | ハングル混入 | Unicode範囲（U+1100-11FF, U+3130-318F, U+A960-A97F, U+D7B0-D7FF, U+AC00-D7A3） |
| `cyrillic` | キリル文字混入 | Unicode範囲（U+0400-04FF） |
| `full_width_alnum` | 全角英数 | Unicode範囲（U+FF10-FF19, U+FF21-FF3A, U+FF41-FF5A） |
| `invisible` | 不可視文字 | U+FFFD, U+200B-U+200D, U+FEFF等 |
| `kana_mix` | 和文ラテン混入 | ラテン文字の和文内出現 |

---

## ディレクトリ構造の詳細

### lint/ - コア検査エンジン

```go
// detector.go
type Detector struct {
    scriptRanges map[string]*regexp.Regexp
}

func (d *Detector) DetectScript(text string) []Issue

// simulator.go
type SIMPTable struct {
    mappings map[string]string
}

func (s *SIMPTable) Load(path string) error
func (s *SIMPTable) Check(text string) []Issue

// invisible.go
func DetectInvisible(text string) []Issue
```

### ai/ - AI連携

```go
// interface.go
type AIProvider interface {
    SuggestCorrection(ctx context.Context, segment, issueType string) (*Correction, error)
}

type Correction struct {
    Original   string
    Suggested  string
    Confidence float64
}

// ollama.go
type OllamaCorrector struct {
    Endpoint string
    Model    string
}

func (o *OllamaCorrector) SuggestCorrection(ctx context.Context, segment, issueType string) (*Correction, error)

// openai.go
type OpenAICorrector struct {
    APIKey string
    Model  string
}

func (o *OpenAICorrector) SuggestCorrection(ctx context.Context, segment, issueType string) (*Correction, error)
```

### server/ - HTTP API

```go
// main.go
func main() {
    config := LoadConfig()
    aiProvider := NewAIProvider(config)
    detector := NewDetector()
    simpTable := LoadSIMPTable("dictionaries/simp_table.txt")

    router := gin.Default()
    router.POST("/inspect", handlerInspect(detector, simpTable, aiProvider))
    router.POST("/inspect-file", handlerInspectFile(detector, simpTable, aiProvider))
    router.GET("/dict", handlerGetDict(simpTable))
    router.POST("/dict", authMiddleware(), handlerUpdateDict(simpTable))
    router.GET("/health", handlerHealth(config))

    if config.EnableMCP {
        mcpServer := NewMCPServer(detector, simpTable, aiProvider)
        go mcpServer.Start(config.MCPPort)
    }

    router.Run(":" + config.Port)
}
```

---

## QualiArtsアピールポイント

| 観点 | 内容 |
|------|------|
| Go実践 | HTTPサーバー、ミドルウェア、設定管理、インターフェース抽象化 |
| マルチデプロイ | Cloud Run + ローカルサーバーの両対応（12-factor app） |
| Docker | コンテナ化、docker-compose |
| MCP | Model Context Protocol対応 |
| AI抽象化 | プロバイダーインターフェース、フォールバック設計 |
| プライバシー | ローカルOllama対応、オフライン動作 |

この「**同じコードでクラウドとローカルの両方を支え、AIプロバイダーも抽象化する**」設計は、technote 113で語られる「リージョナルAPIとグローバルAPIの使い分け」や、実務でAI機能を組み込む際のベストプラクティスとしてアピールできる。

---

## ライセンス

MIT License

---

## 更新履歴

- 2026-12-27: 初版作成
