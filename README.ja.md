<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/banner-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/banner-light.svg">
    <img alt="Hoshiki — Go + Pure-Go SQLite シングルバイナリ・セルフホストブログエンジン" src="docs/assets/banner-light.svg" width="100%">
  </picture>

  <p>
    <a href="README.md">English</a> ·
    <a href="README.zh-TW.md">繁體中文</a> ·
    <a href="README.zh-CN.md">简体中文</a> ·
    <strong>日本語</strong>
  </p>

  <p>
    <a href="https://github.com/hoshimoe/Hoshiki/actions/workflows/check.yml"><img src="https://img.shields.io/github/actions/workflow/status/hoshimoe/Hoshiki/check.yml?branch=main&label=CI&style=flat-square&color=4c5cb2" alt="CI ステータス"></a>
    <img src="https://img.shields.io/badge/Go-Pure--Go%20SQLite-b03f34?style=flat-square" alt="Go + Pure-Go SQLite">
    <img src="https://img.shields.io/badge/Deploy-Single%20Static%20Binary-a87a34?style=flat-square" alt="シングルバイナリ">
    <img src="https://img.shields.io/badge/Themes-4%20Built--In%20%2B%20Custom-3b4996?style=flat-square" alt="4 種の内蔵テーマ">
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-525766?style=flat-square" alt="MIT ライセンス"></a>
  </p>

  <p>
    <strong>Go・Pure-Go SQLite・サーバーサイド HTML で構築されたシングルバイナリのセルフホストブログ＆パブリッシングエンジン。</strong><br>
    CSS・フォントサブセット・ネイティブ JS を実行ファイルへ完全内包し、本番環境で Node.js を必要としません。
  </p>
</div>

---

## スクリーンショット

<table>
  <tr>
    <td width="50%">
      <img src="docs/screenshots/home-celestia-day.png" alt="Hoshiki Celestia デイモードのトップページ">
      <p align="center"><sub><strong>Celestia・デイモード</strong> — 和紙調の背景、天球儀の装飾、朱印モチーフと告知バナー</sub></p>
    </td>
    <td width="50%">
      <img src="docs/screenshots/home-celestia-night.png" alt="Hoshiki Celestia ナイトモードのトップページ">
      <p align="center"><sub><strong>Celestia・ナイトモード</strong> — 深い星空の観測所をイメージしたダークテーマ</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="docs/screenshots/article-reader.png" alt="Hoshiki 記事リーダーと目次・Chroma シンタックスハイライト">
      <p align="center"><sub><strong>記事リーダー</strong> — 折りたたみ可能な目次、Chroma サーバーサイド強調表示、没入型翻訳</sub></p>
    </td>
    <td width="50%">
      <img src="docs/screenshots/admin-console.png" alt="Hoshiki 管理コンソール">
      <p align="center"><sub><strong>独立管理コンソール</strong> — 記事・固定ページ、下書き、リビジョン履歴、メディア、ロール権限管理</sub></p>
    </td>
  </tr>
</table>

---

## 主な特徴

- **シングルバイナリ & Pure-Go SQLite**：`CGO_ENABLED=0` の単一静的バイナリとして配布可能。WAL・`FULL` 同期・外部キー制約・排他ファイルロック・リビジョン番号による楽観的同時実行制御を備え、PostgreSQL / MySQL ストレージ契約にも対応します。
- **4 種の内蔵テーマ & カスタムテーマエンジン**：**Celestia**、**Lumen**、**Paper**、**Midnight** の 4 テーマを標準搭載し、ライト／ダーク／システム連動モードを切り替え可能。外部 Go `html/template` テーマやカスタムページテンプレートにも対応します。
- **サーバー負荷ゼロのクライアントサイド検索**：公開記事の圧縮インデックスをブラウザ側へオンデマンド配信し、Web Worker 上で CJK 部分一致検索とハイライトを実行します。
- **洗練された読書体験**：Markdown / HTML 編集、Chroma によるサーバーサイドコードハイライト、記事目次（Reading Outline）、見出し `#` パーマリンク、没入型翻訳（OpenCC 内蔵 + ブラウザ Translator API）、ライトボックスを備えます。
- **パスワードレス OIDC 認証 & モジュール拡張**：パスワードを一切保存せず OIDC（Authorization Code + S256 PKCE + RS256 JWKS）で認証。公開モジュール API により `friends` / `notices` などの拡張データ・イベント・管理画面を安全に追加できます。
- **Typecho 1.3.0 移行 & ポータブルバックアップ**：URL リダイレクト・コメント階層・添付ハッシュを保持した 4 段階オフライン移行ツール、SHA-256 マニフェスト付きエクスポート、25 プラットフォーム向け再現可能リリース（`SHA256SUMS` + GitHub Artifact Attestation）に対応します。

---

## クイックスタート

```sh
# ビルド＆テスト（hoshi-build 利用時）
hoshi test
hoshi build

# または標準 Go / npm ツールチェーン
go test ./... && go vet ./... && go build -o hoshiki ./cmd/hoshiki

# 初期化と起動（config.example.yaml / secrets.example.yaml をリポジトリ外へコピーして設定）
hoshiki check-config --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki init         --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
hoshiki serve        --config /etc/hoshiki/config.yaml --secrets /etc/hoshiki/secrets.yaml
```

詳細な設定リファレンス・モジュール開発・移行手順は [English README](README.md)・[繁體中文ドキュメント](README.zh-TW.md) および `docs/` 配下の各ドキュメントをご覧ください。

## ライセンス

[MIT License](LICENSE) の下で公開されています。
