# Kovex Code UI

this is a agentic code. like a claude code and Codex.

**「設定ゼロですぐ使える、マルチエージェント司令室GUI」** の画面です。

このリポジトリで公開しているのは、司令室GUIの画面
（`web/` のHTML/CSS/JS）だけです。
Kovex Code の本体（Goのローカル本体・推論エンジン・公式AI・
クレジット・認証）は非公開リポジトリで開発しています。

## 画面の構成

- 左: チーム編成（役割ごとにモデルを差し替え。編成画面は隠さず主役）
- 中央: タイムライン（会議招集・エージェントの会話・承認カード）
- 右: 安全・予算管理（予算上限スライダー、変更ファイル一覧）

TypeScriptは使わず、HTML/CSS＋最小限の素のJSで書いています。
UI改善のPRは歓迎します。

## 免責事項

無保証です。本ソフトウェアの利用によって生じた損害について、作者は責任を負いません。

## ライセンス

GNU Affero General Public License v3.0（AGPL-3.0）
